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

package config_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/workflows"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// effectsOn is scanning with security.effects on and the given annotate
// block.
func effectsOn(annotate string) string {
	return strings.Replace(scanning, "security {\n  enabled = true\n",
		"security {\n  enabled = true\n  effects {\n    enabled = true\n  }\n"+annotate, 1)
}

func TestEffects_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp)
	want := config.Security{
		Enabled:  true,
		Effects:  config.Effects{MaxRules: config.DefaultEffectsMaxRules},
		Annotate: config.Annotate{Private: config.AnnotateOff, Public: config.AnnotateOff, Label: config.DefaultAnnotateLabel},
	}
	got := cfg.Security
	got.Images = config.Images{} // TestImages_Defaults covers it.
	if got.Enabled != want.Enabled || got.Effects != want.Effects || got.Annotate != want.Annotate || got.Images.Enabled {
		t.Errorf("security = %+v, want %+v", cfg.Security, want)
	}
	if cfg.Security.Annotate.On() {
		t.Error("annotations are on without an annotate block")
	}

	// An annotate block defaults private to full and public to labels
	// (DESIGN-0009 § What is disclosed).
	cfg = parseOK(t, minimalApp+securedStore+effectsOn("  annotate {}\n")+storeApp)
	a := cfg.Security.Annotate
	if a.Private != config.AnnotateFull || a.Public != config.AnnotateLabels || a.Label != "security" || !a.On() {
		t.Errorf("annotate = %+v, want full, labels and security", a)
	}
	if a.For(true) != config.AnnotateFull || a.For(false) != config.AnnotateLabels {
		t.Errorf("For = %s, %s", a.For(true), a.For(false))
	}

	cfg = parseOK(t, minimalApp+securedStore+effectsOn(
		"  annotate {\n    private = \"labels\"\n    public = \"off\"\n    label = \"boop\"\n  }\n")+storeApp)
	if a := cfg.Security.Annotate; a.Private != config.AnnotateLabels || a.Public != config.AnnotateOff || a.Label != "boop" {
		t.Errorf("annotate = %+v", a)
	}
}

func TestEffects_Validation(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		src  string
		want string
	}{
		"effects without security": {
			securedStore + "security {\n  effects {\n    enabled = true\n  }\n}\n",
			"needs security { enabled = true }",
		},
		"effects without a match runner": {
			securedStore + strings.Replace(effectsOn(""), "runner \"grype\" {\n  image = \"ghcr.io/anchore/grype:v0@sha256:00\"\n}\n", "", 1),
			"add a runner of phase",
		},
		"max_rules zero": {
			securedStore + strings.Replace(effectsOn(""), "enabled = true\n  }\n", "enabled = true\n    max_rules = 0\n  }\n", 1),
			"between 1 and",
		},
		"max_rules too many": {
			securedStore + strings.Replace(effectsOn(""), "enabled = true\n  }\n", "enabled = true\n    max_rules = 501\n  }\n", 1),
			"between 1 and",
		},
		"annotate without effects": {
			securedStore + strings.Replace(scanning, "security {\n  enabled = true\n", "security {\n  enabled = true\n  annotate {}\n", 1),
			"writes what security.effects computes",
		},
		"unknown disclosure": {securedStore + effectsOn("  annotate {\n    public = \"everything\"\n  }\n"), "security.annotate"},
		"label with a comma": {securedStore + effectsOn("  annotate {\n    label = \"a,b\"\n  }\n"), "Invalid label"},
		"label too long":     {securedStore + effectsOn("  annotate {\n    label = \""+strings.Repeat("x", 42)+"\"\n  }\n"), "Invalid label"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("effects.hcl", []byte(minimalApp+tt.src+storeApp))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
	// Both disclosures off needs no effects.
	parseOK(t, minimalApp+securedStore+strings.Replace(scanning, "security {\n  enabled = true\n",
		"security {\n  enabled = true\n  annotate {\n    private = \"off\"\n    public = \"off\"\n  }\n", 1)+storeApp)
}

// proposed is a repository's proposed updates for the rule tests: each
// kind of matcher, a split, and updates that get no rule.
func proposed() []effects.Proposed {
	key := func(branch, file, name string) effects.UpdateKey {
		return effects.UpdateKey{Branch: branch, PackageFile: file, PackageName: name}
	}
	fix := func(id string, sev findings.Severity, kev bool) effects.Fix {
		return effects.Fix{AdvisoryID: id, Severity: sev, KEV: kev}
	}
	return []effects.Proposed{
		{
			// A version update: name, current version and new value.
			UpdateKey:  key("renovate/golang.org-x-crypto-0.x", "go.mod", "golang.org/x/crypto"),
			UpdateType: "minor", CurrentVersion: "v0.31.0", CurrentValue: "v0.31.0", NewValue: "v0.35.0",
			Fixes: []effects.Fix{
				fix("CVE-2025-22869", findings.SeverityHigh, false), fix("CVE-2024-45337", findings.SeverityCritical, false),
			},
		},
		{
			// A range keeps its operator in the new value.
			UpdateKey:  key("renovate/lodash-4.x", "package.json", "lodash"),
			UpdateType: "patch", CurrentVersion: "4.17.15", CurrentValue: "^4.17.15", NewValue: "^4.17.21",
			Fixes: []effects.Fix{fix("GHSA-p6mc-m468-83gw", findings.SeverityMedium, true)},
		},
		{
			// A digest update: equal values, so current value and update type.
			UpdateKey:  key("renovate/alpine-3.22", "Dockerfile", "alpine"),
			UpdateType: "digest", CurrentVersion: "3.22", CurrentValue: "3.22", NewValue: "3.22",
			Fixes: []effects.Fix{fix("CVE-2025-0001", findings.SeverityLow, false)},
		},
		{
			// One package at one version in two files of one branch; only
			// one fixes something, so the rule names its file.
			UpdateKey:  key("renovate/golang-1.x", "Dockerfile", "golang"),
			UpdateType: "patch", CurrentVersion: "1.27.2", CurrentValue: "1.27.2", NewValue: "1.27.4",
			Fixes: []effects.Fix{fix("CVE-2025-0002", findings.SeverityHigh, false)},
		},
		{
			UpdateKey:  key("renovate/golang-1.x", "ci/Dockerfile", "golang"),
			UpdateType: "patch", CurrentVersion: "1.27.2", CurrentValue: "1.27.2", NewValue: "1.27.4",
		},
		{
			// A value Renovate would read as a glob becomes an anchored regex.
			UpdateKey:  key("renovate/urllib3-2.x", "requirements.txt", "urllib3"),
			UpdateType: "minor", CurrentVersion: "2.2.0", CurrentValue: "==2.2.*", NewValue: "==2.5.*",
			Fixes: []effects.Fix{fix("GHSA-unrated", findings.SeverityUnknown, false)},
		},
		{
			// Recorded before boopd kept the values: no rule until its next run.
			UpdateKey:  key("renovate/requests-2.x", "requirements.txt", "requests"),
			UpdateType: "minor", CurrentVersion: "2.31.0",
			Fixes: []effects.Fix{fix("CVE-2024-35195", findings.SeverityMedium, false)},
		},
		{
			// Fixes nothing: no rule.
			UpdateKey:  key("renovate/express-4.x", "package.json", "express"),
			UpdateType: "minor", CurrentVersion: "4.0.0", CurrentValue: "4.0.0", NewValue: "4.21.0",
		},
	}
}

// TestAnnotationRules_Golden pins the generated rules for each
// disclosure (IMPL-0007 13.6). Regenerate with -update.
func TestAnnotationRules_Golden(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+effectsOn("  annotate {}\n")+storeApp)
	for _, d := range []config.Disclosure{config.AnnotateFull, config.AnnotateLabels} {
		t.Run(string(d), func(t *testing.T) {
			t.Parallel()
			rules, dropped := cfg.AnnotationRules(proposed(), d)
			if len(dropped) != 0 {
				t.Errorf("dropped = %v, want none", dropped)
			}
			got, err := json.MarshalIndent(rules, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden(t, filepath.Join("testdata", "annotate", string(d)+".json"), append(got, '\n'))
		})
	}
	if rules, _ := cfg.AnnotationRules(proposed(), config.AnnotateOff); rules != nil {
		t.Errorf("off = %+v, want no rules", rules)
	}
}

// Under labels a rule carries the one generic label and nothing that
// names an advisory or a severity (IMPL-0007 13.4).
func TestAnnotationRules_LabelsDiscloseNothing(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+effectsOn("  annotate {\n    label = \"boop\"\n  }\n")+storeApp)
	rules, _ := cfg.AnnotationRules(proposed(), config.AnnotateLabels)
	if len(rules) == 0 {
		t.Fatal("no rules")
	}
	for _, r := range rules {
		if !slices.Equal(r.AddLabels, []string{"boop"}) || len(r.PRBodyNotes) != 0 {
			t.Errorf("rule = %+v, want the label boop alone", r)
		}
	}
	b, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"CVE-", "GHSA-", "critical", "high", "medium", "low"} {
		if bytes.Contains(b, []byte(leak)) {
			t.Errorf("labels rules contain %q: %s", leak, b)
		}
	}
}

// More rules than max_rules keeps the most severe: a known-exploited
// fix first, then by severity; the rest are dropped in the same order.
func TestAnnotationRules_Cap(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+strings.Replace(effectsOn("  annotate {}\n"),
		"enabled = true\n  }\n", "enabled = true\n    max_rules = 2\n  }\n", 1)+storeApp)
	rules, dropped := cfg.AnnotationRules(proposed(), config.AnnotateFull)
	if len(rules) != 2 {
		t.Fatalf("rules = %d, want 2", len(rules))
	}
	if names := [][]string{rules[0].MatchPackageNames, rules[1].MatchPackageNames}; names[0][0] != "lodash" || names[1][0] != "golang.org/x/crypto" {
		t.Errorf("kept = %v, want lodash (known exploited) then crypto (critical)", names)
	}
	got := make([]string, 0, len(dropped))
	for _, k := range dropped {
		got = append(got, k.PackageName+"@"+k.PackageFile)
	}
	if want := []string{"golang@Dockerfile", "alpine@Dockerfile", "urllib3@requirements.txt"}; !slices.Equal(got, want) {
		t.Errorf("dropped = %v, want %v", got, want)
	}
}

// Two updates with the same matchers and the same annotation share one
// rule, with no file name.
func TestAnnotationRules_SameAnnotationOneRule(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+effectsOn("  annotate {}\n")+storeApp)
	ups := proposed()[3:5]
	ups[1].Fixes = slices.Clone(ups[0].Fixes)
	rules, _ := cfg.AnnotationRules(ups, config.AnnotateFull)
	if len(rules) != 1 || len(rules[0].MatchFileNames) != 0 {
		t.Errorf("rules = %+v, want one rule without matchFileNames", rules)
	}
}

// With annotate off, or with no rules, the run's RENOVATE_CONFIG is
// byte-identical to the one built without effects (IMPL-0007 Phase 13
// success criteria); with rules they follow the App's and profile's own
// packageRules, outside force.
func TestAnnotationRules_RunConfig(t *testing.T) {
	t.Parallel()
	cfg := loadGolden(t)
	repo := jobspec.Repo{ID: 101, Slug: "donaldgifford/boop", DefaultBranch: "main", InstallationID: 55}
	build := func(rules []workflows.PackageRule) string {
		t.Helper()
		in, err := cfg.BuildInput(cfg.App("boop-bot"), "baseline", repo)
		if err != nil {
			t.Fatal(err)
		}
		in.TokenSecret = "run-101-0"
		in.PackageRules = config.RuleOptions(rules)
		env, err := jobspec.BuildEnv(in)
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
	before := build(nil)
	off, _ := cfg.AnnotationRules(proposed(), config.AnnotateOff)
	if got := build(off); got != before {
		t.Errorf("RENOVATE_CONFIG with annotate off:\n got %s\nwant %s", got, before)
	}
	if got := build([]workflows.PackageRule{}); got != before {
		t.Errorf("RENOVATE_CONFIG with no rules:\n got %s\nwant %s", got, before)
	}

	rules, _ := cfg.AnnotationRules(proposed(), config.AnnotateFull)
	var with map[string]any
	if err := json.Unmarshal([]byte(build(rules)), &with); err != nil {
		t.Fatal(err)
	}
	if _, ok := with["force"]; ok {
		t.Error("generated rules went in force")
	}
	pr, _ := with["packageRules"].([]any)
	if len(pr) != len(rules) {
		t.Fatalf("packageRules = %v, want the %d generated", pr, len(rules))
	}
	first, _ := pr[0].(map[string]any)
	if first["matchNewValue"] != rules[0].MatchNewValue {
		t.Errorf("first rule = %v, want %+v", first, rules[0])
	}
}

// golden compares got with the file at path, or rewrites it with -update.
func golden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run with -update to create it)", err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs (run with -update to rewrite it):\n got %s\nwant %s", path, got, want)
	}
}
