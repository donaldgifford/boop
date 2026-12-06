//go:build scanners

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

package scan_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/scan"
	_ "github.com/donaldgifford/boop/internal/scan/grype"
	_ "github.com/donaldgifford/boop/internal/scan/syft"
	_ "github.com/donaldgifford/boop/internal/scan/trivy"
)

// The real scanners against the fixture trees (IMPL-0007 21.5, OQ5):
// the runner images examples/boopd.hcl pins, run with the arguments
// boopd gives them, over the trees in testdata/trees.txtar, and parsed
// by boopd's parsers. Grype matches against the database of the day,
// so what it finds may grow; the test holds what must not change. It
// needs Docker and the network (Grype's database), so it runs only
// under the build tag `scanners`: `just test-scanners` and CI's "Real
// Scanners" job, which does not gate merges.
//
// BOOPD_TRIVY_IMAGE names the trivy runner's image; its default is
// boop-trivy as `docker buildx bake boop-trivy` tags it, since boopd
// runs Trivy offline and only that image carries the checks bundle.

// Paths in the scanner containers, as in the scan and match Jobs.
const (
	srcDir = "/src"
	outDir = "/out"
)

// TestRealScanners runs each tree runner over each tree and Grype over
// each SBOM; every output parses, and the mixed tree gives what the
// scan e2e's recording does: minimist with its advisory, one secret
// whose text the parsed result never holds, and the SSH rule.
func TestRealScanners(t *testing.T) {
	cfg, diags := config.Load(filepath.Join("..", "..", "examples", "boopd.hcl"))
	if diags.HasErrors() {
		t.Fatalf("Load: %v", diags.Error())
	}
	images := map[string]string{}
	for _, r := range cfg.Runners {
		images[r.Name] = r.Image
	}
	images["trivy"] = envOr("BOOPD_TRIVY_IMAGE", "ghcr.io/donaldgifford/boop-trivy:dev")

	work := t.TempDir()
	trees := unpackTrees(t, work)
	token := "ghp_" + randomHex(t, 18)
	writeFile(t, filepath.Join(work, "mixed", "prod.env"), "GITHUB_TOKEN="+token+"\n")

	results := map[string]map[string]*findings.Result{}
	for _, tree := range trees {
		out := filepath.Join(work, "out-"+tree)
		if err := os.MkdirAll(out, 0o777); err != nil { //nolint:gosec // G301: the scanners' users write here
			t.Fatal(err)
		}
		if err := os.Chmod(out, 0o777); err != nil { //nolint:gosec // G302: as above, past the umask
			t.Fatal(err)
		}
		results[tree] = map[string]*findings.Result{}
		for _, name := range []string{"syft", "trivy"} {
			results[tree][name] = runTree(t, name, images[name], filepath.Join(work, tree), out)
		}
		results[tree]["grype"] = runMatch(t, images["grype"], out)
	}

	mixed := results["mixed"]
	if !slices.ContainsFunc(mixed["syft"].Components, func(c findings.Component) bool { return c.PURL == "pkg:npm/minimist@1.2.5" }) {
		t.Errorf("syft's mixed SBOM has no minimist 1.2.5: %+v", mixed["syft"].Components)
	}
	// The parser names the advisory by its CVE where grype gives one.
	if !slices.ContainsFunc(mixed["grype"].Findings, func(f findings.Finding) bool {
		return (f.AdvisoryID == "GHSA-xvch-5gv4-984h" || f.AdvisoryID == "CVE-2021-44906") && f.PURL == "pkg:npm/minimist@1.2.5"
	}) {
		t.Errorf("grype did not match GHSA-xvch-5gv4-984h (CVE-2021-44906) on minimist: %+v", mixed["grype"].Findings)
	}
	kinds := map[findings.Kind]int{}
	for _, f := range mixed["trivy"].Findings {
		kinds[f.Kind]++
	}
	if kinds[findings.KindSecret] != 1 || kinds[findings.KindMisconfig] != 1 {
		t.Errorf("trivy's mixed findings by kind = %v, want one secret and one misconfiguration", kinds)
	}
	for tree, byRunner := range results {
		for runner, res := range byRunner {
			b, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(b, []byte(token[4:])) {
				t.Errorf("%s's parsed %s result holds the planted secret", runner, tree)
			}
		}
	}
}

// runTree runs a tree runner's image over dir and parses its output.
func runTree(t *testing.T, name, image, dir, out string) *findings.Result {
	t.Helper()
	r, err := scan.Lookup(name)
	if err != nil {
		t.Fatal(err)
	}
	target := &scan.Target{SourceDir: srcDir, OutputPath: outDir + "/" + name + ".json"}
	if name == "trivy" {
		target.Scanners = []string{"misconfig", "secret", "license"}
	}
	docker(t, image, r.Command(), r.Args(target), "-v", dir+":"+srcDir+":ro", "-v", out+":"+outDir)
	if name == "syft" {
		// Grype reads the SBOM syft wrote, as the match Job does.
		if err := os.Rename(filepath.Join(out, "syft.json"), filepath.Join(out, "sbom"+scan.SBOMExt)); err != nil {
			t.Fatal(err)
		}
		return parse(t, r, filepath.Join(out, "sbom"+scan.SBOMExt), target)
	}
	return parse(t, r, filepath.Join(out, name+".json"), target)
}

// runMatch runs Grype over the SBOM in out and parses its matches.
func runMatch(t *testing.T, image, out string) *findings.Result {
	t.Helper()
	r, err := scan.Lookup("grype")
	if err != nil {
		t.Fatal(err)
	}
	target := &scan.Target{SBOMPath: outDir + "/sbom" + scan.SBOMExt, OutputPath: outDir + "/grype.json"}
	cache := envOr("BOOPD_GRYPE_CACHE", "boop-grype-db")
	docker(t, image, r.Command(), r.Args(target), "-v", out+":"+outDir, "-v", cache+":/cache", "-e", "GRYPE_DB_CACHE_DIR=/cache")
	return parse(t, r, filepath.Join(out, "grype.json"), target)
}

// docker runs image with the runner's command and args.
func docker(t *testing.T, image string, command, args []string, flags ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	full := append([]string{"run", "--rm", "--entrypoint", command[0]}, flags...)
	full = append(full, image)
	full = append(full, command[1:]...)
	full = append(full, args...)
	if out, err := exec.CommandContext(ctx, "docker", full...).CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(full, " "), err, out)
	}
}

// parse reads a runner's output as the scan Job hands it on: through
// Sanitize first for a runner that has one, as upload does.
func parse(t *testing.T, r scan.Runner, path string, target *scan.Target) *findings.Result {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: the test's own output file
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := r.(scan.Sanitizer); ok {
		if data, err = s.Sanitize(data); err != nil {
			t.Fatalf("%s's output %s does not sanitize: %v", r.Name(), path, err)
		}
	}
	res, err := r.Parse(bytes.NewReader(data), target)
	if err != nil {
		t.Fatalf("%s's output %s does not parse: %v", r.Name(), path, err)
	}
	return res
}

// unpackTrees unpacks testdata/trees.txtar under dir and returns the
// trees' names.
func unpackTrees(t *testing.T, dir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "trees.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	var (
		trees []string
		file  string
		body  strings.Builder
	)
	flush := func() {
		if file != "" {
			writeFile(t, filepath.Join(dir, file), body.String())
		}
		body.Reset()
	}
	for _, line := range strings.SplitAfter(string(raw), "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "-- "); ok && strings.HasSuffix(name, " --") {
			flush()
			file = strings.TrimSuffix(name, " --")
			if tree, _, _ := strings.Cut(file, "/"); !slices.Contains(trees, tree) {
				trees = append(trees, tree)
			}
			continue
		}
		if file != "" {
			body.WriteString(line)
		}
	}
	flush()
	if len(trees) == 0 {
		t.Fatal("no trees in trees.txtar")
	}
	return trees
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: the scanners read it
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil { //nolint:gosec // G306: the scanners read it
		t.Fatal(err)
	}
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
