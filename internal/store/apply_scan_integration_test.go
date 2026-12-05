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
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// findingsKindCases are the findings kinds' rows of TestApply_EveryKind:
// each applies, is a no-op when replayed, and is not overwritten by an
// older event.
func findingsKindCases() []kindCase {
	scan := func(kind store.Kind, key string, at time.Time, outcome string) store.Event {
		return ev(kind, key, at, 300, &store.Scan{V: 1, Scan: findings.Scan{
			ID: "scan-300", Source: "syft", SourceVersion: outcome, StartedAt: setupAt, Outcome: outcome,
		}})
	}
	sbom := func(key string, at time.Time, purl string) store.Event {
		return ev(store.KindSBOMStored, key, at, 301, &store.SBOMStored{
			V: 1,
			SBOM: findings.SBOM{
				RepoID: 301, Source: "syft", Format: "cyclonedx-json",
				ObjectKey: "sbom/301/" + key, SHA256: key, GeneratedAt: at,
			},
			Components: []findings.Component{{PURL: purl, Scope: findings.ScopeDirect}},
		})
	}
	set := func(key string, at time.Time, version string) store.Event {
		return ev(store.KindFindingsSynced, key, at, 302, &store.FindingsSynced{
			V: 1, ScanID: key, Source: "grype", ObservedAt: at, Full: true,
			Findings: []findings.Finding{{
				Kind: findings.KindVulnerability, AdvisoryID: "CVE-2026-302",
				PURL: "pkg:npm/left-pad@" + version, Severity: findings.SeverityHigh,
			}},
		})
	}
	advisory := func(key string, at time.Time, summary string, sev findings.Severity) store.Event {
		return ev(store.KindAdvisoryUpdated, key, at, 0, &store.AdvisoryUpdated{
			V: 1, Source: "grype", ObservedAt: at,
			Advisories: []findings.Advisory{{ID: "CVE-2026-303", Summary: summary, Severity: sev}},
		})
	}

	return []kindCase{
		{
			name: "scan.started", role: storetest.RoleScan,
			newer: scan(store.KindScanStarted, "ss/new", newerAt, "new"),
			older: scan(store.KindScanStarted, "ss/old", olderAt, "old"),
			views: []view{{"scans", "id = 'scan-300'"}}, want: `"source_version": "new"`,
		},
		{
			name: "scan.finished", role: storetest.RoleScan,
			newer: scan(store.KindScanFinished, "sf/new", newerAt.Add(time.Hour), "succeeded"),
			older: scan(store.KindScanFinished, "sf/old", olderAt, "failed"),
			views: []view{{"scans", "id = 'scan-300'"}}, want: `"outcome": "succeeded"`,
		},
		{
			name: "sbom.stored", role: storetest.RoleScan,
			newer: sbom("sb-new", newerAt, "pkg:npm/left-pad@1.3.0"),
			older: sbom("sb-old", olderAt, "pkg:npm/left-pad@1.0.0"),
			views: []view{{"sboms", "repo_id = 301"}, {"components", "repo_id = 301"}},
			want:  `"version": "1.3.0"`,
		},
		{
			name: "findings.synced", role: storetest.RoleScan,
			newer: set("fs-new", newerAt, "1.3.0"),
			older: set("fs-old", olderAt, "1.0.0"),
			views: []view{{"findings", "repo_id = 302"}, {"finding_sets", "repo_id = 302"}},
			want:  `"version": "1.3.0"`,
		},
		{
			name: "advisory.updated", role: storetest.RoleScan,
			newer: advisory("au/new", newerAt, "newer summary", findings.SeverityHigh),
			older: advisory("au/old", olderAt, "older summary", findings.SeverityLow),
			views: []view{{"advisories", "id = 'CVE-2026-303'"}}, want: `"newer summary"`,
		},
	}
}

// findingRows reads the findings of a repository as fingerprint to
// state, advisory and first_seen_at.
type findingRow struct {
	state, advisory string
	firstSeen       time.Time
	resolved        bool
}

func findingRows(t *testing.T, p *pgxpool.Pool, repoID int64) map[string]findingRow {
	t.Helper()
	rows, err := p.Query(t.Context(),
		`SELECT fingerprint, state, coalesce(advisory_id, ''), first_seen_at, resolved_at IS NOT NULL
		 FROM findings WHERE repo_id = $1`, repoID)
	if err != nil {
		t.Fatalf("query findings: %v", err)
	}
	defer rows.Close()

	out := make(map[string]findingRow)
	for rows.Next() {
		var fp string
		var r findingRow
		if err := rows.Scan(&fp, &r.state, &r.advisory, &r.firstSeen, &r.resolved); err != nil {
			t.Fatalf("scan finding: %v", err)
		}
		out[fp] = r
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read findings: %v", err)
	}

	return out
}

func vuln(fp, advisory string) findings.Finding {
	return findings.Finding{
		Fingerprint: fp, Kind: findings.KindVulnerability, AdvisoryID: advisory,
		PURL: "pkg:npm/" + fp + "@1.0.0", Severity: findings.SeverityMedium,
	}
}

func synced(repoID int64, scanID string, at time.Time, full bool, fs ...findings.Finding) store.Event {
	return ev(store.KindFindingsSynced, store.FindingsSyncedKey(repoID, "grype", scanID), at, repoID,
		&store.FindingsSynced{V: 1, ScanID: scanID, Source: "grype", ObservedAt: at, Full: full, Findings: fs})
}

func TestApply_FindingsLifecycle(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	s := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	ctx := t.Context()
	const repo = 400
	t0 := base
	append1 := func(e store.Event) {
		t.Helper()
		if err := s.Append(ctx, e); err != nil {
			t.Fatalf("Append(%s): %v", e.Key, err)
		}
	}

	append1(synced(repo, "s1", t0, true, vuln("a", "CVE-1"), vuln("b", "CVE-2")))
	got := findingRows(t, owner, repo)
	if len(got) != 2 || got["a"].state != "open" || got["b"].state != "open" {
		t.Fatalf("after the first set = %+v, want a and b open", got)
	}

	t.Run("a full set resolves what it omits", func(t *testing.T) {
		append1(synced(repo, "s2", t0.Add(time.Hour), true, vuln("a", "CVE-1")))
		got := findingRows(t, owner, repo)
		if got["a"].state != "open" || got["b"].state != "resolved" || !got["b"].resolved {
			t.Errorf("after s2 = %+v, want a open and b resolved", got)
		}
	})

	t.Run("a partial set resolves nothing", func(t *testing.T) {
		append1(synced(repo, "p1", t0.Add(2*time.Hour), false, vuln("c", "CVE-3")))
		got := findingRows(t, owner, repo)
		if got["a"].state != "open" || got["c"].state != "open" {
			t.Errorf("after the partial set = %+v, want a and c open", got)
		}
	})

	t.Run("a finding that returns reopens and keeps first_seen_at", func(t *testing.T) {
		append1(synced(repo, "s3", t0.Add(3*time.Hour), true, vuln("a", "CVE-1"), vuln("b", "CVE-2")))
		got := findingRows(t, owner, repo)
		if got["b"].state != "open" || got["b"].resolved {
			t.Errorf("b = %+v, want reopened", got["b"])
		}
		if !got["b"].firstSeen.Equal(t0) {
			t.Errorf("b first_seen_at = %s, want %s", got["b"].firstSeen, t0)
		}
		// The partial set's finding is omitted by this full set.
		if got["c"].state != "resolved" {
			t.Errorf("c = %+v, want resolved by the full set", got["c"])
		}
	})

	t.Run("a duplicate key is a no-op", func(t *testing.T) {
		before := snapshot(t, owner, "findings", fmt.Sprintf("repo_id = %d", repo))
		dup := synced(repo, "s3", t0.Add(4*time.Hour), true)
		append1(dup)
		if after := snapshot(t, owner, "findings", fmt.Sprintf("repo_id = %d", repo)); after != before {
			t.Errorf("duplicate key changed findings:\n got %s\nwant %s", after, before)
		}
	})

	t.Run("an older set never overwrites a newer one", func(t *testing.T) {
		before := snapshot(t, owner, "findings", fmt.Sprintf("repo_id = %d", repo))
		append1(synced(repo, "s0", t0.Add(-time.Hour), true, vuln("z", "CVE-9")))
		if after := snapshot(t, owner, "findings", fmt.Sprintf("repo_id = %d", repo)); after != before {
			t.Errorf("older set changed findings:\n got %s\nwant %s", after, before)
		}
	})
}

func TestApply_AdvisoryAliases(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	s := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	ctx := t.Context()
	const repo = 410
	advisories := func(key string, at time.Time, as ...findings.Advisory) store.Event {
		return ev(store.KindAdvisoryUpdated, key, at, 0,
			&store.AdvisoryUpdated{V: 1, Source: "grype", ObservedAt: at, Advisories: as})
	}

	// A source that knows only the GHSA: the finding and the advisory
	// are under it.
	if err := s.Append(ctx,
		advisories("adv/1", base, findings.Advisory{ID: "GHSA-aaaa-bbbb-cccc", Severity: findings.SeverityMedium}),
		synced(repo, "s1", base, true, vuln("x", "GHSA-aaaa-bbbb-cccc")),
	); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if got := findingRows(t, owner, repo)["x"].advisory; got != "GHSA-aaaa-bbbb-cccc" {
		t.Fatalf("advisory before the alias = %q", got)
	}

	// The CVE arrives with the GHSA as an alias: one row under the CVE,
	// the finding re-attached, the highest severity kept.
	if err := s.Append(ctx, advisories("adv/2", base.Add(time.Hour), findings.Advisory{
		ID: "CVE-2026-1", Aliases: []string{"GHSA-aaaa-bbbb-cccc"}, Severity: findings.SeverityLow,
	})); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if got := findingRows(t, owner, repo)["x"].advisory; got != "CVE-2026-1" {
		t.Errorf("advisory after the alias = %q, want CVE-2026-1", got)
	}
	var n int
	var severity string
	if err := owner.QueryRow(
		ctx,
		`SELECT count(*), max(severity) FROM advisories WHERE id = 'CVE-2026-1' OR 'GHSA-aaaa-bbbb-cccc' = ANY(aliases) OR id = 'GHSA-aaaa-bbbb-cccc'`,
	).Scan(&n, &severity); err != nil {
		t.Fatal(err)
	}
	if n != 1 || severity != "medium" {
		t.Errorf("advisory rows = %d, severity %q; want 1 row at medium", n, severity)
	}

	// A later set from a GHSA-only source lands on the CVE.
	if err := s.Append(ctx, synced(repo, "s2", base.Add(2*time.Hour), true, vuln("x", "ghsa-AAAA-bbbb-cccc"))); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if got := findingRows(t, owner, repo)["x"].advisory; got != "CVE-2026-1" {
		t.Errorf("advisory of a GHSA-only report = %q, want CVE-2026-1", got)
	}
}

func TestGrants_Findings(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	tables := []string{"scans", "sboms", "components", "advisories", "findings", "finding_sets"}
	want := map[string]map[string]bool{
		storetest.RoleScan:   {"SELECT": true, "INSERT": true, "UPDATE": true, "DELETE": true},
		storetest.RoleWorker: {"SELECT": true},
		storetest.RoleRO:     {"SELECT": true},
		storetest.RoleIngest: {},
		storetest.RoleImport: {},
	}
	for role, privs := range want {
		for _, table := range tables {
			for _, priv := range []string{"SELECT", "INSERT", "UPDATE", "DELETE"} {
				var has bool
				if err := owner.QueryRow(t.Context(), "SELECT has_table_privilege($1, $2, $3)", role, table, priv).Scan(&has); err != nil {
					t.Fatal(err)
				}
				if has != privs[priv] {
					t.Errorf("%s %s on %s = %v, want %v", role, priv, table, has, privs[priv])
				}
			}
		}
	}

	// boopd_scan appends events; it never updates or deletes them.
	for priv, want := range map[string]bool{"INSERT": true, "UPDATE": false, "DELETE": false} {
		var has bool
		if err := owner.QueryRow(t.Context(), "SELECT has_table_privilege($1, 'events', $2)", storetest.RoleScan, priv).Scan(&has); err != nil {
			t.Fatal(err)
		}
		if has != want {
			t.Errorf("%s %s on events = %v, want %v", storetest.RoleScan, priv, has, want)
		}
	}
}

// scan.started and scan.finished set the repository's scan state
// through boopd_scan's column grant; an older scan never overwrites a
// newer one, and a repository with no row is left alone (IMPL-0007 6.8).
func TestApply_RepoScanState(t *testing.T) {
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	s := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	ctx := t.Context()
	const repo = 420
	if _, err := owner.Exec(ctx,
		`INSERT INTO repositories (id, installation_id, owner, slug, updated_at) VALUES ($1, 1, 'acme', 'acme/api', $2)`,
		repo, base); err != nil {
		t.Fatal(err)
	}
	scanEv := func(kind store.Kind, id string, at time.Time, outcome string) store.Event {
		sc := findings.Scan{ID: id, Source: "syft", StartedAt: at, Outcome: outcome}
		if kind == store.KindScanFinished {
			fin := at.Add(time.Minute)
			sc.FinishedAt = &fin
		}
		return ev(kind, string(kind)+"/"+id, at, repo, &store.Scan{V: 1, Scan: sc})
	}
	state := func() (st, id string, at time.Time) {
		t.Helper()
		if err := owner.QueryRow(ctx,
			`SELECT scan_state, last_scan_id, last_scan_at FROM repositories WHERE id = $1`, repo).Scan(&st, &id, &at); err != nil {
			t.Fatal(err)
		}
		return st, id, at
	}

	t1 := base.Add(time.Hour)
	if err := s.Append(ctx, scanEv(store.KindScanStarted, "s1-syft", t1, "")); err != nil {
		t.Fatal(err)
	}
	if st, id, at := state(); st != store.ScanStateRunning || id != "s1-syft" || !at.Equal(t1) {
		t.Errorf("after the start = %s %s %s", st, id, at)
	}
	if err := s.Append(ctx, scanEv(store.KindScanFinished, "s1-syft", t1, "Succeeded")); err != nil {
		t.Fatal(err)
	}
	if st, _, at := state(); st != "Succeeded" || !at.Equal(t1.Add(time.Minute)) {
		t.Errorf("after the finish = %s %s", st, at)
	}
	if err := s.Append(ctx,
		scanEv(store.KindScanFinished, "s0-syft", base, "Failed"),
		ev(store.KindScanFinished, "sf/none", t1, 999, &store.Scan{V: 1, Scan: findings.Scan{ID: "x", Source: "syft", StartedAt: t1}}),
	); err != nil {
		t.Fatal(err)
	}
	if st, id, _ := state(); st != "Succeeded" || id != "s1-syft" {
		t.Errorf("an older scan overwrote the state: %s %s", st, id)
	}
}

// PendingMatches lists the SBOMs a runner has not matched against a
// database version: all after an update, only new ones otherwise; a
// failed match stays pending. LastDBVersion is the newest match's.
func TestStore_PendingMatches(t *testing.T) {
	srv := migrated(t)
	s := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	ctx := t.Context()
	sbom := func(repo int64, sha string) store.Event {
		return ev(store.KindSBOMStored, fmt.Sprintf("sb/%d/%s", repo, sha), base, repo, &store.SBOMStored{V: 1, SBOM: findings.SBOM{
			RepoID: repo, CommitSHA: sha, Source: "syft", Format: "cyclonedx-json", ObjectKey: fmt.Sprintf("sbom/%d/%s", repo, sha),
			SHA256: sha, GeneratedAt: base,
		}})
	}
	match := func(repo int64, sha, db, outcome string, at time.Time) store.Event {
		return ev(store.KindScanFinished, fmt.Sprintf("m/%d/%s/%s", repo, db, outcome), at, repo, &store.Scan{V: 1, Scan: findings.Scan{
			ID: fmt.Sprintf("match-%d-%s-%s", repo, db, outcome), Source: "grype", CommitSHA: sha, DBVersion: db,
			Outcome: outcome, StartedAt: at,
		}})
	}
	if err := s.Append(ctx, sbom(500, "a"), sbom(501, "b"), sbom(502, "c"),
		match(500, "a", "v1", "Succeeded", base.Add(time.Hour)),
		match(501, "b", "v1", "Failed", base.Add(time.Hour)),
	); err != nil {
		t.Fatal(err)
	}
	repos := func(db string, repo int64) []int64 {
		t.Helper()
		got, err := s.PendingMatches(ctx, "grype", db, repo)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, p := range got {
			if p.RepoID >= 500 && p.RepoID < 600 {
				out = append(out, p.RepoID)
			}
		}
		return out
	}
	if got := repos("v1", 0); fmt.Sprint(got) != "[501 502]" {
		t.Errorf("pending at v1 = %v, want the failed and the new", got)
	}
	if got := repos("v2", 0); fmt.Sprint(got) != "[500 501 502]" {
		t.Errorf("pending at v2 = %v, want all after an update", got)
	}
	if got := repos("v1", 502); fmt.Sprint(got) != "[502]" {
		t.Errorf("pending for 502 = %v", got)
	}
	if v, err := s.LastDBVersion(ctx, "grype"); err != nil || v != "v1" {
		t.Errorf("LastDBVersion = %q, %v", v, err)
	}
	if v, err := s.LastDBVersion(ctx, "nothing"); err != nil || v != "" {
		t.Errorf("LastDBVersion of nothing = %q, %v", v, err)
	}
}
