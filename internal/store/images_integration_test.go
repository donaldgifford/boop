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
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// imageKindCases are the image kinds' apply cases: a newer answer wins
// and an older one changes nothing (DESIGN-0012 § Data Model).
func imageKindCases() []kindCase {
	resolved := func(key string, at time.Time, digest string) store.Event {
		return ev(store.KindImageResolved, key, at, 0, &store.ImageResolved{V: 1, ResolvedAt: at, Refs: []store.ImageRef{{
			Repository: "docker.io/library/kc", Reference: "1", Platform: "linux/amd64", Digest: digest,
		}}})
	}
	scanned := func(key string, at time.Time, state string) store.Event {
		return ev(store.KindImageScanned, key, at, 0, &store.ImageScanned{
			V: 1, Digest: "sha256:kc", Repository: "docker.io/library/kc", Platform: "linux/amd64", State: state, ScannedAt: at,
		})
	}
	matched := func(key string, at time.Time, n int) store.Event {
		ms := make([]effects.ImageMatch, n)
		for i := range ms {
			ms[i] = effects.ImageMatch{AdvisoryID: fmt.Sprintf("CVE-%d", i), PurlBase: "pkg:deb/debian/kc", Severity: findings.SeverityHigh}
		}
		return ev(store.KindImageMatched, key, at, 0, &store.ImageMatched{
			V: 1, Digest: "sha256:kc", DBVersion: "db1", MatchedAt: at, Matches: ms, Counts: store.CountMatches(ms),
		})
	}
	return []kindCase{{
		name: "image.resolved", role: storetest.RoleScan,
		newer: resolved("img-resolved/new", newerAt, "sha256:new"), older: resolved("img-resolved/old", olderAt, "sha256:old"),
		views: []view{{"image_refs", "repository = 'docker.io/library/kc'"}}, want: `"digest": "sha256:new"`,
	}, {
		name: "image.scanned", role: storetest.RoleScan,
		newer: scanned("img-scanned/new", newerAt, store.ImageStateScanned), older: scanned("img-scanned/old", olderAt, store.ImageStateFailed),
		views: []view{{"images", "digest = 'sha256:kc'"}}, want: `"state": "scanned"`,
	}, {
		name: "image.matched", role: storetest.RoleScan,
		newer: matched("img-matched/new", newerAt, 2), older: matched("img-matched/old", olderAt, 1),
		views: []view{{"image_matches", "digest = 'sha256:kc'"}}, want: `"CVE-1"`,
	}}
}

const (
	imgDB      = "2026-12-05T06:20:24Z"
	debianFrom = "sha256:56ff"
	debianTo   = "sha256:e67e"
	platFrom   = "sha256:p-from"
	platTo     = "sha256:p-to"
	alpinePin  = "sha256:4934"
)

// repoWithImages onboards repo with three image updates from INV-0006's
// fixture: debian:12-slim rebuilt (both digests reported), alpine's
// pinDigest (a tag on one side, a digest on the other) and an OCI chart
// a kustomization lists.
func (f *effectFixture) repoWithImages(t *testing.T, repo int64) {
	t.Helper()
	on := ev(store.KindRepoOnboarded, fmt.Sprintf("on/%d", repo), setupAt, repo,
		&store.Repository{V: 1, Owner: fmt.Sprintf("own%d", repo), Slug: fmt.Sprintf("own%d/r", repo)})
	run := ev(store.KindRunFinished, fmt.Sprintf("run/%d", repo), base, repo, &store.RunFinished{
		V: 1, RunID: fmt.Sprintf("run-%d", repo), Owner: fmt.Sprintf("own%d", repo), Slug: fmt.Sprintf("own%d/r", repo),
		StartedAt: base, FinishedAt: base, Outcome: store.RunSucceeded,
		Updates: []store.BranchUpdate{{
			Branch: "renovate/debian", PRNumber: 7, PackageFile: "Dockerfile", PackageName: "debian", DepName: "debian",
			Manager: "dockerfile", Datasource: "docker", UpdateType: "digest", FromVersion: "12", ToVersion: "12-slim",
			CurrentValue: "12-slim", NewValue: "12-slim", CurrentDigest: debianFrom, NewDigest: debianTo,
		}, {
			Branch: "renovate/pin", PackageFile: "pin/Dockerfile", PackageName: "alpine", DepName: "alpine",
			Manager: "dockerfile", Datasource: "docker", UpdateType: "pinDigest", FromVersion: "3.22", ToVersion: "3.22",
			CurrentValue: "3.22", NewValue: "3.22", NewDigest: alpinePin,
		}, {
			Branch: "renovate/chart", PackageFile: "kustomization.yaml", PackageName: "ghcr.io/acme/charts/app", DepName: "app",
			Manager: "kustomize", Datasource: "docker", UpdateType: "minor", FromVersion: "1.2.0", ToVersion: "1.3.0",
			CurrentValue: "1.2.0", NewValue: "1.3.0",
		}},
		Dependencies: []store.Dependency{{
			Manager: "kustomize", PackageFile: "kustomization.yaml", PackageName: "ghcr.io/acme/charts/app", DepName: "app",
			Datasource: "docker", CurrentValue: "1.2.0", DepType: "HelmChart",
		}},
	})
	if err := f.worker.Append(t.Context(), on, run); err != nil {
		t.Fatal(err)
	}
}

// TestImages_EffectPath runs an image effect through the store as the
// effect pass does: references resolved, both images scanned and
// matched, the inputs read, the result applied and read back by the
// API's reads (DESIGN-0012).
func TestImages_EffectPath(t *testing.T) {
	f := newEffectFixture(t)
	const repo = 501
	f.repoWithImages(t, repo)

	ups, err := f.scan.ImageUpdates(t.Context(), []int64{repo})
	if err != nil || len(ups) != 3 {
		t.Fatalf("ImageUpdates = %+v, %v", ups, err)
	}
	if ups[0].Image.DepType != "HelmChart" || ups[0].PackageName != "ghcr.io/acme/charts/app" {
		t.Errorf("the chart's depType = %q, want HelmChart from its dependency", ups[0].Image.DepType)
	}

	// Nothing resolved yet: pending, but the chart is known not to be an
	// image with no request.
	in, err := f.scan.ImageInputs(t.Context(), repo, imgDB, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	debian := effects.UpdateKey{Branch: "renovate/debian", PackageFile: "Dockerfile", PackageName: "debian"}
	pin := effects.UpdateKey{Branch: "renovate/pin", PackageFile: "pin/Dockerfile", PackageName: "alpine"}
	chart := effects.UpdateKey{Branch: "renovate/chart", PackageFile: "kustomization.yaml", PackageName: "ghcr.io/acme/charts/app"}
	if in[debian].Reason != effects.ReasonPending || in[pin].Reason != effects.ReasonPending || in[chart].Reason != effects.ReasonNotAnImage {
		t.Fatalf("before resolution: %+v %+v %+v", in[debian], in[pin], in[chart])
	}

	at := base.Add(time.Minute)
	refs := []store.ImageRef{
		{Repository: "docker.io/library/debian", Reference: debianFrom, Platform: "linux/amd64", IndexDigest: debianFrom, Digest: platFrom},
		{Repository: "docker.io/library/debian", Reference: debianTo, Platform: "linux/amd64", IndexDigest: debianTo, Digest: platTo},
		{Repository: "docker.io/library/alpine", Reference: "3.22", Platform: "linux/amd64", IndexDigest: alpinePin, Digest: "sha256:a1"},
		{Repository: "docker.io/library/alpine", Reference: alpinePin, Platform: "linux/amd64", IndexDigest: alpinePin, Digest: "sha256:a1"},
	}
	appendScan(t, f.scan, ev(store.KindImageResolved, store.ImageResolvedKey(refs, at), at, 0,
		&store.ImageResolved{V: 1, ResolvedAt: at, Refs: refs}))
	in, err = f.scan.ImageInputs(t.Context(), repo, imgDB, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got := in[pin]; got.Reason != "" || got.DigestFrom != "sha256:a1" || got.DigestTo != "sha256:a1" {
		t.Errorf("pinDigest = %+v, want the same digest on both sides, no scan", got)
	}
	if got := in[debian]; got.Reason != effects.ReasonPending || got.DigestFrom != platFrom || got.DigestTo != platTo {
		t.Errorf("debian before its scans = %+v, want pending on the platform digests", got)
	}

	crit := findings.SeverityCritical
	fromMatches := []effects.ImageMatch{
		{AdvisoryID: "CVE-1", PurlBase: "pkg:deb/debian/zlib1g", Version: "1.2", Severity: crit},
		{AdvisoryID: "CVE-2", PurlBase: "pkg:deb/debian/libc6", Version: "2.36", Severity: findings.SeverityLow},
	}
	toMatches := []effects.ImageMatch{{AdvisoryID: "CVE-2", PurlBase: "pkg:deb/debian/libc6", Version: "2.36", Severity: findings.SeverityLow}}
	for digest, ms := range map[string][]effects.ImageMatch{platFrom: fromMatches, platTo: toMatches} {
		appendScan(t, f.scan,
			ev(store.KindImageScanned, store.ImageScannedKey(digest, 1), at, 0, &store.ImageScanned{
				V: 1, Digest: digest, Repository: "docker.io/library/debian", Platform: "linux/amd64",
				State: store.ImageStateScanned, SBOMKey: "sbom/image/" + digest + "/syft.cyclonedx-json.json", ScannedAt: at,
			}),
			ev(store.KindImageMatched, store.ImageMatchedKey(digest, imgDB), at, 0, &store.ImageMatched{
				V: 1, Digest: digest, DBVersion: imgDB, MatchedAt: at, Matches: ms, Counts: store.CountMatches(ms),
			}))
	}
	// A match at another build is not this pass's.
	if in, _ := f.scan.ImageInputs(t.Context(), repo, "2026-12-06T00:00:00Z", "linux/amd64"); in[debian].Reason != effects.ReasonPending {
		t.Errorf("at a newer build = %+v, want pending", in[debian])
	}

	in2, last, err := f.scan.EffectInput(t.Context(), repo, imgDB)
	if err != nil {
		t.Fatal(err)
	}
	in2.Images, err = f.scan.ImageInputs(t.Context(), repo, imgDB, "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	res := effects.Compute(in2)
	digest := res.Digest(imgDB)
	if digest == last {
		t.Fatal("the image pass computed what was already recorded")
	}
	appendScan(t, f.scan, ev(store.KindEffectsComputed, store.EffectsComputedKey(repo, digest, at), at, repo, &store.EffectsComputed{
		V: 1, DBVersion: imgDB, ComputedAt: at, Digest: digest, Updates: res.Updates, Effects: res.Effects,
		Buckets: res.Buckets, Counts: res.Counts,
	}))

	be, err := f.worker.BranchEffects(t.Context(), []int64{repo, repo, repo}, []string{"renovate/debian", "renovate/pin", "renovate/chart"})
	if err != nil {
		t.Fatal(err)
	}
	var fixes, remains int32
	for _, e := range be.Effects {
		if e.Subject != string(effects.SubjectImage) || e.AdvisoryID != "" {
			t.Errorf("effect %+v is not an image row", e)
		}
		if e.Effect == string(effects.Fixes) {
			fixes += e.Count
			remains += e.Remains
		}
	}
	if fixes != 1 || remains != 1 {
		t.Errorf("image rows fix %d and keep %d, want 1 and 1: %+v", fixes, remains, be.Effects)
	}
	states := map[string]string{}
	for _, s := range be.States {
		states[s.Branch] = s.State + "/" + s.UnknownReason + "/" + s.Subject
		if s.Branch == "renovate/debian" && (s.DigestFrom != platFrom || s.DigestTo != platTo) {
			t.Errorf("debian's digests = %s, %s", s.DigestFrom, s.DigestTo)
		}
	}
	want := map[string]string{
		"renovate/debian": "known//image", "renovate/pin": "known//image", "renovate/chart": "unknown/not-an-image/image",
	}
	for b, w := range want {
		if states[b] != w {
			t.Errorf("state of %s = %q, want %q", b, states[b], w)
		}
	}

	// Image fixes set no rank and no urgent fix (DESIGN-0012 § Image
	// effects and policy tiers), and the annotation reads their counts.
	urgent, err := f.scan.RecordedUrgentFixes(t.Context(), repo)
	if err != nil || len(urgent) != 0 {
		t.Errorf("RecordedUrgentFixes = %v, %v; want none from an image", urgent, err)
	}
	ann, err := f.worker.AnnotationUpdates(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ann {
		if p.UpdateKey == debian {
			if len(p.Fixes) != 0 || p.Image == nil || p.Image.Fixes.Critical != 1 || p.Image.Base != 1 || p.Image.Remains != 1 {
				t.Errorf("debian's annotation = %+v, %+v; want one critical image fix in the base, one remaining", p, p.Image)
			}
		} else if p.Image != nil || len(p.Fixes) != 0 {
			t.Errorf("%s's annotation = %+v, want nothing fixed", p.Branch, p)
		}
	}

	// The image is visible to a caller who can see the repository, and to
	// nobody else.
	if d, err := f.worker.ImageDetail(t.Context(), store.Scope{Owners: []string{"own501"}}, platFrom); err != nil ||
		d.Image.State != store.ImageStateScanned || d.Match == nil || len(d.References) != 1 {
		t.Errorf("ImageDetail(own501) = %+v, %v", d, err)
	}
	if _, err := f.worker.ImageDetail(t.Context(), store.Scope{Owners: []string{"someone"}}, platFrom); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("ImageDetail(someone) = %v, want ErrNotFound", err)
	}
}

// TestImages_Retention: an image no effect refers to goes after its
// retention, with its matches and references; one an effect refers to
// stays (DESIGN-0012 § Retention).
func TestImages_Retention(t *testing.T) {
	f := newEffectFixture(t)
	const repo = 502
	f.repoWithImages(t, repo)
	at := base
	for _, d := range []string{"sha256:kept", "sha256:gone"} {
		appendScan(t, f.scan,
			ev(store.KindImageResolved, "r/"+d, at, 0, &store.ImageResolved{V: 1, ResolvedAt: at, Refs: []store.ImageRef{{
				Repository: "docker.io/library/x", Reference: d, Platform: "linux/amd64", Digest: d,
			}}}),
			ev(store.KindImageScanned, store.ImageScannedKey(d, 1), at, 0, &store.ImageScanned{
				V: 1, Digest: d, Repository: "docker.io/library/x", Platform: "linux/amd64", State: store.ImageStateEmpty, ScannedAt: at,
			}),
			ev(store.KindImageMatched, store.ImageMatchedKey(d, imgDB), at, 0, &store.ImageMatched{V: 1, Digest: d, DBVersion: imgDB, MatchedAt: at}))
	}
	appendScan(t, f.scan, ev(store.KindEffectsComputed, "eff/ret", at, repo, &store.EffectsComputed{
		V: 1, DBVersion: imgDB, ComputedAt: at, Digest: "x",
		Updates: []effects.UpdateState{{
			UpdateKey: effects.UpdateKey{Branch: "renovate/pin", PackageFile: "pin/Dockerfile", PackageName: "alpine"}, State: effects.Known,
			Subject: effects.SubjectImage, DigestFrom: "sha256:kept", DigestTo: "sha256:kept",
		}},
	}))
	n, err := f.scan.DeleteUnreferredImages(t.Context(), at.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	owner := pool(t, f.srv.OwnerDSN())
	var digests []string
	rows, err := owner.Query(t.Context(), `SELECT digest FROM images ORDER BY digest`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		digests = append(digests, d)
	}
	rows.Close()
	if len(digests) != 1 || digests[0] != "sha256:kept" || n != 1 {
		t.Errorf("after retention: images %v (%d gone), want only sha256:kept", digests, n)
	}
	for _, table := range []string{"image_matches", "image_refs"} {
		if got := snapshot(t, owner, table, "digest = 'sha256:gone'"); got != "[]" {
			t.Errorf("%s keeps the gone image: %s", table, got)
		}
	}
}

func appendScan(t *testing.T, s *store.Store, events ...store.Event) {
	t.Helper()
	for i := range events {
		events[i].InstallationID = 0
	}
	if err := s.Append(t.Context(), events...); err != nil {
		t.Fatal(err)
	}
}
