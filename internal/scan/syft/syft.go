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

// Package syft is the syft runner (DESIGN-0007): a tree runner that
// writes a CycloneDX JSON SBOM of the source tree. Parse reads it
// through internal/imports/decode into the SBOM record and its
// components. Importing the package registers the runner.
package syft

import (
	"fmt"
	"io"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/scan"
)

// Name is the runner's name in boopd.hcl.
const Name = "syft"

// Format is the SBOM format syft writes, as SBOM records name it.
const Format = "cyclonedx-json"

// Runner is the syft runner.
type Runner struct{}

func init() { scan.Register(Runner{}) }

// Name is "syft".
func (Runner) Name() string { return Name }

// Phase is scan.PhaseTree.
func (Runner) Phase() scan.Phase { return scan.PhaseTree }

// Command is the syft image's entrypoint.
func (Runner) Command() []string { return []string{"/syft"} }

// Args scans the source directory and writes CycloneDX JSON to the
// output path.
func (Runner) Args(t *scan.Target) []string {
	return []string{"scan", "dir:" + t.SourceDir, "--quiet", "-o", Format + "=" + t.OutputPath}
}

// Parse reads syft's CycloneDX output into the SBOM record and its
// components. A document that is not CycloneDX, or not syft's, fails.
func (Runner) Parse(r io.Reader, t *scan.Target) (*findings.Result, error) {
	bom, err := decode.DecodeCycloneDX(r)
	if err != nil {
		return nil, fmt.Errorf("syft: %w", err)
	}
	doc := bom.Document()
	if doc.Generator != Name {
		return nil, fmt.Errorf("syft: %w: written by %q", decode.ErrNotCycloneDX, doc.Generator)
	}
	sbom := &findings.SBOM{
		RepoID: t.RepoID, CommitSHA: t.CommitSHA, Source: Name, Format: Format,
		ComponentCount: len(doc.Components),
	}
	if bom.Metadata != nil {
		if at, err := time.Parse(time.RFC3339, bom.Metadata.Timestamp); err == nil {
			sbom.GeneratedAt = at.UTC()
		}
	}
	return &findings.Result{SBOM: sbom, Components: doc.Components}, nil
}

// SBOMFormat makes syft's output the SBOM (scan.SBOMWriter).
func (Runner) SBOMFormat() string { return Format }
