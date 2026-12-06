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

package decode_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/decode"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// goldens are the decoders' golden documents: the recordings of the
// pinned Syft, Grype and Trivy images (testdata/record.sh and
// internal/scan/testdata), and hand-written ones for what the images do
// not write.
var goldens = []struct {
	name, format, path string
}{
	{"syft-node-cyclonedx", imports.FormatCycloneDX, "../../scan/testdata/syft/node.cdx.json"},
	{"grype-node-cyclonedx", imports.FormatCycloneDX, "testdata/grype/node.cdx.json"},
	{"trivy-node-cyclonedx", imports.FormatCycloneDX, "testdata/trivy/node.cdx.json"},
	{"syft-node-spdx", imports.FormatSPDX, "testdata/syft/node.spdx.json"},
	{"trivy-terraform-sarif", imports.FormatSARIF, "testdata/trivy/terraform.sarif.json"},
	{"ci-sarif", imports.FormatSARIF, "testdata/hand/ci.sarif.json"},
	{"osv-scanner", imports.FormatOSV, "testdata/hand/osv-scanner.json"},
	{"osv-record", imports.FormatOSV, "testdata/hand/osv-record.json"},
	{"boopd", imports.FormatBoopd, "testdata/hand/boopd.json"},
	{"dependabot", imports.FormatDependabot, "testdata/hand/dependabot.json"},
}

// decoded is a golden's document as the importer stores it: decoded and
// sanitized.
func decoded(t *testing.T, format, path string) *imports.Document {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := decode.Lookup(format)
	if !ok {
		t.Fatalf("no adapter %s", format)
	}
	lim := imports.DefaultLimits()
	if err := imports.CheckShape(body, &lim); err != nil {
		t.Fatalf("CheckShape: %v", err)
	}
	doc, err := a.Decode(body)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if err := imports.Sanitize(doc, &lim); err != nil {
		t.Fatalf("Sanitize: %v", err)
	}
	return doc
}

// TestDecode_Golden pins each decoder, through Sanitize, to its golden
// documents. Re-record (testdata/record.sh) and run with -update
// together when an image is bumped.
func TestDecode_Golden(t *testing.T) {
	t.Parallel()
	for _, g := range goldens {
		t.Run(g.name, func(t *testing.T) {
			t.Parallel()
			got, err := json.MarshalIndent(decoded(t, g.format, g.path), "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden := filepath.Join("testdata", "golden", g.name+".golden.json")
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
				t.Errorf("%s differs from %s:\n%s", g.path, golden, got)
			}
		})
	}
}

// TestDecode_Shapes checks what the goldens are for, so a regenerated
// golden cannot quietly lose it.
func TestDecode_Shapes(t *testing.T) {
	t.Parallel()

	t.Run("a CycloneDX BOM with vulnerabilities is full, with findings", func(t *testing.T) {
		t.Parallel()
		for _, path := range []string{"testdata/grype/node.cdx.json", "testdata/trivy/node.cdx.json"} {
			doc := decoded(t, imports.FormatCycloneDX, path)
			if !doc.Full || len(doc.Findings) == 0 || len(doc.Advisories) == 0 || len(doc.Components) == 0 {
				t.Errorf("%s: full %v, %d findings, %d advisories, %d components", path, doc.Full,
					len(doc.Findings), len(doc.Advisories), len(doc.Components))
			}
			for _, f := range doc.Findings {
				if f.PURLBase == "" || f.AdvisoryID == "" || f.Fingerprint == "" {
					t.Errorf("%s: finding %+v lacks its package or advisory", path, f)
				}
			}
		}
	})
	t.Run("Syft's own BOM has components and is no findings set", func(t *testing.T) {
		t.Parallel()
		doc := decoded(t, imports.FormatCycloneDX, "../../scan/testdata/syft/node.cdx.json")
		if doc.Full || len(doc.Findings) != 0 || len(doc.Components) != 3 || doc.Generator != "syft" {
			t.Errorf("syft BOM: full %v, %d findings, %d components, generator %q", doc.Full,
				len(doc.Findings), len(doc.Components), doc.Generator)
		}
	})
	t.Run("Syft's SPDX names the same packages as its CycloneDX", func(t *testing.T) {
		t.Parallel()
		cdx := decoded(t, imports.FormatCycloneDX, "../../scan/testdata/syft/node.cdx.json")
		spdx := decoded(t, imports.FormatSPDX, "testdata/syft/node.spdx.json")
		if got, want := purls(spdx.Components), purls(cdx.Components); got != want {
			t.Errorf("SPDX purls %s, CycloneDX %s", got, want)
		}
		if spdx.Full || spdx.SBOMFormat != decode.SPDXFormat {
			t.Errorf("SPDX full %v, format %q", spdx.Full, spdx.SBOMFormat)
		}
	})
	t.Run("SARIF names its repository and never keeps a secret's message", func(t *testing.T) {
		t.Parallel()
		doc := decoded(t, imports.FormatSARIF, "testdata/hand/ci.sarif.json")
		if doc.SubjectURL != "https://github.com/Acme/API.git" || imports.RepoSlugFromURL(doc.SubjectURL) != "acme/api" {
			t.Errorf("subject %q", doc.SubjectURL)
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "boopFakeToken") || strings.Contains(string(raw), "abc123:prod.env:3") {
			t.Errorf("the document keeps the secret or its fingerprint: %s", raw)
		}
		if doc.Findings[0].Kind != findings.KindSecret || doc.Findings[1].Kind != findings.KindMisconfig {
			t.Errorf("kinds %s, %s", doc.Findings[0].Kind, doc.Findings[1].Kind)
		}
	})
	t.Run("OSV attaches to the CVE, skips withdrawn records, and is partial", func(t *testing.T) {
		t.Parallel()
		doc := decoded(t, imports.FormatOSV, "testdata/hand/osv-scanner.json")
		if doc.Full || len(doc.Findings) != 2 {
			t.Fatalf("full %v, findings %+v", doc.Full, doc.Findings)
		}
		f := doc.Findings[0]
		if f.AdvisoryID != "CVE-2021-23337" || f.PURL != "pkg:npm/lodash@4.17.15" || f.Severity != findings.SeverityHigh ||
			f.FixState != findings.FixFixed || len(f.FixedVersions) != 1 || f.FixedVersions[0] != "4.17.21" {
			t.Errorf("lodash finding %+v", f)
		}
		for _, a := range doc.Advisories {
			for _, u := range a.URLs {
				if !strings.HasPrefix(u, "https://") {
					t.Errorf("advisory %s keeps %q", a.ID, u)
				}
			}
		}
	})
}

// TestDecode_Dependabot: open alerts only, withdrawn advisories left
// out, the package without a version, the fix, and full only for a
// complete list of a named repository.
func TestDecode_Dependabot(t *testing.T) {
	t.Parallel()
	doc := decoded(t, imports.FormatDependabot, "testdata/hand/dependabot.json")
	if !doc.Full || doc.SubjectRepoID != 702 || doc.SubjectRepo != "acme/api" || len(doc.Findings) != 2 || len(doc.Advisories) != 2 {
		t.Fatalf("full %v, subject %d %q, %d findings, %d advisories", doc.Full, doc.SubjectRepoID, doc.SubjectRepo,
			len(doc.Findings), len(doc.Advisories))
	}
	lodash, django := doc.Findings[0], doc.Findings[1]
	if lodash.AdvisoryID != "CVE-2021-23337" || lodash.PURL != "pkg:npm/lodash" || lodash.Version != "" ||
		lodash.FixState != findings.FixFixed || !slices.Equal(lodash.FixedVersions, []string{"4.17.21"}) ||
		lodash.Severity != findings.SeverityHigh || lodash.Location.File != "package-lock.json" {
		t.Errorf("lodash finding %+v", lodash)
	}
	if django.PURL != "pkg:pypi/django" || django.FixState != findings.FixNotFixed || strings.Contains(django.Title, "\n") {
		t.Errorf("django finding %+v", django)
	}
	adv := doc.Advisories[0]
	if adv.CVSS == nil || *adv.CVSS != 7.2 || adv.EPSS != nil || !slices.Equal(adv.Aliases, []string{"GHSA-35jh-r3h4-6jhm"}) ||
		!slices.Equal(adv.URLs, []string{"https://nvd.nist.gov/vuln/detail/CVE-2021-23337"}) {
		t.Errorf("lodash advisory %+v", adv)
	}

	t.Run("a bare array is partial and names no repository", func(t *testing.T) {
		t.Parallel()
		a, _ := decode.Lookup(imports.FormatDependabot)
		bare, err := a.Decode([]byte(`[{"number":1,"state":"open","security_advisory":{"ghsa_id":"GHSA-35jh-r3h4-6jhm"},` +
			`"security_vulnerability":{"package":{"ecosystem":"npm","name":"lodash"}}}]`))
		if err != nil {
			t.Fatal(err)
		}
		if bare.Full || bare.SubjectRepo != "" || len(bare.Findings) != 1 {
			t.Errorf("bare: full %v, subject %q, %d findings", bare.Full, bare.SubjectRepo, len(bare.Findings))
		}
	})
}

func purls(cs []findings.Component) string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.PURL)
	}
	return strings.Join(out, " ")
}

// TestDecode_Refused: documents each library reads that boopd must
// refuse.
func TestDecode_Refused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		file, format string
		want         error
	}{
		{"cyclonedx-no-bomformat.json", imports.FormatCycloneDX, decode.ErrNotCycloneDX},
		{"spdx-3.json", imports.FormatSPDX, decode.ErrNotSPDX},
		{"sarif-2.2.json", imports.FormatSARIF, decode.ErrNotSARIF},
		{"sarif-no-runs.json", imports.FormatSARIF, decode.ErrNotSARIF},
		{"osv-no-id.json", imports.FormatOSV, decode.ErrNotOSV},
		{"boopd-unknown-field.json", imports.FormatBoopd, decode.ErrNotBoopd},
		{"boopd-version.json", imports.FormatBoopd, decode.ErrNotBoopd},
		{"dependabot-no-ghsa.json", imports.FormatDependabot, decode.ErrNotDependabot},
		{"dependabot-no-alerts.json", imports.FormatDependabot, decode.ErrNotDependabot},
	} {
		t.Run(c.file, func(t *testing.T) {
			t.Parallel()
			body, err := os.ReadFile(filepath.Join("testdata", "refused", c.file))
			if err != nil {
				t.Fatal(err)
			}
			a, _ := decode.Lookup(c.format)
			if _, err := a.Decode(body); !errors.Is(err, c.want) {
				t.Errorf("Decode = %v, want %v", err, c.want)
			}
		})
	}
}

// TestDecode_OtherFormats: every decoder refuses the others' documents.
func TestDecode_OtherFormats(t *testing.T) {
	t.Parallel()
	for _, g := range goldens {
		body, err := os.ReadFile(g.path)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range decode.Formats() {
			if f == g.format {
				continue
			}
			a, _ := decode.Lookup(f)
			if doc, err := a.Decode(body); err == nil {
				t.Errorf("%s decoded %s: %d components, %d findings", f, g.path, len(doc.Components), len(doc.Findings))
			}
		}
	}
}

// libraries are the decoding libraries of OQ7.
var libraries = []string{
	"github.com/CycloneDX/cyclonedx-go",
	"github.com/spdx/tools-golang",
	"github.com/owenrumney/go-sarif",
	"github.com/ossf/osv-schema",
}

// TestLibrariesStayInDecode fails when a package other than this one
// imports a decoding library (IMPL-0007 OQ7, 10.2): library types stop
// here and never reach the store.
// TestFormatsAreConfigAdapters keeps boopd.hcl's adapter list (config
// cannot import this package) in step with the built-in adapters.
func TestFormatsAreConfigAdapters(t *testing.T) {
	t.Parallel()
	if got, want := decode.Formats(), config.SourceAdapters(); !slices.Equal(got, want) {
		t.Errorf("decode.Formats() = %v, config.SourceAdapters() = %v", got, want)
	}
	for _, f := range decode.Formats() {
		a, ok := decode.Lookup(f)
		if !ok || a.Name() != f {
			t.Errorf("Lookup(%q) = %v, %v", f, a, ok)
		}
	}
}

func TestLibrariesStayInDecode(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..")
	here, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", ".claude", "node_modules", "ui", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		abs, err := filepath.Abs(filepath.Dir(path))
		if err != nil {
			return err
		}
		if abs == here {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range f.Imports {
			p, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				return err
			}
			for _, lib := range libraries {
				if p == lib || strings.HasPrefix(p, lib+"/") {
					t.Errorf("%s imports %s; only internal/imports/decode may", path, p)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
