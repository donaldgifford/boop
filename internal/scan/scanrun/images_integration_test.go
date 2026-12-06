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

package scanrun_test

import (
	"fmt"
	"io"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	ggcrregistry "github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan/registry"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
	"github.com/donaldgifford/boop/internal/workflows"
)

// imageRegistry is an in-process registry holding debian:12 and
// debian:12-slim, debian:13-slim (each an index of linux/amd64 and
// linux/arm64) and an OCI Helm chart at two versions; it counts blob
// requests.
type imageRegistry struct {
	host       string
	slim12     v1.Hash // the linux/amd64 manifest of debian:12-slim
	slim13     v1.Hash
	plain12    v1.Hash
	blobs      atomic.Int32
	manifests  atomic.Int32
	registered atomic.Bool
}

func newImageRegistry(t *testing.T) *imageRegistry {
	t.Helper()
	r := &imageRegistry{}
	h := ggcrregistry.New(ggcrregistry.Logger(log.New(io.Discard, "", 0)))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if r.registered.Load() {
			switch {
			case strings.Contains(req.URL.Path, "/blobs/"):
				r.blobs.Add(1)
			case strings.Contains(req.URL.Path, "/manifests/"):
				r.manifests.Add(1)
			}
		}
		h.ServeHTTP(w, req)
	}))
	t.Cleanup(srv.Close)
	r.host = strings.TrimPrefix(srv.URL, "http://")
	index := func(tag string) v1.Hash {
		amd, err := random.Image(512, 2)
		if err != nil {
			t.Fatal(err)
		}
		arm, err := random.Image(512, 1)
		if err != nil {
			t.Fatal(err)
		}
		idx := mutate.AppendManifests(empty.Index,
			mutate.IndexAddendum{Add: amd, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}},
			mutate.IndexAddendum{Add: arm, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}},
		)
		ref, err := name.ParseReference(r.host+"/library/debian:"+tag, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.WriteIndex(ref, idx); err != nil {
			t.Fatal(err)
		}
		d, err := amd.Digest()
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	r.plain12, r.slim12, r.slim13 = index("12"), index("12-slim"), index("13-slim")
	for _, v := range []string{"1.2.0", "1.3.0"} {
		img, err := random.Image(256, 1)
		if err != nil {
			t.Fatal(err)
		}
		chart := mutate.ConfigMediaType(img, types.MediaType(images.MediaTypeHelmConfig))
		ref, err := name.ParseReference(r.host+"/acme/charts/app:"+v, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(ref, chart); err != nil {
			t.Fatal(err)
		}
	}
	r.registered.Store(true)
	return r
}

func imagesConfig(host string) *config.Config {
	cfg := matchConfig()
	cfg.Security.Effects.Enabled = true
	cfg.Security.Images = config.Images{
		Enabled: true, Platforms: []string{"linux/amd64"}, MaxImageSize: 1 << 30, MaxConcurrent: 2,
		TagTTL: 24 * time.Hour, Retention: 720 * time.Hour, Allow: []string{host},
	}
	return cfg
}

// TestImages_ResolveScanMatchEffect runs the image branch against
// Postgres and an in-process registry (IMPL-0007 14.4 to 14.7, 14.12,
// Phase 14 criteria): two repositories propose the same Dockerfile
// update, debian 12-slim to 13-slim, by tag. Each tag resolves to its
// linux/amd64 manifest, debian:12-slim and not debian:12; the two
// digests are scanned once for both repositories; their matches give
// one fix in the base image and one that remains. An OCI chart ends
// not-an-image with no blob pulled, and a host outside the allowlist
// registry-denied with no request.
func TestImages_ResolveScanMatchEffect(t *testing.T) {
	reg := newImageRegistry(t)
	srv := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), srv.OwnerDSN(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	open := func(role string) *store.Store {
		p, err := store.Open(t.Context(), srv.RoleDSN(role))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return store.New(p, role, nil)
	}
	worker, scanStore := open(storetest.RoleWorker), open(storetest.RoleScan)
	t0 := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	debian := reg.host + "/library/debian"
	chart := reg.host + "/acme/charts/app"
	for _, repo := range []int64{601, 602} {
		owner, slug := fmt.Sprintf("own%d", repo), fmt.Sprintf("own%d/r", repo)
		ups := []store.BranchUpdate{{
			Branch: "renovate/debian", PRNumber: 3, PackageFile: "Dockerfile", PackageName: debian, DepName: "debian",
			Manager: "dockerfile", Datasource: "docker", UpdateType: "major", FromVersion: "12", ToVersion: "13",
			CurrentValue: "12-slim", NewValue: "13-slim",
		}}
		if repo == 601 {
			ups = append(ups, store.BranchUpdate{
				Branch: "renovate/app", PackageFile: "Chart.yaml", PackageName: chart, DepName: "app",
				Manager: "helmv3", Datasource: "docker", UpdateType: "minor", FromVersion: "1.2.0", ToVersion: "1.3.0",
				CurrentValue: "1.2.0", NewValue: "1.3.0",
			}, store.BranchUpdate{
				Branch: "renovate/evil", PackageFile: "Dockerfile", PackageName: "evil.example.com/x/y", DepName: "y",
				Manager: "dockerfile", Datasource: "docker", UpdateType: "minor", FromVersion: "1", ToVersion: "2",
				CurrentValue: "1", NewValue: "2",
			})
		}
		if err := worker.Append(t.Context(),
			store.Event{
				Key: fmt.Sprintf("on/%d", repo), OccurredAt: t0, Kind: store.KindRepoOnboarded, Source: store.SourceWorker, RepoID: repo,
				Data: &store.Repository{V: 1, Owner: owner, Slug: slug},
			},
			store.Event{
				Key: fmt.Sprintf("run/%d", repo), OccurredAt: t0, Kind: store.KindRunFinished, Source: store.SourceWorker, RepoID: repo,
				Data: &store.RunFinished{
					V: 1, RunID: fmt.Sprintf("run-%d", repo), Owner: owner, Slug: slug, StartedAt: t0, FinishedAt: t0,
					Outcome: store.RunSucceeded, Updates: ups,
				},
			}); err != nil {
			t.Fatal(err)
		}
	}

	cs := fake.NewClientset()
	bucket := &putObjects{m: map[string][]byte{}}
	now := t0.Add(time.Hour)
	a := scanrun.New(&scanrun.Deps{
		Config: imagesConfig(reg.host), Image: "ghcr.io/donaldgifford/boopd-scan:dev",
		Store: scanStore, Objects: bucket, Effects: scanStore, ImageStore: scanStore,
		Images: registry.New(&registry.Options{Allow: []string{reg.host}, Insecure: true}),
		Now:    func() time.Time { return now },
		Runner: kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
	})
	all := workflows.EffectRequest{All: true}

	res, err := a.ResolveImages(t.Context(), &workflows.ResolveImagesInput{EffectRequest: all, DBVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	scanned := make([]string, 0, len(res.Scan))
	for _, s := range res.Scan {
		scanned = append(scanned, s.Digest)
		if s.Repository != debian || s.Platform != "linux/amd64" || s.Attempt != 1 {
			t.Errorf("scan %+v", s)
		}
	}
	slices.Sort(scanned)
	want := []string{reg.slim12.String(), reg.slim13.String()}
	slices.Sort(want)
	if !slices.Equal(scanned, want) {
		t.Fatalf("to scan = %v, want the two slim amd64 digests %v once for both repositories (debian:12 is %s)",
			scanned, want, reg.plain12)
	}
	if res.Resolved != 6 || res.MaxConcurrent != 2 {
		t.Errorf("resolved %d (want 6: two debian tags, two chart versions, two denied), max %d", res.Resolved, res.MaxConcurrent)
	}
	if n := reg.blobs.Load(); n != 0 {
		t.Errorf("%d blob requests while resolving, want none: a chart is told by its manifest", n)
	}

	// The image Jobs: each SBOM stored by its upload, then recorded.
	for _, s := range res.Scan {
		fixture := "testdata/image-from.cdx.json"
		if s.Digest == reg.slim13.String() {
			fixture = "testdata/image-to.cdx.json"
		}
		data, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		obj, err := bucket.Put(t.Context(), artifacts.ImageSBOMKey(s.Digest, "syft", "cyclonedx-json"), data)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := a.RecordImage(t.Context(), &workflows.RecordImageInput{Image: s, Result: workflows.ImageScanResult{
			Outcome: workflows.ImageScanSucceeded, SBOMKey: obj.Key, SHA256: obj.SHA256,
		}})
		if err != nil || rec.State != store.ImageStateScanned || rec.Components != 2 {
			t.Fatalf("RecordImage = %+v, %v", rec, err)
		}
	}

	// A second pass asks no registry within tag_ttl, scans nothing again
	// and matches both.
	asked := reg.manifests.Load()
	res, err = a.ResolveImages(t.Context(), &workflows.ResolveImagesInput{EffectRequest: all, DBVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Scan) != 0 || res.Resolved != 0 || reg.manifests.Load() != asked {
		t.Errorf("second pass: %+v, %d manifest requests", res, reg.manifests.Load()-asked)
	}
	slices.Sort(res.Match)
	if !slices.Equal(res.Match, want) {
		t.Fatalf("to match = %v, want %v", res.Match, want)
	}

	for _, d := range res.Match {
		fixture := "testdata/image-from.grype.json"
		if d == reg.slim13.String() {
			fixture = "testdata/image-to.grype.json"
		}
		data, err := os.ReadFile(fixture)
		if err != nil {
			t.Fatal(err)
		}
		bucket.m[artifacts.ScanKey(0, "image-"+strings.TrimPrefix(d, "sha256:"), "grype")] = data
	}
	kubelet(t, cs, corev1.PodSucceeded,
		[]*corev1.ContainerStatus{done("match-fetch", 0, ""), done("grype", 0, "")}, done("match-upload", 0, `{"exits":[0,0]}`))
	m, err := a.MatchImages(t.Context(), &workflows.MatchImagesInput{Runner: "grype", DBVersion: "v1", Pass: "effects-p", Digests: res.Match})
	if err != nil || m.Matched != 2 || m.Failed != 0 {
		t.Fatalf("MatchImages = %+v, %v", m, err)
	}

	rec, err := a.RecordEffects(t.Context(), &workflows.RecordEffectsInput{
		EffectRequest: workflows.EffectRequest{RepoIDs: []int64{601, 602}}, DBVersion: "v1",
	})
	if err != nil || rec.Changed != 2 {
		t.Fatalf("RecordEffects = %+v, %v", rec, err)
	}
	for _, repo := range []int64{601, 602} {
		in, err := scanStore.ImageInputs(t.Context(), repo, "v1", "linux/amd64")
		if err != nil {
			t.Fatal(err)
		}
		key := effects.UpdateKey{Branch: "renovate/debian", PackageFile: "Dockerfile", PackageName: debian}
		iu := in[key]
		if iu == nil || iu.Reason != "" || iu.DigestFrom != reg.slim12.String() || iu.DigestTo != reg.slim13.String() {
			t.Fatalf("repo %d debian: %+v", repo, iu)
		}
		c := effects.CountImage(iu.From, iu.To)
		if c.Fixes.High != 1 || c.FixesBase.High != 1 || c.Remains.Medium != 1 || c.Introduces != (effects.SeverityCounts{}) {
			t.Errorf("repo %d counts = %+v, want one high fix in the base image and one medium remaining", repo, c)
		}
	}
	in, err := scanStore.ImageInputs(t.Context(), 601, "v1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	appKey := effects.UpdateKey{Branch: "renovate/app", PackageFile: "Chart.yaml", PackageName: chart}
	if r := in[appKey].Reason; r != effects.ReasonNotAnImage {
		t.Errorf("chart reason = %q, want not-an-image", r)
	}
	evilKey := effects.UpdateKey{Branch: "renovate/evil", PackageFile: "Dockerfile", PackageName: "evil.example.com/x/y"}
	if r := in[evilKey].Reason; r != effects.ReasonRegistryDenied {
		t.Errorf("evil reason = %q, want registry-denied", r)
	}
	if n := reg.blobs.Load(); n != 0 {
		t.Errorf("%d blob requests, want none outside the image Jobs", n)
	}

	// A newer database re-matches both digests with no registry request
	// and no image Job: until then their effect at it is pending.
	asked = reg.manifests.Load()
	res, err = a.ResolveImages(t.Context(), &workflows.ResolveImagesInput{EffectRequest: all, DBVersion: "v2"})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(res.Match)
	if len(res.Scan) != 0 || res.Resolved != 0 || reg.manifests.Load() != asked || !slices.Equal(res.Match, want) {
		t.Errorf("pass at v2: %+v, %d manifest requests; want %v matched, nothing scanned or asked", res, reg.manifests.Load()-asked, want)
	}
	in, err = scanStore.ImageInputs(t.Context(), 601, "v2", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	debianKey := effects.UpdateKey{Branch: "renovate/debian", PackageFile: "Dockerfile", PackageName: debian}
	if r := in[debianKey].Reason; r != effects.ReasonPending {
		t.Errorf("debian at v2 before matching = %q, want pending", r)
	}
}
