//go:build e2e

package e2e

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// The image e2e (IMPL-0007 14.12, Phase 14's criteria): the stub GitHub
// is also an in-memory registry, at stub-github.<ns>.svc:8443, a
// cluster-local name at a private address, so boopd.hcl declares it
// private = true (DESIGN-0012, amended 2026-12-08).
const (
	// imagesSlug is the second repository proposing the same update.
	imagesSlug = runOwner + "/images"
	// imagesBranch is the stub Renovate's images fixture's branch.
	imagesBranch = "renovate/team-app-2.x"
	// The stub scanner's labels (test/stub-scanner/image.go).
	labelStubFixture = "dev.boop.stub-fixture"
	labelStubHold    = "dev.boop.stub-hold"
	// imagesMaxSize is max_image_size: the image Job's unpack limit is
	// four times it plus 256Mi, which bombSize passes.
	imagesMaxSize = "2Mi"
	bombSize      = 320 << 20
)

// imagesHarness is the security harness with image effects on.
type imagesHarness struct {
	*securityHarness
	// registry is the in-cluster registry's host.
	registry string
	// second is the second repository's id.
	second int64
	// from and to are team/app:1 and team/app:2, bomb team/bomb:1.
	from, to, bomb v1.Image
}

// TestImages runs the image e2e against one install, in order: a
// Dockerfile update between two fixture images in the in-cluster
// registry, proposed in two repositories, shows one fix, with one pull
// per digest; then an image whose layer expands past the image Job's
// limits gets its pod evicted and leaves the node healthy.
//
//nolint:tparallel // ordered subtests
func TestImages(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	h := installImages(ctx, t)

	t.Run("Effect_OneFixOnePullPerDigest", func(t *testing.T) { imagesOneFix(ctx, t, h) })
	t.Run("Eviction_LayerPastTheLimit", func(t *testing.T) { imagesEviction(ctx, t, h) })
}

// installImages installs the security harness with image effects on,
// the registry declared private, the image Jobs' egress to it and to
// Garage, the stub Renovate's images fixture, and a second repository
// with a config; then pushes the fixture images.
func installImages(ctx context.Context, t *testing.T) *imagesHarness {
	t.Helper()
	ih := &imagesHarness{}
	ih.securityHarness = installSecurity(ctx, t, func(ctx context.Context, t *testing.T, h *chartHarness, values map[string]any) {
		t.Helper()
		ih.registry = fmt.Sprintf("stub-github.%s.svc:8443", h.env.Namespace)
		ih.second = quickRepoIDFrom(t, 10*time.Minute, 10*time.Second, h.repoID+2)
		// The main repository as installSecurity serves it (its secret
		// is not looked for here), and the second.
		repos := baseRepos(h.repoID)
		repos[0].Private = true
		repos[0].Files, repos[0].Contents = mixedTree(t, plantedToken(t))
		repos = append(repos, fakegithub.Repo{
			ID: ih.second, NodeID: "R_images", Slug: imagesSlug, DefaultBranch: "main",
			HasConfig: true, ConfigPath: ".github/renovate.json5", Config: `{extends: ["config:recommended",],}`,
		})
		h.setRepos(ctx, t, repos)

		boopd := values["boopd"].(map[string]any)
		boopd["renovate"].(map[string]any)["global"] = map[string]any{
			"customEnvVariables": map[string]any{"STUB_FIXTURE": "images", "STUB_REGISTRY": ih.registry},
		}
		boopd["security"].(map[string]any)["images"] = map[string]any{
			"enabled": true, "maxImageSize": imagesMaxSize, "allow": []string{"ghcr.io"},
			"registries": map[string]any{ih.registry: map[string]any{"private": true}},
		}
		// Only the main repository's tree is scanned; the second has none.
		exclude := boopd["scans"].(map[string]any)["exclude"].(map[string]any)
		exclude["repos"] = append(exclude["repos"].([]string), imagesSlug)
		// The image Jobs reach the registry and Garage; the default
		// allows public addresses only.
		values["security"].(map[string]any)["networkPolicy"].(map[string]any)["images"] = []any{
			map[string]any{"ports": []any{
				map[string]any{"port": 8443, "protocol": "TCP"},
				map[string]any{"port": garagePort, "protocol": "TCP"},
			}},
		}
	})
	ih.pushImages(ctx, t)
	return ih
}

// pushImages pushes team/app:1 (the image-from recording), team/app:2
// (image-to) and team/bomb:1 (a 320Mi file of zeros, about 320Ki
// compressed, held for three minutes) through a port-forward to the
// stub GitHub, trusting the e2e CA.
func (h *imagesHarness) pushImages(ctx context.Context, t *testing.T) {
	t.Helper()
	port := forward(ctx, t, h.env, "app=stub-github", 8443)
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(h.caPEM) {
		t.Fatal("the e2e CA does not parse")
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", port))
		},
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}
	push := func(ref string, img v1.Image) {
		t.Helper()
		r, err := name.ParseReference(h.registry + "/" + ref)
		if err != nil {
			t.Fatal(err)
		}
		if err := remote.Write(r, img, remote.WithTransport(tr), remote.WithContext(ctx)); err != nil {
			t.Fatalf("push %s: %v", ref, err)
		}
	}
	h.from = labelled(t, randomImage(t), map[string]string{labelStubFixture: "image-from"})
	h.to = labelled(t, randomImage(t), map[string]string{labelStubFixture: "image-to"})
	bomb, err := mutate.AppendLayers(empty.Image, bombLayer(t))
	if err != nil {
		t.Fatal(err)
	}
	h.bomb = labelled(t, bomb, map[string]string{labelStubFixture: "image-from", labelStubHold: "3m"})
	push("team/app:1", h.from)
	push("team/app:2", h.to)
	push("team/bomb:1", h.bomb)
}

func randomImage(t *testing.T) v1.Image {
	t.Helper()
	img, err := random.Image(1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// labelled is img with labels in its config.
func labelled(t *testing.T, img v1.Image, labels map[string]string) v1.Image {
	t.Helper()
	cfg, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	cfg = cfg.DeepCopy()
	cfg.Config.Labels = labels
	out, err := mutate.ConfigFile(img, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// bombLayer is one file of bombSize zeros, gzipped at the best ratio.
func bombLayer(t *testing.T) v1.Layer {
	t.Helper()
	open := func() (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() {
			tw := tar.NewWriter(pw)
			err := tw.WriteHeader(&tar.Header{Name: "zeros", Mode: 0o644, Size: bombSize, Typeflag: tar.TypeReg})
			if err == nil {
				_, err = io.CopyN(tw, zeros{}, bombSize)
			}
			if err == nil {
				err = tw.Close()
			}
			pw.CloseWithError(err)
		}()
		return pr, nil
	}
	l, err := tarball.LayerFromOpener(open, tarball.WithCompressionLevel(gzip.BestCompression))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// zeros reads as an endless run of zero bytes.
type zeros struct{}

func (zeros) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

// imagesOneFix (Phase 14's criterion): both repositories' runs propose
// team/app 1 to 2. Once the main repository is scanned and matched (an
// effect pass needs a database version), each run's effect pass
// resolves each tag at the private registry, scans each digest once in
// an image
// Job given the private host, and matches them: the update fixes one
// high in the base image, in both repositories. Each blob of the two
// images is fetched once.
func imagesOneFix(ctx context.Context, t *testing.T, h *imagesHarness) {
	t.Helper()
	// An effect pass needs a database version, which is that of the
	// newest recorded match: the main repository's scan gives one.
	h.scanAndMatch(ctx, t)
	eventually(t, 3*time.Minute, "a match at a database version", func() bool {
		return h.count(ctx, t, "scans", "source = 'grype' AND db_version <> ''") >= 1
	})
	h.onboard(ctx, t)
	h.waitRun(ctx, t, h.second, time.Time{}, 4*time.Minute)

	for _, id := range []int64{h.repo.ID, h.second} {
		eventually(t, 6*time.Minute, fmt.Sprintf("repo %d's image effect", id), func() bool {
			return h.count(ctx, t, "update_effects", fmt.Sprintf(
				"repo_id = %d AND branch = '%s' AND subject = 'image' AND effect = 'fixes' AND severity = 'high' "+
					"AND count = 1 AND base_count = 1", id, imagesBranch)) == 1
		})
		var fixes int
		if err := h.db.QueryRow(ctx, "SELECT coalesce(sum(count), 0) FROM update_effects "+
			"WHERE repo_id = $1 AND branch = $2 AND subject = 'image' AND effect = 'fixes'", id, imagesBranch).Scan(&fixes); err != nil {
			t.Fatal(err)
		}
		if fixes != 1 {
			t.Errorf("repo %d: image fixes = %d, want 1", id, fixes)
		}
		if n := h.count(ctx, t, "update_effects", fmt.Sprintf(
			"repo_id = %d AND subject = 'image' AND effect = 'introduces'", id)); n != 0 {
			t.Errorf("repo %d: %d image introduces rows, want none", id, n)
		}
	}

	from, to := imageDigest(t, h.from), imageDigest(t, h.to)
	if n := h.count(ctx, t, "images", fmt.Sprintf("state = 'scanned' AND digest IN ('%s', '%s')", from, to)); n != 2 {
		t.Errorf("scanned images = %d, want both", n)
	}
	jobs := h.jobs.matching(func(j *batchv1.Job) bool {
		return j.Labels[jobspec.LabelComponent] == jobspec.ComponentImage
	})
	scanned := make([]string, 0, len(jobs))
	for i := range jobs {
		scanned = append(scanned, jobs[i].Annotations[jobspec.AnnotationImageDigest])
		args := jobs[i].Spec.Template.Spec.InitContainers[0].Args
		if !slices.Contains(args, "--private") || !slices.Contains(args, h.registry) {
			t.Errorf("image Job %s fetch args = %v, want --private %s", jobs[i].Name, args, h.registry)
		}
	}
	slices.Sort(scanned)
	want := []string{from, to}
	slices.Sort(want)
	if !slices.Equal(scanned, want) {
		t.Errorf("image Jobs for %v, want one per digest %v", scanned, want)
	}

	reg := h.registryState(ctx, t)
	for _, img := range []v1.Image{h.from, h.to} {
		for _, b := range blobs(t, img) {
			if n := reg.Blobs[b]; n != 1 {
				t.Errorf("blob %s fetched %d times, want once", b, n)
			}
		}
	}
}

// imagesEviction (14.12, DESIGN-0012 § Testing Strategy, hostile image):
// an image Job for team/bomb:1, whose one layer is 320Mi of zeros under
// 2Mi compressed, passes the size check, and its pod is evicted as Syft
// unpacks it past the tmp limit (4 x 2Mi + 256Mi). The node stays
// Ready with no disk pressure, and the image is not recorded scanned.
// The workflow's later attempts are not waited for: it is terminated.
func imagesEviction(ctx context.Context, t *testing.T, h *imagesHarness) {
	t.Helper()
	bomb := imageDigest(t, h.bomb)
	evicted := watchEviction(ctx, t, h.env, bomb)
	id := workflows.ImageScanWorkflowID(bomb)
	_, err := h.srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{
		ID: id, TaskQueue: workflows.ScanTaskQueue,
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
	}, workflows.ImageScanWorkflowName, &workflows.ImageScan{
		Digest: bomb, Repository: h.registry + "/team/bomb", Platform: "linux/amd64", Attempt: 1,
	})
	if err != nil {
		t.Fatalf("start %s: %v", id, err)
	}
	t.Cleanup(func() {
		if err := h.srv.Client.TerminateWorkflow(context.WithoutCancel(ctx), id, "", "e2e done"); err != nil {
			t.Logf("terminate %s: %v", id, err)
		}
	})

	select {
	case msg := <-evicted:
		if !strings.Contains(msg, "exceeds") {
			t.Errorf("eviction message = %q, want a storage limit exceeded", msg)
		}
	case <-time.After(5 * time.Minute):
		t.Fatal("the bomb's image Job pod was not evicted")
	}

	nodes, err := h.env.Clientset.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for i := range nodes.Items {
		for _, c := range nodes.Items[i].Status.Conditions {
			bad := (c.Type == corev1.NodeReady && c.Status != corev1.ConditionTrue) ||
				(c.Type == corev1.NodeDiskPressure && c.Status == corev1.ConditionTrue)
			if bad {
				t.Errorf("node %s %s = %s after the eviction", nodes.Items[i].Name, c.Type, c.Status)
			}
		}
	}
	if n := h.count(ctx, t, "images", fmt.Sprintf("digest = '%s' AND state = 'scanned'", bomb)); n != 0 {
		t.Error("the bomb was recorded scanned")
	}
}

// watchEviction sends the message of the first image Job pod for
// digest that is evicted.
func watchEviction(ctx context.Context, t *testing.T, env *Env, digest string) <-chan string {
	t.Helper()
	w, err := env.Clientset.CoreV1().Pods(env.Namespace).Watch(ctx, metav1.ListOptions{
		LabelSelector: jobspec.LabelComponent + "=" + jobspec.ComponentImage,
	})
	if err != nil {
		t.Fatalf("watch image pods: %v", err)
	}
	t.Cleanup(w.Stop)
	out := make(chan string, 1)
	go func() {
		for ev := range w.ResultChan() {
			pod, ok := ev.Object.(*corev1.Pod)
			if !ok || pod.Annotations[jobspec.AnnotationImageDigest] != digest {
				continue
			}
			if pod.Status.Phase == corev1.PodFailed && pod.Status.Reason == "Evicted" {
				out <- pod.Status.Message
				return
			}
		}
	}()
	return out
}

// registryState reads the stub registry's blob fetches and manifest
// reads through the service proxy.
func (h *imagesHarness) registryState(ctx context.Context, t *testing.T) (s struct {
	Blobs     map[string]int `json:"blobs"`
	Manifests map[string]int `json:"manifests"`
},
) {
	t.Helper()
	raw, err := h.env.Clientset.CoreV1().Services(h.env.Namespace).
		ProxyGet("https", "stub-github", "8443", "_stub/registry", nil).DoRaw(ctx)
	if err != nil {
		t.Fatalf("registry state: %v", err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func imageDigest(t *testing.T, img v1.Image) string {
	t.Helper()
	d, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return d.String()
}

// blobs are an image's config and layer digests.
func blobs(t *testing.T, img v1.Image) []string {
	t.Helper()
	cfg, err := img.ConfigName()
	if err != nil {
		t.Fatal(err)
	}
	layers, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, 1+len(layers))
	out = append(out, cfg.String())
	for _, l := range layers {
		d, err := l.Digest()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, d.String())
	}
	return out
}
