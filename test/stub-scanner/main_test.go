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

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fixtures = "../../internal/scan/testdata"

// tree makes a directory holding one marker file.
func tree(t *testing.T, marker string) string {
	t.Helper()

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, marker), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	return dir
}

func recording(t *testing.T, rel string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(fixtures, rel))
	if err != nil {
		t.Fatal(err)
	}

	return data
}

func TestRun_Stdout(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{"syft go", []string{"scan", "dir:" + tree(t, "go.mod"), "-o", "cyclonedx-json"}, "syft/go.cdx.json"},
		{"syft node", []string{"scan", "dir:" + tree(t, "package.json"), "-o", "cyclonedx-json"}, "syft/node.cdx.json"},
		{"trivy python", []string{
			"fs", "--quiet", "--scanners", "misconfig,secret,license", "--format", "json", tree(t, "requirements.txt"),
		}, "trivy/python.json"},
		{"trivy terraform", []string{"fs", "--format", "json", tree(t, "main.tf")}, "trivy/terraform.json"},
		{"grype known sbom", []string{"sbom:" + filepath.Join(fixtures, "syft", "node.cdx.json"), "-o", "json"}, "grype/node.json"},
		{"grype unknown sbom", []string{"sbom:" + filepath.Join(fixtures, "syft", "terraform.cdx.json"), "-o", "json"}, "grype/terraform.json"},
		{"grype db status", []string{"db", "status", "-o", "json"}, "grype/db-status.json"},
		{"grype db update", []string{"db", "update"}, ""},
		{"syft mixed", []string{"scan", "dir:" + mixedTree(t, ""), "-o", "cyclonedx-json"}, "syft/mixed.cdx.json"},
		{"trivy mixed without its secret file", []string{"fs", "--format", "json", mixedTree(t, "")}, "trivy/mixed.json"},
		{"grype mixed sbom", []string{"sbom:" + filepath.Join(fixtures, "syft", "mixed.cdx.json"), "-o", "json"}, "grype/mixed.json"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var out bytes.Buffer
			if err := run(tt.args, fixtures, &out); err != nil {
				t.Fatalf("run: %v", err)
			}

			var want []byte
			if tt.want != "" {
				want = recording(t, tt.want)
			}
			if !bytes.Equal(out.Bytes(), want) {
				t.Errorf("output is not %s (%d bytes, want %d)", tt.want, out.Len(), len(want))
			}
		})
	}
}

func TestRun_OutputFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	tests := []struct {
		name string
		args []string
		file string
		want string
	}{
		{"syft", []string{"scan", "dir:" + tree(t, "go.mod"), "-o", "cyclonedx-json=" + filepath.Join(dir, "s.json")}, "s.json", "syft/go.cdx.json"},
		{"trivy", []string{"fs", "--format", "json", "--output", filepath.Join(dir, "t.json"), tree(t, "main.tf")}, "t.json", "trivy/terraform.json"},
		{
			"grype",
			[]string{"sbom:" + filepath.Join(fixtures, "syft", "go.cdx.json"), "-o", "json", "--file", filepath.Join(dir, "g.json")},
			"g.json",
			"grype/go.json",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer
			if err := run(tt.args, fixtures, &stdout); err != nil {
				t.Fatalf("run: %v", err)
			}
			if stdout.Len() != 0 {
				t.Errorf("wrote %d bytes to stdout, want none", stdout.Len())
			}

			got, err := os.ReadFile(filepath.Join(dir, tt.file))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, recording(t, tt.want)) {
				t.Errorf("%s is not %s", tt.file, tt.want)
			}
		})
	}
}

func TestRun_Errors(t *testing.T) {
	t.Parallel()

	tests := map[string][]string{
		"no arguments":      nil,
		"unknown command":   {"version"},
		"syft without dir":  {"scan", "-o", "cyclonedx-json"},
		"unknown tree":      {"scan", "dir:" + t.TempDir()},
		"trivy without dir": {"fs", "--format", "json"},
		"unknown db":        {"db", "import"},
	}
	for name, args := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if err := run(args, fixtures, &bytes.Buffer{}); err == nil {
				t.Error("run succeeded, want an error")
			}
		})
	}
}

// mixedTree is the mixed fixture tree's markers, with prod.env holding
// secret when it is not empty.
func mixedTree(t *testing.T, secret string) string {
	t.Helper()

	dir := tree(t, "package.json")
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		if err := os.WriteFile(filepath.Join(dir, "prod.env"), []byte(secret+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return dir
}

// TestRun_TrivyUnredacts: the secret's line comes back from the scanned
// file in Match and the cause line, and nothing else changes.
func TestRun_TrivyUnredacts(t *testing.T) {
	t.Parallel()

	const line = "GITHUB_TOKEN=ghp_notARealToken0123456789abcdefghijk"
	var out bytes.Buffer
	if err := run([]string{"fs", "--format", "json", mixedTree(t, line)}, fixtures, &out); err != nil {
		t.Fatalf("run: %v", err)
	}

	var doc struct {
		Results []struct {
			Target  string
			Secrets []struct {
				Match string
				Code  struct {
					Lines []struct {
						Content string
						IsCause bool
					}
				}
			}
			Misconfigurations []json.RawMessage
		}
	}
	if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
		t.Fatal(err)
	}
	var secrets, misconfigs int
	for _, r := range doc.Results {
		misconfigs += len(r.Misconfigurations)
		for _, s := range r.Secrets {
			secrets++
			if s.Match != line {
				t.Errorf("Match = %q, want the file's line", s.Match)
			}
			for _, l := range s.Code.Lines {
				if l.IsCause && l.Content != line {
					t.Errorf("cause line = %q, want the file's line", l.Content)
				}
			}
		}
	}
	if secrets != 1 || misconfigs != 1 {
		t.Errorf("secrets %d misconfigurations %d, want 1 1", secrets, misconfigs)
	}
	if strings.Contains(out.String(), "****") {
		t.Error("the output still has the redacted match")
	}
}

// TestRun_GrypePurls: the recorded matches of the purls asked for, once
// each, and none for a purl no recording matched.
func TestRun_GrypePurls(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	in := filepath.Join(dir, "p.purls")
	purls := "pkg:npm/minimist@1.2.5\npkg:npm/minimist@1.2.6\npkg:npm/lodash@4.17.15\n"
	if err := os.WriteFile(in, []byte(purls), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "p.json")
	var stdout bytes.Buffer
	if err := run([]string{"purl:" + in, "--quiet", "-o", "json", "--file", out}, fixtures, &stdout); err != nil {
		t.Fatalf("run: %v", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Matches []struct {
			Artifact struct {
				PURL string
			}
			Vulnerability struct {
				ID string
			}
		}
		Descriptor struct {
			Name string
		}
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, m := range doc.Matches {
		got[m.Artifact.PURL]++
	}
	want := map[string]int{"pkg:npm/minimist@1.2.5": 1, "pkg:npm/lodash@4.17.15": 5}
	if len(got) != len(want) || got["pkg:npm/minimist@1.2.5"] != 1 || got["pkg:npm/lodash@4.17.15"] != 5 {
		t.Errorf("matches by purl = %v, want %v", got, want)
	}
	if doc.Descriptor.Name != "grype" {
		t.Errorf("descriptor name = %q, want grype", doc.Descriptor.Name)
	}
}

// After `db stub-fail-update`, `db update` fails with Grype's full
// volume error and `db status` still answers.
func TestGrypeDB_FailUpdate(t *testing.T) {
	t.Parallel()
	cache := t.TempDir()
	if _, err := grypeDB([]string{"update"}, "fixtures", cache); err != nil {
		t.Fatalf("update before the marker = %v", err)
	}
	if _, err := grypeDB([]string{"stub-fail-update"}, "fixtures", cache); err != nil {
		t.Fatal(err)
	}
	if _, err := grypeDB([]string{"update"}, "fixtures", cache); err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Errorf("update after the marker = %v, want no space left on device", err)
	}
	if src, err := grypeDB([]string{"status", "-o", "json"}, "fixtures", cache); err != nil || !strings.HasSuffix(src, "db-status.json") {
		t.Errorf("status after the marker = %q, %v", src, err)
	}
}
