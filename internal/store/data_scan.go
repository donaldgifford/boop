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

import (
	"fmt"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
)

// The payloads of the findings kinds (DESIGN-0006 § Events). They carry
// the records of internal/findings as they are.

// Scan is scan.started and scan.finished: one scanner execution or
// import.
type Scan struct {
	V int `json:"v"`
	findings.Scan
}

// SBOMStored is sbom.stored: an SBOM object was written, and Components
// is the repository's component set from it, replacing the source's.
type SBOMStored struct {
	V          int                  `json:"v"`
	SBOM       findings.SBOM        `json:"sbom"`
	Components []findings.Component `json:"components,omitempty"`
}

// FindingsSynced is findings.synced: one source's findings for one
// repository, as a full or a partial set.
type FindingsSynced struct {
	V      int    `json:"v"`
	ScanID string `json:"scan_id"`
	Source string `json:"source"`
	// ObservedAt is when the source saw the set; an older set than one
	// already applied is ignored.
	ObservedAt time.Time `json:"observed_at"`
	// Full resolves every open finding of the source the set omits.
	Full     bool               `json:"full"`
	Findings []findings.Finding `json:"findings,omitempty"`
	// ObjectKey, set instead of Findings for a set over
	// MaxInlineFindings, names the object holding the set as a JSON
	// array; SHA256 is that object's (DESIGN-0006 OQ7).
	ObjectKey string `json:"object_key,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	// Count is the set's size, inline or not.
	Count int `json:"count,omitempty"`

	// loaded is the set read from ObjectKey before the apply; it is
	// never stored in the event.
	loaded []findings.Finding
}

// MaxInlineFindings is the most findings a findings.synced event
// carries in its data; a larger set goes to the object store. It is
// workflows.MaxDependencies, the cap RunResult.Dependencies uses.
const MaxInlineFindings = 2000

// set returns the findings to apply: inline, or loaded from the object.
func (d *FindingsSynced) set() []findings.Finding {
	if d.ObjectKey != "" {
		return d.loaded
	}

	return d.Findings
}

// AdvisoryUpdated is advisory.updated: what one source says about a
// batch of advisories.
type AdvisoryUpdated struct {
	V          int                 `json:"v"`
	Source     string              `json:"source"`
	ObservedAt time.Time           `json:"observed_at"`
	Advisories []findings.Advisory `json:"advisories"`
	// FillOnly is an imported source's report: it adds aliases and URLs,
	// raises the severity and CVSS, and fills what is unknown, but
	// changes nothing another source already said (DESIGN-0008 § Trust).
	FillOnly bool `json:"fill_only,omitempty"`
}

// The idempotency keys of the findings kinds.

// ScanStartedKey is the key of scan.started for a scan.
func ScanStartedKey(scanID string) string { return "scan:" + scanID + ":started" }

// ScanFinishedKey is the key of scan.finished for a scan.
func ScanFinishedKey(scanID string) string { return "scan:" + scanID + ":finished" }

// SBOMStoredKey is the key of sbom.stored: one per repository, source
// and SBOM content.
func SBOMStoredKey(repoID int64, source, sha256 string) string {
	return fmt.Sprintf("sbom:%d:%s:%s", repoID, source, sha256)
}

// FindingsSyncedKey is the key of findings.synced: one per repository,
// source and scan.
func FindingsSyncedKey(repoID int64, source, scanID string) string {
	return fmt.Sprintf("findings:%d:%s:%s", repoID, source, scanID)
}

// AdvisoryUpdatedKey is the key of advisory.updated: one per source and
// scan that reported the batch.
func AdvisoryUpdatedKey(source, scanID string) string {
	return "advisories:" + source + ":" + scanID
}

// Version implements Data.
func (d *Scan) Version() int { return d.V }

// Version implements Data.
func (d *SBOMStored) Version() int { return d.V }

// Version implements Data.
func (d *FindingsSynced) Version() int { return d.V }

// Version implements Data.
func (d *AdvisoryUpdated) Version() int { return d.V }
