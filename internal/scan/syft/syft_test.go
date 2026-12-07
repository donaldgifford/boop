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

package syft_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/syft"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var target = &scan.Target{RepoID: 7, Slug: "acme/fixture", CommitSHA: "0123456789abcdef", SourceDir: "/src", OutputPath: "/out/syft.cdx.json"}

// TestParse_Golden pins Parse to the recorded output of the pinned syft
// image (internal/scan/testdata, IMPL-0007 1.12). Re-record and run with
// -update together when the image is bumped.
func TestParse_Golden(t *testing.T) {
	t.Parallel()
	for _, tree := range []string{"go", "node", "python", "terraform"} {
		t.Run(tree, func(t *testing.T) {
			t.Parallel()
			f, err := os.Open(filepath.Join("..", "testdata", "syft", tree+".cdx.json"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			res, err := syft.Runner{}.Parse(f, target)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			got, err := json.MarshalIndent(res, "", "  ")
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

func TestParse_Refuses(t *testing.T) {
	t.Parallel()
	for name, doc := range map[string]string{
		"not json":       "nope",
		"not cyclonedx":  `{"bomFormat":"SPDX"}`,
		"another writer": `{"bomFormat":"CycloneDX","specVersion":"1.6","metadata":{"tools":{"components":[{"name":"trivy"}]}}}`,
		"no writer":      `{"bomFormat":"CycloneDX","specVersion":"1.6"}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := (syft.Runner{}).Parse(strings.NewReader(doc), target); !errors.Is(err, decode.ErrNotCycloneDX) {
				t.Errorf("Parse = %v, want ErrNotCycloneDX", err)
			}
		})
	}
}

func TestRunner(t *testing.T) {
	t.Parallel()
	r, err := scan.Lookup(syft.Name)
	if err != nil {
		t.Fatal(err)
	}
	if r.Phase() != scan.PhaseTree {
		t.Errorf("phase = %s", r.Phase())
	}
	want := "scan dir:/src --quiet -o cyclonedx-json=/out/syft.cdx.json"
	if got := strings.Join(r.Args(target), " "); got != want {
		t.Errorf("args = %q, want %q", got, want)
	}
}
