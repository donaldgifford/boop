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
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/scan"
)

func TestRun_VersionAndUsage(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut); code != exitOK || !strings.HasPrefix(out.String(), "boopd-scan ") {
		t.Errorf("version = %d %q", code, out.String())
	}
	if code := run([]string{"nope"}, &out, &errOut); code != exitUsage || !strings.Contains(errOut.String(), "boopd-scan worker") {
		t.Errorf("unknown command = %d %q", code, errOut.String())
	}
}

// The Job steps refuse to run half-configured.
func TestRun_Steps(t *testing.T) {
	t.Setenv(jobspec.EnvScanToken, "")
	var out, errOut bytes.Buffer
	if code := run([]string{"fetch"}, &out, &errOut); code != exitUsage {
		t.Errorf("fetch without a repo = %d, want usage", code)
	}
	if code := run([]string{"fetch", "--repo", "a/b", "--sha", "s"}, &out, &errOut); code != exitInvalid ||
		!strings.Contains(errOut.String(), jobspec.EnvScanToken) {
		t.Errorf("fetch without a token = %d %q", code, errOut.String())
	}
	if code := run([]string{"upload", "--repo-id", "7", "--sha", "s"}, &out, &errOut); code != exitUsage {
		t.Errorf("upload without runners = %d, want usage", code)
	}
}

// exec records the runner's exit code and exits 0 whatever it was.
func TestRun_Exec(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		argv []string
		want string
	}{
		"fails":     {[]string{"false"}, "1\n"},
		"succeeds":  {[]string{"true"}, "0\n"},
		"not found": {[]string{filepath.Join(dir, "no-such-runner")}, "127\n"},
	} {
		file := filepath.Join(dir, strings.ReplaceAll(name, " ", "-")+".exit")
		var out, errOut bytes.Buffer
		if code := run(append([]string{"exec", "--exit-file", file, "--"}, tt.argv...), &out, &errOut); code != exitOK {
			t.Errorf("%s: exec = %d (%s), want 0", name, code, errOut.String())
		}
		if b, err := os.ReadFile(file); err != nil || string(b) != tt.want {
			t.Errorf("%s: exit file = %q, %v; want %q", name, b, err, tt.want)
		}
	}
}

// exec --report leaves the runner's exit code and the end of its
// standard error in the report file, a termination message, and still
// exits 0 (IMPL-0010 6.2).
func TestRun_ExecReport(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, tt := range map[string]struct {
		script string
		want   scan.ExecReport
	}{
		"fails":    {"echo downloading >&2; echo no space left on device >&2; exit 3", scan.ExecReport{Code: 3, Stderr: "downloading\nno space left on device"}},
		"succeeds": {"echo downloading >&2", scan.ExecReport{}},
	} {
		exit, report := filepath.Join(dir, name+".exit"), filepath.Join(dir, name+".report")
		var out, errOut bytes.Buffer
		argv := []string{"exec", "--exit-file", exit, "--report", report, "--", "sh", "-c", tt.script}
		if code := run(argv, &out, &errOut); code != exitOK {
			t.Errorf("%s: exec = %d (%s), want 0", name, code, errOut.String())
		}
		b, err := os.ReadFile(report)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := scan.ParseExecReport(string(b)); err != nil || got != tt.want {
			t.Errorf("%s: report = %+v, %v; want %+v", name, got, err, tt.want)
		}
		if !strings.Contains(errOut.String(), "downloading") {
			t.Errorf("%s: standard error was not passed through: %q", name, errOut.String())
		}
	}
}

// TestLoadScanConfig_ReadsOnlyScanKeys: the scan worker reads the scan
// App's key and never the Renovate App's, whose file does not exist.
func TestLoadScanConfig_ReadsOnlyScanKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "secrets", "boop-scan"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secrets", "boop-scan", "key"), []byte("pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "boopd.hcl")
	src := strings.ReplaceAll(scanConfigFile, "SECRETS", filepath.Join(dir, "secrets"))
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	cfg, err := loadScanConfig(path, &stderr)
	if err != nil {
		t.Fatalf("loadScanConfig: %v (%s)", err, stderr.String())
	}
	if len(cfg.Apps) != 1 || cfg.Apps[0].Name != "boop-scan" || cfg.Apps[0].PrivateKey.Reveal() != "pem" {
		t.Errorf("apps = %+v, want boop-scan with its key", cfg.Apps)
	}
}

const scanConfigFile = `
secrets_dir = "SECRETS"
renovate {
  image = "ghcr.io/renovatebot/renovate:44@sha256:0f5b1a9e4c3d2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a392"
}
runs {
  namespace = "boopd"
}
profile "baseline" {}
order           = ["baseline"]
default_profile = "baseline"
unknown_profile = "baseline"
store {
  enabled = true
  dsn_secret_ref {
    name = "boopd-store"
    key  = "worker"
  }
  artifacts {
    bucket = "boopd-artifacts"
  }
}
security {
  enabled = true
}
scans {
  namespace = "boopd-scan"
}
app "boop-bot" {
  app_id = 1
  private_key_secret_ref {
    name = "boop-bot"
    key  = "key"
  }
}
app "boop-scan" {
  role   = "scan"
  app_id = 2
  private_key_secret_ref {
    name = "boop-scan"
    key  = "key"
  }
}
`

// match runs the command once per item with {in} and {out} replaced,
// records each exit and exits 0.
func TestRun_Match(t *testing.T) {
	t.Parallel()
	in, out := t.TempDir(), t.TempDir()
	for i, body := range []string{"0", "1"} {
		if err := os.WriteFile(filepath.Join(in, fmt.Sprintf("%d.cdx.json", i)), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// cp copies the SBOM to the output; item 2 has no SBOM, so cp fails.
	var stdout, errOut bytes.Buffer
	code := run([]string{"match", "--in", in, "--out", out, "--count", "3", "--", "cp", "{in}", "{out}"}, &stdout, &errOut)
	if code != exitOK {
		t.Fatalf("match = %d: %s", code, errOut.String())
	}
	for i, want := range []string{"0\n", "0\n", "1\n"} {
		if b, err := os.ReadFile(filepath.Join(out, fmt.Sprintf("%d.exit", i))); err != nil || string(b) != want {
			t.Errorf("item %d exit = %q, %v; want %q", i, b, err, want)
		}
	}
	if b, err := os.ReadFile(filepath.Join(out, "1.json")); err != nil || string(b) != "1" {
		t.Errorf("item 1 output = %q, %v", b, err)
	}
	if code := run([]string{"match", "--count", "0", "--", "true"}, &stdout, &errOut); code != exitUsage {
		t.Errorf("match without items = %d, want usage", code)
	}
	if code := run([]string{"match", "--count", "1", "--ext", ".txt", "--", "true"}, &stdout, &errOut); code != exitUsage {
		t.Errorf("match with an unknown extension = %d, want usage", code)
	}
}

// With --ext .purls, {in} is the item's purl file.
func TestRun_MatchPurls(t *testing.T) {
	t.Parallel()
	in, out := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(in, "0.purls"), []byte("pkg:golang/a@v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, errOut bytes.Buffer
	if code := run([]string{"match", "--in", in, "--out", out, "--count", "1", "--ext", ".purls", "--", "cp", "{in}", "{out}"},
		&stdout, &errOut); code != exitOK {
		t.Fatalf("match = %d: %s", code, errOut.String())
	}
	if b, err := os.ReadFile(filepath.Join(out, "0.exit")); err != nil || string(b) != "0\n" {
		t.Errorf("exit = %q, %v", b, err)
	}
}

// import refuses to run without a source and a file, and names the
// source a file does not have.
func TestRun_Import(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run([]string{"import", "--file", "x.json"}, &out, &errOut); code != exitUsage {
		t.Errorf("import without a source = %d, want usage", code)
	}
	if code := run([]string{"import", "--source", "osv"}, &out, &errOut); code != exitUsage {
		t.Errorf("import without a file = %d, want usage", code)
	}
	cfg := filepath.Join(t.TempDir(), "boopd.hcl")
	if err := os.WriteFile(cfg, []byte("not = hcl {"), 0o600); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	if code := run([]string{"import", "--config", cfg, "--source", "osv", "--file", "x.json"}, &out, &errOut); code != exitInvalid ||
		!strings.Contains(errOut.String(), "boopd-scan import") {
		t.Errorf("import with a bad file = %d %q", code, errOut.String())
	}
}

// import-api refuses extra arguments, and a file with no push source
// that has a writer: there is nothing to take pushes for.
func TestRun_ImportAPI(t *testing.T) {
	t.Parallel()
	var out, errOut bytes.Buffer
	if code := run([]string{"import-api", "extra"}, &out, &errOut); code != exitUsage {
		t.Errorf("import-api with an argument = %d, want usage", code)
	}
	cfg := filepath.Join(t.TempDir(), "boopd.hcl")
	if err := os.WriteFile(cfg, []byte(strings.ReplaceAll(scanConfigFile, "SECRETS", t.TempDir())), 0o600); err != nil {
		t.Fatal(err)
	}
	errOut.Reset()
	if code := run([]string{"import-api", "--config", cfg}, &out, &errOut); code != exitInvalid ||
		!strings.Contains(errOut.String(), "no push source has a writer block") {
		t.Errorf("import-api without a writer = %d %q", code, errOut.String())
	}
}
