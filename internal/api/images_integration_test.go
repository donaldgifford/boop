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

package api_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

const (
	imageFrom  = "sha256:" + "aa00000000000000000000000000000000000000000000000000000000000001"
	imageTo    = "sha256:" + "bb00000000000000000000000000000000000000000000000000000000000002"
	imageDB    = "2026-12-05T06:20:24Z"
	imageSBOM  = `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`
	cveLibssl  = "CVE-2024-0001"
	cveLibc    = "CVE-2024-0002"
	cveGolang  = "GHSA-gggg-hhhh-iiii"
	debianRepo = "registry.example.com/library/debian"
)

// imageEvents puts a debian base image update on site's lodash branch
// (PR 7): the new image fixes a high in libssl3 and a medium in a Go
// module, and a medium in libc6 remains.
func imageEvents() []store.Event {
	at := ago(4 * time.Minute)
	img := effects.UpdateKey{Branch: "renovate/lodash-4.x", PackageFile: "Dockerfile", PackageName: "debian"}
	lodash := effects.UpdateKey{Branch: "renovate/lodash-4.x", PackageFile: "package.json", PackageName: "lodash"}
	libssl := effects.ImageMatch{AdvisoryID: cveLibssl, PurlBase: "pkg:deb/debian/libssl3", Version: "3.0.11", Severity: findings.SeverityHigh}
	libc := effects.ImageMatch{AdvisoryID: cveLibc, PurlBase: "pkg:deb/debian/libc6", Version: "2.36", Severity: findings.SeverityMedium}
	gomod := effects.ImageMatch{AdvisoryID: cveGolang, PurlBase: "pkg:golang/example.com/x", Version: "1.0.0", Severity: findings.SeverityMedium}
	scanned := func(digest, key, sum string) store.Event {
		return store.Event{
			Key: store.ImageScannedKey(digest, 1), OccurredAt: at, Kind: store.KindImageScanned, Source: store.SourceWorker,
			Summary: "image scanned", Data: &store.ImageScanned{
				V: 1, Digest: digest, Repository: debianRepo, Platform: "linux/amd64", SizeBytes: 30 << 20,
				State: store.ImageStateScanned, SBOMKey: key, SHA256: sum, ComponentCount: 3, Distro: "debian-12", ScannedAt: at,
			},
		}
	}
	matched := func(digest string, ms ...effects.ImageMatch) store.Event {
		return store.Event{
			Key: store.ImageMatchedKey(digest, imageDB), OccurredAt: at, Kind: store.KindImageMatched, Source: store.SourceWorker,
			Summary: "image matched", Data: &store.ImageMatched{
				V: 1, Digest: digest, DBVersion: imageDB, MatchedAt: at, Matches: ms, Counts: store.CountMatches(ms),
			},
		}
	}
	refs := []store.ImageRef{
		{Repository: debianRepo, Reference: "12.7-slim", Platform: "linux/amd64", Digest: imageFrom},
		{Repository: debianRepo, Reference: "12.8-slim", Platform: "linux/amd64", Digest: imageTo},
	}
	computed := &store.EffectsComputed{
		V: 1, DBVersion: imageDB, ComputedAt: at, Digest: "site-images",
		Updates: []effects.UpdateState{
			{UpdateKey: lodash, State: effects.Known},
			{UpdateKey: img, State: effects.Known, Subject: effects.SubjectImage, DigestFrom: imageFrom, DigestTo: imageTo},
		},
		Effects: []effects.Effect{
			{UpdateKey: lodash, AdvisoryID: cveLodash, Kind: effects.Fixes, Severity: "critical"},
			{UpdateKey: img, Kind: effects.Fixes, Severity: findings.SeverityHigh, Subject: effects.SubjectImage, Count: 1, Base: 1},
			{
				UpdateKey: img, Kind: effects.Fixes, Severity: findings.SeverityMedium, Subject: effects.SubjectImage,
				Count: 1, Remains: 1,
			},
		},
		Buckets: []effects.Bucket{{Fingerprint: "fp-lodash", Bucket: effects.FixedByOpenPR, FixedByBranch: lodash.Branch}},
		Counts:  map[effects.BucketName]int{effects.FixedByOpenPR: 1},
	}
	// A later run on site proposes the debian update on the lodash
	// branch beside lodash's.
	run := store.Event{
		Key: "run:r4:finished", OccurredAt: ago(time.Hour), Kind: store.KindRunFinished, Source: store.SourceWorker,
		InstallationID: 10, RepoID: 1, Summary: "run done",
		Data: &store.RunFinished{
			V: 1, RunID: "r4", Owner: "acme-web", Slug: "acme-web/site", StartedAt: ago(time.Hour + 10*time.Minute),
			FinishedAt: ago(time.Hour), Outcome: store.RunSucceeded, RepositoryResult: "done", RenovateVersion: "41.0.0",
			Updates: []store.BranchUpdate{
				{
					Branch: lodash.Branch, PackageFile: "package.json", PackageName: "lodash", Manager: "npm",
					Datasource: "npm", UpdateType: "minor", FromVersion: "4.17.20", ToVersion: "4.17.21", PRNumber: 7,
				},
				{
					Branch: img.Branch, PackageFile: "Dockerfile", PackageName: "debian", Manager: "dockerfile",
					Datasource: "docker", UpdateType: "minor", FromVersion: "12.7-slim", ToVersion: "12.8-slim", PRNumber: 7,
				},
			},
		},
	}
	return []store.Event{
		run,
		{
			Key: store.ImageResolvedKey(refs, at), OccurredAt: at, Kind: store.KindImageResolved, Source: store.SourceWorker,
			Summary: "images resolved", Data: &store.ImageResolved{V: 1, ResolvedAt: at, Refs: refs},
		},
		scanned(imageFrom, "", ""),
		scanned(imageTo, artifacts.ImageSBOMKey(imageTo, "syft", "cyclonedx-json"), sha([]byte(imageSBOM))),
		matched(imageFrom, libssl, libc, gomod),
		matched(imageTo, libc),
		{
			Key: store.EffectsComputedKey(1, computed.Digest, at), OccurredAt: at, Kind: store.KindEffectsComputed,
			Source: store.SourceWorker, InstallationID: 10, RepoID: 1, Summary: "effects", Data: computed,
		},
	}
}

func imagesSeeded(t *testing.T) (*store.Store, memObjects) {
	t.Helper()
	db := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), db.OwnerDSN(), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner, err := store.Open(t.Context(), db.OwnerDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(),
		slices.Concat(seedEvents(), securityEvents(), effectsEvents(), imageEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	objects := memObjects{artifacts.ImageSBOMKey(imageTo, "syft", "cyclonedx-json"): []byte(imageSBOM)}
	return store.New(ro, "boopd_ro", nil), objects
}

// The image reads (IMPL-0007 14.9): a pull request's image effect with
// its digests, summary and matches by component; an image by digest
// with its references and counts; its SBOM; and both 404 out of scope
// or with image effects off.
func TestAPI_Images(t *testing.T) {
	st, objects := imagesSeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Objects = objects
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Effects: true, Images: true}
	})

	t.Run("the pull request carries its image effect", func(t *testing.T) {
		pr := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.team)
		if pr.ImageEffects == nil || len(*pr.ImageEffects) != 1 {
			t.Fatalf("image_effects = %+v", pr.ImageEffects)
		}
		ie := (*pr.ImageEffects)[0]
		if ie.PackageName != "debian" || ie.State != "known" || *ie.DigestFrom != imageFrom || *ie.DigestTo != imageTo ||
			*ie.DbVersion != imageDB {
			t.Errorf("image effect = %+v", ie)
		}
		if ie.Fixes.High != 1 || ie.Fixes.Medium != 1 || ie.Fixes.Total != 2 || ie.Remains.Medium != 1 || ie.FixesBase != 1 {
			t.Errorf("fixes %+v remains %+v base %d", ie.Fixes, ie.Remains, ie.FixesBase)
		}
		if ie.Summary != "2 fixes, 1 in the base image" {
			t.Errorf("summary = %q", ie.Summary)
		}
		got := make([]string, 0, len(ie.Matches))
		for _, m := range ie.Matches {
			got = append(got, m.Effect+" "+m.Component+" "+m.AdvisoryId+" "+map[bool]string{true: "base", false: "app"}[m.Base])
		}
		want := []string{
			"remains pkg:deb/debian/libc6 " + cveLibc + " base",
			"fixes pkg:deb/debian/libssl3 " + cveLibssl + " base",
			"fixes pkg:golang/example.com/x " + cveGolang + " app",
		}
		if !slices.Equal(got, want) {
			t.Errorf("matches =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		// The image counts add to the pull request's: the critical
		// lodash fix, the high and the medium.
		if pr.Fixes == nil || pr.Fixes.Critical != 1 || pr.Fixes.High != 1 || pr.Fixes.Medium != 1 {
			t.Errorf("pull request fixes = %+v", pr.Fixes)
		}
		// The advisory detail lists packages' advisories only.
		if pr.Effects == nil || len(*pr.Effects) != 1 {
			t.Errorf("effects = %+v, want lodash's only", pr.Effects)
		}
	})

	t.Run("an image by digest", func(t *testing.T) {
		img := get[gen.ImageDetail](t, a, "/images/"+imageFrom, a.team)
		if img.State != "scanned" || img.Repository != debianRepo || img.ComponentCount != 3 || img.DbVersion == nil ||
			*img.DbVersion != imageDB {
			t.Fatalf("image = %+v", img)
		}
		if img.Counts == nil || img.Counts.High != 1 || img.Counts.Medium != 2 || img.BaseCounts == nil ||
			img.BaseCounts.Medium != 1 || img.BaseCounts.High != 1 {
			t.Errorf("counts %+v base %+v", img.Counts, img.BaseCounts)
		}
		if len(img.References) != 1 || img.References[0].Reference != "12.7-slim" {
			t.Errorf("references = %+v", img.References)
		}
	})

	// GET /images?purl= (IMPL-0007 note of 2026-12-08): the package
	// page's Image card for any image, not only one a pull request
	// updates.
	t.Run("the known images of an image purl", func(t *testing.T) {
		images := func(purl string) gen.ImageList {
			return get[gen.ImageList](t, a, "/images?purl="+url.QueryEscape(purl), a.team)
		}
		l := images("pkg:docker/library/debian?repository_url=registry.example.com")
		if l.Repository != debianRepo || len(l.Items) != 2 {
			t.Fatalf("images of debian = %+v", l)
		}
		from, to := l.Items[0], l.Items[1]
		if from.Digest != imageFrom || from.State != "scanned" || from.Platform != "linux/amd64" ||
			!slices.Equal(from.References, []string{"12.7-slim"}) {
			t.Errorf("first image = %+v", from)
		}
		if to.Digest != imageTo || !slices.Equal(to.References, []string{"12.8-slim"}) {
			t.Errorf("second image = %+v", to)
		}
		// A tag version names the repository only: Renovate's version is
		// not always the tag.
		if l := images("pkg:docker/library/debian@12?repository_url=registry.example.com"); len(l.Items) != 2 {
			t.Errorf("images of debian@12 = %+v, want both", l.Items)
		}
		// A digest narrows to that image.
		l = images("pkg:oci/debian@" + imageTo + "?repository_url=registry.example.com/library/debian")
		if l.Repository != debianRepo || len(l.Items) != 1 || l.Items[0].Digest != imageTo {
			t.Errorf("images of the oci digest = %+v", l)
		}
		if l := images("pkg:docker/library/debian"); l.Repository != "docker.io/library/debian" || len(l.Items) != 0 {
			t.Errorf("images of Docker Hub's debian = %+v, want none", l)
		}
		if resp := a.client.Get("/images?purl="+url.QueryEscape("pkg:npm/lodash@4.17.21"), a.team); resp.Status != http.StatusBadRequest {
			t.Errorf("an npm purl = %d, want 400", resp.Status)
		}
	})

	t.Run("an image's SBOM", func(t *testing.T) {
		resp := a.client.Get("/images/"+imageTo+"/sbom", a.team)
		if resp.Status != http.StatusOK || string(resp.Body) != imageSBOM {
			t.Fatalf("sbom = %d %q", resp.Status, resp.Body)
		}
		if resp := a.client.Get("/images/"+imageFrom+"/sbom", a.team); resp.Status != http.StatusNotFound {
			t.Errorf("an image with no stored SBOM = %d, want 404", resp.Status)
		}
	})

	t.Run("no owners is 403, unknown is 404", func(t *testing.T) {
		other := a.issuer.Valid(t, "nobody")
		purl := "/images?purl=" + url.QueryEscape("pkg:docker/library/debian?repository_url=registry.example.com")
		for _, path := range []string{"/images/" + imageFrom, "/images/" + imageTo + "/sbom", purl} {
			if resp := a.client.Get(path, other); resp.Status != http.StatusForbidden {
				t.Errorf("%s as a caller with no owners = %d, want 403", path, resp.Status)
			}
		}
		unknown := "sha256:" + strings.Repeat("c", 64)
		if resp := a.client.Get("/images/"+unknown, a.platform); resp.Status != http.StatusNotFound {
			t.Errorf("unknown image = %d, want 404", resp.Status)
		}
	})
}

// With image effects off, /images is 404 and no image_effects is
// attached; the image rows still count in the pull request's fixes.
func TestAPI_ImagesOff(t *testing.T) {
	st, objects := imagesSeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Objects = objects
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Effects: true}
	})
	if pr := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform); pr.ImageEffects != nil {
		t.Errorf("image_effects = %+v with images off", pr.ImageEffects)
	}
	purl := "/images?purl=" + url.QueryEscape("pkg:docker/library/debian?repository_url=registry.example.com")
	for _, path := range []string{"/images/" + imageTo, "/images/" + imageTo + "/sbom", purl} {
		if resp := a.client.Get(path, a.platform); resp.Status != http.StatusNotFound {
			t.Errorf("%s with images off = %d, want 404", path, resp.Status)
		}
	}
}
