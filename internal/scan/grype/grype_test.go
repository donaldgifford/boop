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

package grype_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/grype"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var target = &scan.Target{RepoID: 7, CommitSHA: "0123456789abcdef", SBOMPath: "/in/7.cdx.json", OutputPath: "/out/7.grype.json"}

func parse(t *testing.T, tree string) *findings.Result {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "testdata", "grype", tree+".json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	res, err := grype.Runner{}.Parse(f, target)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return res
}

// TestParse_Golden pins Parse to the recorded output of the pinned grype
// image (internal/scan/testdata, IMPL-0007 1.12). Re-record and run with
// -update together when the image is bumped.
func TestParse_Golden(t *testing.T) {
	t.Parallel()
	for _, tree := range []string{"go", "node", "python", "terraform"} {
		t.Run(tree, func(t *testing.T) {
			t.Parallel()
			got, err := json.MarshalIndent(parse(t, tree), "", "  ")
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

// The node tree's lodash 4.17.15 has GHSA-35jh-r3h4-6jhm, filed under
// its CVE with EPSS, CVSS and the fix version; every finding names an
// advisory the result carries, and the set is full.
func TestParse_Node(t *testing.T) {
	t.Parallel()
	res := parse(t, "node")
	if !res.Full || len(res.Findings) == 0 {
		t.Fatalf("result = %+v", res)
	}
	ids := map[string]*findings.Advisory{}
	for i := range res.Advisories {
		ids[res.Advisories[i].ID] = &res.Advisories[i]
	}
	var lodash *findings.Finding
	for i := range res.Findings {
		f := &res.Findings[i]
		if ids[f.AdvisoryID] == nil {
			t.Errorf("finding %s names advisory %s, not in the result", f.Fingerprint, f.AdvisoryID)
		}
		if f.AdvisoryID == "CVE-2021-23337" {
			lodash = f
		}
	}
	if lodash == nil {
		t.Fatal("no finding for CVE-2021-23337")
	}
	if lodash.PURLBase != "pkg:npm/lodash" || lodash.Version != "4.17.15" || lodash.Severity != findings.SeverityHigh ||
		lodash.FixState != findings.FixFixed || len(lodash.FixedVersions) != 1 || lodash.Location.File != "package-lock.json" {
		t.Errorf("lodash finding = %+v", lodash)
	}
	adv := ids["CVE-2021-23337"]
	if adv.EPSS == nil || adv.CVSS == nil || adv.RangeText == "" || len(adv.Aliases) != 1 || adv.Aliases[0] != "GHSA-35jh-r3h4-6jhm" {
		t.Errorf("advisory = %+v", adv)
	}
}

// The known-exploited flag comes from any of the match's vulnerabilities.
func TestParse_KEV(t *testing.T) {
	t.Parallel()
	doc := `{"descriptor":{"name":"grype"},"matches":[{
		"vulnerability":{"id":"GHSA-aaaa-bbbb-cccc","severity":"Critical"},
		"relatedVulnerabilities":[{"id":"CVE-2026-1","knownExploited":[{"cve":"CVE-2026-1"}]}],
		"artifact":{"name":"a","version":"1.0.0","purl":"pkg:npm/a@1.0.0"}}]}`
	res, err := grype.Runner{}.Parse(strings.NewReader(doc), target)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Advisories) != 1 || !res.Advisories[0].KEV || res.Advisories[0].ID != "CVE-2026-1" {
		t.Errorf("advisories = %+v", res.Advisories)
	}
}

func TestParse_Refuses(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"not json":       "nope",
		"another writer": `{"descriptor":{"name":"trivy"},"matches":[]}`,
		"no writer":      `{"matches":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := (grype.Runner{}).Parse(strings.NewReader(doc), target); !errors.Is(err, grype.ErrNotGrype) {
				t.Errorf("Parse = %v, want ErrNotGrype", err)
			}
		})
	}
}

func TestRunner_Args(t *testing.T) {
	t.Parallel()
	r, err := scan.Lookup(grype.Name)
	if err != nil {
		t.Fatal(err)
	}
	if r.Phase() != scan.PhaseMatch {
		t.Errorf("phase = %s", r.Phase())
	}
	if got, want := strings.Join(r.Args(target), " "), "sbom:/in/7.cdx.json --quiet -o json --file /out/7.grype.json"; got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
	purls := *target
	purls.SBOMPath = "/in/7" + grype.PURLFileSuffix
	if got := r.Args(&purls)[0]; got != "purl:/in/7.purls" {
		t.Errorf("purl file input = %q", got)
	}
	pm, ok := r.(scan.PurlMatcher)
	if !ok {
		t.Fatal("grype is not a PurlMatcher")
	}
	if got, want := strings.Join(pm.PurlArgs(&scan.Target{SBOMPath: "{in}", OutputPath: "{out}"}), " "),
		"purl:{in} --quiet -o json --file {out}"; got != want {
		t.Errorf("purl args = %q, want %q", got, want)
	}
}

func TestParseDBStatus(t *testing.T) {
	t.Parallel()
	f, err := os.Open(filepath.Join("..", "testdata", "grype", "db-status.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var r scan.DBRunner = grype.Runner{}
	st, err := r.ParseDBStatus(f)
	if err != nil {
		t.Fatal(err)
	}
	if st.Built.Format(time.RFC3339) != "2026-12-05T06:20:24Z" || st.Schema != "v6.1.10" || !st.Valid {
		t.Errorf("status = %+v", st)
	}
	// A database older than five days, which grype v0.122.1 itself
	// calls invalid, exiting 1: the status still names its build.
	old, err := os.Open(filepath.Join("..", "testdata", "grype", "db-status-old.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	st, err = r.ParseDBStatus(old)
	if err != nil || st.Built.Format(time.RFC3339) != "2026-12-06T06:20:04Z" || st.Valid {
		t.Errorf("old status = %+v, %v; want its build time and invalid", st, err)
	}
	if _, err := r.ParseDBStatus(strings.NewReader(`{"valid":false}`)); !errors.Is(err, grype.ErrNoDB) {
		t.Errorf("no build time = %v, want ErrNoDB", err)
	}
	if env := r.DBEnv("/db", false); env["GRYPE_DB_AUTO_UPDATE"] != "false" || env["GRYPE_DB_CACHE_DIR"] != "/db" {
		t.Errorf("match env = %v", env)
	}
	if env := r.DBEnv("/db", true); env["GRYPE_DB_AUTO_UPDATE"] != "" {
		t.Errorf("update env = %v", env)
	}
}
