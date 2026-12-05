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

package trivy_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/trivy"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var target = &scan.Target{RepoID: 7, CommitSHA: "0123456789abcdef", SourceDir: "/src", OutputPath: "/out/trivy.json"}

// plantedSecret is the secret record.sh plants in the secret tree:
// GitHub token-shaped, and fake. It is built here so the clear text is
// in no fixture.
var plantedSecret = "ghp_" + "boopFakeToken0123456789abcdefghijklm"

func fixture(t *testing.T, tree string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "testdata", "trivy", tree+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// parse is the upload step then the parser: Sanitize, then Parse.
func parse(t *testing.T, data []byte) *findings.Result {
	t.Helper()
	clean, err := trivy.Runner{}.Sanitize(data)
	if err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	res, err := trivy.Runner{}.Parse(bytes.NewReader(clean), target)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return res
}

func kinds(res *findings.Result) map[findings.Kind]int {
	out := map[findings.Kind]int{}
	for i := range res.Findings {
		out[res.Findings[i].Kind]++
	}
	return out
}

// TestParse_Golden pins Parse to the recorded output of the pinned trivy
// image (internal/scan/testdata). Re-record and run with -update
// together when the image is bumped.
func TestParse_Golden(t *testing.T) {
	t.Parallel()
	for _, tree := range []string{"go", "node", "python", "terraform", "secret"} {
		t.Run(tree, func(t *testing.T) {
			t.Parallel()
			got, err := json.MarshalIndent(parse(t, fixture(t, tree)), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join("testdata", tree+".golden.json")
			if *update {
				if err := os.WriteFile(golden, append(got, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(bytes.TrimSpace(want), got) {
				t.Errorf("Parse(%s) differs from %s:\n%s", tree, golden, got)
			}
		})
	}
}

// The terraform tree's failed checks are misconfig findings with their
// file, resource and lines; the set is full.
func TestParse_Misconfig(t *testing.T) {
	t.Parallel()
	res := parse(t, fixture(t, "terraform"))
	if !res.Full || kinds(res)[findings.KindMisconfig] != len(res.Findings) || len(res.Findings) < 10 {
		t.Fatalf("result = %d findings %v, full %v", len(res.Findings), kinds(res), res.Full)
	}
	i := slices.IndexFunc(res.Findings, func(f findings.Finding) bool { return f.RuleID == "AWS-0086" })
	if i < 0 {
		t.Fatal("no AWS-0086 finding")
	}
	f := res.Findings[i]
	if f.Location.File != "main.tf" || f.Location.Resource != "aws_s3_bucket.fixture" || f.Location.StartLine != 1 ||
		f.Severity != findings.SeverityHigh || f.Title == "" || f.Fingerprint == "" {
		t.Errorf("AWS-0086 = %+v", f)
	}
}

// The node tree's licences name their package by purl.
func TestParse_License(t *testing.T) {
	t.Parallel()
	res := parse(t, fixture(t, "node"))
	if kinds(res)[findings.KindLicense] != 2 {
		t.Fatalf("findings = %v, want 2 licences", kinds(res))
	}
	i := slices.IndexFunc(res.Findings, func(f findings.Finding) bool { return f.PURLBase == "pkg:npm/lodash" })
	if i < 0 {
		t.Fatalf("no lodash licence in %+v", res.Findings)
	}
	if f := res.Findings[i]; f.RuleID != "MIT" || f.Version != "4.17.15" || f.Location.File != "package-lock.json" {
		t.Errorf("lodash licence = %+v", f)
	}
}

// The secret tree's planted token is one secret finding, fingerprinted
// from the redacted match's digest, with no text of the match anywhere
// in the stored output or the result (IMPL-0007 8.3, 8.4).
func TestParse_Secret(t *testing.T) {
	t.Parallel()
	raw := fixture(t, "secret")
	clean, err := trivy.Runner{}.Sanitize(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"GITHUB_TOKEN", "****", `"Match"`, `"Code"`} {
		if bytes.Contains(clean, []byte(text)) {
			t.Errorf("sanitized output holds %q:\n%s", text, clean)
		}
	}
	res := parse(t, raw)
	if len(res.Findings) != 1 {
		t.Fatalf("findings = %+v, want the planted secret", res.Findings)
	}
	f := res.Findings[0]
	if f.Kind != findings.KindSecret || f.RuleID != "github-pat" || f.Location.File != "prod.env" ||
		f.Location.StartLine != 1 || f.Severity != findings.SeverityCritical {
		t.Errorf("secret = %+v", f)
	}
	out, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(out, []byte("GITHUB_TOKEN")) || bytes.Contains(out, []byte("****")) {
		t.Errorf("result holds match text: %s", out)
	}
}

// A scanner that did not redact, or a hostile file that made it echo
// the secret, still stores none of it: Sanitize drops the match, the
// code lines and any field it does not know, and keeps the rest.
func TestSanitize_StripsClearText(t *testing.T) {
	t.Parallel()
	raw := strings.ReplaceAll(string(fixture(t, "secret")), "****************************************", plantedSecret)
	raw = strings.Replace(raw, `"Offset": 13`, `"Offset": 13, "Snippet": "`+plantedSecret+`"`, 1)
	if !strings.Contains(raw, plantedSecret) {
		t.Fatal("the planted secret is not in the test input")
	}
	clean, err := trivy.Runner{}.Sanitize([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(clean, []byte(plantedSecret)) || bytes.Contains(clean, []byte("boopFakeToken")) {
		t.Fatalf("sanitized output holds the secret:\n%s", clean)
	}
	for _, kept := range []string{`"RuleID":"github-pat"`, `"StartLine":1`, `"SchemaVersion":2`, `"MatchSHA256":"`} {
		if !bytes.Contains(clean, []byte(kept)) {
			t.Errorf("sanitized output lost %s:\n%s", kept, clean)
		}
	}
	// The digest differs from the redacted run's: it is the scanner's
	// match, whatever that was.
	a, b := parse(t, fixture(t, "secret")), parse(t, []byte(raw))
	if a.Findings[0].Fingerprint == b.Findings[0].Fingerprint {
		t.Error("a different match gave the same fingerprint")
	}
}

func TestParse_Refuses(t *testing.T) {
	t.Parallel()
	syft, err := os.ReadFile(filepath.Join("..", "testdata", "syft", "node.cdx.json"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		in   []byte
		want error
	}{
		"not json":         {[]byte("nope"), trivy.ErrNotTrivy},
		"syft's output":    {syft, trivy.ErrNotTrivy},
		"unsanitized":      {fixture(t, "secret"), trivy.ErrUnsanitized},
		"empty object":     {[]byte("{}"), trivy.ErrNotTrivy},
		"secrets not list": {[]byte(`{"Results":[{"Secrets":"x"}]}`), trivy.ErrNotTrivy},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var err error
			if name == "secrets not list" {
				_, err = trivy.Runner{}.Sanitize(tc.in)
			} else {
				_, err = trivy.Runner{}.Parse(bytes.NewReader(tc.in), target)
			}
			if !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestArgs(t *testing.T) {
	t.Parallel()
	got := strings.Join(trivy.Runner{}.Args(target), " ")
	for _, want := range []string{
		"fs --quiet --scanners misconfig,secret,license", "--skip-db-update", "--skip-check-update",
		"--offline-scan", "--exit-code 0", "--format json --output /out/trivy.json /src",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("Args = %q, missing %q", got, want)
		}
	}
	vuln := *target
	vuln.Scanners = []string{"vuln"}
	if got := strings.Join(trivy.Runner{}.Args(&vuln), " "); !strings.Contains(got, "--scanners vuln ") {
		t.Errorf("Args with scanners = %q", got)
	}
}
