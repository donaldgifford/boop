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

package decode

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	spdxjson "github.com/spdx/tools-golang/json"
	"github.com/spdx/tools-golang/spdx"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
)

// ErrNotSPDX is returned for a document that is not an SPDX 2 JSON
// document.
var ErrNotSPDX = errors.New("not an SPDX 2 JSON document")

// SPDXFormat is an SPDX SBOM's format on its SBOM record.
const SPDXFormat = "spdx-json"

// spdxDocument names the library's document so SPDX can embed it beside
// its own Document method.
type spdxDocument = spdx.Document

// SPDX is a decoded SPDX JSON document, at the library's latest SPDX 2
// model (2.2 documents are converted on read).
type SPDX struct {
	spdxDocument
}

// DecodeSPDX reads an SPDX 2 JSON document. A document the library reads
// that does not say it is SPDX 2 is refused.
func DecodeSPDX(r io.Reader) (*SPDX, error) {
	doc, err := spdxjson.Read(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSPDX, err)
	}
	if doc == nil || !strings.HasPrefix(doc.SPDXVersion, "SPDX-2.") {
		version := ""
		if doc != nil {
			version = doc.SPDXVersion
		}
		return nil, fmt.Errorf("%w: spdxVersion %q", ErrNotSPDX, version)
	}
	return &SPDX{spdxDocument: *doc}, nil
}

// Document is the document's packages that carry a purl, as components
// of unknown scope, its subject's repository URL and the tool that wrote
// it. An SPDX SBOM has no findings, so it is never Full.
func (d *SPDX) Document() *imports.Document {
	doc := &imports.Document{Format: imports.FormatSPDX, SBOMFormat: SPDXFormat}
	if ci := d.CreationInfo; ci != nil {
		for _, c := range ci.Creators {
			if c.CreatorType == "Tool" && doc.Generator == "" {
				doc.Generator, doc.GeneratorVersion = splitTool(c.Creator)
			}
		}
		if at, err := time.Parse(time.RFC3339, ci.Created); err == nil {
			doc.GeneratedAt = at.UTC()
		}
	}
	described := d.described()
	for _, p := range d.Packages {
		if p == nil {
			continue
		}
		if described[string(p.PackageSPDXIdentifier)] && doc.SubjectURL == "" && imports.RepoSlugFromURL(p.PackageDownloadLocation) != "" {
			doc.SubjectURL = p.PackageDownloadLocation
		}
		for _, ref := range p.PackageExternalReferences {
			if ref == nil || ref.RefType != "purl" {
				continue
			}
			doc.Components = append(doc.Components, findings.Component{PURL: ref.Locator, Scope: findings.ScopeUnknown})
			break
		}
	}
	return doc
}

// described are the packages the document DESCRIBES: its subject.
func (d *SPDX) described() map[string]bool {
	out := map[string]bool{}
	for _, r := range d.Relationships {
		if r == nil {
			continue
		}
		switch r.Relationship {
		case "DESCRIBES":
			out[string(r.RefB.ElementRefID)] = true
		case "DESCRIBED_BY":
			out[string(r.RefA.ElementRefID)] = true
		}
	}
	return out
}

// splitTool reads "syft-1.57.2" as the tool syft at 1.57.2.
func splitTool(s string) (name, version string) {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "-"); i > 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}
