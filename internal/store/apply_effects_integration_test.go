//go:build integration

/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package store_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

const (
	cryptoFrom = "pkg:golang/golang.org/x/crypto@v0.31.0"
	cryptoTo   = "pkg:golang/golang.org/x/crypto@v0.35.0"
)

// effectsKindCases is effects.computed's apply case: the newer set's
// bucket wins and an older one changes nothing.
func effectsKindCases() []kindCase {
	const repo = 310
	seen := ev(store.KindFindingsSynced, "ec/seen", setupAt, repo, &store.FindingsSynced{
		V: 1, ScanID: "ec", Source: "grype", ObservedAt: setupAt, Full: true,
		Findings: []findings.Finding{cryptoFinding("ec-fp")},
	})
	computed := func(key string, at time.Time, b effects.BucketName, branch string) store.Event {
		return ev(store.KindEffectsComputed, key, at, repo, &store.EffectsComputed{
			V: 1, DBVersion: "2026-12-05T06:20:24Z", ComputedAt: at, Digest: key,
			Buckets: []effects.Bucket{{Fingerprint: "ec-fp", Bucket: b, FixedByBranch: branch}},
			Counts:  map[effects.BucketName]int{b: 1},
		})
	}
	return []kindCase{{
		name: "effects.computed", role: storetest.RoleScan,
		setup: []store.Event{seen},
		newer: computed("ec/new", newerAt, effects.FixedByOpenPR, "renovate/crypto"),
		older: computed("ec/old", olderAt, effects.NoFix, ""),
		views: []view{{"findings", fmt.Sprintf("repo_id = %d", repo)}}, want: `"bucket": "fixed-by-open-pr"`,
	}, {
		// Timeline-only: the worker's PlanRun records a cap it hit.
		name: "effects.capped", role: storetest.RoleWorker,
		newer: ev(store.KindEffectsCapped, "cap/new", newerAt, repo, &store.EffectsCapped{
			V: 1, MaxRules: 1, Generated: 2,
			Dropped: []effects.UpdateKey{{Branch: "renovate/x", PackageFile: "go.mod", PackageName: "example.com/x"}},
		}),
		older: ev(store.KindEffectsCapped, "cap/old", olderAt, repo, &store.EffectsCapped{V: 1, MaxRules: 1, Generated: 3}),
		views: []view{{"findings", fmt.Sprintf("repo_id = %d", repo)}},
	}}
}

func cryptoFinding(fp string) findings.Finding {
	return findings.Finding{
		Fingerprint: fp, Kind: findings.KindVulnerability, AdvisoryID: "CVE-2025-22869", PURL: cryptoFrom,
		FixedVersions: []string{"v0.35.0"}, FixState: findings.FixFixed, Severity: findings.SeverityHigh,
	}
}

// effectFixture is a store with the four roles' writers.
type effectFixture struct {
	worker, ingest, scan *store.Store
	srv                  *storetest.Server
}

func newEffectFixture(t *testing.T) *effectFixture {
	t.Helper()
	srv := migrated(t)
	return &effectFixture{
		srv:    srv,
		worker: store.New(pool(t, srv.RoleDSN(storetest.RoleWorker)), storetest.RoleWorker, nil),
		ingest: store.New(pool(t, srv.RoleDSN(storetest.RoleIngest)), storetest.RoleIngest, nil),
		scan:   store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil),
	}
}

// repoWithBump onboards repo with one proposed crypto bump on its
// branch, the pull request numbered pr (0 for none), and its open
// finding of the from version.
func (f *effectFixture) repoWithBump(t *testing.T, repo int64, pr int) {
	t.Helper()
	on := ev(store.KindRepoOnboarded, fmt.Sprintf("on/%d", repo), setupAt, repo,
		&store.Repository{V: 1, Owner: "acme", Slug: fmt.Sprintf("acme/r%d", repo)})
	run := ev(store.KindRunFinished, fmt.Sprintf("run/%d", repo), base, repo, &store.RunFinished{
		V: 1, RunID: fmt.Sprintf("run-%d", repo), Owner: "acme", Slug: fmt.Sprintf("acme/r%d", repo),
		StartedAt: base, FinishedAt: base, Outcome: store.RunSucceeded,
		Updates: []store.BranchUpdate{{
			Branch: "renovate/crypto", PRNumber: pr, PackageFile: "go.mod", PackageName: "golang.org/x/crypto",
			Manager: "gomod", Datasource: "go", UpdateType: "minor", FromVersion: "v0.31.0", ToVersion: "v0.35.0",
		}},
	})
	if err := f.worker.Append(t.Context(), on, run); err != nil {
		t.Fatal(err)
	}
	seen := ev(store.KindFindingsSynced, fmt.Sprintf("seen/%d", repo), base, repo, &store.FindingsSynced{
		V: 1, ScanID: "s", Source: "grype", ObservedAt: base, Full: true,
		Findings: []findings.Finding{cryptoFinding("fp-crypto")},
	})
	if err := f.scan.Append(t.Context(), seen); err != nil {
		t.Fatal(err)
	}
}

// pr records the pull request's state as ingest would.
func (f *effectFixture) pr(t *testing.T, repo int64, number int, state string, at time.Time) {
	t.Helper()
	opened := base
	e := ev(store.KindPROpened, fmt.Sprintf("pr/%d/%d/%s", repo, number, state), at, repo, &store.PullRequest{
		V: 1, Number: number, Branch: "renovate/crypto", State: state, Title: "Update crypto",
		OpenedAt: &opened, UpdatedAt: at,
	})
	e.Source, e.PRNumber = store.SourceWebhook, number
	if err := f.ingest.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

// pass runs one repository's effect pass at dbVersion as RecordEffects
// does: read, compute, append unless the digest is the last one.
func (f *effectFixture) pass(t *testing.T, repo int64, dbVersion string, at time.Time) *effects.Result {
	t.Helper()
	in, last, err := f.scan.EffectInput(t.Context(), repo, dbVersion)
	if err != nil {
		t.Fatal(err)
	}
	res := effects.Compute(in)
	digest := res.Digest(dbVersion)
	if digest == last {
		return res
	}
	e := ev(store.KindEffectsComputed, store.EffectsComputedKey(repo, digest, at), at, repo, &store.EffectsComputed{
		V: 1, DBVersion: dbVersion, ComputedAt: at, Digest: digest,
		Updates: res.Updates, Effects: res.Effects, Buckets: res.Buckets, Counts: res.Counts,
	})
	if err := f.scan.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
	return res
}

func (f *effectFixture) bucket(t *testing.T, repo int64) string {
	t.Helper()
	owner := pool(t, f.srv.OwnerDSN())
	var b *string
	if err := owner.QueryRow(t.Context(), `SELECT bucket FROM findings WHERE repo_id = $1 AND fingerprint = 'fp-crypto'`, repo).
		Scan(&b); err != nil {
		t.Fatal(err)
	}
	if b == nil {
		return ""
	}
	return *b
}

// TestEffects_SameBumpMatchedOnce: two repositories proposing the same
// bump need its two purls matched once (DESIGN-0009 § Computing V).
func TestEffects_SameBumpMatchedOnce(t *testing.T) {
	f := newEffectFixture(t)
	f.repoWithBump(t, 401, 0)
	f.repoWithBump(t, 402, 0)
	const db = "2026-12-05T06:20:24Z"
	purls, err := f.scan.UnmatchedPurls(t.Context(), db, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{cryptoFrom, cryptoTo}; !slices.Equal(purls, want) {
		t.Fatalf("UnmatchedPurls = %v, want %v", purls, want)
	}
	if err := f.scan.RecordPurlMatches(t.Context(), db, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}, cryptoTo: nil}); err != nil {
		t.Fatal(err)
	}
	for _, ids := range [][]int64{nil, {401}, {402}} {
		purls, err := f.scan.UnmatchedPurls(t.Context(), db, ids)
		if err != nil {
			t.Fatal(err)
		}
		if len(purls) != 0 {
			t.Errorf("UnmatchedPurls(%v) after the match = %v, want none", ids, purls)
		}
	}
	// A new build has matched nothing yet.
	if purls, _ := f.scan.UnmatchedPurls(t.Context(), "2026-12-06T06:20:24Z", []int64{401}); len(purls) != 2 {
		t.Errorf("UnmatchedPurls at a new build = %v, want both", purls)
	}
	repos, err := f.scan.EffectRepositories(t.Context())
	if err != nil || !slices.Equal(repos, []int64{401, 402}) {
		t.Errorf("EffectRepositories = %v, %v", repos, err)
	}
}

// TestEffects_BucketMoves follows the fixture repository's finding as
// its update waits, its pull request opens and is closed unmerged, and
// the update that crosses the fixed version shows fixes: 1 (Phase 12's
// success criteria).
func TestEffects_BucketMoves(t *testing.T) {
	f := newEffectFixture(t)
	const repo, db = 403, "2026-12-05T06:20:24Z"
	f.repoWithBump(t, repo, 0)
	if err := f.scan.RecordPurlMatches(t.Context(), db, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}, cryptoTo: {}}); err != nil {
		t.Fatal(err)
	}

	res := f.pass(t, repo, db, base.Add(time.Minute))
	if got := effects.Tally(res.Effects, effects.Fixes); got.Total() != 1 {
		t.Errorf("fixes = %+v, want 1", got)
	}
	if got := f.bucket(t, repo); got != string(effects.FixedByWaitingUpdate) {
		t.Errorf("waiting: bucket = %q", got)
	}

	// Renovate's next run reports the pull request; the store sees it open.
	run := ev(store.KindRunFinished, "run/403/b", base.Add(2*time.Minute), repo, &store.RunFinished{
		V: 1, RunID: "run-403-b", Owner: "acme", Slug: "acme/r403", Outcome: store.RunSucceeded,
		StartedAt: base.Add(2 * time.Minute), FinishedAt: base.Add(2 * time.Minute),
		Updates: []store.BranchUpdate{{
			Branch: "renovate/crypto", PRNumber: 21, PackageFile: "go.mod", PackageName: "golang.org/x/crypto",
			Manager: "gomod", Datasource: "go", FromVersion: "v0.31.0", ToVersion: "v0.35.0",
		}},
	})
	if err := f.worker.Append(t.Context(), run); err != nil {
		t.Fatal(err)
	}
	f.pr(t, repo, 21, "open", base.Add(3*time.Minute))
	f.pass(t, repo, db, base.Add(4*time.Minute))
	if got := f.bucket(t, repo); got != string(effects.FixedByOpenPR) {
		t.Errorf("open: bucket = %q", got)
	}
	be, err := f.scan.BranchEffects(t.Context(), []int64{repo}, []string{"renovate/crypto"})
	if err != nil {
		t.Fatal(err)
	}
	if len(be.Effects) != 1 || be.Effects[0].Effect != string(effects.Fixes) || len(be.States) != 1 || be.States[0].State != "known" {
		t.Errorf("BranchEffects = %+v", be)
	}
	counts, err := f.scan.BucketCounts(t.Context(), store.Scope{All: true}, nil)
	if err != nil || len(counts) != 1 || counts[0].Bucket != string(effects.FixedByOpenPR) || counts[0].Count != 1 || counts[0].Rank != 3 {
		t.Errorf("BucketCounts = %+v, %v", counts, err)
	}

	// Closed unmerged: Renovate will not propose it again.
	f.pr(t, repo, 21, "closed", base.Add(5*time.Minute))
	f.pass(t, repo, db, base.Add(6*time.Minute))
	if got := f.bucket(t, repo); got != string(effects.FixNotProposed) {
		t.Errorf("closed: bucket = %q", got)
	}

	// The next scan no longer reports it: resolved, no bucket.
	gone := ev(store.KindFindingsSynced, "seen/403/gone", base.Add(7*time.Minute), repo, &store.FindingsSynced{
		V: 1, ScanID: "s2", Source: "grype", ObservedAt: base.Add(7 * time.Minute), Full: true,
	})
	if err := f.scan.Append(t.Context(), gone); err != nil {
		t.Fatal(err)
	}
	if got := f.bucket(t, repo); got != "" {
		t.Errorf("resolved: bucket = %q, want none", got)
	}
}

// TestEffects_NewDatabaseNoRun: a new database build that knows an
// advisory for the from side changes the effect with no Renovate run
// (Phase 12's success criteria).
func TestEffects_NewDatabaseNoRun(t *testing.T) {
	f := newEffectFixture(t)
	const repo = 404
	f.repoWithBump(t, repo, 0)
	const v1, v2 = "2026-12-04T06:00:00Z", "2026-12-05T06:00:00Z"
	if err := f.scan.RecordPurlMatches(t.Context(), v1, base, map[string][]string{cryptoFrom: {}, cryptoTo: {}}); err != nil {
		t.Fatal(err)
	}
	res := f.pass(t, repo, v1, base.Add(time.Minute))
	if len(res.Effects) != 0 {
		t.Fatalf("v1 effects = %+v, want none", res.Effects)
	}
	if got := f.bucket(t, repo); got != string(effects.FixNotProposed) {
		t.Errorf("v1: bucket = %q", got)
	}

	if err := f.scan.RecordPurlMatches(t.Context(), v2, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}, cryptoTo: {}}); err != nil {
		t.Fatal(err)
	}
	res = f.pass(t, repo, v2, base.Add(2*time.Minute))
	if got := effects.Tally(res.Effects, effects.Fixes); got.Total() != 1 {
		t.Errorf("v2 fixes = %+v, want 1", got)
	}
	if got := f.bucket(t, repo); got != string(effects.FixedByWaitingUpdate) {
		t.Errorf("v2: bucket = %q", got)
	}
	set, err := f.scan.EffectSet(t.Context(), repo)
	if err != nil || set.DbVersion != v2 {
		t.Errorf("EffectSet = %+v, %v", set, err)
	}

	// The same answer again appends nothing.
	before := count(t, pool(t, f.srv.OwnerDSN()), `SELECT count(*) FROM events WHERE kind = 'effects.computed'`)
	f.pass(t, repo, v2, base.Add(3*time.Minute))
	if after := count(t, pool(t, f.srv.OwnerDSN()), `SELECT count(*) FROM events WHERE kind = 'effects.computed'`); after != before {
		t.Errorf("an unchanged pass appended: %d events, want %d", after, before)
	}

	// Retention drops the older build's cache, but not the newest.
	owner := pool(t, f.srv.OwnerDSN())
	if _, err := owner.Exec(t.Context(), `UPDATE purl_matches SET matched_at = $1`, base.Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	n, err := f.scan.Maintain(t.Context(), store.RuleEffects, base, store.Retention{Scans: 90 * 24 * time.Hour})
	if err != nil || n != 2 {
		t.Errorf("Maintain(effects) = %d, %v; want the 2 rows of v1", n, err)
	}
	if got := count(t, owner, `SELECT count(*) FROM purl_matches WHERE db_version = $1`, v2); got != 2 {
		t.Errorf("v2 rows = %d, want 2", got)
	}
}

// TestEffects_SeriesAndUnknown: the bucket series counts each
// repository's newest set by then, and an image update is unknown.
func TestEffects_SeriesAndUnknown(t *testing.T) {
	f := newEffectFixture(t)
	const repo = 405
	f.repoWithBump(t, repo, 7)
	const db = "2026-12-05T06:00:00Z"
	if err := f.scan.RecordPurlMatches(t.Context(), db, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}}); err != nil {
		t.Fatal(err)
	}
	// cryptoTo is not matched: the update's effect is unknown and covers
	// nothing.
	res := f.pass(t, repo, db, base.Add(time.Minute))
	if len(res.Updates) != 1 || res.Updates[0].State != effects.Unknown {
		t.Errorf("states = %+v, want unknown", res.Updates)
	}
	day := 24 * time.Hour
	origin := base.Truncate(day)
	points, err := f.scan.Series(t.Context(), store.Scope{All: true}, store.SeriesFindingsByBucket, origin.Add(-day), origin, day)
	if err != nil {
		t.Fatal(err)
	}
	if len(points) != 2 || points[0].Value != 0 || points[1].Value != 1 || points[1].By[string(effects.FixNotProposed)] != 1 {
		t.Errorf("series = %+v", points)
	}
}
