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

package store

import "time"

// The payloads of the imports kinds (DESIGN-0008 § Data Model). An
// import's own records travel in sbom.stored, findings.synced and
// advisory.updated, caused by its import.applied.

// Import outcomes, imports.outcome.
const (
	ImportReceivedOutcome = "received"
	ImportAppliedOutcome  = "applied"
	ImportRejectedOutcome = "rejected"
)

// ImportReceived is import.received: a source's document arrived and is
// stored, unmodified, as ObjectKey.
type ImportReceived struct {
	V      int    `json:"v"`
	ID     string `json:"id"`
	Source string `json:"source"`
	Mode   string `json:"mode,omitempty"`
	Format string `json:"format,omitempty"`
	// ObjectKey is empty for a document refused before it was stored.
	ObjectKey  string    `json:"object_key,omitempty"`
	SHA256     string    `json:"sha256,omitempty"`
	Size       int64     `json:"size,omitempty"`
	ReceivedAt time.Time `json:"received_at"`
	// The push API's (IMPL-0007 Phase 11): Repo is the subject the
	// caller named, owner/name or an ID; Owners are the owners the
	// caller's token may write for, which the apply holds the resolved
	// subject to; Writer names the token, its issuer and subject.
	Repo   string   `json:"repo,omitempty"`
	Owners []string `json:"owners,omitempty"`
	Writer string   `json:"writer,omitempty"`
}

// ImportApplied is import.applied: the document was decoded and applied
// whole. The sbom.stored, findings.synced and advisory.updated it caused
// carry its key as their cause_key.
type ImportApplied struct {
	V       int    `json:"v"`
	ID      string `json:"id"`
	Source  string `json:"source"`
	Adapter string `json:"adapter,omitempty"`
	Mode    string `json:"mode,omitempty"`
	// RepoID is the resolved subject; 0 for none.
	RepoID int64 `json:"repo_id,omitempty"`
	// Subject is how the document named its subject; Unmatched is set
	// when boopd does not know it.
	Subject    string `json:"subject,omitempty"`
	Unmatched  bool   `json:"unmatched,omitempty"`
	Components int    `json:"components"`
	Findings   int    `json:"findings"`
	Advisories int    `json:"advisories"`
	Full       bool   `json:"full"`
	// Cursor is the pull adapter's cursor after the document.
	Cursor    string    `json:"cursor,omitempty"`
	AppliedAt time.Time `json:"applied_at"`
}

// ImportRejected is import.rejected: the document was refused, and
// nothing of it applied.
type ImportRejected struct {
	V          int       `json:"v"`
	ID         string    `json:"id"`
	Source     string    `json:"source"`
	Adapter    string    `json:"adapter,omitempty"`
	Mode       string    `json:"mode,omitempty"`
	Reason     string    `json:"reason"`
	RejectedAt time.Time `json:"rejected_at"`
}

// SourceStale is source.stale: a check of a source's stale_after at At.
// Its apply resolves, with reason stale, the open findings an earlier
// check labelled and nothing has seen within StaleAfter, labels the
// ones newly past it, and marks the source stale when its newest
// applied import is older than StaleAfter (IMPL-0007 10.10).
type SourceStale struct {
	V          int           `json:"v"`
	Source     string        `json:"source"`
	At         time.Time     `json:"at"`
	StaleAfter time.Duration `json:"stale_after"`
	// Labelled and Resolved are what the check expected to change, for
	// the timeline; the apply recomputes them.
	Labelled int `json:"labelled,omitempty"`
	Resolved int `json:"resolved,omitempty"`
}

// The idempotency keys of the imports kinds.

// ImportReceivedKey is the key of an import's import.received.
func ImportReceivedKey(id string) string { return "import:" + id + ":received" }

// ImportAppliedKey is the key of an import's import.applied.
func ImportAppliedKey(id string) string { return "import:" + id + ":applied" }

// ImportRejectedKey is the key of an import's import.rejected.
func ImportRejectedKey(id string) string { return "import:" + id + ":rejected" }

// SourceStaleKey is the key of a source's stale check at at.
func SourceStaleKey(source string, at time.Time) string {
	return "source:" + source + ":stale:" + at.UTC().Format(time.RFC3339Nano)
}

// Version implements Data.
func (d *ImportReceived) Version() int { return d.V }

// Version implements Data.
func (d *ImportApplied) Version() int { return d.V }

// Version implements Data.
func (d *ImportRejected) Version() int { return d.V }

// Version implements Data.
func (d *SourceStale) Version() int { return d.V }
