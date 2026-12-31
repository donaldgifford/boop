package renovate_test

import (
	"bufio"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/renovate"
)

const slug = "boop-bot/scratch"

func scan(t *testing.T, name string) *renovate.Result {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := renovate.NewScanner(slug)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		s.Feed(sc.Text())
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return s.Result()
}

// upgradesInReport counts branches[].upgrades[] in the fixture's report
// line, independently of the parser.
func upgradesInReport(t *testing.T, name string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, raw := range splitLines(b) {
		var l struct {
			Msg    string `json:"msg"`
			Report struct {
				Repositories map[string]struct {
					Branches []struct {
						Upgrades []json.RawMessage `json:"upgrades"`
					} `json:"branches"`
				} `json:"repositories"`
			} `json:"report"`
		}
		if json.Unmarshal(raw, &l) != nil || l.Msg != "Printing report" {
			continue
		}
		for _, r := range l.Report.Repositories {
			for _, br := range r.Branches {
				n += len(br.Upgrades)
			}
		}
	}
	return n
}

func splitLines(b []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, b[start:i])
			start = i + 1
		}
	}
	return out
}

func TestScanner_Live(t *testing.T) {
	t.Parallel()
	got := scan(t, "synthetic-live.log")
	if got.ReportMissing {
		t.Fatal("Result().ReportMissing = true, want the report parsed")
	}
	if want := upgradesInReport(t, "synthetic-live.log"); len(got.Tuples) != want || want == 0 {
		t.Fatalf("Result() tuples = %d, want %d (branches[].upgrades[] total)", len(got.Tuples), want)
	}
	for _, tu := range got.Tuples {
		if tu.Manager == "" {
			t.Errorf("tuple %+v has no Manager", tu)
		}
	}
	if got.Progress != (renovate.Progress{BranchesChanged: 3, PRsChanged: 3}) {
		t.Errorf("Progress = %+v, want 3 branches, 3 PRs (another repository's line ignored)", got.Progress)
	}
	if got.Finished == nil || *got.Finished != (renovate.Finished{Result: "done", Status: "activated", DurationMs: 48211, Cloned: true}) {
		t.Errorf("Finished = %+v, want done/activated/48211/cloned", got.Finished)
	}
	if got.RenovateVersion != "44.132.5" {
		t.Errorf("RenovateVersion = %q, want 44.132.5", got.RenovateVersion)
	}
	if want := []string{"github-actions", "npm", "pip_requirements"}; !slices.Equal(got.Managers, want) {
		t.Errorf("Managers = %v, want %v", got.Managers, want)
	}
	if len(got.Problems) != 1 || got.Problems[0] != (renovate.Problem{Level: 40, Message: "Found renovate config warnings"}) {
		t.Errorf("Problems = %+v, want the one warning", got.Problems)
	}
	req := got.Tuples[1]
	want := renovate.UpdateTuple{
		BranchName: "renovate/requests-2.x", BranchResult: "pr-created", PRNumber: 13, Manager: "pip_requirements",
		Datasource: "pypi", DepName: "requests", PackageName: "requests", PackageFile: "requirements.txt",
		UpdateType: "minor", CurrentVersion: "2.31.0", NewVersion: "2.32.3",
		// The values keep the file's operator; a generated rule's
		// matchNewValue needs it (INV-0007).
		CurrentValue: "==2.31.0", NewValue: "==2.32.3",
	}
	if req != want {
		t.Errorf("tuple 1 = %+v, want %+v", req, want)
	}
	// currentVersion missing falls back to currentValue.
	if co := got.Tuples[3]; co.CurrentVersion != "v3" || co.NewVersion != "v4" || co.PRNumber != 0 {
		t.Errorf("tuple 3 = %+v, want v3 -> v4 from the values, no PR", co)
	}
}

func TestScanner_DryRun(t *testing.T) {
	t.Parallel()
	got := scan(t, "synthetic-dryrun.log")
	if got.Progress != (renovate.Progress{BranchesChanged: 2, PRsChanged: 2}) {
		t.Errorf("Progress = %+v, want 2 branches, 2 PRs from DRY-RUN lines", got.Progress)
	}
	if got.ReportMissing || len(got.Tuples) != upgradesInReport(t, "synthetic-dryrun.log") {
		t.Errorf("tuples = %d, missing %v; want the report's", len(got.Tuples), got.ReportMissing)
	}
}

func TestScanner_TruncatedReport(t *testing.T) {
	t.Parallel()
	got := scan(t, "synthetic-truncated-report.log")
	if !got.ReportMissing {
		t.Fatal("ReportMissing = false, want true for a truncated report line")
	}
	if len(got.Managers) != 0 {
		t.Errorf("Managers = %v, want none without a report", got.Managers)
	}
	want := []renovate.UpdateTuple{
		{BranchName: "renovate/lodash-4.x", BranchResult: "pr-updated", PRNumber: 12},
		{BranchName: "renovate/requests-2.x", BranchResult: "pr-created", PRNumber: 13},
	}
	if !slices.Equal(got.Tuples, want) {
		t.Errorf("rebuilt tuples = %+v, want %+v", got.Tuples, want)
	}
	if got.Finished == nil || got.Finished.Result != "done" {
		t.Errorf("Finished = %+v, want done", got.Finished)
	}
}

func TestScanner_NoFinishedLine(t *testing.T) {
	t.Parallel()
	s := renovate.NewScanner(slug)
	s.Feed(`{"msg":"Branch created","repository":"boop-bot/scratch","branch":"renovate/a"}`)
	got := s.Result()
	if got.Finished != nil || !got.ReportMissing || got.Progress.BranchesChanged != 1 {
		t.Errorf("Result() = %+v, want no Finished, ReportMissing, one branch", got)
	}
}

// TestScanner_PendingBranch: a branch held for Dependency Dashboard
// approval is in the report with result needs-approval, no pull request
// and its upgrades (INV-0006 Observation 2, INV-0007 Observation 4), so
// its updates are recorded like any other and a waiting update's effect
// can be computed (IMPL-0007 12.3).
func TestScanner_PendingBranch(t *testing.T) {
	t.Parallel()
	s := renovate.NewScanner(slug)
	s.Feed(`{"msg":"Printing report","report":{"problems":[],"repositories":{"boop-bot/scratch":{"problems":[],` +
		`"branches":[{"branchName":"renovate/golang.org-x-crypto-0.x","prTitle":"Update module golang.org/x/crypto to v0.35.0",` +
		`"result":"needs-approval","upgrades":[{"datasource":"go","depName":"golang.org/x/crypto","packageName":"golang.org/x/crypto",` +
		`"packageFile":"go.mod","updateType":"minor","currentVersion":"v0.31.0","currentValue":"v0.31.0","newVersion":"v0.35.0","newValue":"v0.35.0"}]}],` +
		`"packageFiles":{"gomod":[{"packageFile":"go.mod","deps":[{"depName":"golang.org/x/crypto","datasource":"go","currentValue":"v0.31.0"}]}]}}}}}`)
	got := s.Result()
	want := []renovate.UpdateTuple{{
		BranchName: "renovate/golang.org-x-crypto-0.x", BranchResult: "needs-approval", Manager: "gomod",
		Datasource: "go", DepName: "golang.org/x/crypto", PackageName: "golang.org/x/crypto", PackageFile: "go.mod",
		UpdateType: "minor", CurrentVersion: "v0.31.0", NewVersion: "v0.35.0", CurrentValue: "v0.31.0", NewValue: "v0.35.0",
	}}
	if got.ReportMissing || !slices.Equal(got.Tuples, want) {
		t.Errorf("tuples = %+v (missing %v), want %+v", got.Tuples, got.ReportMissing, want)
	}
}

func TestScanner_ExitCodeField(t *testing.T) {
	t.Parallel()
	s := renovate.NewScanner(slug)
	s.Feed(`{"msg":"Repository finished","repository":"boop-bot/scratch","result":"external-host-error","exitCode":7}`)
	if f := s.Result().Finished; f == nil || f.ExitCode != 7 || f.Result != "external-host-error" {
		t.Errorf("Finished = %+v, want external-host-error / 7", f)
	}
}

func TestScanner_SecondaryLimit(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		line  string
		hit   bool
		after time.Duration
	}{
		{
			name:  "429 with retry-after",
			line:  `{"msg":"GitHub request failed","repository":"acme/app","err":{"statusCode":429,"headers":{"retry-after":"90"}}}`,
			hit:   true,
			after: 90 * time.Second,
		},
		{
			name: "403 secondary rate limit without retry-after",
			line: `{"msg":"GitHub request failed","err":{"statusCode":403,"message":"You have exceeded a secondary rate limit"}}`,
			hit:  true,
		},
		{
			name: "403 that is not a rate limit",
			line: `{"msg":"GitHub request failed","err":{"statusCode":403,"message":"Resource not accessible by integration"}}`,
		},
		{
			name: "another repository's 429",
			line: `{"msg":"GitHub request failed","repository":"acme/other","err":{"statusCode":429}}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := renovate.NewScanner("acme/app")
			s.Feed(tt.line)
			got := s.Result()
			if got.SecondaryLimit != tt.hit || got.RetryAfter != tt.after {
				t.Errorf("SecondaryLimit=%v RetryAfter=%v, want %v %v", got.SecondaryLimit, got.RetryAfter, tt.hit, tt.after)
			}
		})
	}
}

// The renovate-44-* fixtures are real Renovate 44 output (IMPL-0001 4.5;
// testdata/README.md has the command), so a change in Renovate's message
// strings or report shape fails here rather than in a run.
func TestScanner_Renovate44Live(t *testing.T) {
	t.Parallel()
	got := scan(t, "renovate-44-live.log")
	if got.ReportMissing {
		t.Fatal("Result().ReportMissing = true, want the report parsed")
	}
	if want := upgradesInReport(t, "renovate-44-live.log"); len(got.Tuples) != want || want == 0 {
		t.Fatalf("Result() tuples = %d, want %d (branches[].upgrades[] total)", len(got.Tuples), want)
	}
	// Two branches and PRs created; two aborted by the token's missing
	// workflow scope, which Renovate reports as no-work.
	if got.Progress != (renovate.Progress{BranchesChanged: 2, PRsChanged: 2}) {
		t.Errorf("Progress = %+v, want 2 branches, 2 PRs", got.Progress)
	}
	if got.Finished == nil || *got.Finished != (renovate.Finished{Result: "done", Status: "onboarded", DurationMs: 33144, Cloned: true}) {
		t.Errorf("Finished = %+v, want done/onboarded/33144/cloned", got.Finished)
	}
	if got.RenovateVersion != "44.179.2" {
		t.Errorf("RenovateVersion = %q, want 44.179.2", got.RenovateVersion)
	}
	prs := make(map[string]int)
	for _, tu := range got.Tuples {
		if tu.Manager == "" || tu.DepName == "" || tu.BranchName == "" {
			t.Errorf("tuple %+v lacks a manager, dependency or branch", tu)
		}
		if tu.PRNumber != 0 {
			prs[tu.BranchName] = tu.PRNumber
		}
	}
	if want := map[string]int{"renovate-fixture/docker-images-(non-major)": 2, "renovate-fixture/mise-tools-(non-major)": 3}; !maps.Equal(prs, want) {
		t.Errorf("PR numbers by branch = %v, want %v", prs, want)
	}
	if len(got.Problems) != 0 {
		t.Errorf("Problems = %+v, want none", got.Problems)
	}
	if want := []string{"dockerfile", "github-actions", "gomod", "helm-values", "mise", "renovate-config"}; !slices.Equal(got.Managers, want) {
		t.Errorf("Managers = %v, want %v", got.Managers, want)
	}
	checkDependencies(t, got.Dependencies)
}

// checkDependencies pins the live report's packageFiles[].deps[]: 140 of
// them, each with a manager, file and package, the first the
// Dockerfile's syntax image.
func checkDependencies(t *testing.T, deps []renovate.Dependency) {
	t.Helper()
	if len(deps) != 140 {
		t.Fatalf("Dependencies = %d, want 140", len(deps))
	}
	for i := range deps {
		if d := &deps[i]; d.Manager == "" || d.PackageFile == "" || d.PackageName == "" {
			t.Errorf("dependency %+v lacks a manager, file or package", d)
		}
	}
	want := renovate.Dependency{
		Manager: "dockerfile", PackageFile: "Dockerfile", DepName: "docker/dockerfile", PackageName: "docker/dockerfile",
		Datasource: "docker", CurrentValue: "1.7", CurrentVersion: "1.7", DepType: "syntax",
	}
	if deps[0] != want {
		t.Errorf("Dependencies[0] = %+v, want %+v", deps[0], want)
	}
}

func TestScanner_Renovate44DryRun(t *testing.T) {
	t.Parallel()
	got := scan(t, "renovate-44-dryrun.log")
	// Eleven "Would commit files" lines; at info level Renovate logs no
	// "Would create PR" line.
	if got.Progress != (renovate.Progress{BranchesChanged: 11}) {
		t.Errorf("Progress = %+v, want 11 branches from DRY-RUN lines", got.Progress)
	}
	if want := upgradesInReport(t, "renovate-44-dryrun.log"); got.ReportMissing || len(got.Tuples) != want || want == 0 {
		t.Errorf("tuples = %d, missing %v; want the report's %d", len(got.Tuples), got.ReportMissing, want)
	}
	if got.Finished == nil || got.Finished.Result != "done" {
		t.Errorf("Finished = %+v, want result done", got.Finished)
	}
}

// TestScanner_Renovate44ForcedFloor is IMPL-0006 task 1.1: the pinned
// Renovate, with the floor forced off the way an ordinary enforce-mode
// run is, leaves pip-compile out of boop-fixture-python-sdist's report
// while the ungated managers stay, and fails nothing.
func TestScanner_Renovate44ForcedFloor(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("testdata", "renovate-44-forced-floor.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := renovate.NewScanner("donaldgifford/boop-fixture-python-sdist")
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
	for sc.Scan() {
		s.Feed(sc.Text())
	}
	got := s.Result()
	if got.ReportMissing || !slices.Equal(got.Managers, []string{"pip_requirements", "renovate-config"}) {
		t.Errorf("managers = %v (report missing %v), want pip_requirements and renovate-config, no pip-compile", got.Managers, got.ReportMissing)
	}
	if len(got.Problems) != 0 {
		t.Errorf("problems = %+v, want none: the forced object must carry the default patterns", got.Problems)
	}
	if got.RenovateVersion != "44.149.2" {
		t.Errorf("RenovateVersion = %q, want the pinned 44.149.2", got.RenovateVersion)
	}
}

// IMPL-0010 1.2: a real run whose every update is outside its schedule.
// The report lists each held branch, never created, with the result
// not-scheduled, and the run still finishes done: the signal
// RepoWorkflow's schedule cadence rests on.
func TestScanner_Renovate44NotScheduled(t *testing.T) {
	t.Parallel()
	got := scan(t, "renovate-44-not-scheduled.log")
	if got.ReportMissing {
		t.Fatal("Result().ReportMissing = true, want the report parsed")
	}
	if got.Finished == nil || got.Finished.Result != "done" {
		t.Fatalf("Finished = %+v, want result done", got.Finished)
	}
	if got.RenovateVersion != "44.149.2" {
		t.Errorf("RenovateVersion = %q, want the chart's pinned 44.149.2", got.RenovateVersion)
	}
	if got.Progress != (renovate.Progress{}) {
		t.Errorf("Progress = %+v, want none: nothing is created outside the schedule", got.Progress)
	}
	results := make(map[string]string)
	for _, tu := range got.Tuples {
		results[tu.BranchName] = tu.BranchResult
		if tu.PRNumber != 0 {
			t.Errorf("%s has pull request %d, want none", tu.BranchName, tu.PRNumber)
		}
	}
	want := map[string]string{
		"renovate-fixture/node-packages-(non-major)": "not-scheduled",
		"renovate-fixture/typescript-7.x":            "not-scheduled",
		"renovate-fixture/hono-5.x":                  "not-scheduled",
	}
	if !maps.Equal(results, want) {
		t.Errorf("branch results = %v, want %v", results, want)
	}
}

// TestScanner_Renovate44ImageDigests pins the nine docker upgrades of
// INV-0006's fixture (IMPL-0007 14.1): the values as written, so
// debian keeps its -slim, and the digests exactly where the file pins
// one or the result will be pinned.
func TestScanner_Renovate44ImageDigests(t *testing.T) {
	t.Parallel()
	got := scan(t, "renovate-44-image-digests.log")
	const (
		alpinePin   = "sha256:49340b346798875b5592e5d420241f2f9cfba5f47e62ebb1446a1b34734e898f"
		alpineNext  = "sha256:f59abe656b692d901e184be3445e084786602108599d2a51d229c0f5a48c71bf"
		debianOld   = "sha256:56ff6d36d4eb3db13a741b342ec466f121480b5edded42e4b7ee850ce7a418ee"
		debianNew   = "sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e"
		debian13    = "sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0"
		staticOld   = "sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab"
		staticNew   = "sha256:d75cdd72874d4790092fcb1b058493ecf6bb5bf2b2b897045b00ff01d91843f2"
		golangOld   = "sha256:820153096fda4de6ac1b7194d12e416b7dd8f4e9a33d17e0345b111b945162d8"
		golangNew   = "sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5"
		staticImage = "gcr.io/distroless/static-debian12"
	)
	type upgrade struct {
		Branch, Dep, File, Type, FromVersion, ToVersion, FromValue, ToValue, FromDigest, ToDigest string
	}
	want := []upgrade{
		{"renovate-fixture/pin-dependencies", "alpine", "pin-me/Dockerfile", "pinDigest", "3.22", "3.22", "3.22", "3.22", "", alpinePin},
		{"renovate-fixture/debian-12-slim", "debian", "rebuilt/Dockerfile", "digest", "12", "12-slim", "12-slim", "12-slim", debianOld, debianNew},
		{"renovate-fixture/gcr.io-distroless-static-debian12", staticImage, "digest-only/Dockerfile", "digest", "", "", "", "", staticOld, staticNew},
		{"renovate-fixture/golang-1.x", "golang", "unpinned/Dockerfile", "patch", "1.27.2", "1.27.4", "1.27.2", "1.27.4", "", ""},
		{"renovate-fixture/golang-1.x", "golang", "pinned/Dockerfile", "patch", "1.27.2", "1.27.4", "1.27.2", "1.27.4", golangOld, golangNew},
		{"renovate-fixture/alpine-3.x", "alpine", "pin-me/Dockerfile", "minor", "3.22", "3.24", "3.22", "3.24", "", alpineNext},
		{"renovate-fixture/nginx-1.x", "nginx", "compose/docker-compose.yaml", "minor", "1.30.0", "1.31.10", "1.30.0", "1.31.10", "", ""},
		{"renovate-fixture/redis-8.x", "redis", "k8s/deploy.yaml", "minor", "8.10.0", "8.12.0", "8.10.0", "8.12.0", "", ""},
		{"renovate-fixture/debian-13.x", "debian", "rebuilt/Dockerfile", "major", "12", "13", "12-slim", "13-slim", debianOld, debian13},
	}
	if len(got.Tuples) != len(want) {
		t.Fatalf("tuples = %d, want %d", len(got.Tuples), len(want))
	}
	for i := range want {
		u := &got.Tuples[i]
		if u.Datasource != "docker" {
			t.Errorf("tuple %d datasource = %q, want docker", i, u.Datasource)
		}
		g := upgrade{
			u.BranchName, u.DepName, u.PackageFile, u.UpdateType, u.CurrentVersion, u.NewVersion,
			u.CurrentValue, u.NewValue, u.CurrentDigest, u.NewDigest,
		}
		if g != want[i] {
			t.Errorf("tuple %d =\n %+v\nwant\n %+v", i, g, want[i])
		}
	}
}

// The lines of a real Renovate 44 run that failed on one GitHub request
// (issue #92): the scanner keeps the request's method, host, path and
// code, from the log line and again from the report, and nothing that
// could hold a credential.
func TestScanner_Renovate44HostError(t *testing.T) {
	t.Parallel()
	got := scan(t, "renovate-44-host-error.log")
	want := renovate.HostError{Method: "PATCH", Host: "api.github.com", Path: "/repos/boop-bot/scratch/pulls/7", Code: "ECONNRESET"}
	if got.HostError == nil || *got.HostError != want {
		t.Fatalf("HostError = %+v, want %+v", got.HostError, want)
	}
	if s := got.HostError.String(); s != "PATCH api.github.com/repos/boop-bot/scratch/pulls/7 (ECONNRESET)" {
		t.Errorf("String() = %q", s)
	}
	if len(got.Problems) != 1 || got.Problems[0].Message != "Host error: "+got.HostError.String() {
		t.Errorf("Problems = %+v, want the report's host error with its request", got.Problems)
	}
}

func TestScanner_HostErrorEdges(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		line string
		want *renovate.HostError
	}{
		"no err": {`{"msg":"Host error","repository":"boop-bot/scratch"}`, nil},
		"err with no request": {
			`{"msg":"Host error","repository":"boop-bot/scratch","err":{"message":"boom"}}`, nil,
		},
		"query string and credentials dropped, message for a missing code": {
			`{"msg":"Host error","repository":"boop-bot/scratch","err":{"message":"timeout",` +
				`"options":{"method":"GET","url":"https://user:secret@example.com/a/b?token=secret","headers":{"authorization":"Bearer secret"}}}}`,
			&renovate.HostError{Method: "GET", Host: "example.com", Path: "/a/b", Code: "timeout"},
		},
		"another repository's line": {
			`{"msg":"Host error","repository":"someone/else","err":{"code":"E","options":{"method":"GET","url":"https://example.com/x"}}}`, nil,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := renovate.NewScanner(slug)
			s.Feed(tt.line)
			got := s.Result().HostError
			if (got == nil) != (tt.want == nil) || (got != nil && *got != *tt.want) {
				t.Errorf("HostError = %+v, want %+v", got, tt.want)
			}
			if got != nil && strings.Contains(got.String(), "secret") {
				t.Errorf("HostError keeps a credential: %s", got)
			}
		})
	}
}
