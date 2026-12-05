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

// Package imports is boopd-scan's importer (DESIGN-0008). Document is
// boopd's own form of a decoded document: the decoders of
// internal/imports/decode embed the upstream libraries' types and return
// a Document, so no library type reaches the scanners or the store
// (IMPL-0007 OQ7). The adapters and the importer arrive with Phase 10.
package imports

import "github.com/donaldgifford/boop/internal/findings"

// Format names of the documents the decoders read.
const (
	FormatCycloneDX = "cyclonedx"
)

// Document is one decoded document in boopd's terms.
type Document struct {
	// Format is the decoder's format, one of the Format constants.
	Format string
	// SubjectURL is the repository URL the document names, if any
	// (DESIGN-0008 § Resolving the subject, step 2).
	SubjectURL string
	// Generator and GeneratorVersion are the tool that wrote it, when the
	// document says.
	Generator        string
	GeneratorVersion string
	Components       []findings.Component
	Findings         []findings.Finding
	Advisories       []findings.Advisory
	// Full marks the document as its source's complete current view of
	// its subject (DESIGN-0008 § Full and partial results).
	Full bool
}
