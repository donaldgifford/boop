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

// Package decode holds boopd's document decoders (IMPL-0007 10.2): each
// is a boopd type that embeds the upstream library's document and has
// one method that returns an imports.Document. Library types stop here.
package decode

import (
	"errors"
	"fmt"
	"io"

	cdx "github.com/CycloneDX/cyclonedx-go"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
)

// ErrNotCycloneDX is returned for a document that is not a CycloneDX
// JSON BOM.
var ErrNotCycloneDX = errors.New("not a CycloneDX BOM")

// CycloneDX is a decoded CycloneDX JSON BOM.
type CycloneDX struct {
	cdx.BOM
}

// DecodeCycloneDX reads a CycloneDX JSON BOM. Unknown fields are
// tolerated; a document without bomFormat CycloneDX is refused.
func DecodeCycloneDX(r io.Reader) (*CycloneDX, error) {
	var d CycloneDX
	if err := cdx.NewBOMDecoder(r, cdx.BOMFileFormatJSON).Decode(&d.BOM); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotCycloneDX, err)
	}
	if d.BOMFormat != cdx.BOMFormat {
		return nil, fmt.Errorf("%w: bomFormat %q", ErrNotCycloneDX, d.BOMFormat)
	}
	return &d, nil
}

// Document is the BOM's components, its subject's VCS URL and the tool
// that wrote it. A BOM's vulnerabilities are read in Phase 10.
func (d *CycloneDX) Document() *imports.Document {
	doc := &imports.Document{Format: imports.FormatCycloneDX, Components: findings.ComponentsFromBOM(&d.BOM)}
	m := d.Metadata
	if m == nil {
		return doc
	}
	if m.Tools != nil && m.Tools.Components != nil && len(*m.Tools.Components) > 0 {
		tool := (*m.Tools.Components)[0]
		doc.Generator, doc.GeneratorVersion = tool.Name, tool.Version
	}
	if m.Component != nil && m.Component.ExternalReferences != nil {
		for _, ref := range *m.Component.ExternalReferences {
			if ref.Type == cdx.ERTypeVCS {
				doc.SubjectURL = ref.URL
				break
			}
		}
	}
	return doc
}
