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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
)

// ErrNotBoopd is returned for a document that is not boopd's native
// format.
var ErrNotBoopd = errors.New("not a boopd document")

// BoopdVersion is the native format's version, its "boopd" field.
const BoopdVersion = 1

// BoopdFormat is a native document's format on its SBOM record, when it
// has components.
const BoopdFormat = "boopd-json"

// Boopd is boopd's native document (DESIGN-0008 § Formats): the records
// of findings.Result as their JSON, for scripts. It has no upstream
// library; its fields are boopd's own and an unknown one is refused.
type Boopd struct {
	// Boopd is the format version, BoopdVersion.
	Boopd int `json:"boopd"`
	// RepoID, Repo and RepoURL name the subject: a GitHub ID, owner/name
	// or a URL.
	RepoID      int64                `json:"repo_id,omitempty"`
	Repo        string               `json:"repo,omitempty"`
	RepoURL     string               `json:"repo_url,omitempty"`
	Generator   string               `json:"generator,omitempty"`
	GeneratedAt *time.Time           `json:"generated_at,omitempty"`
	Full        bool                 `json:"full,omitempty"`
	Components  []findings.Component `json:"components,omitempty"`
	Findings    []findings.Finding   `json:"findings,omitempty"`
	Advisories  []findings.Advisory  `json:"advisories,omitempty"`
}

// DecodeBoopd reads a native document strictly: unknown fields and any
// version but BoopdVersion are refused.
func DecodeBoopd(r io.Reader) (*Boopd, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var d Boopd
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotBoopd, err)
	}
	if d.Boopd != BoopdVersion {
		return nil, fmt.Errorf("%w: version %d, want %d", ErrNotBoopd, d.Boopd, BoopdVersion)
	}
	return &d, nil
}

// Document is the document's records as they are; the importer
// sanitizes them like any other.
func (d *Boopd) Document() *imports.Document {
	doc := &imports.Document{
		Format: imports.FormatBoopd, SubjectRepoID: d.RepoID, SubjectRepo: d.Repo, SubjectURL: d.RepoURL,
		Generator: d.Generator, Components: d.Components, Findings: d.Findings, Advisories: d.Advisories, Full: d.Full,
	}
	if d.GeneratedAt != nil {
		doc.GeneratedAt = d.GeneratedAt.UTC()
	}
	if len(d.Components) > 0 {
		doc.SBOMFormat = BoopdFormat
	}
	return doc
}
