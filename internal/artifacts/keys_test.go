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

package artifacts_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/artifacts"
)

func TestKeys(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 3, 9, 23, 30, 0, 0, time.FixedZone("x", -2*3600))
	tests := map[string]string{
		artifacts.SBOMKey(42, "abc123", "syft", "cyclonedx"): "sbom/42/abc123/syft.cyclonedx.json",
		artifacts.ScanKey(42, "abc123", "trivy"):             "scan/42/abc123/trivy.json",
		artifacts.ImportKey("wiz", at, "imp-1"):              "import/wiz/2026/03/10/imp-1.json",
		artifacts.FindingsKey(42, "scan-9", "grype"):         "scan/42/scan-9/grype.findings.json",
		// A segment never adds a level or climbs out.
		artifacts.ScanKey(1, "../x", "a/b"): "scan/1/.._x/a_b.json",
		artifacts.ScanKey(1, "..", ""):      "scan/1/_/_.json",
	}
	for got, want := range tests {
		if got != want {
			t.Errorf("key = %q, want %q", got, want)
		}
	}
}

func TestInvalidKey(t *testing.T) {
	t.Parallel()

	c, err := artifacts.New(context.Background(), &artifacts.Config{Bucket: "b", Region: "us-east-1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", "/sbom/x", "sbom//x", "sbom/../x", "sbom/./x", "sbom/"} {
		if _, err := c.Put(t.Context(), key, nil); !errors.Is(err, artifacts.ErrInvalidKey) {
			t.Errorf("Put(%q) = %v, want ErrInvalidKey", key, err)
		}
	}
}

func TestNew_Config(t *testing.T) {
	t.Parallel()

	tests := map[string]*artifacts.Config{
		"no bucket":         {Region: "us-east-1"},
		"request checksum":  {Bucket: "b", RequestChecksum: "always"},
		"response checksum": {Bucket: "b", ResponseChecksum: "never"},
	}
	for name, cfg := range tests {
		if _, err := artifacts.New(t.Context(), cfg); err == nil {
			t.Errorf("%s: New succeeded, want an error", name)
		}
	}
}
