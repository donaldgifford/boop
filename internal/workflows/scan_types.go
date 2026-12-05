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

package workflows

import "time"

// ScanDiscovered is the discovered signal a scan App's discovery pass
// sends a ScanWorkflow: the repository was listed by App's installation.
type ScanDiscovered struct {
	App            string
	InstallationID int64
	Slug           string
	DefaultBranch  string
}

// ScanInstallation is one installation, of one scan App, that reaches a
// repository. A repository several scan Apps reach keeps each; the scan
// takes its lease from the one with the most budget left (IMPL-0007
// OQ10).
type ScanInstallation struct {
	App            string
	InstallationID int64
	// LastSeen is when its discovery pass last listed the repository.
	LastSeen time.Time
}

// ScanState is ScanWorkflow's state, carried across ContinueAsNew.
type ScanState struct {
	Platform      string
	RepoID        int64
	Slug          string
	DefaultBranch string
	Installations []ScanInstallation
	// EventAt and EventReason are the newest event signal not yet
	// scanned for (a push to the default branch); zero when none is
	// waiting. Later events merge into it.
	EventAt     time.Time `json:",omitzero"`
	EventReason string    `json:",omitempty"`
	// Iterations counts signals handled since the last ContinueAsNew.
	Iterations int
}

// Reaches records that inst's discovery listed the repository at now,
// adding the installation or refreshing it.
func (s *ScanState) Reaches(d *ScanDiscovered, now time.Time) {
	if d.Slug != "" {
		s.Slug = d.Slug
	}
	if d.DefaultBranch != "" {
		s.DefaultBranch = d.DefaultBranch
	}
	for i := range s.Installations {
		in := &s.Installations[i]
		if in.App == d.App && in.InstallationID == d.InstallationID {
			in.LastSeen = now
			return
		}
	}
	s.Installations = append(s.Installations, ScanInstallation{App: d.App, InstallationID: d.InstallationID, LastSeen: now})
}

// Event records an event signal at now: the newest wins.
func (s *ScanState) Event(e *Event, now time.Time) {
	s.EventAt, s.EventReason = now, e.Reason
}

// PlanScanInput is PlanScan's input: the repository and the
// installations that reach it.
type PlanScanInput struct {
	RepoID        int64
	Installations []ScanInstallation
}

// ScanPlan is PlanScan's answer: the installation the scan takes its
// budget lease from and mints its token through.
type ScanPlan struct {
	App            string
	InstallationID int64
	// Remaining is that installation's core requests left when planned.
	Remaining int
}

// Scan outcomes, as scans.outcome records them (DESIGN-0007 § Failure
// handling).
const (
	ScanSucceeded = "Succeeded"
	// ScanPartial is a scan where some runner failed: the others' results
	// are kept, and nothing is resolved by the failed runner's absence.
	ScanPartial = "Partial"
	ScanFailed  = "Failed"
	// ScanSkipped is a scan that did not run, with a reason.
	ScanSkipped = "Skipped"
)

// Scan reasons.
const (
	ScanReasonTooLarge = "too-large"
	ScanReasonDeadline = "deadline"
	ScanReasonFetch    = "fetch-failed"
	ScanReasonUpload   = "upload-failed"
	ScanReasonRunner   = "runner-failed"
)

// RunScanInput is RunScan's input: one scan of a repository's default
// branch through one installation.
type RunScanInput struct {
	// ScanID names the scan; each runner's scan row is ScanID-<runner>.
	ScanID         string
	App            string
	InstallationID int64
	RepoID         int64
	Slug           string
	DefaultBranch  string
	// Attempt numbers the Job, scan-<repo id>-<attempt>.
	Attempt int
}

// ScanObject is one runner output the scan Job stored.
type ScanObject struct {
	Runner string
	Key    string
	SHA256 string
	Size   int64
}

// ScanRunResult is RunScan's answer.
type ScanRunResult struct {
	ScanID    string
	CommitSHA string
	Outcome   string
	Reason    string `json:",omitempty"`
	StartedAt time.Time
	// FinishedAt is when the Job ended.
	FinishedAt time.Time
	// Runners are the tree runners the scan ran, in order; Exits their
	// codes (-1 for one that never ran).
	Runners []string
	Exits   map[string]int
	Objects []ScanObject
	// TarballBytes is the fetched tarball's size, when known.
	TarballBytes int64 `json:",omitempty"`
}

// RecordScanInput is RecordScan's input.
type RecordScanInput struct {
	InstallationID int64
	RepoID         int64
	Result         ScanRunResult
	// CauseKey is the key of the event that asked for the scan, if any.
	CauseKey string `json:",omitempty"`
}

// RecordScanResult is what RecordScan recorded.
type RecordScanResult struct {
	Components int
	Findings   int
}
