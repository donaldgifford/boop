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

// Package imports is boopd-scan's importer (DESIGN-0008): SBOMs and
// findings from outside, through an Adapter, into the model of
// DESIGN-0006 under a configured source.
//
// Document is boopd's own form of a decoded document: the decoders of
// internal/imports/decode embed the upstream libraries' types and return
// a Document, so no library type reaches the store (IMPL-0007 OQ7). The
// Importer stores each document unmodified in the object store, checks
// it against the source's Limits, decodes it, makes its text, URLs and
// purls safe (Sanitize), resolves its subject to a repository in the
// four steps of DESIGN-0008 § Resolving the subject (Resolve), and
// appends its events in one transaction: import.received, then either
// import.rejected, or sbom.stored, findings.synced, advisory.updated and
// import.applied. A document is applied whole or not at all.
//
// internal/imports/osv is the osv pull source, and
// internal/imports/importrun the scan worker's PullSource and
// CheckSourceStale activities, which ImportWorkflow runs per source on
// its import/<source> Schedule, and the mapping from boopd.hcl's source
// blocks that boopd-scan import also uses. boopd links none of these.
package imports

import (
	"time"

	"github.com/donaldgifford/boop/internal/findings"
)

// Format names of the documents the decoders read; each is also the
// name of the built-in adapter that decodes it.
const (
	FormatCycloneDX = "cyclonedx"
	FormatSPDX      = "spdx"
	FormatSARIF     = "sarif"
	FormatOSV       = "osv"
	FormatBoopd     = "boopd"
	// FormatDependabot is GitHub's Dependabot alerts, as the
	// github-dependabot pull source writes them.
	FormatDependabot = "github-dependabot"
)

// Document is one decoded document in boopd's terms.
type Document struct {
	// Format is the decoder's format, one of the Format constants.
	Format string
	// SubjectRepoID is the repository's GitHub numeric ID, when the
	// document gives it; it wins over a name (DESIGN-0008 § Resolving
	// the subject, step 2).
	SubjectRepoID int64
	// SubjectRepo is the repository as owner/name, when the document
	// names it so.
	SubjectRepo string
	// SubjectURL is the repository URL the document names, if any
	// (step 2).
	SubjectURL string
	// Generator and GeneratorVersion are the tool that wrote it, when the
	// document says.
	Generator        string
	GeneratorVersion string
	// GeneratedAt is when the tool wrote it, when the document says.
	GeneratedAt time.Time
	Components  []findings.Component
	Findings    []findings.Finding
	Advisories  []findings.Advisory
	// SBOMFormat is the SBOM format of a document that is an SBOM
	// (cyclonedx-json, spdx-json); empty for one that is not.
	SBOMFormat string
	// Full marks the document as its source's complete current view of
	// its subject (DESIGN-0008 § Full and partial results).
	Full bool
}
