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
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan"
	_ "github.com/donaldgifford/boop/internal/scan/grype"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	_ "github.com/donaldgifford/boop/internal/scan/syft"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

const ns = "boopd-scan"

// memStore records appended events.
type memStore struct {
	mu     sync.Mutex
	events []store.Event
}

func (m *memStore) Append(_ context.Context, events ...store.Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, events...)
	return nil
}

func (m *memStore) kinds() []store.Kind {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]store.Kind, 0, len(m.events))
	for i := range m.events {
		out = append(out, m.events[i].Kind)
	}
	return out
}

// memMetrics records scan metrics.
type memMetrics struct {
	mu         sync.Mutex
	runners    []string
	outcome    string
	tarball    int64
	components []int
}

func (m *memMetrics) ScanRunner(runner, outcome string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runners = append(m.runners, runner+"="+outcome)
}

func (m *memMetrics) ScanFinished(outcome string, _ time.Duration, tarball int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.outcome, m.tarball = outcome, tarball
}

func (m *memMetrics) SBOMStored(_ string, n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.components = append(m.components, n)
}

func (*memMetrics) VulnDBAge(string, time.Duration)          {}
func (*memMetrics) MatchFinished(string, time.Duration, int) {}
func (*memMetrics) Finding(string, string, string)           {}

// memObjects serves objects by key.
type memObjects map[string][]byte

func (m memObjects) Get(_ context.Context, key, _ string) ([]byte, error) { return m[key], nil }

func scanConfig(gh *fakegithub.Server) *config.Config {
	return &config.Config{
		Apps: []*config.App{{
			Name: "boop-scan", AppID: 2, Role: config.RoleScan, Endpoint: gh.BaseURL(), PrivateKey: config.NewSecret(gh.PEM),
		}},
		Runners: []*config.Runner{
			{Name: "syft", Image: "ghcr.io/anchore/syft:v1@sha256:00", Phase: config.PhaseTree},
			{Name: "grype", Image: "ghcr.io/anchore/grype:v0@sha256:00", Phase: config.PhaseMatch},
		},
		Scans: &config.Scans{Namespace: ns, MaxTarball: 1 << 20, PendingTimeout: 5 * time.Second},
	}
}

// kubelet plays the scan pod once its Job is unsuspended: the
// containers end with statuses.
func kubelet(t *testing.T, cs *fake.Clientset, phase corev1.PodPhase, inits []*corev1.ContainerStatus, main *corev1.ContainerStatus) {
	t.Helper()
	go func() {
		for t.Context().Err() == nil {
			jobs, err := cs.BatchV1().Jobs(ns).List(t.Context(), metav1.ListOptions{})
			if err == nil {
				for i := range jobs.Items {
					j := &jobs.Items[i]
					if j.Spec.Suspend != nil && !*j.Spec.Suspend {
						p := &corev1.Pod{
							ObjectMeta: metav1.ObjectMeta{
								Name: j.Name + "-x", Namespace: ns, Labels: map[string]string{kube.JobNameLabel: j.Name},
							},
							Status: corev1.PodStatus{Phase: phase, ContainerStatuses: []corev1.ContainerStatus{*main}},
						}
						for _, c := range inits {
							p.Status.InitContainerStatuses = append(p.Status.InitContainerStatuses, *c)
						}
						_, _ = cs.CoreV1().Pods(ns).Create(t.Context(), p, metav1.CreateOptions{})
						// The fake ignores a watch's resource version, so a
						// pod created between the Runner's list and watch
						// is missed: re-send it until the test ends.
						for t.Context().Err() == nil {
							time.Sleep(50 * time.Millisecond)
							_, _ = cs.CoreV1().Pods(ns).Update(t.Context(), p, metav1.UpdateOptions{})
						}
						return
					}
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func done(name string, code int32, msg string) *corev1.ContainerStatus {
	term := &corev1.ContainerStateTerminated{ExitCode: code, Message: msg}
	return &corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Terminated: term}}
}

func never(name string) *corev1.ContainerStatus {
	return &corev1.ContainerStatus{Name: name, State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{}}}
}

func runScan(
	t *testing.T,
	phase corev1.PodPhase,
	inits []*corev1.ContainerStatus,
	main *corev1.ContainerStatus,
) (*workflows.ScanRunResult, *fakegithub.Server, *fake.Clientset) {
	t.Helper()
	res, gh, cs, _ := runScanMetrics(t, phase, inits, main)
	return res, gh, cs
}

func runScanMetrics(
	t *testing.T,
	phase corev1.PodPhase,
	inits []*corev1.ContainerStatus,
	main *corev1.ContainerStatus,
) (*workflows.ScanRunResult, *fakegithub.Server, *fake.Clientset, *memMetrics) {
	t.Helper()
	gh := fakegithub.New(t)
	gh.AddApp(fakegithub.App{ID: 2, Installations: []fakegithub.Installation{{ID: 20, Account: "acme"}}})
	gh.SetRepos(fakegithub.Repo{ID: 7, Slug: "acme/api", DefaultBranch: "main"})
	m := &memMetrics{}
	cs := fake.NewClientset()
	// The API server sets a Job's UID; the fake does not.
	cs.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		a.(k8stesting.CreateAction).GetObject().(*batchv1.Job).UID = "uid-scan"
		return false, nil, nil
	})
	kubelet(t, cs, phase, inits, main)
	a := scanrun.New(&scanrun.Deps{
		Config: scanConfig(gh), GitHub: activities.NewGitHub(),
		Runner: kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
		Image:  "ghcr.io/donaldgifford/boopd-scan:dev", Metrics: m,
	})
	res, err := a.RunScan(t.Context(), &workflows.RunScanInput{
		ScanID: "s1", App: "boop-scan", InstallationID: 20, RepoID: 7, Slug: "acme/api", DefaultBranch: "main",
	})
	if err != nil {
		t.Fatalf("RunScan: %v", err)
	}
	return res, gh, cs, m
}

func report(t *testing.T, rep *scan.Report) string {
	t.Helper()
	b, err := json.Marshal(rep)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// RunScan mints a contents:read token for the one repository, runs the
// Job on the default branch's commit, revokes the token and deletes the
// Job (IMPL-0007 6.6).
func TestRunScan_Succeeded(t *testing.T) {
	t.Parallel()
	key := "sbom/7/" + fakegithub.DefaultHeadSHA + "/syft.cyclonedx-json.json"
	msg := report(t, &scan.Report{Exits: map[string]int{"syft": 0}, Objects: []scan.ReportObject{{Runner: "syft", Key: key, SHA256: "abc", Size: 9}}})
	res, gh, cs, m := runScanMetrics(t, corev1.PodSucceeded,
		[]*corev1.ContainerStatus{done("fetch", 0, "4096"), done("syft", 0, "")}, done("upload", 0, msg))
	if res.TarballBytes != 4096 || m.tarball != 4096 || m.outcome != workflows.ScanSucceeded ||
		!slices.Equal(m.runners, []string{"syft=Succeeded"}) {
		t.Errorf("tarball %d, metrics %+v", res.TarballBytes, m)
	}

	if res.Outcome != workflows.ScanSucceeded || res.CommitSHA != fakegithub.DefaultHeadSHA || !slices.Equal(res.Runners, []string{"syft"}) {
		t.Errorf("result = %+v", res)
	}
	if len(res.Objects) != 1 || res.Objects[0].Key != key {
		t.Errorf("objects = %+v", res.Objects)
	}
	mints := gh.Mints()
	if len(mints) != 1 || !slices.Equal(mints[0].RepoIDs, []int64{7}) || mints[0].Permissions["contents"] != "read" ||
		len(mints[0].Permissions) != 2 {
		t.Errorf("mints = %+v, want one contents:read token for repository 7", mints)
	}
	if revokes := gh.Revokes(); len(revokes) != 1 || revokes[0] != mints[0].Token {
		t.Errorf("revokes = %v, want the scan token", revokes)
	}
	if jobs, _ := cs.BatchV1().Jobs(ns).List(t.Context(), metav1.ListOptions{}); len(jobs.Items) != 0 {
		t.Errorf("jobs left = %d", len(jobs.Items))
	}
}

func TestRunScan_Outcomes(t *testing.T) {
	t.Parallel()
	t.Run("too large", func(t *testing.T) {
		t.Parallel()
		res, _, _ := runScan(t, corev1.PodFailed, []*corev1.ContainerStatus{done("fetch", jobspec.ExitTooLarge, ""), never("syft")}, never("upload"))
		if res.Outcome != workflows.ScanSkipped || res.Reason != workflows.ScanReasonTooLarge || res.Exits["syft"] != scan.ExitMissing {
			t.Errorf("result = %+v, want Skipped too-large", res)
		}
	})
	t.Run("runner failed", func(t *testing.T) {
		t.Parallel()
		msg := report(t, &scan.Report{Exits: map[string]int{"syft": 2}})
		res, _, _ := runScan(t, corev1.PodSucceeded, []*corev1.ContainerStatus{done("fetch", 0, ""), done("syft", 0, "")}, done("upload", 0, msg))
		if res.Outcome != workflows.ScanPartial || res.Exits["syft"] != 2 || len(res.Objects) != 0 {
			t.Errorf("result = %+v, want Partial with nothing stored", res)
		}
	})
	t.Run("upload failed", func(t *testing.T) {
		t.Parallel()
		res, _, _ := runScan(t, corev1.PodFailed, []*corev1.ContainerStatus{done("fetch", 0, ""), done("syft", 0, "")}, done("upload", 1, ""))
		if res.Outcome != workflows.ScanFailed || res.Reason != workflows.ScanReasonUpload {
			t.Errorf("result = %+v, want Failed upload", res)
		}
	})
}

// RecordScan parses the stored SBOM and records sbom.stored with its
// components and a scan row per runner; a failed runner records only
// its row.
func TestRecordScan(t *testing.T) {
	t.Parallel()
	sbom, err := os.ReadFile("../testdata/syft/node.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	key := "sbom/7/abc/syft.cyclonedx-json.json"
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{Config: &config.Config{}, Store: st, Objects: memObjects{key: sbom}})
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	got, err := a.RecordScan(t.Context(), &workflows.RecordScanInput{InstallationID: 20, RepoID: 7, Result: workflows.ScanRunResult{
		ScanID: "s1", CommitSHA: "abc", Outcome: workflows.ScanSucceeded, StartedAt: now, FinishedAt: now.Add(time.Minute),
		Runners: []string{"syft"}, Exits: map[string]int{"syft": 0},
		Objects: []workflows.ScanObject{{Runner: "syft", Key: key, SHA256: "d1", Size: int64(len(sbom))}},
	}})
	if err != nil {
		t.Fatalf("RecordScan: %v", err)
	}
	if got.Components == 0 {
		t.Errorf("components = %d", got.Components)
	}
	if k := st.kinds(); !slices.Equal(k, []store.Kind{store.KindSBOMStored, store.KindScanFinished}) {
		t.Fatalf("kinds = %v", k)
	}
	stored := st.events[0].Data.(*store.SBOMStored)
	if stored.SBOM.ObjectKey != key || stored.SBOM.SHA256 != "d1" || stored.SBOM.CommitSHA != "abc" || len(stored.Components) != got.Components {
		t.Errorf("sbom.stored = %+v", stored.SBOM)
	}
	row := st.events[1].Data.(*store.Scan)
	if row.ID != "s1-syft" || row.Source != "syft" || row.Outcome != workflows.ScanSucceeded || st.events[1].RepoID != 7 {
		t.Errorf("scan row = %+v", row.Scan)
	}

	failed := &memStore{}
	a = scanrun.New(&scanrun.Deps{Config: &config.Config{}, Store: failed, Objects: memObjects{}})
	if _, err := a.RecordScan(t.Context(), &workflows.RecordScanInput{RepoID: 7, Result: workflows.ScanRunResult{
		ScanID: "s2", Outcome: workflows.ScanPartial, StartedAt: now, FinishedAt: now, Runners: []string{"syft"}, Exits: map[string]int{"syft": 1},
	}}); err != nil {
		t.Fatal(err)
	}
	if k := failed.kinds(); !slices.Equal(k, []store.Kind{store.KindScanFinished}) ||
		failed.events[0].Data.(*store.Scan).Outcome != workflows.ScanFailed {
		t.Errorf("failed runner recorded %v", k)
	}
}

// findingsRunner reports one finding in a full set, and refuses output
// that is not "ok".
type findingsRunner struct{}

func (findingsRunner) Name() string               { return "fake-findings" }
func (findingsRunner) Phase() scan.Phase          { return scan.PhaseTree }
func (findingsRunner) Command() []string          { return []string{"/fake"} }
func (findingsRunner) Args(*scan.Target) []string { return nil }
func (findingsRunner) Parse(r io.Reader, _ *scan.Target) (*findings.Result, error) {
	b, err := io.ReadAll(r)
	if err != nil || string(b) != `"ok"` {
		return nil, errors.New("not ok")
	}
	return &findings.Result{Full: true, Findings: []findings.Finding{{
		Kind: findings.KindVulnerability, AdvisoryID: "CVE-1", PURL: "pkg:npm/a@1.0.0", Severity: findings.SeverityHigh,
	}}}, nil
}

func init() { scan.Register(findingsRunner{}) }

// A partial scan's full set is recorded as partial, so it resolves
// nothing; unparseable output fails its runner and records no set
// (IMPL-0007 6.10, DESIGN-0007 § Failure handling).
func TestRecordScan_FailureHandling(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	record := func(t *testing.T, outcome, body string) *memStore {
		t.Helper()
		st := &memStore{}
		a := scanrun.New(&scanrun.Deps{Config: &config.Config{}, Store: st, Objects: memObjects{"k": []byte(body)}})
		_, err := a.RecordScan(t.Context(), &workflows.RecordScanInput{RepoID: 7, Result: workflows.ScanRunResult{
			ScanID: "s", Outcome: outcome, StartedAt: now, FinishedAt: now,
			Runners: []string{"fake-findings", "syft"}, Exits: map[string]int{"fake-findings": 0, "syft": 1},
			Objects: []workflows.ScanObject{{Runner: "fake-findings", Key: "k", SHA256: "x"}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	t.Run("partial", func(t *testing.T) {
		t.Parallel()
		st := record(t, workflows.ScanPartial, `"ok"`)
		if k := st.kinds(); !slices.Equal(k, []store.Kind{store.KindFindingsSynced, store.KindScanFinished, store.KindScanFinished}) {
			t.Fatalf("kinds = %v", k)
		}
		if set := st.events[0].Data.(*store.FindingsSynced); set.Full {
			t.Error("a partial scan's set is full: it would resolve findings")
		}
		if o := st.events[2].Data.(*store.Scan).Outcome; o != workflows.ScanFailed {
			t.Errorf("syft row = %s, want Failed", o)
		}
	})
	t.Run("succeeded", func(t *testing.T) {
		t.Parallel()
		st := record(t, workflows.ScanSucceeded, `"ok"`)
		if set := st.events[0].Data.(*store.FindingsSynced); !set.Full {
			t.Error("a successful scan's set is not full")
		}
	})
	t.Run("unparseable", func(t *testing.T) {
		t.Parallel()
		st := record(t, workflows.ScanSucceeded, `{"other":1}`)
		if k := st.kinds(); !slices.Equal(k, []store.Kind{store.KindScanFinished, store.KindScanFinished}) {
			t.Fatalf("kinds = %v, want only the rows", k)
		}
		if o := st.events[0].Data.(*store.Scan).Outcome; o != workflows.ScanFailed {
			t.Errorf("unparseable runner's row = %s, want Failed", o)
		}
	})
}

// dbCheck is one CheckVulnDB run: how the update container ended, the
// recorded status the status container prints (none for no database),
// and what the activity recorded.
type dbCheck struct {
	update *corev1.ContainerStatus
	status string
	maxAge time.Duration
	now    time.Time
	ages   *ageMetrics
}

// ageMetrics records the database ages CheckVulnDB reports, the one
// metric it calls.
type ageMetrics struct {
	scanrun.Metrics

	mu   sync.Mutex
	ages []time.Duration
}

func (m *ageMetrics) VulnDBAge(_ string, age time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ages = append(m.ages, age)
}

// updated is the update container as "boopd-scan exec --report" leaves
// it: exit 0, with the runner's own code and error in the message.
func updated(code int, stderr string) *corev1.ContainerStatus {
	return done("update", 0, scan.ExecReport{Code: code, Stderr: stderr}.String())
}

// checkVulnDB runs CheckVulnDB against a pod whose update container
// ended as c says and whose status container prints the named status.
func checkVulnDB(t *testing.T, c *dbCheck) (*workflows.VulnDB, error) {
	t.Helper()
	var status []byte
	if c.status != "" {
		var err error
		if status, err = os.ReadFile("../testdata/grype/" + c.status); err != nil {
			t.Fatal(err)
		}
	}
	maxAge, now := c.maxAge, c.now
	c.ages = &ageMetrics{}
	cs := fake.NewClientset()
	kubelet(t, cs, corev1.PodSucceeded,
		[]*corev1.ContainerStatus{done("tools", 0, ""), c.update}, done("status", 0, string(status)))
	cfg := &config.Config{
		Runners: []*config.Runner{{
			Name: "grype", Image: "ghcr.io/anchore/grype:v0.122.1@sha256:00", Phase: config.PhaseMatch,
			DB: &config.RunnerDB{MaxAge: maxAge},
		}},
		Scans: &config.Scans{Namespace: ns, PendingTimeout: 5 * time.Second},
	}
	a := scanrun.New(&scanrun.Deps{
		Config: cfg, Image: "ghcr.io/donaldgifford/boopd-scan:dev", Now: func() time.Time { return now },
		Runner:  kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
		Metrics: c.ages,
	})
	return a.CheckVulnDB(t.Context(), &workflows.CheckVulnDBInput{Runner: "grype", Pass: "p1"})
}

// CheckVulnDB reports the database's build time, stale past max_age. A
// failed update keeps the runner's own error: with a database already
// on the volume it is reported stale with its age recorded, with none
// it is ErrDBUpdate (IMPL-0007 7.3, IMPL-0010 6.2).
func TestCheckVulnDB(t *testing.T) {
	t.Parallel()
	const noSpace = "write /db/grype-db-download/vulnerability.db: no space left on device"
	built := time.Date(2026, 12, 5, 6, 20, 24, 0, time.UTC)
	t.Run("fresh", func(t *testing.T) {
		t.Parallel()
		c := &dbCheck{update: updated(0, ""), status: "db-status.json", maxAge: 48 * time.Hour, now: built.Add(time.Hour)}
		db, err := checkVulnDB(t, c)
		if err != nil {
			t.Fatal(err)
		}
		if db.Version() != "2026-12-05T06:20:24Z" || db.Stale || db.UpdateFailed || db.Schema != "v6.1.10" {
			t.Errorf("db = %+v", db)
		}
	})
	t.Run("stale", func(t *testing.T) {
		t.Parallel()
		c := &dbCheck{update: updated(0, ""), status: "db-status.json", maxAge: 48 * time.Hour, now: built.Add(72 * time.Hour)}
		db, err := checkVulnDB(t, c)
		if err != nil || !db.Stale || db.UpdateFailed {
			t.Errorf("db = %+v, %v; want stale", db, err)
		}
	})
	// The database Grype itself calls invalid for its age, after an
	// update that ran out of space: what the homelab saw.
	t.Run("update failed over an old database", func(t *testing.T) {
		t.Parallel()
		old := time.Date(2026, 12, 6, 6, 20, 4, 0, time.UTC)
		c := &dbCheck{update: updated(1, noSpace), status: "db-status-old.json", maxAge: 48 * time.Hour, now: old.Add(24 * 24 * time.Hour)}
		db, err := checkVulnDB(t, c)
		if err != nil || !db.Stale || !db.UpdateFailed || db.Version() != "2026-12-06T06:20:04Z" {
			t.Errorf("db = %+v, %v; want the last database, stale", db, err)
		}
		if !slices.Equal(c.ages.ages, []time.Duration{24 * 24 * time.Hour}) {
			t.Errorf("recorded ages = %v, want the old database's 24 days", c.ages.ages)
		}
	})
	t.Run("update failed with no database", func(t *testing.T) {
		t.Parallel()
		c := &dbCheck{update: updated(1, noSpace), maxAge: 48 * time.Hour, now: built}
		_, err := checkVulnDB(t, c)
		if !errors.Is(err, scanrun.ErrDBUpdate) || !strings.Contains(err.Error(), "exit 1: "+noSpace) {
			t.Errorf("err = %v, want ErrDBUpdate with the runner's error", err)
		}
		if len(c.ages.ages) != 0 {
			t.Errorf("recorded ages = %v, want none", c.ages.ages)
		}
	})
	// A container that did not end through the wrapper failed too.
	t.Run("update killed", func(t *testing.T) {
		t.Parallel()
		killed := done("update", 137, "")
		killed.State.Terminated.Reason = "OOMKilled"
		db, err := checkVulnDB(t, &dbCheck{update: killed, status: "db-status.json", maxAge: 48 * time.Hour, now: built.Add(time.Hour)})
		if err != nil || !db.Stale || !db.UpdateFailed {
			t.Errorf("db = %+v, %v; want the last database, stale", db, err)
		}
		_, err = checkVulnDB(t, &dbCheck{update: killed, maxAge: 48 * time.Hour, now: built})
		if !errors.Is(err, scanrun.ErrDBUpdate) || !strings.Contains(err.Error(), "container exit 137 OOMKilled") {
			t.Errorf("err = %v, want ErrDBUpdate naming the kill", err)
		}
	})
	t.Run("update left no report", func(t *testing.T) {
		t.Parallel()
		c := &dbCheck{update: done("update", 0, ""), status: "db-status.json", maxAge: 48 * time.Hour, now: built.Add(time.Hour)}
		db, err := checkVulnDB(t, c)
		if err != nil || !db.UpdateFailed {
			t.Errorf("db = %+v, %v; want a failed update", db, err)
		}
	})
}

// memMatches answers the match pass's store reads.
type memMatches struct {
	pending []store.PendingMatch
	last    string
	asked   []string // the db versions PendingMatches was asked for
}

func (m *memMatches) PendingMatches(_ context.Context, _, dbVersion string, repoID int64) ([]store.PendingMatch, error) {
	m.asked = append(m.asked, dbVersion)
	var out []store.PendingMatch
	for _, p := range m.pending {
		if repoID == 0 || p.RepoID == repoID {
			out = append(out, p)
		}
	}
	return out, nil
}

func (m *memMatches) LastDBVersion(context.Context, string) (string, error) { return m.last, nil }

// matchPass runs MatchSBOMs over two SBOMs whose Job reports exits; the
// first item's stored output is output.
func matchPass(t *testing.T, db *workflows.VulnDB, exits string, output []byte, matches *memMatches) (*workflows.MatchResult, *memStore) {
	t.Helper()
	cs := fake.NewClientset()
	kubelet(t, cs, corev1.PodSucceeded,
		[]*corev1.ContainerStatus{done("match-fetch", 0, ""), done("grype", 0, "")}, done("match-upload", 0, exits))
	cfg := &config.Config{
		Runners: []*config.Runner{{
			Name: "grype", Image: "ghcr.io/anchore/grype:v0.122.1@sha256:00", Phase: config.PhaseMatch,
			DB: &config.RunnerDB{MaxAge: 48 * time.Hour},
		}},
		Scans: &config.Scans{Namespace: ns, PendingTimeout: 5 * time.Second},
	}
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{
		Config: cfg, Image: "ghcr.io/donaldgifford/boopd-scan:dev", Store: st, Matches: matches,
		Objects: memObjects{"scan/7/aaa/grype.json": output},
		Now:     func() time.Time { return time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC) },
		Runner:  kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
	})
	res, err := a.MatchSBOMs(t.Context(), &workflows.MatchSBOMsInput{Runner: "grype", Pass: "p1", DB: db})
	if err != nil {
		t.Fatalf("MatchSBOMs: %v", err)
	}
	return res, st
}

func twoSBOMs() *memMatches {
	return &memMatches{pending: []store.PendingMatch{
		{RepoID: 7, CommitSHA: "aaa", ObjectKey: "sbom/7/aaa/syft.cyclonedx-json.json", SHA256: "s7"},
		{RepoID: 8, CommitSHA: "bbb", ObjectKey: "sbom/8/bbb/syft.cyclonedx-json.json", SHA256: "s8"},
	}}
}

func grypeNode(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("../testdata/grype/node.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A match pass records, per repository, the full findings set, the
// advisories and a scan row with db_version; an item the runner failed
// records only a Failed row (IMPL-0007 7.4, 7.6).
func TestMatchSBOMs(t *testing.T) {
	t.Parallel()
	built := time.Date(2026, 12, 5, 6, 20, 24, 0, time.UTC)
	res, st := matchPass(t, &workflows.VulnDB{Runner: "grype", Built: built}, `{"exits":[0,1]}`, grypeNode(t), twoSBOMs())
	if res.Pending != 2 || res.Matched != 1 || res.Failed != 1 || res.Findings != 7 || res.DBVersion != "2026-12-05T06:20:24Z" {
		t.Errorf("result = %+v", res)
	}
	want := []store.Kind{store.KindFindingsSynced, store.KindAdvisoryUpdated, store.KindScanFinished, store.KindScanFinished}
	if k := st.kinds(); !slices.Equal(k, want) {
		t.Fatalf("kinds = %v, want %v", k, want)
	}
	if set := st.events[0].Data.(*store.FindingsSynced); !set.Full || set.Source != "grype" || st.events[0].RepoID != 7 {
		t.Errorf("set = %+v", set)
	}
	ok, failed := st.events[2].Data.(*store.Scan), st.events[3].Data.(*store.Scan)
	if ok.DBVersion != res.DBVersion || ok.Outcome != workflows.ScanSucceeded || ok.CommitSHA != "aaa" || ok.ID != "match-p1-7" {
		t.Errorf("row = %+v", ok.Scan)
	}
	if failed.Outcome != workflows.ScanFailed || st.events[3].RepoID != 8 {
		t.Errorf("failed row = %+v", failed.Scan)
	}
}

// A stale or failed database never resolves a finding: its sets are
// partial (IMPL-0007 7.7).
func TestMatchSBOMs_StaleResolvesNothing(t *testing.T) {
	t.Parallel()
	built := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	res, st := matchPass(t, &workflows.VulnDB{Runner: "grype", Built: built, Stale: true}, `{"exits":[0]}`, grypeNode(t),
		&memMatches{pending: twoSBOMs().pending[:1]})
	if !res.Stale {
		t.Errorf("result = %+v", res)
	}
	if set := st.events[0].Data.(*store.FindingsSynced); set.Full {
		t.Error("a stale database's set is full: it would resolve findings")
	}
	t.Run("last recorded database past max_age", func(t *testing.T) {
		t.Parallel()
		m := &memMatches{pending: twoSBOMs().pending[:1], last: "2026-12-01T00:00:00Z"}
		res, st := matchPass(t, nil, `{"exits":[0]}`, grypeNode(t), m)
		if !res.Stale || st.events[0].Data.(*store.FindingsSynced).Full || m.asked[0] != "2026-12-01T00:00:00Z" {
			t.Errorf("result = %+v, asked %v", res, m.asked)
		}
	})
}

// With nothing pending no Job runs; with no database recorded yet the
// pass waits for the first CheckVulnDB.
func TestMatchSBOMs_Skips(t *testing.T) {
	t.Parallel()
	res, st := matchPass(t, &workflows.VulnDB{Runner: "grype", Built: time.Now()}, "", nil, &memMatches{})
	if res.Pending != 0 || len(st.events) != 0 {
		t.Errorf("nothing pending: %+v, %d events", res, len(st.events))
	}
	m := twoSBOMs()
	res, _ = matchPass(t, nil, "", nil, m)
	if res.DBVersion != "" || len(m.asked) != 0 {
		t.Errorf("no database: %+v, asked %v", res, m.asked)
	}
}

// A database update changes the findings with no new scan: the same
// SBOM matched against an older database that knows nothing, then a
// newer one that knows its vulnerabilities (IMPL-0007 7.10).
func TestMatchSBOMs_NewDatabaseNoScan(t *testing.T) {
	t.Parallel()
	older := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	empty := []byte(`{"descriptor":{"name":"grype"},"matches":[]}`)
	m := &memMatches{pending: twoSBOMs().pending[:1]}
	_, before := matchPass(t, &workflows.VulnDB{Runner: "grype", Built: older}, `{"exits":[0]}`, empty, m)
	_, after := matchPass(t, &workflows.VulnDB{Runner: "grype", Built: older.Add(24 * time.Hour)}, `{"exits":[0]}`, grypeNode(t), m)
	if n := len(before.events[0].Data.(*store.FindingsSynced).Findings); n != 0 {
		t.Errorf("older database: %d findings", n)
	}
	set := after.events[0].Data.(*store.FindingsSynced)
	if len(set.Findings) != 7 || !set.Full {
		t.Errorf("newer database: %d findings, full %v", len(set.Findings), set.Full)
	}
	if !slices.Equal(m.asked, []string{"2026-12-04T00:00:00Z", "2026-12-05T00:00:00Z"}) {
		t.Errorf("asked = %v", m.asked)
	}
}
