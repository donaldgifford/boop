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
	"context"
	"os"
	"slices"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/registry"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
	"github.com/donaldgifford/boop/internal/workflows"
)

const imgDigest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"

// imageScanConfig has a docker.io registry block with a credential,
// ghcr.io allowed anonymously, a private in-cluster registry, and
// quay.io mirrored by harbor.lan, which is private.
func imageScanConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := matchConfig()
	cfg.Security.Effects.Enabled = true
	cfg.Security.Images = config.Images{
		Enabled: true, Platforms: []string{"linux/amd64"}, MaxImageSize: 1 << 30, MaxConcurrent: 2, TagTTL: 24 * time.Hour,
		Allow: []string{"docker.io", "ghcr.io"},
		Registries: []*config.Registry{
			{
				Host: "docker.io", Mirror: "mirror.example.com/hub",
				CredentialsSecretRef: &config.SecretRef{Name: "boopd-image-pull", Key: "docker.io"},
			},
			{Host: "registry.boopd.svc:5000", Private: true},
			{Host: "quay.io", Mirror: "harbor.lan/quay"},
			{Host: "harbor.lan", Private: true},
		},
	}
	dir := t.TempDir()
	cfg.SecretsDir = dir
	if err := os.MkdirAll(dir+"/boopd-image-pull", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir+"/boopd-image-pull/docker.io", []byte("bot:s3cret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ReadImageSecrets(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func runImageScan(t *testing.T, repository string, inits []*corev1.ContainerStatus, main *corev1.ContainerStatus,
) (*workflows.ImageScanResult, *fake.Clientset, error) {
	t.Helper()
	cs := fake.NewClientset()
	cs.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		a.(k8stesting.CreateAction).GetObject().(*batchv1.Job).UID = "uid-image"
		return false, nil, nil
	})
	kubelet(t, cs, corev1.PodSucceeded, inits, main)
	a := scanrun.New(&scanrun.Deps{
		Config: imageScanConfig(t), Image: "ghcr.io/donaldgifford/boopd-scan:dev",
		Runner: kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
	})
	res, err := a.RunImageScan(t.Context(), &workflows.ImageScan{Digest: imgDigest, Repository: repository, Platform: "linux/amd64", Attempt: 1})
	return res, cs, err
}

// RunImageScan gives the fetch its registry's mirror and credential, the
// credential in a Secret the Job owns, and reads the stored SBOM from
// the upload's report (IMPL-0007 14.5).
func TestRunImageScan_Succeeded(t *testing.T) {
	t.Parallel()
	key := "sbom/image/sha256_1111/syft.cyclonedx-json.json"
	msg := report(t, &scan.Report{Exits: map[string]int{"syft": 0}, Objects: []scan.ReportObject{{Runner: "syft", Key: key, SHA256: "abc"}}})
	res, cs, err := runImageScan(t, "docker.io/library/debian",
		[]*corev1.ContainerStatus{done("fetch", 0, "1024"), done("syft", 0, "")}, done("upload", 0, msg))
	if err != nil {
		t.Fatal(err)
	}
	if res.Outcome != workflows.ImageScanSucceeded || res.SBOMKey != key || res.SHA256 != "abc" {
		t.Errorf("result = %+v", res)
	}
	name := jobspec.ImageJobName(imgDigest, 1)
	s, err := cs.CoreV1().Secrets(ns).Get(t.Context(), name, metav1.GetOptions{})
	if err != nil {
		t.Fatalf("credential Secret: %v", err)
	}
	if string(s.Data[jobspec.ImageCredentialKey]) != "bot:s3cret" || s.OwnerReferences[0].UID != "uid-image" {
		t.Errorf("Secret = %+v", s)
	}
	for _, act := range cs.Actions() {
		if c, ok := act.(k8stesting.CreateAction); ok && act.GetResource().Resource == "jobs" {
			job := c.GetObject().(*batchv1.Job)
			args := job.Spec.Template.Spec.InitContainers[0].Args
			cred := jobspec.ImageCredentialDir + "/" + jobspec.ImageCredentialKey
			if !contains(args, "--mirror", "mirror.example.com/hub") || !contains(args, "--credential-file", cred) {
				t.Errorf("fetch args = %v", args)
			}
		}
	}
}

// RunImageScan hands the fetch the private hosts only when it fetches
// from one, itself or through its mirror (DESIGN-0012, amended
// 2026-12-08).
func TestRunImageScan_Private(t *testing.T) {
	t.Parallel()
	msg := report(t, &scan.Report{Exits: map[string]int{"syft": 0}, Objects: []scan.ReportObject{{Runner: "syft", Key: "k", SHA256: "abc"}}})
	for repository, private := range map[string]bool{
		"registry.boopd.svc:5000/team/app": true, "quay.io/acme/app": true,
		"docker.io/library/debian": false, "ghcr.io/acme/app": false,
	} {
		t.Run(repository, func(t *testing.T) {
			t.Parallel()
			_, cs, err := runImageScan(t, repository,
				[]*corev1.ContainerStatus{done("fetch", 0, "1024"), done("syft", 0, "")}, done("upload", 0, msg))
			if err != nil {
				t.Fatal(err)
			}
			for _, act := range cs.Actions() {
				c, ok := act.(k8stesting.CreateAction)
				if !ok || act.GetResource().Resource != "jobs" {
					continue
				}
				args := c.GetObject().(*batchv1.Job).Spec.Template.Spec.InitContainers[0].Args
				got := contains(args, "--private", "registry.boopd.svc:5000") && contains(args, "--private", "harbor.lan")
				if got != private || (!private && slices.Contains(args, "--private")) {
					t.Errorf("fetch args = %v, want the private hosts %v", args, private)
				}
			}
		})
	}
}

func contains(args []string, flag, value string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag && args[i+1] == value {
			return true
		}
	}
	return false
}

// An anonymous registry gets no Secret; fetch's exit codes are answers,
// not failures; a failed runner is an error the workflow retries.
func TestRunImageScan_Outcomes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		fetch   *corev1.ContainerStatus
		syft    *corev1.ContainerStatus
		upload  *corev1.ContainerStatus
		want    workflows.ImageScanResult
		wantErr bool
	}{
		{
			name: "too large", fetch: done("fetch", jobspec.ExitTooLarge, "99"), syft: never("syft"), upload: never("upload"),
			want: workflows.ImageScanResult{Outcome: workflows.ImageScanTooLarge},
		},
		{
			name: "rate limited", fetch: done("fetch", jobspec.ExitRateLimited, "120"), syft: never("syft"), upload: never("upload"),
			want: workflows.ImageScanResult{Outcome: workflows.ImageScanRateLimited, RetryAfter: 2 * time.Minute},
		},
		{
			name: "not an image", fetch: done("fetch", jobspec.ExitNotAnImage, ""), syft: never("syft"), upload: never("upload"),
			want: workflows.ImageScanResult{Outcome: workflows.ImageScanFailed, Reason: string(effects.ReasonNotAnImage)},
		},
		{name: "fetch failed", fetch: done("fetch", 1, ""), syft: never("syft"), upload: never("upload"), wantErr: true},
		{
			name: "syft failed", fetch: done("fetch", 0, ""), syft: done("syft", 0, ""),
			upload: done("upload", 0, `{"exits":{"syft":2}}`), wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res, cs, err := runImageScan(t, "ghcr.io/acme/app", []*corev1.ContainerStatus{tt.fetch, tt.syft}, tt.upload)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("result %+v, want an error", res)
				}
			} else if err != nil || *res != tt.want {
				t.Fatalf("result %+v, %v; want %+v", res, err, tt.want)
			}
			if l, _ := cs.CoreV1().Secrets(ns).List(t.Context(), metav1.ListOptions{}); len(l.Items) != 0 {
				t.Errorf("an anonymous pull made %d Secrets", len(l.Items))
			}
		})
	}
}

// RecordImage records a scanned image's component count and distro, an
// SBOM with no component as empty, and a failure or a rate limit with
// the time it is tried again.
func TestRecordImage(t *testing.T) {
	t.Parallel()
	from, err := os.ReadFile("testdata/image-from.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	objs := &putObjects{m: map[string][]byte{"sbom/image/a/syft.cyclonedx-json.json": from}}
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{Config: imageScanConfig(t), Store: st, Objects: objs, Now: func() time.Time { return effectsNow }})
	img := workflows.ImageScan{Digest: imgDigest, Repository: "docker.io/library/debian", Platform: "linux/amd64", Attempt: 2}
	tests := []struct {
		result workflows.ImageScanResult
		state  string
		retry  time.Duration
	}{
		{
			workflows.ImageScanResult{Outcome: workflows.ImageScanSucceeded, SBOMKey: "sbom/image/a/syft.cyclonedx-json.json"},
			store.ImageStateScanned, 0,
		},
		{workflows.ImageScanResult{Outcome: workflows.ImageScanFailed}, store.ImageStateFailed, 24 * time.Hour},
		{workflows.ImageScanResult{Outcome: workflows.ImageScanRateLimited, RetryAfter: time.Minute}, store.ImageStateRateLimited, time.Minute},
		{workflows.ImageScanResult{Outcome: workflows.ImageScanTooLarge}, store.ImageStateTooLarge, 0},
	}
	for i, tt := range tests {
		rec, err := a.RecordImage(t.Context(), &workflows.RecordImageInput{Image: img, Result: tt.result})
		if err != nil || rec.State != tt.state {
			t.Fatalf("%s: %+v, %v", tt.result.Outcome, rec, err)
		}
		e := st.events[i]
		d := e.Data.(*store.ImageScanned)
		if e.Kind != store.KindImageScanned || e.Key != store.ImageScannedKey(imgDigest, 2) || d.Attempts != 2 {
			t.Errorf("%s: event %+v", tt.result.Outcome, e)
		}
		switch {
		case tt.retry == 0 && d.RetryAt != nil, tt.retry != 0 && (d.RetryAt == nil || !d.RetryAt.Equal(effectsNow.Add(tt.retry))):
			t.Errorf("%s: retry at %v, want now + %v", tt.result.Outcome, d.RetryAt, tt.retry)
		}
		if tt.state == store.ImageStateScanned && (d.ComponentCount != 2 || d.Distro != "debian-12") {
			t.Errorf("scanned: %d components, distro %q", d.ComponentCount, d.Distro)
		}
	}
}

func TestImageMatches(t *testing.T) {
	t.Parallel()
	got := scanrun.ImageMatches([]findings.Finding{
		{AdvisoryID: "CVE-2", PURLBase: "pkg:deb/debian/libc6", Version: "2.36", Severity: findings.SeverityMedium},
		{AdvisoryID: "CVE-1", PURLBase: "pkg:deb/debian/libssl3", Version: "3.0.11", Severity: findings.SeverityHigh, FixState: findings.FixFixed},
		// The same advisory in the same component at two paths is one row.
		{AdvisoryID: "CVE-2", PURLBase: "pkg:deb/debian/libc6", Version: "2.36", Severity: findings.SeverityMedium},
		{AdvisoryID: "", PURLBase: "pkg:deb/debian/x"},
	})
	if len(got) != 2 || got[0].PurlBase != "pkg:deb/debian/libc6" || got[1].AdvisoryID != "CVE-1" || got[1].FixState != "fixed" {
		t.Errorf("ImageMatches = %+v", got)
	}
}

// fakeResolver answers rate-limited for one host and a digest for the
// rest, and counts what it was asked.
type fakeResolver struct {
	limited string
	asked   []string
}

func (f *fakeResolver) Resolve(_ context.Context, repository, reference, _ string) (*registry.Result, error) {
	f.asked = append(f.asked, repository+":"+reference)
	if images.Host(repository) == f.limited {
		at := effectsNow.Add(time.Hour)
		return &registry.Result{Reason: effects.ReasonRateLimited, RetryAt: &at}, nil
	}
	return &registry.Result{IndexDigest: "sha256:i-" + reference, Digest: "sha256:" + repository + "-" + reference, SizeBytes: 10}, nil
}

// memImages is the image store: updates and what was resolved.
type memImages struct {
	ups  []store.ImageUpdate
	refs map[store.RefKey]db.ImageRef
}

func (m *memImages) ImageUpdates(context.Context, []int64) ([]store.ImageUpdate, error) {
	return m.ups, nil
}

func (m *memImages) ImageRefs(_ context.Context, _ string, keys []store.RefKey) (map[store.RefKey]db.ImageRef, error) {
	out := map[store.RefKey]db.ImageRef{}
	for _, k := range keys {
		if r, ok := m.refs[k]; ok {
			out[k] = r
		}
	}
	return out, nil
}

func (*memImages) Images(context.Context, []string) (map[string]db.Image, error) { return nil, nil }

func (*memImages) ImageMatchesAt(context.Context, string, []string) (map[string][]effects.ImageMatch, error) {
	return nil, nil
}

func (*memImages) TouchImages(context.Context, []string, time.Time) error { return nil }

func (*memImages) ImageInputs(context.Context, int64, string, string) (map[effects.UpdateKey]*effects.ImageUpdate, error) {
	return nil, nil
}

func (*memImages) DeleteUnreferredImages(context.Context, time.Time) (int64, error) { return 0, nil }

func imageUpdate(pkg, from, to string) store.ImageUpdate {
	return store.ImageUpdate{
		RepoID: 7, UpdateKey: effects.UpdateKey{Branch: "renovate/" + pkg, PackageFile: "Dockerfile", PackageName: pkg},
		Image: images.Update{PackageName: pkg, CurrentValue: from, NewValue: to},
	}
}

// A registry that answers 429 is asked nothing more in the pass: its
// other references are rate-limited until the time it stated. A tag
// resolved within tag_ttl and a digest resolved ever are not asked
// again; a tag older than tag_ttl is (DESIGN-0012 § Budget and failure
// handling).
func TestResolveImages_BackoffAndCache(t *testing.T) {
	t.Parallel()
	fresh := effectsNow.Add(-time.Hour)
	old := effectsNow.Add(-25 * time.Hour)
	m := &memImages{
		ups: []store.ImageUpdate{
			imageUpdate("debian", "12", "13"), imageUpdate("golang", "1.24", "1.25"), imageUpdate("ghcr.io/a/b", "1", "2"),
			imageUpdate("ghcr.io/a/c", "sha256:aa", "3"),
		},
		refs: map[store.RefKey]db.ImageRef{
			{Repository: "ghcr.io/a/b", Reference: "1"}:         {Reference: "1", Digest: "sha256:b1", ResolvedAt: fresh},
			{Repository: "ghcr.io/a/b", Reference: "2"}:         {Reference: "2", Digest: "sha256:b2", ResolvedAt: old},
			{Repository: "ghcr.io/a/c", Reference: "sha256:aa"}: {Reference: "sha256:aa", Digest: "sha256:c1", ResolvedAt: old},
		},
	}
	r := &fakeResolver{limited: "docker.io"}
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{
		Config: imageScanConfig(t), Store: st, Images: r, ImageStore: m, Now: func() time.Time { return effectsNow },
	})
	res, err := a.ResolveImages(t.Context(), &workflows.ResolveImagesInput{EffectRequest: workflows.EffectRequest{All: true}, DBVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	// docker.io is asked once, then backed off; ghcr.io/a/b:2 is stale,
	// ghcr.io/a/c:3 new.
	want := []string{"docker.io/library/debian:12", "ghcr.io/a/b:2", "ghcr.io/a/c:3"}
	if !slices.Equal(r.asked, want) || res.Resolved != 3 {
		t.Errorf("asked %v (%d), want %v", r.asked, res.Resolved, want)
	}
	if len(st.events) != 1 || st.events[0].Kind != store.KindImageResolved {
		t.Fatalf("events = %v", st.kinds())
	}
	refs := st.events[0].Data.(*store.ImageResolved).Refs
	limited := 0
	for _, ref := range refs {
		if images.Host(ref.Repository) == "docker.io" {
			if ref.UnknownReason != string(effects.ReasonRateLimited) || ref.RetryAt == nil || !ref.RetryAt.Equal(effectsNow.Add(time.Hour)) {
				t.Errorf("docker.io ref %+v, want rate-limited for an hour", ref)
			}
			limited++
		}
	}
	if limited != 4 || len(refs) != 6 {
		t.Errorf("%d rate-limited of %d recorded, want all 4 docker.io references of 6", limited, len(refs))
	}
	// ghcr.io/a/b and ghcr.io/a/c resolved to two images each: scanned.
	if len(res.Scan) != 4 {
		t.Errorf("scan = %+v, want the four ghcr.io images", res.Scan)
	}
}
