package workflows

import (
	"slices"
	"testing"

	"go.temporal.io/sdk/workflow"
)

// TestWorkflowIDs pins ADR-0002's ID forms: the platform is the second
// segment of every entity ID, and the discovery Schedule is per App.
func TestWorkflowIDs(t *testing.T) {
	t.Parallel()

	if got := RepoWorkflowID(42); got != "repo/github/42" {
		t.Errorf("RepoWorkflowID(42) = %q", got)
	}

	if got := InstallationWorkflowID(7); got != "installation/github/7" {
		t.Errorf("InstallationWorkflowID(7) = %q", got)
	}

	if got := DiscoveryScheduleID("boop-bot"); got != "discovery/boop-bot" {
		t.Errorf("DiscoveryScheduleID = %q", got)
	}

	if got := DiscoveryWorkflowID(); got != "discovery/github" {
		t.Errorf("DiscoveryWorkflowID = %q", got)
	}
}

// TestScanNames pins the names of phases 5 to 8 (IMPL-0007 5.11): they
// are part of every execution's identity once one runs.
func TestScanNames(t *testing.T) {
	t.Parallel()
	for got, want := range map[string]string{
		ScanWorkflowName: "ScanWorkflow", MatchWorkflowName: "MatchWorkflow",
		PlanScanActivity: "PlanScan", RunScanActivity: "RunScan", RecordScanActivity: "RecordScan",
		CheckVulnDBActivity: "CheckVulnDB", MatchSBOMsActivity: "MatchSBOMs", MaintainFindingsActivity: "MaintainFindings",
		ImportWorkflowName: "ImportWorkflow", PullSourceActivity: "PullSource", CheckSourceStaleActivity: "CheckSourceStale",
		ImportScheduleID("osv"): "import/osv",
		RescanSignal:            "rescan", MatchScheduleID: "match", ScanTaskQueue: "boopd-scan",
		ScanWorkflowID(42): "scan/github/42", ScanCapacityWorkflowID: "capacity/scans", CapacityWorkflowID: "capacity/runs",
	} {
		if got != want {
			t.Errorf("name = %q, want %q", got, want)
		}
	}
}

func TestTaskPriority(t *testing.T) {
	t.Parallel()

	p := TaskPriority(PriorityHigh, 7)
	if p.PriorityKey != 1 || p.FairnessKey != "7" {
		t.Errorf("TaskPriority(high, 7) = %+v, want key 1, fairness by installation", p)
	}

	if PriorityNormal != 3 {
		t.Errorf("PriorityNormal = %d, want the server default 3", PriorityNormal)
	}
}

// recordingRegistry records registered workflow names.
type recordingRegistry struct{ names []string }

func (*recordingRegistry) RegisterWorkflow(any) {}

func (r *recordingRegistry) RegisterWorkflowWithOptions(_ any, o workflow.RegisterOptions) {
	r.names = append(r.names, o.Name)
}

func (*recordingRegistry) RegisterDynamicWorkflow(any, workflow.DynamicRegisterOptions) {}

func TestRegister(t *testing.T) {
	t.Parallel()

	var r recordingRegistry

	Register(&r)

	if !slices.Contains(r.names, InstallationWorkflowName) {
		t.Errorf("Register registered %v, want %s", r.names, InstallationWorkflowName)
	}
}

// TestMetricNames pins the metrics workflow code emits (DESIGN-0001
// § Observability).
func TestMetricNames(t *testing.T) {
	t.Parallel()
	for got, want := range map[string]string{
		MetricBudgetLimit:        "boopd_budget_limit",
		MetricBudgetRemaining:    "boopd_budget_remaining",
		MetricBudgetAdmittedRuns: "boopd_budget_admitted_runs",
		MetricRateSpendPerRun:    "boopd_rate_spend_per_run",
		MetricDiscoveryMissed:    "boopd_discovery_missed",
		MetricReposStalled:       "boopd_repos_stalled",
		MetricReposIncomplete:    "boopd_repos_incomplete",
		MetricReposScheduleStale: "boopd_repos_schedule_stale",
		MetricReposWriteFailed:   "boopd_repos_write_failed",
		MetricCapacityLeases:     "boopd_capacity_leases",
		MetricCapacityLimit:      "boopd_capacity_limit",
		MetricCapacityDenied:     "boopd_capacity_denied_total",
		MetricRepoEventRuns:      "boopd_repo_event_runs_total",
		MetricDeliveriesFailed:   "boopd_ingest_deliveries_failed_total",
		MetricDeliveriesMissed:   "boopd_ingest_deliveries_missed_total",
	} {
		if got != want {
			t.Errorf("metric %q, want %q", got, want)
		}
	}
}
