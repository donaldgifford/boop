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
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

// recordPins are record.sh's image pins by runner name.
func recordPins(t *testing.T) map[string]string {
	t.Helper()
	script, err := os.ReadFile(filepath.Join("testdata", "record.sh"))
	if err != nil {
		t.Fatal(err)
	}
	pins := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^readonly (SYFT|GRYPE|TRIVY)="([^"]+)"$`).FindAllSubmatch(script, -1) {
		pins[strings.ToLower(string(m[1]))] = string(m[2])
	}
	if len(pins) != 3 {
		t.Fatalf("record.sh pins = %v, want syft, grype and trivy", pins)
	}
	return pins
}

// tag is an image reference's tag, without the v prefix.
func tag(image string) string {
	ref, _, _ := strings.Cut(image, "@")
	_, t, _ := strings.Cut(ref[strings.LastIndex(ref, "/")+1:], ":")
	return strings.TrimPrefix(t, "v")
}

// recordedVersion is the tool version a recorded output names.
func recordedVersion(t *testing.T, runner string) string {
	t.Helper()
	file := map[string]string{"syft": "syft/node.cdx.json", "grype": "grype/node.json", "trivy": "trivy/node.json"}[runner]
	data, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Metadata struct {
			Tools struct {
				Components []struct{ Name, Version string }
			}
		}
		Descriptor struct{ Version string }
		Trivy      struct{ Version string }
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	switch runner {
	case "syft":
		for _, c := range doc.Metadata.Tools.Components {
			if c.Name == "syft" {
				return c.Version
			}
		}
		return ""
	case "grype":
		return doc.Descriptor.Version
	default:
		return doc.Trivy.Version
	}
}

// TestRunnerPins pins each parser's golden files to the runner image in
// examples/boopd.hcl (IMPL-0007 8.5): the example's image is the one
// record.sh recorded the fixtures with, the fixtures name that version,
// and boop-trivy builds on it. A Renovate bump of one image alone fails
// here until the fixtures are re-recorded and the goldens updated.
func TestRunnerPins(t *testing.T) {
	t.Parallel()
	cfg, diags := config.Load(filepath.Join("..", "..", "examples", "boopd.hcl"))
	if diags.HasErrors() {
		t.Fatalf("Load: %v", diags.Error())
	}
	pins := recordPins(t)
	seen := 0
	for _, r := range cfg.Runners {
		pin, ok := pins[r.Name]
		if !ok {
			continue
		}
		seen++
		if r.Image != pin {
			t.Errorf("examples/boopd.hcl runner %q image = %s, record.sh pins %s: re-record the fixtures", r.Name, r.Image, pin)
		}
		if got := recordedVersion(t, r.Name); got != tag(pin) {
			t.Errorf("%s fixtures were recorded with %q, the pin is %q: re-record them", r.Name, got, tag(pin))
		}
	}
	if seen != len(pins) {
		t.Errorf("examples/boopd.hcl has %d of the %d pinned runners", seen, len(pins))
	}
	dockerfile, err := os.ReadFile(filepath.Join("..", "..", "images", "boop-trivy", "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	froms := regexp.MustCompile(`(?m)^FROM (?:--platform=\S+ )?(\S+)`).FindAllSubmatch(dockerfile, -1)
	if len(froms) == 0 {
		t.Fatal("boop-trivy's Dockerfile has no FROM")
	}
	for _, m := range froms {
		if string(m[1]) != pins["trivy"] {
			t.Errorf("boop-trivy builds FROM %s, record.sh pins %s", m[1], pins["trivy"])
		}
	}
}
