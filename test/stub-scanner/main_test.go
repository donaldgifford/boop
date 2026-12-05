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
	"os"
	"path/filepath"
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
