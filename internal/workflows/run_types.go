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

// Activity error types (temporal.ApplicationError.Type()) RunRenovate
// returns, so the workflow can tell its failure rows apart
// (DESIGN-0001 § RunRenovate activity, Classification).
const (
	// ErrTypePending: the pod was not Running within the pending
	// timeout; the Job was deleted. Release the lease and back off.
	ErrTypePending = "pending"
	// ErrTypeRateLimited: Renovate hit a rate limit. Details carry a
	// RateLimited with the retryAt for the installation.
	ErrTypeRateLimited = "rate-limited"
	// ErrTypeInfrastructure: everything else that is not the
	// repository's fault (token mint, API server, a run that ended
	// without a result).
	ErrTypeInfrastructure = "infrastructure"
	// ErrTypeTokenPermissions: GitHub refused the sandboxed run's token
	// permissions; the App lacks one. Non-retryable: the config or the
	// App's settings must change (IMPL-0006 task 6.4).
	ErrTypeTokenPermissions = "token-permissions"
	// ErrTypeNeedsSandbox: a sandboxed run had no sandbox to run in (no
	// sandbox block, no RuntimeClass, or a pod the sandbox could not
	// start). Non-retryable: the repository waits for its next cadence
	// or a recheck (IMPL-0006 Phase 8).
	ErrTypeNeedsSandbox = "needs-sandbox"
)

// ErrTypeGitHubRateLimited is the type of a GitHub rate limit returned
// by the discovery activities (ListInstallations, DiscoverInstallation)
// when GitHub named a wait. The error's NextRetryDelay is that wait, so
// Temporal's next attempt honours it instead of the retry policy's
// backoff (#16). It carries no details.
const ErrTypeGitHubRateLimited = "github-rate-limited"

// RateLimited is the details of an ErrTypeRateLimited error.
type RateLimited struct {
	RetryAt time.Time
}

// Outcome is a run's classification.
type Outcome string

// Outcomes (DESIGN-0001 § RunRenovate activity, Classification).
const (
	OutcomeSucceeded Outcome = "Succeeded"
	OutcomeSkipped   Outcome = "Skipped"
	OutcomeFailed    Outcome = "Failed"
	OutcomeTimedOut  Outcome = "TimedOut"
)

// RunInput is the RunRenovate activity input.
type RunInput struct {
	RepoID         int64
	Slug           string
	DefaultBranch  string
	InstallationID int64
	Endpoint       string // unset for api.github.com
	Profile        string // resolved by the workflow
	LeaseID        string
	Attempt        int    // part of the Job name
	DryRun         string // "" or "full"
	// FloorManagers and WouldSandbox are the plan's floor evidence, for
	// the run's log: the floor managers the tree listing found, and
	// whether report mode ran a repository the floor would sandbox.
	FloorManagers []string
	WouldSandbox  bool
	// PackageRules are the plan's generated rules (IMPL-0007 13.3), sent
	// in the run's global config. Histories from before them decode none.
	PackageRules []PackageRule `json:",omitempty"`
	// Policy is the plan's security-policy options (IMPL-0007 15.4); nil
	// with no acting policy and in histories from before it.
	Policy *RunPolicy `json:",omitempty"`
}

// PackageRule is one Renovate package rule boopd generates from a
// proposed update's effects (DESIGN-0009 § Surfaces on GitHub): matchers
// that pin it to the one update (INV-0007), and the labels and note it
// adds. The JSON names are Renovate's.
type PackageRule struct {
	MatchPackageNames   []string `json:"matchPackageNames,omitempty"`
	MatchFileNames      []string `json:"matchFileNames,omitempty"`
	MatchCurrentVersion string   `json:"matchCurrentVersion,omitempty"`
	MatchCurrentValue   string   `json:"matchCurrentValue,omitempty"`
	MatchNewValue       string   `json:"matchNewValue,omitempty"`
	MatchUpdateTypes    []string `json:"matchUpdateTypes,omitempty"`
	AddLabels           []string `json:"addLabels,omitempty"`
	PRBodyNotes         []string `json:"prBodyNotes,omitempty"`
	// DependencyDashboardApproval false releases the update from the
	// policy's gate, and PRPriority orders it by tier (DESIGN-0010 §
	// Telling Renovate). Annotation rules set neither.
	DependencyDashboardApproval *bool `json:"dependencyDashboardApproval,omitempty"`
	PRPriority                  *int  `json:"prPriority,omitempty"`
}

// RunPolicy is the security policy's decision for one run (DESIGN-0010):
// the options it adds to the run's config. The release set's rules
// travel in PackageRules with the annotation rules; Released names the
// branches they release, for the history.
type RunPolicy struct {
	// Name is the policy; Mode the mode the run runs under, after a
	// fallback (annotate) or a repository that sets approval itself
	// (prioritize).
	Name string
	Mode string
	// FallbackReason and NotEnforced say why Mode is not the policy's.
	FallbackReason string `json:",omitempty"`
	NotEnforced    string `json:",omitempty"`
	// Gate sends dependencyDashboardApproval: true in the run's global
	// config.
	Gate bool `json:",omitempty"`
	// PRConcurrentLimit, when positive, is forced: slots plus overflow.
	PRConcurrentLimit int `json:",omitempty"`
	// DisableAlerts forces vulnerabilityAlerts and
	// osvVulnerabilityAlerts off (renovate_alerts = "disable").
	DisableAlerts bool `json:",omitempty"`
	// Released are the branches the run's rules release or prioritize.
	Released []string `json:",omitempty"`
}

// RunResult is the RunRenovate activity result.
type RunResult struct {
	Outcome          Outcome
	RepositoryResult string        // Renovate's result, e.g. "done", "disabled-no-config"
	ExitCode         int           // from the container's terminated state
	Duration         time.Duration // pod Running to container exit
	PodStart         time.Duration // Job creation to pod Running
	RenovateVersion  string
	Managers         []string      // keys of the report's packageFiles
	Tuples           []UpdateTuple // from the report
	Problems         []Problem     // repository-level problems from the report
	// Dependencies is the report's packageFiles[].deps[], at most
	// MaxDependencies; DependenciesTruncated says more were dropped
	// (IMPL-0005 OQ5).
	Dependencies          []Dependency
	DependenciesTruncated bool
	Progress              Progress // this attempt only
	ReportMissing         bool     // tuples rebuilt from branch and PR events
	RateBefore            *Readings
	RateAfter             *Readings
	// Sandbox is the RuntimeClass a sandboxed run ran under; "" for an
	// ordinary run.
	Sandbox string
	// UnsafeExecutions are the allowedUnsafeExecutions a sandboxed run
	// was granted.
	UnsafeExecutions []string
	// HostError is the request Renovate gave up on, when its log named
	// one: what an external-host-error result failed on (IMPL-0011).
	HostError *HostError `json:",omitempty"`
}

// HostError is one failed request to an external host: its method,
// host, path and error code, and nothing that could hold a credential.
type HostError struct {
	Method string
	Host   string
	Path   string
	Code   string
}

// String is "PATCH api.github.com/repos/o/r/pulls/7 (ECONNRESET)".
func (e *HostError) String() string {
	s := e.Host + e.Path
	if e.Method != "" {
		s = e.Method + " " + s
	}
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	return s
}

// UpdateTuple is one row per upgrade in the report's
// branches[].upgrades[], with Manager recovered from packageFiles.
type UpdateTuple struct {
	BranchName     string
	BranchResult   string
	PRNumber       int
	Manager        string
	Datasource     string
	DepName        string
	PackageName    string
	PackageFile    string
	UpdateType     string
	CurrentVersion string
	NewVersion     string
	// CurrentValue and NewValue are the report's currentValue and
	// newValue; histories from before them decode them empty.
	CurrentValue string `json:",omitempty"`
	NewValue     string `json:",omitempty"`
	// CurrentDigest and NewDigest are the report's image digests, where
	// the file pins one or the result will be (INV-0006).
	CurrentDigest string `json:",omitempty"`
	NewDigest     string `json:",omitempty"`
}

// MaxDependencies caps RunResult.Dependencies, which lives in workflow
// history (IMPL-0005 OQ5).
const MaxDependencies = 2000

// Dependency is one dependency the report found.
type Dependency struct {
	Manager        string
	PackageFile    string
	DepName        string
	PackageName    string
	Datasource     string
	CurrentValue   string
	CurrentVersion string
	DepType        string
	SkipReason     string
}

// Problem is a repository-level problem from the report.
type Problem struct {
	Level   int // bunyan level: 40 warn, 50 error
	Message string
}

// Progress counts what one attempt changed.
type Progress struct {
	BranchesChanged int
	PRsChanged      int
}

// Discovered is the discovered signal DiscoverInstallation sends with
// SignalWithStart to repo/github/<id>.
type Discovered struct {
	Slug              string
	DefaultBranch     string
	InstallationID    int64
	DiscoveryInterval time.Duration
	Extends           []string
	// Record is set when the store is on. An execution that predates
	// the store-record gate continues as new on it, so the new execution
	// records (an upgrade adopts running workflows; signals in older
	// histories lack it, so replay is unchanged).
	Record bool
	// OwnApproval is where the probed config sets
	// dependencyDashboardApproval; "" for nowhere.
	OwnApproval string `json:",omitempty"`
}

// Event is the event signal: something on GitHub wants a run
// (DESIGN-0003 § RepoWorkflow: event and changed). It never runs at once:
// it schedules a run after the settle time, and later events merge into
// that schedule.
type Event struct {
	// Reason is why, one of the EventReason values.
	Reason string
	// Priority is PriorityHigh for a person's checkbox click, which skips
	// min_interval; PriorityNormal otherwise. Zero means normal.
	Priority Priority
	// DeliveryID is the X-GitHub-Delivery that caused it, for the
	// decision log.
	DeliveryID string
	// TraceParent is the sending request's W3C traceparent, which the
	// run links; empty with tracing off.
	TraceParent string `json:",omitempty"`
}

// Event reasons ingest sends.
const (
	EventReasonDashboard  = "dashboard"
	EventReasonPRCheckbox = "pr-checkbox"
	EventReasonPRClosed   = "pr-closed"
	EventReasonChanged    = "changed"
	// EventReasonEffects is a new critical or known-exploited fix among
	// a repository's update effects, sent by boopd-scan at PriorityHigh
	// so the annotation lands sooner (IMPL-0007 13.5).
	EventReasonEffects = "effects"
	// EventReasonPush is a push to the default branch, sent to a
	// ScanWorkflow by a scan App's ingest route (IMPL-0007 5.9).
	EventReasonPush = "push"
)

// Changed is the changed signal: the repository itself may have changed
// (config, slug, branch, lifecycle). The workflow runs CheckRepo first;
// ingest also starts a workflow with it (SignalWithStart) for a push
// that adds a config file.
type Changed struct {
	// Reason is why, one of the ChangedReason values.
	Reason string
	// Slug, DefaultBranch and InstallationID are the payload's; zero
	// values leave the state's.
	Slug           string
	DefaultBranch  string
	InstallationID int64
	// DeliveryID is the X-GitHub-Delivery that caused it.
	DeliveryID string
	// TraceParent is the sending request's W3C traceparent, which the
	// run links; empty with tracing off.
	TraceParent string `json:",omitempty"`
}

// Changed reasons ingest sends.
const (
	ChangedReasonConfig              = "config"
	ChangedReasonRepository          = "repository"
	ChangedReasonRemoved             = "removed"
	ChangedReasonInstallationDeleted = "installation-deleted"
)

// RunSummary is the last run as RepoWorkflow keeps it.
type RunSummary struct {
	Outcome          Outcome
	RepositoryResult string
	// StartedAt is the run's start, which min_interval is measured from;
	// zero in state from before webhooks.
	StartedAt  time.Time
	FinishedAt time.Time
	Progress   Progress
}

// RepoState is RepoWorkflow's input and its ContinueAsNew state
// (DESIGN-0001 § RepoWorkflow).
type RepoState struct {
	Platform          string
	RepoID            int64
	Slug              string
	DefaultBranch     string
	InstallationID    int64
	DiscoveryInterval time.Duration
	Extends           []string
	Managers          []string
	Profile           string
	LastSeen          time.Time
	LastRun           *RunSummary
	NextDue           time.Time
	StallCount        int
	ConsecutiveReruns int
	Iterations        int
	// HeldSince is the start of the first run, in the current streak of
	// successful runs, whose report had an update held by a Renovate
	// schedule; zero when the last such run held nothing. While set,
	// the next run is due after the schedule cadence (IMPL-0010).
	HeldSince time.Time `json:",omitzero"`
	// HeldStale is set once HeldSince is older than ScheduleStaleAfter,
	// so the stale signal fires once per streak.
	HeldStale bool `json:",omitempty"`
	// WriteFailures counts the runs in a row that changed a branch or a
	// pull request and then ended in an infrastructure error; a
	// Succeeded run clears it (IMPL-0011).
	WriteFailures int `json:",omitempty"`
	// EventDue is when a pending webhook event's run is due; zero when
	// none is pending. The run happens at min(NextDue, EventDue).
	EventDue time.Time
	// EventPriority is the highest priority among the pending events.
	EventPriority Priority
	// EventReason is the reason of the event EventDue came from.
	EventReason string
	// RecordSeq numbers this repository's recorded decisions; with the
	// run id it makes each event's key (IMPL-0005 5.4).
	RecordSeq int
	// Recorded is set once the store has this repository's onboarding,
	// so an execution adopted after an upgrade records it only once.
	Recorded bool
	// CauseKey is the key of the last run-scheduled or recheck event, the
	// cause of the next run.
	CauseKey string
	// OwnApproval is where the repository's config sets
	// dependencyDashboardApproval, from discovery's probe or CheckRepo.
	OwnApproval string `json:",omitempty"`
	// Unit numbers the runs, each its own trace (IMPL-0009 2.5).
	Unit UnitState `json:",omitzero"`
	// Links are the requests the next run links (IMPL-0009 2.6).
	Links TraceLinks `json:",omitzero"`
}

// RepoView is RepoWorkflow's state Query answer: the state plus what the
// workflow is doing now, for the API's live view (DESIGN-0004
// § Repository).
type RepoView struct {
	RepoState
	// Phase is the current phase (the Phase values), or PhaseWaitingBudget
	// while an acquire waits on the installation's budget.
	Phase string
	// RunningSince is the running attempt's start; zero unless running.
	RunningSince time.Time
	// BudgetWaitUntil is when the budget wait ends; zero unless waiting.
	BudgetWaitUntil time.Time
}

// ListInstallationsInput is the ListInstallations activity input.
type ListInstallationsInput struct {
	App string
}

// InstallationInfo is one installation ListInstallations returns.
type InstallationInfo struct {
	ID        int64
	Account   string
	Suspended bool
}

// DiscoverInput is the DiscoverInstallation activity input.
type DiscoverInput struct {
	App            string
	InstallationID int64
	// Scan is a pass for an App of role scan: no config probe, and each
	// repository the onboarding rules keep is signalled to its
	// ScanWorkflow instead of a RepoWorkflow (DESIGN-0007 § The scan App).
	Scan bool `json:",omitempty"`
}

// DiscoverProgress is DiscoverInstallation's heartbeat; a retry resumes
// after Page.
type DiscoverProgress struct {
	Page      int
	Seen      int
	Onboarded int
}

// DiscoverSummary is DiscoverInstallation's result.
type DiscoverSummary struct {
	InstallationID int64
	Pages          int
	Seen           int
	Onboarded      int
	ProbeCost      int
}

// CheckRepoInput is the CheckRepo activity input.
type CheckRepoInput struct {
	InstallationID int64
	RepoID         int64
}

// CheckRepoResult is CheckRepo's answer. State is "gone", "no-config" or
// "present"; an outage is an activity error, never an answer.
type CheckRepoResult struct {
	State         string
	Slug          string
	DefaultBranch string
	// Extends is a present repository's config extends; histories from
	// before it decode it empty.
	Extends []string
	// OwnApproval is where a present repository's config sets
	// dependencyDashboardApproval: ApprovalTopLevel, ApprovalPackageRule,
	// or "" for nowhere (IMPL-0007 15.4a).
	OwnApproval string `json:",omitempty"`
}

// Where a repository's own config sets dependencyDashboardApproval, so
// a policy's gate cannot hold it (DESIGN-0010 § Telling Renovate).
const (
	ApprovalTopLevel    = "top-level"
	ApprovalPackageRule = "package-rule"
)

// CheckRepo states.
const (
	RepoGone     = "gone"
	RepoNoConfig = "no-config"
	RepoPresent  = "present"
)

// PlanRunInput is the PlanRun activity input: what the profile rules
// read.
type PlanRunInput struct {
	InstallationID int64
	Extends        []string
	Managers       []string
	// RepoID and DefaultBranch let PlanRun list the tree for floor
	// files (DESIGN-0005 § Learning the managers safely). Histories from
	// before them decode zero, and PlanRun then skips the listing.
	RepoID        int64
	DefaultBranch string
	// Annotate asks for the repository's generated package rules: set
	// for the plan just before a run, behind the annotate-rules version.
	Annotate bool `json:",omitempty"`
	// Policy asks for the repository's security-policy decision: set for
	// the plan just before a run, behind the security-policy version.
	// Slug resolves the policy, and OwnApproval is where the
	// repository's own config sets dependencyDashboardApproval, "" for
	// nowhere (IMPL-0007 15.4a).
	Policy      bool   `json:",omitempty"`
	Slug        string `json:",omitempty"`
	OwnApproval string `json:",omitempty"`
}

// RunPlan is PlanRun's answer from the config file, which never travels
// in a payload: the profile for the next run, the app's cadence, and the
// ingest timings webhook events are scheduled by (DESIGN-0003 § Settle
// and min_interval). Histories from before Settle and MinInterval decode
// them as zero.
type RunPlan struct {
	Profile string
	Cadence time.Duration
	// ScheduleCadence is the cadence while the last run reported an
	// update held by a Renovate schedule; zero is off, and so is a plan
	// from a worker before IMPL-0010.
	ScheduleCadence time.Duration
	// Settle delays a run an event asks for, gathering a burst into one.
	Settle time.Duration
	// MinInterval is the least time from the last run's start to a run a
	// normal-priority event asks for.
	MinInterval time.Duration
	// Sandboxed is true when Profile runs in the sandbox (DESIGN-0005).
	Sandboxed bool
	// FloorRaised is true when the floor moved the repository into a
	// sandboxed profile, or would have in report mode, where Profile
	// stays the ordinary one.
	FloorRaised bool
	// FloorManagers are the floor managers the tree listing found.
	FloorManagers []string
	// Record is store.enabled: record runs and decisions (IMPL-0005
	// OQ15). False schedules no store activity.
	Record bool
	// PackageRules are the rules generated from the repository's update
	// effects for an Annotate plan, most severe first and at most
	// security.effects.max_rules (DESIGN-0009 § Surfaces on GitHub). A
	// Policy plan puts its release rules first, under the same cap.
	PackageRules []PackageRule `json:",omitempty"`
	// Policy is the security policy's decision for a Policy plan; nil
	// when the repository has no policy that prioritizes or gates.
	Policy *RunPolicy `json:",omitempty"`
}

// DiscoveryInput is DiscoveryWorkflow's input; the discovery/<app>
// Schedule passes it.
type DiscoveryInput struct {
	App string
	// Record is store.enabled: record the pass as discovery.finished.
	Record bool
	// Installations, when set, limits the pass to these installation IDs
	// (targeted discovery, DESIGN-0003). The App's allowlist still holds:
	// an ID outside it, or not in the App's listing, is skipped with a
	// warn. Empty is every installation, as the Schedule passes.
	Installations []int64
	// Scan is a pass for an App of role scan, on boopd-scan's queue: no
	// config probe, no pull-request reconcile and no recording; each
	// repository is signalled to its ScanWorkflow (DESIGN-0007).
	Scan bool `json:",omitempty"`
}

// DiscoveryResult is DiscoveryWorkflow's summary of one pass.
type DiscoveryResult struct {
	App           string
	Installations int
	Suspended     int
	Failed        int
	Seen          int
	Onboarded     int
	ProbeCost     int
	// PRsSynced is the pr.synced events the reconciles appended, and
	// ReconcileFailed the installations whose reconcile failed.
	PRsSynced       int
	ReconcileFailed int
}

// OffboardResults are the repository results that end a RepoWorkflow
// (DESIGN-0001 § RunRenovate activity, Classification, first row).
var OffboardResults = []string{"disabled-no-config", "archived", "not-found", "renamed", "pending-deletion", "mirror"}

// ListHookDeliveriesInput is the ListHookDeliveries activity input.
type ListHookDeliveriesInput struct {
	App string
	// After is the newest delivery id the last pass read; the activity
	// reads only newer ones. Zero reads GitHub's whole 3-day window.
	After int64
}

// DeliveryCounts is one event's deliveries in one audit pass, by
// outcome: Failed (the last attempt was not 2xx), Missed (2xx at GitHub
// and no record in the store), Redelivered (a later attempt was 2xx) or
// OK.
type DeliveryCounts struct {
	Event       string
	Failed      int
	Missed      int
	Redelivered int
	OK          int
}

// DeliveryAudit is ListHookDeliveries' answer.
type DeliveryAudit struct {
	// Newest is the newest delivery id read, the next pass's After.
	Newest int64
	// Read is how many delivery attempts the pass read, in Pages pages.
	Read  int
	Pages int
	// Counts are by event, sorted by event name.
	Counts []DeliveryCounts
}

// DeliveryAuditInput is DeliveryAuditWorkflow's input and its
// ContinueAsNew state.
type DeliveryAuditInput struct {
	App string
	// Every is the wait between passes (ingest.audit_every).
	Every time.Duration
	// Cursor is the newest delivery id read so far.
	Cursor int64
}

// ReconcilePRsInput is the ReconcilePullRequests activity input: one
// installation of App, on Account.
type ReconcilePRsInput struct {
	App            string
	InstallationID int64
	Account        string
}

// ReconcilePRsResult is what one reconcile read and recorded.
type ReconcilePRsResult struct {
	// Open is the bot's open PRs GitHub listed; Left is the PRs the store
	// held open that were not listed, each read once.
	Open, Left int
	// Synced is the pr.synced events appended, duplicates included.
	Synced int
	// Dashboards is the bot's open Dependency Dashboards GitHub listed,
	// each appended as dashboard.updated (an unchanged one is a
	// duplicate).
	Dashboards int
	// Cost is the searches' GraphQL cost.
	Cost int
}

// MaintainStoreInput is the MaintainStore activity input: one rule, as of
// Now (the workflow's clock, so a test can move it).
type MaintainStoreInput struct {
	Rule string
	Now  time.Time
}

// MaintainStoreResult is what one rule removed: partitions for
// "partitions", rows otherwise.
type MaintainStoreResult struct {
	Rule    string
	Removed int64
}

// StoreMaintenanceInput is the store-maintenance Schedule's argument.
// A Schedule created before it existed starts the workflow with none.
type StoreMaintenanceInput struct {
	// FindingsQueue, when set, is the task queue of boopd-scan, which
	// runs FindingsMaintenanceRules after the worker's rules.
	FindingsQueue string
}

// StoreMaintenanceResult is one maintenance pass: each rule that ran, and
// how many failed.
type StoreMaintenanceResult struct {
	Rules  []MaintainStoreResult
	Failed int
}
