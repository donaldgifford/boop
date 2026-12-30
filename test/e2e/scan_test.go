//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.temporal.io/sdk/client"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/utils/ptr"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/artifacts/artifactstest"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// The security e2e (IMPL-0007 Phase 21): the chart with
// security.enabled, a scan App beside the Renovate App, the stub scanner
// as Syft, Grype and Trivy, and Garage in the namespace as the object
// store.
const (
	stubScannerImage = "ghcr.io/donaldgifford/boopd-stub-scanner:dev"
	boopdScanImage   = "ghcr.io/donaldgifford/boopd-scan"
	// scanApp is the scan App's name in boopd.hcl; the stub serves it
	// the default installations, as it does any App it was not told of.
	scanApp   = "scan"
	scanAppID = 2
	// The mixed fixture tree's one finding of each kind
	// (internal/scan/testdata/README.md). Grype matches minimist on
	// GHSA-xvch-5gv4-984h; boopd keys the advisory by its CVE.
	mixedAdvisory = "CVE-2021-44906"
	mixedPurl     = "pkg:npm/minimist@1.2.5"
	// minimistBranch is the stub Renovate's security fixture's branch
	// that takes minimist past the fix; its pull request is uiPullNumber.
	minimistBranch = "renovate/minimist-1.x"
	// The Garage node's fixed test key (artifactstest's).
	garageKeyID  = "GK0000000000000000000000b0"
	garageSecret = "00000000000000000000000000000000000000000000000000000000000000b0"
	garagePort   = 3900
)

// garageConfig is a one-node Garage with its S3 API on garagePort.
const garageConfig = `metadata_dir = "/var/lib/garage/meta"
data_dir = "/var/lib/garage/data"
db_engine = "sqlite"
replication_factor = 1
rpc_bind_addr = "[::]:3901"
rpc_public_addr = "127.0.0.1:3901"
rpc_secret = "00000000000000000000000000000000000000000000000000000000000000a0"

[s3_api]
s3_region = "garage"
api_bind_addr = "[::]:3900"
root_domain = ".s3.garage.localhost"
`

// securityHarness is the store harness with security on.
type securityHarness struct {
	*storeHarness
	// repo is the main repository, serving the mixed fixture tree.
	repo fakegithub.Repo
	// token is the secret planted in the repository's prod.env, made
	// for this run and never written anywhere else by the test.
	token string
	// objects reads the bucket through a port-forward to Garage.
	objects *s3.Client
	// jobs records every Job created in the namespace.
	jobs *jobRecorder
	// scanner is the stub scanner's image, every runner's.
	scanner string
}

// TestSecurity runs IMPL-0007 Phase 21's scenarios in order against one
// install: a scan gives one finding of each kind and the secret's text
// is nowhere (21.1); a Renovate run's update fixes that finding, the
// pull request carries it, the next run is annotated and planned under
// a gate policy (21.2); a pushed SARIF document lands as findings, and
// another owner's push is refused (21.3). Later cases read what earlier
// ones recorded.
//
//nolint:tparallel // ordered subtests
func TestSecurity(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 14*time.Minute)
	defer cancel()
	h := installSecurity(ctx, t, langfuseOn)

	t.Run("Scan_FindingOfEachKind", func(t *testing.T) { scanFindingOfEachKind(ctx, t, h) })
	t.Run("Scan_SecretNowhere", func(t *testing.T) { scanSecretNowhere(ctx, t, h) })
	api := h.apiClient(ctx, t)
	t.Run("Effects_FixedByOpenPR", func(t *testing.T) { effectsFixedByOpenPR(ctx, t, h, api) })
	t.Run("Annotation_And_PolicyPlan", func(t *testing.T) { annotationAndPolicyPlan(ctx, t, h, api) })
	// Before the pull request closes: only an open one is classified.
	t.Run("Assessment_LangfuseTrace", func(t *testing.T) { assessmentLangfuseTrace(ctx, t, h) })
	t.Run("Effects_ClosedUnmerged", func(t *testing.T) { effectsClosedUnmerged(ctx, t, h) })
	t.Run("Import_PushedSARIF", func(t *testing.T) { importPushedSARIF(ctx, t, h) })
	// Last: it leaves the database's updates failing.
	t.Run("VulnDB_FailedUpdate", func(t *testing.T) { vulnDBFailedUpdate(ctx, t, h) })
}

// vulnDBFailedUpdate (IMPL-0010 6.3): once the database's updates fail
// as Grype's do on a full volume, the next match pass still reads the
// database already there, says why the update failed, and finishes.
func vulnDBFailedUpdate(ctx context.Context, t *testing.T, h *securityHarness) {
	t.Helper()
	cs, ns := h.env.Clientset, h.env.Namespace
	// The stub's marker, left on the database volume by a pod of its own.
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "stub-fail-db-update", Namespace: ns},
		Spec: batchv1.JobSpec{
			BackoffLimit: ptr.To[int32](0),
			Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
				RestartPolicy:                corev1.RestartPolicyNever,
				AutomountServiceAccountToken: ptr.To(false),
				SecurityContext: &corev1.PodSecurityContext{
					RunAsNonRoot: ptr.To(true), RunAsUser: ptr.To(jobspec.ScanUID), RunAsGroup: ptr.To(jobspec.ScanUID),
					FSGroup:        ptr.To(jobspec.ScanUID),
					SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
				},
				Containers: []corev1.Container{{
					Name: "mark", Image: h.scanner, Command: []string{"/grype", "db", "stub-fail-update"},
					Env: []corev1.EnvVar{{Name: "GRYPE_DB_CACHE_DIR", Value: jobspec.MatchDBDir}},
					SecurityContext: &corev1.SecurityContext{
						AllowPrivilegeEscalation: ptr.To(false), ReadOnlyRootFilesystem: ptr.To(true),
						Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
					},
					VolumeMounts: []corev1.VolumeMount{{Name: "db", MountPath: jobspec.MatchDBDir}},
				}},
				Volumes: []corev1.Volume{{Name: "db", VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: jobspec.VulnDBClaim("grype")},
				}}},
			}},
		},
	}
	if _, err := cs.BatchV1().Jobs(ns).Create(ctx, job, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create the marker Job: %v", err)
	}
	eventually(t, 2*time.Minute, "the marker on the database volume", func() bool {
		j, err := cs.BatchV1().Jobs(ns).Get(ctx, job.Name, metav1.GetOptions{})
		return err == nil && j.Status.Succeeded == 1
	})

	scanLogs := func() string {
		pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=boopd-scan"})
		if err != nil || len(pods.Items) == 0 {
			return ""
		}
		raw, err := cs.CoreV1().Pods(ns).GetLogs(pods.Items[0].Name, &corev1.PodLogOptions{}).DoRaw(ctx)
		if err != nil {
			return ""
		}
		return string(raw)
	}
	const warning = "vulnerability database update failed; matching against the last one"
	if recs := records(scanLogs(), warning); len(recs) != 0 {
		t.Fatalf("an update failed before the marker: %v", recs)
	}
	id := workflows.MatchRunnerScheduleID("grype")
	h.triggerSchedule(ctx, t, id)
	var failed map[string]any
	eventually(t, 3*time.Minute, "the failed update's warning", func() bool {
		recs := records(scanLogs(), warning)
		if len(recs) == 0 {
			return false
		}
		failed = recs[0]
		return true
	})
	if reason, _ := failed["error"].(string); !strings.Contains(reason, "exit 2") || !strings.Contains(reason, "no space left on device") {
		t.Errorf("the warning's error = %q, want the stub's exit code and its error", failed["error"])
	}
	if built, _ := failed["built"].(string); built == "" {
		t.Errorf("the warning names no database: %v", failed)
	}
	// The pass went on with the old database and ended well.
	eventually(t, 3*time.Minute, "the match pass to finish", func() bool {
		desc, err := h.srv.Client.ScheduleClient().GetHandle(ctx, id).Describe(ctx)
		if err != nil || len(desc.Info.RecentActions) == 0 {
			return false
		}
		last := desc.Info.RecentActions[len(desc.Info.RecentActions)-1].StartWorkflowResult
		if last == nil {
			return false
		}
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return h.srv.Client.GetWorkflow(wctx, last.WorkflowID, last.FirstExecutionRunID).Get(wctx, nil) == nil
	})
}

// installSecurity installs the store harness with security on: Garage,
// the scan worker on an image that trusts the e2e CA, the stub scanner
// as every runner, effects, the annotation, a gate policy, assessment,
// and a push source. It serves the main repository the mixed fixture
// tree with a fresh planted secret. opts run after its own values.
func installSecurity(ctx context.Context, t *testing.T, opts ...chartOption) *securityHarness {
	t.Helper()
	sh := &securityHarness{token: plantedToken(t)}
	security := func(ctx context.Context, t *testing.T, h *chartHarness, values map[string]any) {
		t.Helper()
		sh.jobs = recordJobs(ctx, t, h.env)
		deployGarage(ctx, t, h)
		h.secret(ctx, t, "boopd-artifacts", map[string][]byte{
			"access_key_id": []byte(garageKeyID), "secret_access_key": []byte(garageSecret),
		})
		scanImage := scanImageWithCA(ctx, t, h)
		// The chart's bind Job binds grype's volume on k3d's
		// WaitForFirstConsumer class, so helm --wait does not hang.
		stub := stubImageDigest(ctx, t, stubScannerImage)
		sh.scanner = stub
		// The tree is served before the scan worker starts: its
		// discovery may scan at once, and a commit is scanned once.
		repos := baseRepos(h.repoID)
		// Private, so the annotation is the full one (DESIGN-0009).
		repos[0].Private = true
		repos[0].Files, repos[0].Contents = mixedTree(t, sh.token)
		h.setRepos(ctx, t, repos)
		sh.repo = repos[0]
		ns := h.env.Namespace

		values["security"] = map[string]any{
			"enabled":                       true,
			"image":                         map[string]any{"repository": boopdScanImage, "tag": scanImage, "pullPolicy": "Never"},
			"replicaCount":                  1,
			"terminationGracePeriodSeconds": 30,
			"networkPolicy": map[string]any{
				// The scan Jobs reach the stub GitHub and Garage, not 443.
				"restricted": []any{map[string]any{"ports": []any{
					map[string]any{"port": 8443, "protocol": "TCP"},
					map[string]any{"port": garagePort, "protocol": "TCP"},
				}}},
			},
		}
		boopd := values["boopd"].(map[string]any)
		boopd["renovate"].(map[string]any)["global"] = map[string]any{
			"customEnvVariables": map[string]any{"STUB_FIXTURE": "security"},
		}
		boopd["store"] = map[string]any{"artifacts": map[string]any{
			"bucket":               artifactstest.Bucket,
			"endpoint":             fmt.Sprintf("http://garage.%s.svc:%d", ns, garagePort),
			"region":               "garage",
			"pathStyle":            true,
			"requestChecksum":      "when_required",
			"responseChecksum":     "when_required",
			"credentialsSecretRef": map[string]any{"name": "boopd-artifacts"},
		}}
		boopd["apps"].(map[string]any)[scanApp] = map[string]any{
			"role":                scanApp,
			"endpoint":            fmt.Sprintf("https://stub-github.%s.svc:8443/", ns),
			"appId":               scanAppID,
			"privateKeySecretRef": map[string]any{"name": "e2e-app", "key": "private-key.pem"},
			"discovery":           map[string]any{"every": "1h"},
		}
		boopd["scans"] = map[string]any{
			"settle": "2s", "minInterval": "1s",
			"exclude": map[string]any{"repos": []string{"boop-e2e/no-config", hiddenOwner + "/hidden"}},
		}
		boopd["runners"] = map[string]any{
			"syft":  map[string]any{"image": stub, "format": "cyclonedx-json"},
			"trivy": map[string]any{"image": stub, "scanners": []string{"misconfig", "secret", "license"}},
			// The recorded database is a day old on the day it was
			// recorded; the age bound only has to outlast the fixture.
			"grype": map[string]any{"image": stub, "db": map[string]any{
				"checkEvery": "1h", "maxAge": "87600h", "volumeSize": "64Mi",
			}},
		}
		boopd["security"] = map[string]any{
			"effects":  map[string]any{"enabled": true},
			"annotate": map[string]any{"private": "full", "public": "labels"},
		}
		// One slot: the minimist fix is released, the routine checkout
		// major is held (DESIGN-0010).
		boopd["securityPolicies"] = map[string]any{"gated": map[string]any{
			"mode": "gate", "slots": 1, "reservedRoutine": 0, "overflow": 0, "minTier": "high",
			"maxFindingsAge": "87600h", "maxDBAge": "87600h",
		}}
		boopd["defaultSecurityPolicy"] = "gated"
		boopd["assessment"] = map[string]any{"enabled": true}
		boopd["sources"] = map[string]any{importSource: map[string]any{
			"adapter": "sarif", "mode": "push",
			"writers": []any{map[string]any{
				"issuer": fmt.Sprintf("https://mock-oidc.%s.svc:9443", ns), "audience": importAudience,
				"claim": importClaim, "owners": []string{runOwner}, "formats": []string{"sarif"},
			}},
		}}
		values["importApi"] = map[string]any{"enabled": true, "replicaCount": 1}
		for _, opt := range opts {
			opt(ctx, t, h, values)
		}
	}
	sh.storeHarness = installStore(ctx, t, security)

	sh.repos[0] = sh.repo

	port := forward(ctx, t, sh.env, "app=garage", garagePort)
	sh.objects = artifactstest.S3(&artifacts.Config{
		Endpoint: fmt.Sprintf("http://127.0.0.1:%d", port), Bucket: artifactstest.Bucket, Region: "garage",
		AccessKeyID: garageKeyID, SecretAccessKey: garageSecret, PathStyle: true,
		RequestChecksum: artifacts.ChecksumWhenRequired, ResponseChecksum: artifacts.ChecksumWhenRequired,
	})
	return sh
}

// scanFindingOfEachKind (21.1): the scan App's discovery starts a scan;
// one Job fetches the commit, the stub scanner runs as Syft and Trivy,
// the SBOM is stored and matched, and the repository has exactly one
// open vulnerability, secret and misconfiguration finding.
func scanFindingOfEachKind(ctx context.Context, t *testing.T, h *securityHarness) {
	t.Helper()
	h.scanAndMatch(ctx, t)
	id := h.repo.ID
	eventually(t, 3*time.Minute, "the match pass's vulnerability", func() bool {
		return h.count(ctx, t, "findings", fmt.Sprintf("repo_id = %d AND state = 'open' AND kind = 'vulnerability'", id)) >= 1
	})

	if n := h.count(ctx, t, "components", fmt.Sprintf("repo_id = %d AND purl = '%s'", id, mixedPurl)); n != 1 {
		t.Errorf("components with %s = %d, want 1", mixedPurl, n)
	}
	var key string
	if err := h.db.QueryRow(ctx, "SELECT object_key FROM sboms WHERE repo_id = $1", id).Scan(&key); err != nil {
		t.Fatalf("the repository's SBOM row: %v", err)
	}
	if _, err := h.objects.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(artifactstest.Bucket), Key: aws.String(key)}); err != nil {
		t.Errorf("the SBOM object %s: %v", key, err)
	}

	got := map[string]int{}
	rows, err := h.db.Query(ctx,
		"SELECT kind, coalesce(advisory_id, rule_id, '') FROM findings WHERE repo_id = $1 AND state = 'open'", id)
	if err != nil {
		t.Fatal(err)
	}
	var vuln string
	for rows.Next() {
		var kind, ref string
		if err := rows.Scan(&kind, &ref); err != nil {
			t.Fatal(err)
		}
		got[kind]++
		if kind == "vulnerability" {
			vuln = ref
		}
	}
	rows.Close()
	want := map[string]int{"vulnerability": 1, "secret": 1, "misconfig": 1}
	if len(got) != len(want) || got["vulnerability"] != 1 || got["secret"] != 1 || got["misconfig"] != 1 {
		t.Errorf("open findings by kind = %v, want %v", got, want)
	}
	if vuln != mixedAdvisory {
		t.Errorf("the vulnerability = %q, want %s", vuln, mixedAdvisory)
	}
	if n := h.count(ctx, t, "advisories", fmt.Sprintf("id = '%s'", mixedAdvisory)); n != 1 {
		t.Errorf("advisory %s rows = %d, want 1", mixedAdvisory, n)
	}

	scans := h.jobs.matching(func(j *batchv1.Job) bool {
		return j.Labels["app.kubernetes.io/component"] == "scan" && j.Labels["boopd.dev/repo-id"] == fmt.Sprint(id)
	})
	if len(scans) != 1 {
		t.Errorf("scan Jobs for the repository = %d, want 1", len(scans))
	}
	for i := range scans {
		for j := range scans[i].Spec.Template.Spec.InitContainers {
			c := &scans[i].Spec.Template.Spec.InitContainers[j]
			if c.Name == "fetch" {
				continue
			}
			for _, e := range c.Env {
				if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
					t.Errorf("runner %s reads Secret %s", c.Name, e.ValueFrom.SecretKeyRef.Name)
				}
			}
		}
	}
}

// scanSecretNowhere (21.1, the Phase 8 criterion): the stub's Trivy
// hands boopd the planted secret's line unredacted, and no table, event
// or object holds any of its text.
func scanSecretNowhere(ctx context.Context, t *testing.T, h *securityHarness) {
	t.Helper()
	body := strings.TrimPrefix(h.token, "ghp_")
	tables, err := h.db.Query(ctx, "SELECT tablename FROM pg_tables WHERE schemaname = 'public'")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var n string
		if err := tables.Scan(&n); err != nil {
			t.Fatal(err)
		}
		names = append(names, n)
	}
	tables.Close()
	for _, table := range names {
		var n int
		q := fmt.Sprintf("SELECT count(*) FROM %q t WHERE t::text LIKE '%%' || $1 || '%%'", table)
		if err := h.db.QueryRow(ctx, q, body).Scan(&n); err != nil {
			t.Fatalf("search %s: %v", table, err)
		}
		if n != 0 {
			t.Errorf("table %s has %d rows with the planted secret", table, n)
		}
	}

	objects := 0
	var token *string
	for {
		page, err := h.objects.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
			Bucket: aws.String(artifactstest.Bucket), ContinuationToken: token,
		})
		if err != nil {
			t.Fatalf("list the bucket: %v", err)
		}
		for _, o := range page.Contents {
			objects++
			res, err := h.objects.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(artifactstest.Bucket), Key: o.Key})
			if err != nil {
				t.Fatalf("get %s: %v", aws.ToString(o.Key), err)
			}
			b, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte(body)) {
				t.Errorf("object %s holds the planted secret", aws.ToString(o.Key))
			}
		}
		if !aws.ToBool(page.IsTruncated) {
			break
		}
		token = page.NextContinuationToken
	}
	// The SBOM, the runners' outputs and the match: something was searched.
	if objects < 3 {
		t.Errorf("the bucket holds %d objects, want the scan's and the match's", objects)
	}
	if n := h.count(ctx, t, "findings", fmt.Sprintf("repo_id = %d AND kind = 'secret' AND title <> ''", h.repo.ID)); n != 1 {
		t.Errorf("secret findings with a title = %d, want 1", n)
	}
}

// scanAndMatch scans the repository through the scan App's discovery,
// then, once its SBOM is stored, starts the hourly Grype match pass,
// which updates the database and matches the SBOM.
func (h *securityHarness) scanAndMatch(ctx context.Context, t *testing.T) {
	t.Helper()
	h.triggerSchedule(ctx, t, workflows.DiscoveryScheduleID(scanApp))
	eventually(t, 4*time.Minute, "sbom.stored", func() bool {
		return h.count(ctx, t, "events", fmt.Sprintf("kind = 'sbom.stored' AND repo_id = %d", h.repo.ID)) >= 1
	})
	h.triggerSchedule(ctx, t, workflows.MatchRunnerScheduleID("grype"))
}

// triggerSchedule triggers a Schedule once it exists.
func (h *securityHarness) triggerSchedule(ctx context.Context, t *testing.T, id string) {
	t.Helper()
	handle := h.srv.Client.ScheduleClient().GetHandle(ctx, id)
	eventually(t, 2*time.Minute, "schedule "+id, func() bool {
		_, err := handle.Describe(ctx)
		return err == nil
	})
	if err := handle.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
		t.Fatalf("trigger %s: %v", id, err)
	}
}

// plantedToken is a GitHub token-shaped secret made for this run.
func plantedToken(t *testing.T) string {
	t.Helper()
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 36)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			t.Fatal(err)
		}
		b[i] = alphabet[n.Int64()]
	}
	return "ghp_" + string(b)
}

// mixedTree is the mixed fixture tree from internal/scan/testdata, with
// prod.env holding token, as the repository's files and contents.
func mixedTree(t *testing.T, token string) ([]string, map[string]string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "internal", "scan", "testdata", "trees.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	contents := map[string]string{}
	var file string
	for _, line := range strings.SplitAfter(string(raw), "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "-- "); ok && strings.HasSuffix(name, " --") {
			file = strings.TrimSuffix(name, " --")
			continue
		}
		if rest, ok := strings.CutPrefix(file, "mixed/"); ok {
			contents[rest] += line
		}
	}
	if len(contents) == 0 {
		t.Fatal("no mixed tree in trees.txtar")
	}
	contents["prod.env"] = "GITHUB_TOKEN=" + token + "\n"
	files := make([]string, 0, len(contents))
	for f := range contents {
		files = append(files, f)
	}
	return files, contents
}

// deployGarage runs a one-node Garage at garage.<ns>.svc:3900 with the
// bucket and the test key, as artifactstest.Garage does.
func deployGarage(ctx context.Context, t *testing.T, h *chartHarness) {
	t.Helper()
	cs, ns := h.env.Clientset, h.env.Namespace
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "garage"}, Data: map[string]string{"garage.toml": garageConfig}}
	if _, err := cs.CoreV1().ConfigMaps(ns).Create(ctx, cm, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create garage config: %v", err)
	}
	labels := map[string]string{"app": "garage"}
	emptyDir := corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "garage"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					SecurityContext: restrictedPod(65532),
					Containers: []corev1.Container{{
						Name: "garage", Image: artifactstest.GarageImage, ImagePullPolicy: corev1.PullIfNotPresent,
						Ports: []corev1.ContainerPort{{Name: "s3", ContainerPort: garagePort}},
						ReadinessProbe: &corev1.Probe{
							ProbeHandler:  corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(garagePort)}},
							PeriodSeconds: 2,
						},
						SecurityContext: restrictedContainer(true),
						VolumeMounts: []corev1.VolumeMount{
							{Name: "config", MountPath: "/etc/garage.toml", SubPath: "garage.toml", ReadOnly: true},
							{Name: "data", MountPath: "/var/lib/garage"},
						},
					}},
					Volumes: []corev1.Volume{
						{Name: "data", VolumeSource: emptyDir},
						{Name: "config", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{Name: "garage"},
						}}},
					},
				},
			},
		},
	}
	createAndWait(ctx, t, h, dep, garagePort)

	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: "app=garage", FieldSelector: "status.phase=Running"})
	if err != nil || len(pods.Items) == 0 {
		t.Fatalf("no garage pod: %v", err)
	}
	pod := pods.Items[0].Name
	garage := func(args ...string) string {
		t.Helper()
		return podExec(ctx, t, h.env, pod, "garage", append([]string{"/garage"}, args...)...)
	}
	// The node answers its id once its RPC is up, a moment after the
	// S3 port opens.
	var node string
	eventually(t, time.Minute, "garage's node id", func() bool {
		for _, line := range strings.Split(garage("node", "id", "-q"), "\n") {
			if id, _, ok := strings.Cut(strings.TrimSpace(line), "@"); ok && len(id) == 64 {
				node = id
			}
		}
		return node != ""
	})
	garage("layout", "assign", "-z", "dc1", "-c", "1G", node)
	garage("layout", "apply", "--version", "1")
	garage("bucket", "create", artifactstest.Bucket)
	garage("key", "import", "--yes", "-n", "boopd", garageKeyID, garageSecret)
	garage("bucket", "allow", "--read", "--write", "--owner", artifactstest.Bucket, "--key", "boopd")
}

// podExec runs cmd in a pod's container and returns its output.
func podExec(ctx context.Context, t *testing.T, env *Env, pod, container string, cmd ...string) string {
	t.Helper()
	req := env.Clientset.CoreV1().RESTClient().Post().Resource("pods").Namespace(env.Namespace).Name(pod).
		SubResource("exec").VersionedParams(&corev1.PodExecOptions{
		Container: container, Command: cmd, Stdout: true, Stderr: true,
	}, scheme.ParameterCodec)
	exe, err := remotecommand.NewSPDYExecutor(env.Config, http.MethodPost, req.URL())
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := exe.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &out, Stderr: &out}); err != nil {
		t.Fatalf("exec %s in %s: %v\n%s", strings.Join(cmd, " "), pod, err, out.String())
	}
	return out.String()
}

// scanImageWithCA commits the boopd-scan image with the e2e CA in
// /etc/ssl/certs, so the scan Job's fetch trusts the stub GitHub as it
// trusts github.com, imports it into the k3d node and returns its tag.
// docker cp and commit need no builder, so CI's buildx setup does not
// matter.
func scanImageWithCA(ctx context.Context, t *testing.T, h *chartHarness) string {
	t.Helper()
	tag := "e2e-" + h.env.Namespace
	image := boopdScanImage + ":" + tag
	ca := filepath.Join(t.TempDir(), "boopd-e2e-ca.pem")
	if err := os.WriteFile(ca, h.caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	ctr := "boopd-scan-" + tag
	docker := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	docker("create", "--name", ctr, boopdScanImage+":dev")
	defer func() {
		if out, err := exec.CommandContext(context.WithoutCancel(ctx), "docker", "rm", ctr).CombinedOutput(); err != nil {
			t.Logf("docker rm %s: %v\n%s", ctr, err, out)
		}
	}()
	docker("cp", ca, ctr+":/etc/ssl/certs/boopd-e2e-ca.pem")
	docker("commit", ctr, image)
	importMu.Lock()
	defer importMu.Unlock()
	if out, err := exec.CommandContext(ctx, "k3d", "image", "import", image, "--cluster", clusterName()).CombinedOutput(); err != nil {
		t.Fatalf("k3d image import %s: %v\n%s", image, err, out)
	}
	t.Cleanup(func() {
		if out, err := exec.CommandContext(context.WithoutCancel(ctx), "docker", "rmi", image).CombinedOutput(); err != nil {
			t.Logf("docker rmi %s: %v\n%s", image, err, out)
		}
	})
	return tag
}

// importMu serializes k3d image imports across parallel tests.
var importMu sync.Mutex

// clusterName is the k3d cluster the suite runs in.
func clusterName() string {
	if c := os.Getenv("BOOPD_E2E_CLUSTER"); c != "" {
		return c
	}
	return "boop"
}

// jobRecorder keeps a copy of every Job created in a namespace, so a
// test can read a run's or a scan's spec after the Job is gone.
type jobRecorder struct {
	mu   sync.Mutex
	jobs []batchv1.Job
}

// recordJobs watches the namespace's Jobs until the test ends.
func recordJobs(ctx context.Context, t *testing.T, env *Env) *jobRecorder {
	t.Helper()
	w, err := env.Clientset.BatchV1().Jobs(env.Namespace).Watch(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatalf("watch jobs: %v", err)
	}
	t.Cleanup(w.Stop)
	r := &jobRecorder{}
	go func() {
		for ev := range w.ResultChan() {
			if j, ok := ev.Object.(*batchv1.Job); ok && ev.Type == "ADDED" {
				r.mu.Lock()
				r.jobs = append(r.jobs, *j.DeepCopy())
				r.mu.Unlock()
			}
		}
	}()
	recordJobLogs(ctx, t, env)
	return r
}

// recordJobLogs keeps the log of each Job pod's container as it ends,
// before the Job is deleted, and logs them if the test fails: a Job's
// containers are where a scan, match or run goes wrong.
func recordJobLogs(ctx context.Context, t *testing.T, env *Env) {
	t.Helper()
	pods := env.Clientset.CoreV1().Pods(env.Namespace)
	w, err := pods.Watch(ctx, metav1.ListOptions{LabelSelector: "job-name"})
	if err != nil {
		t.Fatalf("watch job pods: %v", err)
	}
	var (
		mu   sync.Mutex
		logs []string
		seen = map[string]bool{}
	)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ev := range w.ResultChan() {
			pod, ok := ev.Object.(*corev1.Pod)
			if !ok {
				continue
			}
			statuses := append(slices.Clone(pod.Status.InitContainerStatuses), pod.Status.ContainerStatuses...)
			for i := range statuses {
				c := &statuses[i]
				key := pod.Name + "/" + c.Name
				if c.State.Terminated == nil || seen[key] {
					continue
				}
				seen[key] = true
				raw, err := pods.GetLogs(pod.Name, &corev1.PodLogOptions{Container: c.Name}).DoRaw(ctx)
				if err != nil {
					raw = []byte(err.Error())
				}
				mu.Lock()
				logs = append(logs, fmt.Sprintf("%s exited %d:\n%s", key, c.State.Terminated.ExitCode, raw))
				mu.Unlock()
			}
		}
	}()
	t.Cleanup(func() {
		w.Stop()
		<-done
		if !t.Failed() {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, l := range logs {
			t.Log(l)
		}
	})
}

// matching returns the recorded Jobs keep accepts, oldest first.
func (r *jobRecorder) matching(keep func(*batchv1.Job) bool) []batchv1.Job {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []batchv1.Job
	for i := range r.jobs {
		if keep(&r.jobs[i]) {
			out = append(out, r.jobs[i])
		}
	}
	return out
}
