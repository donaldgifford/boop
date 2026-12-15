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
	// NextDue is the cadence's next scan; zero until the first plan.
	NextDue time.Time `json:",omitzero"`
	// EventDue and EventReason are the scan a pending event asks for (a
	// push to the default branch), settled and no sooner than
	// min_interval after the last scan; zero when none is waiting. A
	// later event never moves it later.
	EventDue    time.Time `json:",omitzero"`
	EventReason string    `json:",omitempty"`
	// Rescan is an operator's pending rescan, run at once at normal
	// priority; nil when none.
	Rescan *Recheck `json:",omitempty"`
	// LastScan is the last scan's summary; nil before the first.
	LastScan *ScanSummary `json:",omitempty"`
	// Scans numbers the scans, across ContinueAsNew: the Job name's
	// attempt.
	Scans int `json:",omitempty"`
	// Failures counts scans in a row that ended in an activity error,
	// for the backoff.
	Failures int `json:",omitempty"`
	// Iterations counts signals and scans since the last ContinueAsNew.
	Iterations int
	// Unit numbers the scans' traces (IMPL-0009 2.5).
	Unit UnitState `json:",omitzero"`
}

// ScanSummary is the last scan.
type ScanSummary struct {
	ScanID     string
	CommitSHA  string
	Outcome    string
	Reason     string `json:",omitempty"`
	StartedAt  time.Time
	FinishedAt time.Time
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

// Event schedules the scan an event signal at now asks for: settle
// after now, and no sooner than minInterval after the last scan's
// start. A pending event keeps the earlier due time, so an event only
// ever brings a scan forward.
func (s *ScanState) Event(e *Event, now time.Time, settle, minInterval time.Duration) {
	due := now.Add(settle)
	if s.LastScan != nil {
		if floor := s.LastScan.StartedAt.Add(minInterval); floor.After(due) {
			due = floor
		}
	}
	if s.EventDue.IsZero() || due.Before(s.EventDue) {
		s.EventDue, s.EventReason = due, e.Reason
	}
}

// due is when the next scan is due, at what priority and why: a
// pending rescan at once, else an event's scan when it is due no later
// than the cadence's.
func (s *ScanState) due(now time.Time) (time.Time, Priority, string) {
	switch {
	case s.Rescan != nil:
		return now, PriorityNormal, ScanReasonRescan
	case !s.EventDue.IsZero() && (s.NextDue.IsZero() || !s.EventDue.After(s.NextDue)):
		return s.EventDue, PriorityLow, s.EventReason
	}
	return s.NextDue, PriorityLow, ScanReasonCadence
}

// ErrTypeNoScanInstallation is PlanScan's non-retryable error type when
// none of the installations it was given belongs to a configured scan
// App.
const ErrTypeNoScanInstallation = "NoScanInstallation"

// PlanScanInput is PlanScan's input: the repository and the
// installations that reach it.
type PlanScanInput struct {
	RepoID        int64
	Installations []ScanInstallation
}

// ScanPlan is PlanScan's answer: the installation the scan takes its
// budget lease from and mints its token through, and the scans block's
// timings, since config never travels in a payload. With no
// installation in the input the installation is zero and only the
// timings are set.
type ScanPlan struct {
	App            string
	InstallationID int64
	// Remaining is that installation's core requests left when planned.
	Remaining int
	// Settle and MinInterval debounce push events; Cadence is the
	// longest a repository goes unscanned.
	Settle, MinInterval, Cadence time.Duration
	// Record is set when the scan is recorded to the store.
	Record bool
	// MatchRunners are the configured match runners: a scan that stores
	// an SBOM has each match it at once (DESIGN-0007 OQ8).
	MatchRunners []string `json:",omitempty"`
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

// Why a scan ran, besides an event's reason.
const (
	ScanReasonCadence = "cadence"
	ScanReasonRescan  = "rescan"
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

// CheckVulnDBInput is CheckVulnDB's input: the match runner whose
// database to update, and the pass, which names the Job.
type CheckVulnDBInput struct {
	Runner string
	Pass   string
}

// VulnDB is a match runner's database after CheckVulnDB.
type VulnDB struct {
	Runner string
	// Built is the database's build time; its RFC 3339 form is the
	// db_version each match records.
	Built  time.Time
	Schema string
	// Stale is set when the database is older than the runner's max_age
	// or the runner calls it invalid: a match against it never resolves
	// a finding (DESIGN-0007 § Failure handling).
	Stale bool
	// UpdateFailed is set when the update failed and Built is the
	// database already on the volume; it is then Stale too.
	UpdateFailed bool `json:",omitempty"`
}

// MatchSBOMsInput is MatchSBOMs' input.
type MatchSBOMsInput struct {
	Runner string
	// Pass names the match Jobs and scan rows of this pass.
	Pass string
	// RepoID limits the pass to one repository's SBOM; 0 is all.
	RepoID int64
	// DB is CheckVulnDB's answer; nil matches against the database the
	// last recorded match used, judged stale by its age.
	DB *VulnDB `json:",omitempty"`
	// CauseKey is carried into the scan rows.
	CauseKey string `json:",omitempty"`
}

// MatchResult is MatchSBOMs' answer.
type MatchResult struct {
	// Pending is how many SBOMs needed a match; 0 skips the pass.
	Pending  int
	Matched  int
	Failed   int
	Findings int
	// DBVersion is the database matched against; Stale as VulnDB's.
	DBVersion string
	Stale     bool
}

// MatchWorkflowInput is MatchWorkflow's input: the match runner.
type MatchWorkflowInput struct {
	Runner string
}

// Version is the database's db_version.
func (v *VulnDB) Version() string { return v.Built.UTC().Format(time.RFC3339) }

// ImportWorkflowInput is ImportWorkflow's input: the source, and whether
// it pulls (mode pull) or is pushed to (mode push), whose documents a
// lost signal left received are applied before the stale check.
type ImportWorkflowInput struct {
	Source string
	Pull   bool
	Push   bool `json:",omitempty"`
}

// PullSourceInput is PullSource's input: the source and the pass's time,
// the received time of every document it imports.
type PullSourceInput struct {
	Source string
	At     time.Time
}

// PullSourceResult is what a pull imported.
type PullSourceResult struct {
	Documents int
	Applied   int
	Rejected  int
	// Cursor is the source's cursor after the pull.
	Cursor string
}

// CheckSourceStaleInput is CheckSourceStale's input: the source and the
// time it is checked at.
type CheckSourceStaleInput struct {
	Source string
	At     time.Time
}

// SourceStaleResult is a stale check's answer: the open findings past
// stale_after, and whether a source.stale event was recorded.
type SourceStaleResult struct {
	Due      int
	Recorded bool
}

// ImportResult is ImportWorkflow's answer: the pull, nil when the source
// does not pull, and the stale check.
type ImportResult struct {
	Pull *PullSourceResult
	// Pending is the push source's sweep; nil for a source that is not
	// pushed to.
	Pending *ApplyPendingResult `json:",omitempty"`
	Stale   SourceStaleResult
}

// ImportPushInput is ImportPushWorkflow's input: the source, and the
// import IDs a ContinueAsNew carried over.
type ImportPushInput struct {
	Source  string
	Pending []string `json:",omitempty"`
	// Unit numbers the documents' traces (IMPL-0009 2.5).
	Unit UnitState `json:",omitzero"`
}

// ApplyImportInput is ApplyImport's input: the source and the import
// the push API recorded.
type ApplyImportInput struct {
	Source string
	ID     string
}

// ApplyImportResult is what ApplyImport did: the outcome, applied or
// rejected, and whether an earlier apply had already decided it.
type ApplyImportResult struct {
	Outcome string
	Already bool
}

// ApplyPendingInput is ApplyPendingImports' input: the source, and the
// time before which a document still only received is applied.
type ApplyPendingInput struct {
	Source string
	Before time.Time
}

// ApplyPendingResult is what a sweep applied and rejected.
type ApplyPendingResult struct {
	Applied  int
	Rejected int
}
