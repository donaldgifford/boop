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

// Package workflows holds boopd's Temporal workflow code (DESIGN-0001 §
// Workflows). Workflow code must be deterministic, so this package never
// imports the GitHub client, the Kubernetes client or the activities
// package; a depguard rule enforces that. Everything with side effects
// runs in the activities package, which workflows reach by the names
// below.
//
// The budget entity (installation.go), the priority and fairness
// presets and the name-only coupling are copied from repo-guardian
// internal/workflows at d1f20a0 (feat/impl-0028-controls-foundations)
// and changed so the budget is discovered from /rate_limit and tracks
// more than one resource (ADR-0008, DESIGN-0001 § InstallationWorkflow).
// CapacityWorkflow (capacity.go) is a second lease entity on the same
// lease book (leases.go): the cluster-wide runs.max_concurrent cap a
// RepoWorkflow takes after its installation lease (IMPL-0002).
// RepoWorkflow and DiscoveryWorkflow record runs and decisions to the
// event store through the RecordRun and RecordEvents activities, behind
// the store-record version gate and store.enabled (repo_record.go,
// IMPL-0005 Phase 5). A recording discovery pass also records each
// listed installation (installation.added or .suspended), so the store
// knows the owners without webhooks. The store is never imported here.
// On boopd-scan's queue the same DiscoveryWorkflow runs scan passes
// that signal ScanWorkflow (scan.go), one per repository, which keeps
// each scan installation that reaches it. It scans on the cadence at
// low priority, after settle for a push (no sooner than min_interval
// after the last scan) and at once for an operator's rescan; each scan
// takes the planned installation's budget lease and a capacity/scans
// lease (a CapacityWorkflow of kind LeaseScans), runs RunScan and
// RecordScan, and backs off on failure (IMPL-0007 Phase 6). A scan that
// stored an SBOM then matches it at once (MatchSBOMs). MatchWorkflow
// (match.go), on a match/<runner> Schedule, checks the runner's
// vulnerability database (CheckVulnDB) and matches every SBOM not yet
// matched at its version; a stale database records findings but
// resolves none (IMPL-0007 Phase 7). ImportWorkflow (import.go), on an
// import/<source> Schedule, pulls a pull source (PullSource) and then
// checks the source for stale findings (CheckSourceStale), the check
// running even when the pull failed (IMPL-0007 Phase 10); for a push
// source it first applies documents a lost signal left received
// (ApplyPendingImports). ImportPushWorkflow (import_push.go), one per
// push source, applies each document the push API records, in order,
// on the signal the API sends (ApplyImport; IMPL-0007 Phase 11).
// EffectWorkflow (effect.go), one execution signal-started by a run that
// changed proposed updates, a findings set and a new database, collects
// the purls not matched at the database (CollectPurls), matches them in
// a match Job (MatchPurls) and records each repository's update effects
// and finding buckets (RecordEffects; IMPL-0007 Phase 12).
// RepoWorkflow asks PlanRun for a security policy behind the
// security-policy version gate and carries the plan's RunPolicy to
// RunRenovate (IMPL-0007 Phase 15). AssessWorkflow (assess.go), one
// execution signal-started by ingest and the reconcile, computes pull
// requests' signals and outcomes (ComputeSignals) and records them
// (RecordAssessment; IMPL-0007 Phase 16); with a classifier it asks for
// the updates' classifications after each pass (ClassifyUpdate; Phase
// 17).
// With tracing on, each run, scan, assess or effect pass and pushed
// document is its own trace (unit.go, DESIGN-0014 § One trace per unit
// of work): startUnit numbers it from the workflow's UnitState and
// links the requests in its TraceLinks, which Event, Changed, Recheck
// and AssessRequest carry as TraceParent (IMPL-0009 Phase 2).
// The package moves to donaldgifford/x in Phase 0 (ADR-0007).
package workflows

import "strconv"

// Workflow type names. They are part of every running execution's
// identity, so renaming one strands the executions already started
// under the old name.
const (
	RepoWorkflowName         = "RepoWorkflow"
	InstallationWorkflowName = "InstallationWorkflow"
	DiscoveryWorkflowName    = "DiscoveryWorkflow"
	CapacityWorkflowName     = "CapacityWorkflow"
	// DeliveryAuditWorkflowName audits the App's webhook deliveries
	// (DESIGN-0003 § Delivery audit).
	DeliveryAuditWorkflowName = "DeliveryAuditWorkflow"
	// StoreMaintenanceWorkflowName applies the store's retention daily
	// (DESIGN-0004 § Retention).
	StoreMaintenanceWorkflowName = "StoreMaintenanceWorkflow"
	// ScanWorkflowName is the per-repository scan entity on boopd-scan's
	// queue (DESIGN-0007 § Components).
	ScanWorkflowName = "ScanWorkflow"
	// MatchWorkflowName re-matches stored SBOMs when the vulnerability
	// database changed, on boopd-scan's queue (DESIGN-0007 § Matching).
	MatchWorkflowName = "MatchWorkflow"
	// ImportWorkflowName pulls a source and checks it for stale
	// findings, on boopd-scan's queue (DESIGN-0008 § The three ways in).
	ImportWorkflowName = "ImportWorkflow"
	// ImportPushWorkflowName applies a push source's documents, one at a
	// time, as the push API signals them (IMPL-0007 Phase 11).
	ImportPushWorkflowName = "ImportPushWorkflow"
	// EffectWorkflowName computes update effects and buckets, on
	// boopd-scan's queue (DESIGN-0009 § Computing V).
	EffectWorkflowName = "EffectWorkflow"
	// ImageScanWorkflowName scans one platform image, on boopd-scan's
	// queue (DESIGN-0012 § The image Job).
	ImageScanWorkflowName = "ImageScanWorkflow"
	// AssessWorkflowName computes pull requests' signals and outcomes,
	// on boopd-scan's queue (DESIGN-0011 § Where it runs).
	AssessWorkflowName = "AssessWorkflow"
)

// Activity names (DESIGN-0001 § Topology and packages). The activities
// package registers under these names and workflows execute by them, so
// neither side imports the other.
const (
	ListInstallationsActivity    = "ListInstallations"
	DiscoverInstallationActivity = "DiscoverInstallation"
	CheckRepoActivity            = "CheckRepo"
	ReadRateLimitActivity        = "ReadRateLimit"
	AcquireBudgetActivity        = "AcquireBudget"
	AcquireCapacityActivity      = "AcquireCapacity"
	PlanRunActivity              = "PlanRun"
	RunRenovateActivity          = "RunRenovate"
	ListHookDeliveriesActivity   = "ListHookDeliveries"
	// ReconcilePullRequestsActivity syncs the store's bot PRs with
	// GitHub after each discovery pass (DESIGN-0004 OQ5).
	ReconcilePullRequestsActivity = "ReconcilePullRequests"
	// MaintainStoreActivity runs one retention rule.
	MaintainStoreActivity = "MaintainStore"
	// MaintainFindingsActivity runs one findings retention rule on the
	// boopd-scan queue (DESIGN-0006 § Retention).
	MaintainFindingsActivity = "MaintainFindings"
	// RecordRunActivity and RecordEventsActivity write to the event
	// store (DESIGN-0004 § Workflow and activity changes).
	RecordRunActivity    = "RecordRun"
	RecordEventsActivity = "RecordEvents"
)

// Scan activity names, registered by boopd-scan only (IMPL-0007 Phases
// 6 and 7).
const (
	// PlanScanActivity decides whether and how a ScanWorkflow scans: the
	// installation with the most budget left, the runners, the cadence.
	PlanScanActivity = "PlanScan"
	// RunScanActivity runs one scan Job: a contents:read token for one
	// repository, the tarball, the tree runners, the upload.
	RunScanActivity = "RunScan"
	// RecordScanActivity records a scan's outcome, SBOM and findings.
	RecordScanActivity = "RecordScan"
	// CheckVulnDBActivity updates the vulnerability database volume and
	// reports its build.
	CheckVulnDBActivity = "CheckVulnDB"
	// MatchSBOMsActivity runs a match Job over a batch of stored SBOMs.
	MatchSBOMsActivity = "MatchSBOMs"
	// PullSourceActivity pulls a pull source's documents newer than its
	// cursor and imports each (IMPL-0007 10.8).
	PullSourceActivity = "PullSource"
	// CheckSourceStaleActivity labels a source's findings stale, then
	// resolves them, after stale_after unseen (IMPL-0007 10.10).
	CheckSourceStaleActivity = "CheckSourceStale"
	// ApplyImportActivity decodes and applies one pushed document the
	// push API recorded as received (IMPL-0007 11.1).
	ApplyImportActivity = "ApplyImport"
	// ApplyPendingImportsActivity applies a push source's documents
	// still only received after a while: a signal the push API could
	// not send.
	ApplyPendingImportsActivity = "ApplyPendingImports"
	// CollectPurlsActivity writes the purls of proposed updates not yet
	// matched at the database to objects (IMPL-0007 12.4).
	CollectPurlsActivity = "CollectPurls"
	// MatchPurlsActivity matches purl objects in a match Job and caches
	// each purl's advisories.
	MatchPurlsActivity = "MatchPurls"
	// RecordEffectsActivity recomputes repositories' effects and buckets
	// and records the ones that changed.
	RecordEffectsActivity = "RecordEffects"
	// ResolveImagesActivity resolves the image updates' references to
	// platform digests and says which images to scan (DESIGN-0012).
	ResolveImagesActivity = "ResolveImages"
	// RunImageScanActivity runs one image Job.
	RunImageScanActivity = "RunImageScan"
	// RecordImageActivity records an image Job's outcome and SBOM.
	RecordImageActivity = "RecordImage"
	// MatchImagesActivity matches image SBOMs at the database in a match
	// Job.
	MatchImagesActivity = "MatchImages"
	// ComputeSignalsActivity computes a page of pull requests' signals
	// and outcomes from the store, with no network (DESIGN-0011 § Where
	// it runs).
	ComputeSignalsActivity = "ComputeSignals"
	// RecordAssessmentActivity appends them as update.assessed and
	// update.outcome.
	RecordAssessmentActivity = "RecordAssessment"
	// ClassifyUpdateActivity asks the classifiers for some updates'
	// classifications and records them (IMPL-0007 17.6). The name keeps
	// clear of internal/activities/classify.go, which classifies run
	// outcomes.
	ClassifyUpdateActivity = "ClassifyUpdate"
	// PushScoresActivity pushes the outcomes a pass made final to
	// Langfuse as scores on their classifications' traces (DESIGN-0014 §
	// Outcomes as scores; IMPL-0009 9.1).
	PushScoresActivity = "PushScores"
)

// Signal names accepted by RepoWorkflow (DESIGN-0001 § RepoWorkflow,
// DESIGN-0003 § RepoWorkflow: event and changed).
const (
	DiscoveredSignal = "discovered"
	RecheckSignal    = "recheck"
	// EventSignal asks for a run after the settle time (Event).
	EventSignal = "event"
	// ChangedSignal asks the workflow to CheckRepo, then refresh or
	// offboard (Changed).
	ChangedSignal = "changed"
	// RescanSignal asks a ScanWorkflow for a scan now, from the API's
	// rescan with its actor (IMPL-0007 6.9).
	RescanSignal = "rescan"
	// ImportReceivedSignal hands ImportPushWorkflow the ID of a document
	// the push API recorded (IMPL-0007 11.1).
	ImportReceivedSignal = "import-received"
	// EffectsSignal hands EffectWorkflow an EffectRequest (IMPL-0007
	// 12.5).
	EffectsSignal = "effects"
	// AssessSignal hands AssessWorkflow an AssessRequest (IMPL-0007
	// 16.6).
	AssessSignal = "assess"
)

// InstallationWorkflow's handlers: acquire is an Update, so the caller
// gets a synchronous grant or wait; report and suspend are Signals.
const (
	AcquireUpdate = "acquire"
	ReportSignal  = "report"
	SuspendSignal = "suspend"
)

// CapacitySignal sets CapacityWorkflow's cap; acquire and report are
// shared with InstallationWorkflow.
const CapacitySignal = "cap"

// StateQuery is the query every entity workflow answers for debugging
// in the Temporal UI: InstallationWorkflow with its BudgetState,
// RepoWorkflow with its RepoState.
const StateQuery = "state"

// Platform is the one platform boopd runs against (RFC-0001). It is the
// second segment of every entity workflow ID (ADR-0002).
const Platform = "github"

// RepoWorkflowID is repo/github/<repository id>: the per-repository
// lock. One RepoWorkflow per repository, kept across renames and
// transfers because GitHub's numeric id never changes.
func RepoWorkflowID(repoID int64) string {
	return "repo/" + Platform + "/" + strconv.FormatInt(repoID, 10)
}

// ScanWorkflowID is scan/github/<repository id>: one ScanWorkflow per
// repository, whichever scan Apps reach it (DESIGN-0007).
func ScanWorkflowID(repoID int64) string {
	return "scan/" + Platform + "/" + strconv.FormatInt(repoID, 10)
}

// InstallationWorkflowID is installation/github/<installation id>, the
// installation's rate budget.
func InstallationWorkflowID(installationID int64) string {
	return "installation/" + Platform + "/" + strconv.FormatInt(installationID, 10)
}

// CapacityWorkflowID is capacity/runs: the cluster-wide run cap.
const CapacityWorkflowID = "capacity/" + LeaseRuns

// ScanCapacityWorkflowID is capacity/scans: the cluster-wide scan cap
// (scans.max_concurrent), a second CapacityWorkflow on boopd-scan's
// queue (IMPL-0007 5.7).
const ScanCapacityWorkflowID = "capacity/" + LeaseScans

// The lease kinds a CapacityWorkflow caps.
const (
	// LeaseRuns are Renovate runs, capped by runs.max_concurrent.
	LeaseRuns = "runs"
	// LeaseScans are scan and image Jobs, capped by scans.max_concurrent.
	LeaseScans = "scans"
)

// CapacityID is the CapacityWorkflow ID of a lease kind; "" is runs.
func CapacityID(kind string) string {
	if kind == "" {
		kind = LeaseRuns
	}
	return "capacity/" + kind
}

// DiscoveryScheduleID is discovery/<app name>: one Temporal Schedule per
// configured GitHub App (DESIGN-0001 § DiscoveryWorkflow).
func DiscoveryScheduleID(app string) string {
	return "discovery/" + app
}

// TargetedDiscoveryID is discovery/<app>/installation/<id>: ingest's
// targeted pass for one installation, started with UseExisting so a
// burst of events for it shares one pass (DESIGN-0003).
func TargetedDiscoveryID(app string, installationID int64) string {
	return "discovery/" + app + "/installation/" + strconv.FormatInt(installationID, 10)
}

// DeliveryAuditScheduleID is delivery-audit/<app name>: one Schedule per
// App with a webhook block.
func DeliveryAuditScheduleID(app string) string {
	return "delivery-audit/" + app
}

// StoreMaintenanceScheduleID is the daily retention Schedule's ID; there
// is one per Temporal namespace.
const StoreMaintenanceScheduleID = "store-maintenance"

// MaintenanceRules are the store's retention rules, in the order
// StoreMaintenanceWorkflow runs them. The store's catalogue is the same
// (a test keeps them in step).
var MaintenanceRules = []string{"partitions", "delivery-payloads", "offboarded", "runs"}

// FindingsMaintenanceRules are the findings retention rules, which
// StoreMaintenanceWorkflow runs on ScanTaskQueue after MaintenanceRules
// when its input names that queue. The store's catalogue is the same.
var FindingsMaintenanceRules = []string{"findings-resolved", "scans", "sbom-objects", "scan-objects", "effects"}

// MatchScheduleID is match: the hourly Schedule that starts
// MatchWorkflow on boopd-scan's queue (IMPL-0007 7.4).
const MatchScheduleID = "match"

// MatchRunnerScheduleID is match/<runner>: a match runner's Schedule.
func MatchRunnerScheduleID(runner string) string { return MatchScheduleID + "/" + runner }

// ImportScheduleID is import/<source>: a source's Schedule, which
// starts ImportWorkflow on boopd-scan's queue.
func ImportScheduleID(source string) string { return "import/" + source }

// ImportPushWorkflowID is import/<source>/push: the push source's
// ImportPushWorkflow, which the push API signal-starts.
func ImportPushWorkflowID(source string) string { return "import/" + source + "/push" }

// EffectWorkflowID is effects: the one EffectWorkflow, which every
// request signal-starts.
const EffectWorkflowID = "effects"

// AssessWorkflowID is assess: the one AssessWorkflow, which every
// request signal-starts.
const AssessWorkflowID = "assess"

// ImageScanWorkflowID is image/<digest>: one platform image's scan, so
// two passes that ask for it at once share one Job.
func ImageScanWorkflowID(digest string) string { return "image/" + digest }

// ScanTaskQueue is boopd-scan's task queue (ADR-0010).
const ScanTaskQueue = "boopd-scan"

// DiscoveryWorkflowID is the workflow ID the Schedule's action starts.
// The server appends the fire time, giving ADR-0002's
// discovery/<platform>/<schedule time>.
func DiscoveryWorkflowID() string {
	return "discovery/" + Platform
}

// Metrics workflow code emits through the SDK's metrics handler
// (DESIGN-0001 § Observability); internal/observability defines the
// rest of the boopd set.
const (
	MetricBudgetLimit        = "boopd_budget_limit"
	MetricBudgetRemaining    = "boopd_budget_remaining"
	MetricBudgetAdmittedRuns = "boopd_budget_admitted_runs"
	MetricRateSpendPerRun    = "boopd_rate_spend_per_run"
	MetricDiscoveryMissed    = "boopd_discovery_missed"
	MetricReposStalled       = "boopd_repos_stalled"
	MetricReposIncomplete    = "boopd_repos_incomplete"
	// MetricReposScheduleStale counts repositories whose updates have
	// been held by a Renovate schedule for longer than
	// ScheduleStaleAfter, once per streak (IMPL-0010).
	MetricReposScheduleStale = "boopd_repos_schedule_stale"
	// MetricReposWriteFailed counts, from the second in a row, the runs
	// of a repository that wrote and then failed (IMPL-0011).
	MetricReposWriteFailed = "boopd_repos_write_failed"
	MetricCapacityLeases   = "boopd_capacity_leases"
	MetricCapacityLimit    = "boopd_capacity_limit"
	MetricCapacityDenied   = "boopd_capacity_denied_total"
	// MetricRepoEventRuns counts runs a webhook event scheduled, by the
	// event's reason (DESIGN-0003).
	MetricRepoEventRuns = "boopd_repo_event_runs_total"
	// MetricDeliveriesFailed counts webhook deliveries GitHub reports
	// failed, by app and event (the delivery audit).
	MetricDeliveriesFailed = "boopd_ingest_deliveries_failed_total"
	// MetricDeliveriesMissed counts deliveries GitHub sent with a 2xx
	// that ingest never recorded, by app and event. It needs the store;
	// without it the audit counts none.
	MetricDeliveriesMissed = "boopd_ingest_deliveries_missed_total"
)
