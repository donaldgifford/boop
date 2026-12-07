//go:build e2e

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

package e2e

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
)

// The fixture repository of TestRenovate_GeneratedRuleDryRun: two npm
// dependencies pinned well behind, and the repository's own package
// rule labelling every npm update.
const (
	rulesPackageJSON  = `{"name":"boop-rules-fixture","version":"1.0.0","dependencies":{"lodash":"4.17.20","minimist":"1.2.5"}}`
	rulesRenovateJSON = `{"packageRules":[{"matchManagers":["npm"],"addLabels":["repo-own"]}]}`
	rulesNote         = "**boop:**"
)

// pinnedRenovate matches the chart's pinned Renovate image, as the
// drift test reads it.
var pinnedRenovate = regexp.MustCompile(`(?m)^ {4}image: (ghcr\.io/renovatebot/renovate:\S+)$`)

// TestRenovate_GeneratedRuleDryRun runs the chart's pinned Renovate, in
// dry run on its local platform, over a fixture repository with the
// RENOVATE_CONFIG boopd builds (IMPL-0007 13.7). The first run has no
// generated rule and gives each update's values; the second sends the
// rule config.AnnotationRules generates for one of them. In the second
// run's branches only that update carries the generic and severity
// labels and the note; the other carries neither; and the repository's
// own rule still labels both. Nothing is written anywhere: the local
// platform has no pull requests. It pulls from the npm registry, so it
// runs only with BOOPD_E2E_RENOVATE=1 (`just e2e-renovate`).
func TestRenovate_GeneratedRuleDryRun(t *testing.T) {
	if os.Getenv("BOOPD_E2E_RENOVATE") != "1" {
		t.Skip("BOOPD_E2E_RENOVATE=1 runs the pinned Renovate in dry run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	image := chartRenovateImage(t)
	repo := rulesFixture(t)

	// Run 1: no generated rules.
	first := runRenovateLocal(ctx, t, image, repo, renovateConfig(t, nil))
	ups := reportUpdates(t, first)
	lodash, minimist := ups["lodash"], ups["minimist"]
	if lodash.NewValue == "" || minimist.NewValue == "" {
		t.Fatalf("report updates = %+v, want lodash and minimist", ups)
	}
	for name, b := range branchesByDep(t, first) {
		if slices.Contains(b.labels, "security") || hasNote(b.notes) {
			t.Errorf("run 1: %s is annotated with no rule: %+v", name, b)
		}
	}

	// Run 2: the rule boopd generates for lodash, which fixes something;
	// minimist fixes nothing.
	lodash.Fixes = []effects.Fix{{AdvisoryID: "CVE-0000-00001", Severity: findings.SeverityCritical}}
	cfg := &config.Config{Security: config.Security{
		Enabled: true,
		Effects: config.Effects{Enabled: true, MaxRules: config.DefaultEffectsMaxRules},
		Annotate: config.Annotate{
			Private: config.AnnotateFull, Public: config.AnnotateLabels, Label: config.DefaultAnnotateLabel,
		},
	}}
	rules, dropped := cfg.AnnotationRules([]effects.Proposed{lodash, minimist}, config.AnnotateFull)
	if len(rules) != 1 || len(dropped) != 0 {
		t.Fatalf("rules = %+v dropped %v, want one rule", rules, dropped)
	}
	second := runRenovateLocal(ctx, t, image, repo, renovateConfig(t, config.RuleOptions(rules)))
	got := branchesByDep(t, second)
	l, m := got["lodash"], got["minimist"]
	if l == nil || m == nil {
		t.Fatalf("run 2 branches = %+v, want lodash and minimist", got)
	}
	t.Logf("rule %+v\nlodash %+v\nminimist %+v", rules[0], *l, *m)
	for _, want := range []string{"security", "security:critical", "repo-own"} {
		if !slices.Contains(l.labels, want) {
			t.Errorf("lodash labels = %v, want %s", l.labels, want)
		}
	}
	if !hasNote(l.notes) {
		t.Errorf("lodash notes = %v, want the boop note", l.notes)
	}
	if slices.Contains(m.labels, "security") || slices.Contains(m.labels, "security:critical") || hasNote(m.notes) {
		t.Errorf("minimist = %+v, want no generated label or note", m)
	}
	if !slices.Contains(m.labels, "repo-own") {
		t.Errorf("minimist labels = %v, want the repository's own repo-own", m.labels)
	}
}

// chartRenovateImage is the chart's pinned Renovate image.
func chartRenovateImage(t *testing.T) string {
	t.Helper()
	values, err := os.ReadFile(filepath.Join("..", "..", "charts", "boopd", "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	m := pinnedRenovate.FindSubmatch(values)
	if m == nil {
		t.Fatal("no pinned Renovate image in charts/boopd/values.yaml")
	}
	return string(m[1])
}

// rulesFixture writes the fixture repository as one git commit.
func rulesFixture(t *testing.T) string {
	t.Helper()
	return gitFixture(t, map[string]string{"package.json": rulesPackageJSON, "renovate.json": rulesRenovateJSON})
}

// gitFixture writes files as a repository of one git commit.
func gitFixture(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "boop-rules-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.email=e2e@boop.invalid", "-c", "user.name=boop-e2e", "commit", "-q", "-m", "fixture"},
	} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

// renovateConfig is the RENOVATE_CONFIG jobspec builds for an App with
// no global config, the default profile and rules.
func renovateConfig(t *testing.T, rules []any) string {
	t.Helper()
	env, err := jobspec.BuildEnv(&jobspec.BuildInput{
		Namespace: "boopd", Image: "renovate", Repo: jobspec.Repo{ID: 1, Slug: "local"},
		Profile: jobspec.Profile{Name: "default"}, TokenSecret: "run-1-0", PackageRules: rules,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		if e.Name == "RENOVATE_CONFIG" {
			return e.Value
		}
	}
	return ""
}

// runRenovateLocal runs image over repo on Renovate's local platform in
// dry run and returns its JSON log lines.
func runRenovateLocal(ctx context.Context, t *testing.T, image, repo, renovateConfig string) []map[string]any {
	t.Helper()
	args := []string{
		"run", "--rm", "-v", repo + ":/repo", "-w", "/repo",
		"-e", "LOG_LEVEL=trace", "-e", "LOG_FORMAT=json",
		"-e", "RENOVATE_PLATFORM=local", "-e", "RENOVATE_DRY_RUN=full",
		"-e", "RENOVATE_ONBOARDING=false", "-e", "RENOVATE_REQUIRE_CONFIG=required",
		"-e", "RENOVATE_REPORT_TYPE=logging",
	}
	if renovateConfig != "" {
		args = append(args, "-e", "RENOVATE_CONFIG="+renovateConfig)
	}
	out, err := exec.CommandContext(ctx, "docker", append(args, image)...).CombinedOutput()
	if err != nil {
		t.Fatalf("renovate: %v\n%s", err, tail(out))
	}
	var lines []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			lines = append(lines, m)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return lines
}

// reportUpdates reads each npm dependency's first update from the
// report, as boopd records it.
func reportUpdates(t *testing.T, lines []map[string]any) map[string]effects.Proposed {
	t.Helper()
	var report struct {
		Repositories map[string]struct {
			PackageFiles map[string][]struct {
				PackageFile string `json:"packageFile"`
				Deps        []struct {
					DepName        string `json:"depName"`
					PackageName    string `json:"packageName"`
					CurrentValue   string `json:"currentValue"`
					CurrentVersion string `json:"currentVersion"`
					Updates        []struct {
						BranchName string `json:"branchName"`
						UpdateType string `json:"updateType"`
						NewValue   string `json:"newValue"`
					} `json:"updates"`
				} `json:"deps"`
			} `json:"packageFiles"`
		} `json:"repositories"`
	}
	if !decodeLine(lines, "Printing report", "report", &report) {
		t.Fatal("no report in the log")
	}
	out := map[string]effects.Proposed{}
	for _, rep := range report.Repositories {
		for _, pf := range rep.PackageFiles["npm"] {
			for _, d := range pf.Deps {
				if len(d.Updates) == 0 {
					continue
				}
				u := d.Updates[0]
				name := cmpOr(d.PackageName, d.DepName)
				out[d.DepName] = effects.Proposed{
					UpdateKey:  effects.UpdateKey{Branch: u.BranchName, PackageFile: pf.PackageFile, PackageName: name},
					UpdateType: u.UpdateType, CurrentVersion: d.CurrentVersion, CurrentValue: d.CurrentValue, NewValue: u.NewValue,
				}
			}
		}
	}
	return out
}

// branchAnnotation is one branch's labels and notes as Renovate built
// them.
type branchAnnotation struct {
	labels, notes []string
}

// branchesByDep reads the trace log's branch configs, keyed by the
// dependency of each branch's upgrades.
func branchesByDep(t *testing.T, lines []map[string]any) map[string]*branchAnnotation {
	t.Helper()
	var branches []struct {
		Labels      []string `json:"labels"`
		AddLabels   []string `json:"addLabels"`
		PRBodyNotes []string `json:"prBodyNotes"`
		Upgrades    []struct {
			DepName string `json:"depName"`
		} `json:"upgrades"`
	}
	if !decodeLine(lines, "branches", "branches", &branches) {
		t.Fatal("no branches line in the trace log")
	}
	out := map[string]*branchAnnotation{}
	for _, b := range branches {
		a := &branchAnnotation{labels: append(slices.Clone(b.Labels), b.AddLabels...), notes: b.PRBodyNotes}
		for _, u := range b.Upgrades {
			out[u.DepName] = a
		}
	}
	return out
}

// decodeLine decodes field of the first line whose msg is msg.
func decodeLine(lines []map[string]any, msg, field string, v any) bool {
	for _, l := range lines {
		if l["msg"] != msg || l[field] == nil {
			continue
		}
		b, err := json.Marshal(l[field])
		if err != nil {
			return false
		}
		return json.Unmarshal(b, v) == nil
	}
	return false
}

func hasNote(notes []string) bool {
	return slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, rulesNote) })
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// tail is the last lines of out, for a failure message.
func tail(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 20 {
		lines = lines[len(lines)-20:]
	}
	return strings.Join(lines, "\n")
}
