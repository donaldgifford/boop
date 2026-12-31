package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRun_ReplaysWithSlugAndPadding(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	cfg := &config{fixture: "live", hangAfter: -1, slug: "o/r", reportBytes: 1 << 20}
	if err := run(cfg, &out); err != nil {
		t.Fatalf("run() = %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	last := lines[len(lines)-1]
	if len(last) < 1<<20 {
		t.Errorf("report line = %d bytes, want >= 1 MiB", len(last))
	}
	var l map[string]any
	if err := json.Unmarshal([]byte(last), &l); err != nil {
		t.Errorf("padded report line is not JSON: %v", err)
	}
	if strings.Contains(out.String(), fixtureSlug) || !strings.Contains(out.String(), `"repository":"o/r"`) {
		t.Error("run() did not replace the fixture slug")
	}
}

func TestMarkers(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var first, second strings.Builder
	for _, out := range []*strings.Builder{&first, &second} {
		if err := run(&config{fixture: "dryrun", hangAfter: -1, markerDirs: []string{dir}}, out); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(first.String(), `"found":null`) {
		t.Errorf("first run saw markers: %s", strings.SplitN(first.String(), "\n", 2)[0])
	}
	if !strings.Contains(second.String(), `"found":["stub-marker-`) {
		t.Errorf("second run in the same dir saw none: %s", strings.SplitN(second.String(), "\n", 2)[0])
	}
}

func TestConfigFromEnv(t *testing.T) {
	t.Parallel()
	env := map[string]string{"STUB_DELAY": "10ms", "STUB_EXIT_CODE": "3", "STUB_HANG_AFTER": "2", "STUB_MARKER_DIRS": "/work,/tmp"}
	cfg, err := configFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	if cfg.exitCode != 3 || cfg.hangAfter != 2 || cfg.delay.Milliseconds() != 10 || len(cfg.markerDirs) != 2 {
		t.Errorf("configFromEnv() = %+v", cfg)
	}
	if _, err := configFromEnv(func(k string) string { return map[string]string{"STUB_EXIT_CODE": "x"}[k] }); err == nil {
		t.Error("configFromEnv(bad exit code) err = nil")
	}
}

func TestLookup_CustomEnvVariables(t *testing.T) {
	t.Parallel()
	env := map[string]string{
		"STUB_EXIT_CODE":  "4",
		"RENOVATE_CONFIG": `{"extends":["x"],"customEnvVariables":{"STUB_EXIT_CODE":"9","STUB_HANG_AFTER":"6","STUB_DROP_REPORT":"true"}}`,
	}
	cfg, err := configFromEnv(lookup(func(k string) string { return env[k] }))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.exitCode != 4 || cfg.hangAfter != 6 || !cfg.dropReport {
		t.Errorf("configFromEnv() = %+v, want the environment first, then customEnvVariables", cfg)
	}
}

func TestRun_DropReport(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := run(&config{fixture: "live", hangAfter: -1, dropReport: true}, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "Printing report") || !strings.Contains(out.String(), "Repository finished") {
		t.Errorf("output kept the report or lost the finished line:\n%s", out.String())
	}
}

// TestRun_SecurityFixture: the security e2e's run reports the minimist
// update with its pull request and the pending checkout major.
func TestRun_SecurityFixture(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := run(&config{fixture: "security", hangAfter: -1, slug: "o/r"}, &out); err != nil {
		t.Fatalf("run() = %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	var rep struct {
		Report struct {
			Repositories map[string]struct {
				Branches []struct {
					BranchName string `json:"branchName"`
					Result     string `json:"result"`
				} `json:"branches"`
			} `json:"repositories"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rep); err != nil {
		t.Fatalf("report line: %v", err)
	}
	got := map[string]string{}
	for _, b := range rep.Report.Repositories["o/r"].Branches {
		got[b.BranchName] = b.Result
	}
	if got["renovate/minimist-1.x"] != "pr-created" || got["renovate/actions-checkout-4.x"] != "pending" || len(got) != 2 {
		t.Errorf("branches = %v", got)
	}
}

// TestRun_ScheduledFixture: the schedule e2e's run reports every
// branch as held by its schedule and still finishes.
func TestRun_ScheduledFixture(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := run(&config{fixture: "scheduled", hangAfter: -1, slug: "o/r"}, &out); err != nil {
		t.Fatalf("run() = %v", err)
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	var rep struct {
		Report struct {
			Repositories map[string]struct {
				Branches []struct {
					Result string `json:"result"`
				} `json:"branches"`
			} `json:"repositories"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rep); err != nil {
		t.Fatalf("report line: %v", err)
	}
	branches := rep.Report.Repositories["o/r"].Branches
	if len(branches) != 3 {
		t.Fatalf("branches = %d, want 3", len(branches))
	}
	for _, b := range branches {
		if b.Result != "not-scheduled" {
			t.Errorf("branch result = %q, want not-scheduled", b.Result)
		}
	}
	if !strings.Contains(out.String(), `"msg":"Repository finished"`) {
		t.Error("the fixture has no Repository finished line")
	}
}

// TestRun_HostErrorFixture: the write-failed e2e's run updates a branch,
// logs the failed request and finishes with external-host-error.
func TestRun_HostErrorFixture(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	if err := run(&config{fixture: "hosterror", hangAfter: -1, slug: "o/r"}, &out); err != nil {
		t.Fatalf("run() = %v", err)
	}
	for _, want := range []string{
		`"msg":"Branch updated"`, `"msg":"Host error"`, `"url":"https://api.github.com/repos/o/r/pulls/7"`,
		`"msg":"Repository finished"`, `"result":"external-host-error"`, `"msg":"Printing report"`,
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the fixture's output lacks %s", want)
		}
	}
}

// TestRun_ImagesFixture: the image e2e's run reports one pending
// Dockerfile update on the registry STUB_REGISTRY names.
func TestRun_ImagesFixture(t *testing.T) {
	t.Parallel()
	env := map[string]string{"STUB_FIXTURE": "images", "STUB_REGISTRY": "reg.ns.svc:8443", "RENOVATE_REPOSITORIES": "o/r"}
	cfg, err := configFromEnv(func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := run(cfg, &out); err != nil {
		t.Fatalf("run() = %v", err)
	}
	if strings.Contains(out.String(), fixtureRegistry) {
		t.Error("run() did not replace the fixture registry")
	}
	lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
	var rep struct {
		Report struct {
			Repositories map[string]struct {
				Branches []struct {
					Upgrades []struct {
						Datasource   string `json:"datasource"`
						PackageName  string `json:"packageName"`
						CurrentValue string `json:"currentValue"`
						NewValue     string `json:"newValue"`
					} `json:"upgrades"`
				} `json:"branches"`
			} `json:"repositories"`
		} `json:"report"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &rep); err != nil {
		t.Fatalf("report line: %v", err)
	}
	b := rep.Report.Repositories["o/r"].Branches
	if len(b) != 1 || len(b[0].Upgrades) != 1 {
		t.Fatalf("branches = %+v", b)
	}
	u := b[0].Upgrades[0]
	if u.Datasource != "docker" || u.PackageName != "reg.ns.svc:8443/team/app" || u.CurrentValue != "1" || u.NewValue != "2" {
		t.Errorf("upgrade = %+v", u)
	}
}
