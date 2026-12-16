//go:build integration

package workflows_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	enumspb "go.temporal.io/api/enums/v1"
	historypb "go.temporal.io/api/history/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	sdktemporal "go.temporal.io/sdk/temporal"
	sdkworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/temporal/temporaltest"
	"github.com/donaldgifford/boop/internal/workflows"
)

// TestRecordReplayHistories writes the replay baselines in
// testdata/replay from the current workflow code against a dev server.
// Re-record only when the histories should move to a new baseline:
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordReplayHistories ./internal/workflows/
func TestRecordReplayHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	checks := 0
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	// Repository 104 records to the store (IMPL-0005 5.9); the others
	// run as the store disabled does.
	register(workflows.PlanRunActivity, func(_ context.Context, in *workflows.PlanRunInput) (*workflows.RunPlan, error) {
		return &workflows.RunPlan{Profile: "default", Cadence: time.Hour, Record: in.RepoID == 104}, nil
	})
	register(workflows.RecordRunActivity, func(context.Context, *workflows.RecordRunInput) error { return nil })
	register(workflows.RecordEventsActivity, func(context.Context, *workflows.RecordEventsInput) error { return nil })
	register(workflows.ReconcilePullRequestsActivity, func(context.Context, *workflows.ReconcilePRsInput) (*workflows.ReconcilePRsResult, error) {
		return &workflows.ReconcilePRsResult{Open: 1, Synced: 1}, nil
	})
	register(workflows.AcquireBudgetActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	var needsSandbox atomic.Int32
	register(workflows.RunRenovateActivity, func(_ context.Context, in *workflows.RunInput) (*workflows.RunResult, error) {
		if in.RepoID == 103 && needsSandbox.CompareAndSwap(0, 1) {
			return nil, sdktemporal.NewNonRetryableApplicationError("RuntimeClass kata does not exist", workflows.ErrTypeNeedsSandbox, nil)
		}
		return &workflows.RunResult{Outcome: workflows.OutcomeSucceeded, RepositoryResult: "done", Sandbox: "kata"}, nil
	})
	register(workflows.CheckRepoActivity, func(context.Context, *workflows.CheckRepoInput) (*workflows.CheckRepoResult, error) {
		checks++
		if checks == 1 {
			return &workflows.CheckRepoResult{State: workflows.RepoPresent, Slug: "boop-e2e/absent", DefaultBranch: "main"}, nil
		}
		return &workflows.CheckRepoResult{State: workflows.RepoGone}, nil
	})
	register(workflows.ListInstallationsActivity, func(context.Context, *workflows.ListInstallationsInput) ([]workflows.InstallationInfo, error) {
		return []workflows.InstallationInfo{{ID: 1, Account: "one"}, {ID: 2, Account: "two"}}, nil
	})
	register(workflows.DiscoverInstallationActivity, func(_ context.Context, in *workflows.DiscoverInput) (*workflows.DiscoverSummary, error) {
		return &workflows.DiscoverSummary{InstallationID: in.InstallationID, Pages: 1, Seen: 3, Onboarded: 1, ProbeCost: 1}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	start := func(id, name string, arg any) client.WorkflowRun {
		t.Helper()
		run, err := srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: id, TaskQueue: srv.Config.TaskQueue}, name, arg)
		if err != nil {
			t.Fatalf("start %s: %v", id, err)
		}
		return run
	}
	now := time.Now()

	// Discovered, ran once, rechecked, ran again, continued as new: two
	// iterations short of MaxIterations, so the second run continues.
	run := start(workflows.RepoWorkflowID(101), workflows.RepoWorkflowName, &workflows.RepoState{
		RepoID: 101, Slug: "boop-e2e/runs", DefaultBranch: "main", InstallationID: 1,
		DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now, Iterations: workflows.MaxIterations - 2,
	})
	waitState(ctx, t, srv.Client, 101, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, srv.Client, 101, workflows.DiscoveredSignal, workflows.Discovered{
		Slug: "boop-e2e/runs", DefaultBranch: "main", InstallationID: 1, DiscoveryInterval: time.Hour, Extends: []string{"config:recommended"},
	})
	signal(ctx, t, srv.Client, 101, workflows.RecheckSignal, nil)
	waitClosed(ctx, t, srv.Client, run, enumspb.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	write(ctx, t, srv.Client, run, "repo-discovered-run-recheck-continue.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.RepoWorkflowID(101), "", "recorded"); err != nil {
		t.Fatal(err)
	}

	// Present, then gone: the absence check runs CheckRepo twice and
	// offboards.
	run = start(workflows.RepoWorkflowID(102), workflows.RepoWorkflowName, &workflows.RepoState{
		RepoID: 102, Slug: "boop-e2e/absent", DefaultBranch: "main", InstallationID: 1,
		DiscoveryInterval: time.Second, LastSeen: now, NextDue: now.Add(24 * time.Hour),
	})
	if err := run.Get(ctx, nil); err != nil {
		t.Fatalf("absence RepoWorkflow: %v", err)
	}
	write(ctx, t, srv.Client, run, "repo-absence-present-then-gone.json")

	// A sandboxed run with no sandbox: needs-sandbox, then a recheck
	// runs it (IMPL-0006 task 8.6).
	run = start(workflows.RepoWorkflowID(103), workflows.RepoWorkflowName, &workflows.RepoState{
		RepoID: 103, Slug: "boop-e2e/sandboxed", DefaultBranch: "main", InstallationID: 1,
		DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
	})
	for ctx.Err() == nil && needsSandbox.Load() == 0 {
		time.Sleep(200 * time.Millisecond)
	}
	signal(ctx, t, srv.Client, 103, workflows.RecheckSignal, nil)
	waitState(ctx, t, srv.Client, 103, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	if err := srv.Client.TerminateWorkflow(ctx, workflows.RepoWorkflowID(103), "", "recorded"); err != nil {
		t.Fatal(err)
	}
	write(ctx, t, srv.Client, run, "repo-needs-sandbox-then-recheck.json")

	// Recording to the store: onboarded, a run, a recheck from the API
	// with its actor, a second run (IMPL-0005 5.9).
	run = start(workflows.RepoWorkflowID(104), workflows.RepoWorkflowName, &workflows.RepoState{
		RepoID: 104, Slug: "boop-e2e/recorded", DefaultBranch: "main", InstallationID: 1,
		DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
	})
	waitState(ctx, t, srv.Client, 104, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, srv.Client, 104, workflows.RecheckSignal, workflows.Recheck{Actor: "dg@example.com", RequestID: "req-1"})
	waitState(ctx, t, srv.Client, 104, func(s *workflows.RepoState) bool { return s.CauseKey != "" && s.RecordSeq >= 4 })
	if err := srv.Client.TerminateWorkflow(ctx, workflows.RepoWorkflowID(104), "", "recorded"); err != nil {
		t.Fatal(err)
	}
	write(ctx, t, srv.Client, run, "repo-store-record-run-recheck.json")

	// A discovery pass that reconciles PRs and records itself (IMPL-0005
	// 7.2).
	run = start(workflows.DiscoveryScheduleID("recorded"), workflows.DiscoveryWorkflowName, &workflows.DiscoveryInput{App: "recorded", Record: true})
	if err := run.Get(ctx, nil); err != nil {
		t.Fatalf("recording DiscoveryWorkflow: %v", err)
	}
	write(ctx, t, srv.Client, run, "discovery-store-record.json")

	// A discovery pass over two installations.
	run = start(workflows.DiscoveryScheduleID("main"), workflows.DiscoveryWorkflowName, &workflows.DiscoveryInput{App: "main"})
	if err := run.Get(ctx, nil); err != nil {
		t.Fatalf("DiscoveryWorkflow: %v", err)
	}
	write(ctx, t, srv.Client, run, "discovery-two-installations.json")
}

// TestRecordCapacityHistories writes the CapacityWorkflow baselines:
// two acquires against a cap of one, a report and a cap Signal, then a
// ContinueAsNew at MaxHandled.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordCapacityHistories ./internal/workflows/
func TestRecordCapacityHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	for _, c := range capacityRecordings {
		run, err := srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: c.id, TaskQueue: srv.Config.TaskQueue},
			workflows.CapacityWorkflowName, c.input)
		if err != nil {
			t.Fatal(err)
		}
		var lease string
		for i, holder := range []string{"a", "b"} {
			h, err := srv.Client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
				WorkflowID: c.id, UpdateName: workflows.AcquireUpdate, WaitForStage: client.WorkflowUpdateStageCompleted,
				Args: []any{&workflows.AcquireRequest{Holder: holder, Priority: workflows.PriorityLow}},
			})
			if err != nil {
				t.Fatal(err)
			}
			var res workflows.AcquireResult
			if err := h.Get(ctx, &res); err != nil || res.Granted != (i == 0) {
				t.Fatalf("acquire %s = %+v, %v", holder, res, err)
			}
			if i == 0 {
				lease = res.LeaseID
			}
		}
		if err := srv.Client.SignalWorkflow(ctx, c.id, "", workflows.ReportSignal, workflows.Report{LeaseID: lease}); err != nil {
			t.Fatal(err)
		}
		if err := srv.Client.SignalWorkflow(ctx, c.id, "", workflows.CapacitySignal, c.cap); err != nil {
			t.Fatal(err)
		}
		waitClosed(ctx, t, srv.Client, run, enumspb.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
		write(ctx, t, srv.Client, run, c.file)
		if err := srv.Client.TerminateWorkflow(ctx, c.id, "", "recorded"); err != nil {
			t.Fatal(err)
		}
	}
}

func signal(ctx context.Context, t *testing.T, c client.Client, repoID int64, name string, arg any) {
	t.Helper()
	if err := c.SignalWorkflow(ctx, workflows.RepoWorkflowID(repoID), "", name, arg); err != nil {
		t.Fatalf("signal %s: %v", name, err)
	}
}

func waitState(ctx context.Context, t *testing.T, c client.Client, repoID int64, cond func(*workflows.RepoState) bool) {
	t.Helper()
	for ctx.Err() == nil {
		if v, err := c.QueryWorkflow(ctx, workflows.RepoWorkflowID(repoID), "", workflows.StateQuery); err == nil {
			var s workflows.RepoState
			if v.Get(&s) == nil && cond(&s) {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("RepoWorkflow %d never reached the state", repoID)
}

// waitClosed waits for run's own execution, not its continuation, to
// close with want.
func waitClosed(ctx context.Context, t *testing.T, c client.Client, run client.WorkflowRun, want enumspb.WorkflowExecutionStatus) {
	t.Helper()
	for ctx.Err() == nil {
		d, err := c.DescribeWorkflowExecution(ctx, run.GetID(), run.GetRunID())
		if err == nil && d.GetWorkflowExecutionInfo().GetStatus() != enumspb.WORKFLOW_EXECUTION_STATUS_RUNNING {
			if got := d.GetWorkflowExecutionInfo().GetStatus(); got != want {
				t.Fatalf("%s closed %v, want %v", run.GetID(), got, want)
			}
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("%s never closed", run.GetID())
}

// write saves run's first execution's history as JSON.
func write(ctx context.Context, t *testing.T, c client.Client, run client.WorkflowRun, name string) {
	t.Helper()
	var h historypb.History
	it := c.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, 0)
	for it.HasNext() {
		e, err := it.Next()
		if err != nil {
			t.Fatalf("history of %s: %v", run.GetID(), err)
		}
		h.Events = append(h.Events, e)
	}
	b, err := protojson.MarshalOptions{Indent: "  "}.Marshal(&h)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("testdata", "replay", name), append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}

// capacityRecordings are TestRecordCapacityHistories' workflows.
var capacityRecordings = []struct {
	id, file string
	input    *workflows.CapacityWorkflowInput
	cap      *workflows.Capacity
}{
	{
		workflows.CapacityWorkflowID, "capacity-runs.json",
		&workflows.CapacityWorkflowInput{MaxConcurrentRuns: 1, MaxHandled: 4}, &workflows.Capacity{MaxConcurrentRuns: 2},
	},
	{
		workflows.ScanCapacityWorkflowID, "capacity-scans.json",
		&workflows.CapacityWorkflowInput{MaxConcurrentRuns: 1, MaxHandled: 4, Kind: workflows.LeaseScans},
		&workflows.Capacity{MaxConcurrentRuns: 2},
	},
}

// TestRecordScanHistories writes the ScanWorkflow baseline: a rescan
// that scans and records, a push event and a discovered signal, then a
// ContinueAsNew at MaxScanIterations.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordScanHistories ./internal/workflows/
func TestRecordScanHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.ScanWorkflow, workflow.RegisterOptions{Name: workflows.ScanWorkflowName})
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	register(workflows.PlanScanActivity, func(_ context.Context, in *workflows.PlanScanInput) (*workflows.ScanPlan, error) {
		plan := &workflows.ScanPlan{Settle: time.Hour, MinInterval: time.Hour, Cadence: 168 * time.Hour, Record: true}
		if len(in.Installations) > 0 {
			plan.App, plan.InstallationID = in.Installations[0].App, in.Installations[0].InstallationID
		}
		return plan, nil
	})
	grant := func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	}
	register(workflows.AcquireBudgetActivity, grant)
	register(workflows.AcquireCapacityActivity, grant)
	register(workflows.RunScanActivity, func(_ context.Context, in *workflows.RunScanInput) (*workflows.ScanRunResult, error) {
		now := time.Now().UTC()
		return &workflows.ScanRunResult{
			ScanID: in.ScanID, CommitSHA: "abc", Outcome: workflows.ScanSucceeded, StartedAt: now, FinishedAt: now,
			Runners: []string{"syft"}, Exits: map[string]int{"syft": 0},
		}, nil
	})
	register(workflows.RecordScanActivity, func(context.Context, *workflows.RecordScanInput) (*workflows.RecordScanResult, error) {
		return &workflows.RecordScanResult{Components: 1}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	id := workflows.ScanWorkflowID(7)
	// The rescan comes with the start, so it is buffered before the
	// first wait and the iteration count is the same on every record.
	run, err := srv.Client.SignalWithStartWorkflow(ctx, id, workflows.RescanSignal,
		workflows.Recheck{Actor: "alice", RequestID: "req-1"},
		client.StartWorkflowOptions{ID: id, TaskQueue: srv.Config.TaskQueue},
		workflows.ScanWorkflowName, &workflows.ScanState{
			RepoID: 7, Slug: "acme/api", DefaultBranch: "main",
			Installations: []workflows.ScanInstallation{{App: "boop-scan", InstallationID: 20, LastSeen: time.Now().UTC()}},
			NextDue:       time.Now().Add(24 * time.Hour).UTC(),
			Iterations:    workflows.MaxScanIterations - 3,
		})
	if err != nil {
		t.Fatal(err)
	}
	send := func(name string, arg any) {
		t.Helper()
		if err := srv.Client.SignalWorkflow(ctx, id, "", name, arg); err != nil {
			t.Fatalf("signal %s: %v", name, err)
		}
	}
	for ctx.Err() == nil {
		v, err := srv.Client.QueryWorkflow(ctx, id, "", workflows.StateQuery)
		var s workflows.ScanState
		if err == nil && v.Get(&s) == nil && s.LastScan != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	send(workflows.EventSignal, workflows.Event{Reason: workflows.EventReasonPush})
	send(workflows.DiscoveredSignal, workflows.ScanDiscovered{App: "boop-scan", InstallationID: 20, Slug: "acme/api"})
	waitClosed(ctx, t, srv.Client, run, enumspb.WORKFLOW_EXECUTION_STATUS_CONTINUED_AS_NEW)
	write(ctx, t, srv.Client, run, "scan.json")
	if err := srv.Client.TerminateWorkflow(ctx, id, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// TestRecordImportHistories writes the ImportWorkflow baseline: a pull
// source's pass, a pull then the stale check.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordImportHistories ./internal/workflows/
func TestRecordImportHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.ImportWorkflow, workflow.RegisterOptions{Name: workflows.ImportWorkflowName})
	w.RegisterActivityWithOptions(func(context.Context, *workflows.PullSourceInput) (*workflows.PullSourceResult, error) {
		return &workflows.PullSourceResult{Documents: 2, Applied: 2, Cursor: "2026-12-05T12:00:00Z"}, nil
	}, activity.RegisterOptions{Name: workflows.PullSourceActivity})
	w.RegisterActivityWithOptions(func(context.Context, *workflows.CheckSourceStaleInput) (*workflows.SourceStaleResult, error) {
		return &workflows.SourceStaleResult{Due: 1, Recorded: true}, nil
	}, activity.RegisterOptions{Name: workflows.CheckSourceStaleActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	run, err := srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: "import/osv", TaskQueue: srv.Config.TaskQueue},
		workflows.ImportWorkflowName, &workflows.ImportWorkflowInput{Source: "osv", Pull: true})
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(ctx, t, srv.Client, run, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	write(ctx, t, srv.Client, run, "import-pull.json")
}

// TestRecordImportPushHistories writes the ImportPushWorkflow baseline:
// two documents signalled by the push API, each applied, then the idle
// wait, during which it is recorded.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordImportPushHistories ./internal/workflows/
func TestRecordImportPushHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*workflows.ImportPushIdle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.ImportPushWorkflow, workflow.RegisterOptions{Name: workflows.ImportPushWorkflowName})
	w.RegisterActivityWithOptions(func(context.Context, *workflows.ApplyImportInput) (*workflows.ApplyImportResult, error) {
		return &workflows.ApplyImportResult{Outcome: "applied"}, nil
	}, activity.RegisterOptions{Name: workflows.ApplyImportActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	id := workflows.ImportPushWorkflowID("ci")
	opts := client.StartWorkflowOptions{ID: id, TaskQueue: srv.Config.TaskQueue}
	for _, imp := range []string{"0123456789abcdef01234567", "89abcdef0123456789abcdef"} {
		if _, err := srv.Client.SignalWithStartWorkflow(ctx, id, workflows.ImportReceivedSignal, imp, opts,
			workflows.ImportPushWorkflowName, &workflows.ImportPushInput{Source: "ci"}); err != nil {
			t.Fatal(err)
		}
	}
	// Both applied, the workflow waits out ImportPushIdle; the history is
	// recorded there, and the run terminated.
	run := srv.Client.GetWorkflow(ctx, id, "")
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 2 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "import-push.json")
	if err := srv.Client.TerminateWorkflow(ctx, id, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// TestRecordEffectHistories writes the EffectWorkflow baseline: two
// requests merged over EffectSettle into one pass (collect, match,
// record), then the idle wait, during which it is recorded. It takes
// EffectSettle of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordEffectHistories ./internal/workflows/
func TestRecordEffectHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*workflows.EffectSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.EffectWorkflow, workflow.RegisterOptions{Name: workflows.EffectWorkflowName})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.CollectPurlsInput) (*workflows.CollectPurlsResult, error) {
		return &workflows.CollectPurlsResult{
			Runner: "grype", DBVersion: "2026-12-05T06:20:24Z", Purls: 2,
			Batches: []workflows.PurlBatch{{Key: "scan/purls/" + in.Pass + "/0.purls", SHA256: "00", Count: 2}},
		}, nil
	}, activity.RegisterOptions{Name: workflows.CollectPurlsActivity})
	w.RegisterActivityWithOptions(func(context.Context, *workflows.MatchPurlsInput) (*workflows.MatchPurlsResult, error) {
		return &workflows.MatchPurlsResult{Matched: 2}, nil
	}, activity.RegisterOptions{Name: workflows.MatchPurlsActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.RecordEffectsInput) (*workflows.RecordEffectsResult, error) {
		return &workflows.RecordEffectsResult{Repositories: len(in.RepoIDs), Changed: 1}, nil
	}, activity.RegisterOptions{Name: workflows.RecordEffectsActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	opts := client.StartWorkflowOptions{ID: workflows.EffectWorkflowID, TaskQueue: srv.Config.TaskQueue}
	for _, id := range []int64{11, 12} {
		if _, err := srv.Client.SignalWithStartWorkflow(ctx, workflows.EffectWorkflowID, workflows.EffectsSignal,
			&workflows.EffectRequest{RepoIDs: []int64{id}}, opts, workflows.EffectWorkflowName, &workflows.EffectWorkflowInput{}); err != nil {
			t.Fatal(err)
		}
	}
	run := srv.Client.GetWorkflow(ctx, workflows.EffectWorkflowID, "")
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 3 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "effects.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.EffectWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// completedActivities counts the activities run has completed so far.
func completedActivities(ctx context.Context, t *testing.T, c client.Client, run client.WorkflowRun) int {
	t.Helper()
	n := 0
	it := c.GetWorkflowHistory(ctx, run.GetID(), run.GetRunID(), false, 0)
	for it.HasNext() {
		e, err := it.Next()
		if err != nil {
			t.Fatalf("history of %s: %v", run.GetID(), err)
		}
		if e.GetEventType() == enumspb.EVENT_TYPE_ACTIVITY_TASK_COMPLETED {
			n++
		}
	}
	return n
}

// TestRecordAnnotateHistories writes the annotate-rules baseline
// (IMPL-0007 13.2, 13.5): a run whose plan carries generated package
// rules, then an effects event at high priority, from boopd-scan on a new
// critical fix, runs it again with the rules.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordAnnotateHistories ./internal/workflows/
func TestRecordAnnotateHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	rules := []workflows.PackageRule{{
		MatchPackageNames: []string{"golang.org/x/crypto"}, MatchCurrentVersion: "v0.31.0", MatchNewValue: "v0.35.0",
		AddLabels:   []string{"security", "security:critical"},
		PRBodyNotes: []string{"**boop:** this update fixes 1 critical finding in this repository: CVE-2024-45337."},
	}}
	register(workflows.PlanRunActivity, func(_ context.Context, in *workflows.PlanRunInput) (*workflows.RunPlan, error) {
		plan := &workflows.RunPlan{Profile: "default", Cadence: time.Hour, Settle: time.Second}
		if in.Annotate {
			plan.PackageRules = rules
		}
		return plan, nil
	})
	register(workflows.AcquireBudgetActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	var runs atomic.Int32
	register(workflows.RunRenovateActivity, func(_ context.Context, in *workflows.RunInput) (*workflows.RunResult, error) {
		if len(in.PackageRules) != 1 {
			return nil, sdktemporal.NewNonRetryableApplicationError("run without the plan's rules", "test", nil)
		}
		runs.Add(1)
		return &workflows.RunResult{Outcome: workflows.OutcomeSucceeded, RepositoryResult: "done"}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	now := time.Now()
	run, err := srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflows.RepoWorkflowID(105), TaskQueue: srv.Config.TaskQueue},
		workflows.RepoWorkflowName, &workflows.RepoState{
			RepoID: 105, Slug: "boop-e2e/annotated", DefaultBranch: "main", InstallationID: 1,
			DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
		})
	if err != nil {
		t.Fatal(err)
	}
	waitState(ctx, t, srv.Client, 105, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, srv.Client, 105, workflows.EventSignal, workflows.Event{Reason: workflows.EventReasonEffects, Priority: workflows.PriorityHigh})
	for ctx.Err() == nil && runs.Load() < 2 {
		time.Sleep(200 * time.Millisecond)
	}
	waitState(ctx, t, srv.Client, 105, func(s *workflows.RepoState) bool { return s.Iterations >= 2 && s.LastRun != nil })
	if err := srv.Client.TerminateWorkflow(ctx, workflows.RepoWorkflowID(105), "", "recorded"); err != nil {
		t.Fatal(err)
	}
	write(ctx, t, srv.Client, run, "repo-annotate-rules.json")
}

// TestRecordPolicyHistories writes repo-security-policy.json
// (IMPL-0007 15.11): a RepoWorkflow at the security-policy version whose
// plan before each run carries a gate decision and its release rule,
// which RunRenovate receives, run twice (the second by an effects
// event), then terminated.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordPolicyHistories ./internal/workflows/
func TestRecordPolicyHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	release := []workflows.PackageRule{{
		MatchPackageNames: []string{"golang.org/x/crypto"}, MatchCurrentVersion: "v0.31.0", MatchNewValue: "v0.35.0",
		DependencyDashboardApproval: new(false), PRPriority: new(40),
	}}
	pol := &workflows.RunPolicy{
		Name: "gated", Mode: "gate", Gate: true, PRConcurrentLimit: 7, DisableAlerts: true,
		Released: []string{"renovate/golang.org-x-crypto-0.x"},
	}
	register(workflows.PlanRunActivity, func(_ context.Context, in *workflows.PlanRunInput) (*workflows.RunPlan, error) {
		plan := &workflows.RunPlan{Profile: "default", Cadence: time.Hour, Settle: time.Second}
		if in.Policy {
			plan.PackageRules, plan.Policy = release, pol
		}
		return plan, nil
	})
	register(workflows.AcquireBudgetActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	var runs atomic.Int32
	register(workflows.RunRenovateActivity, func(_ context.Context, in *workflows.RunInput) (*workflows.RunResult, error) {
		if in.Policy == nil || !in.Policy.Gate || len(in.PackageRules) != 1 {
			return nil, sdktemporal.NewNonRetryableApplicationError("run without the plan's policy", "test", nil)
		}
		runs.Add(1)
		return &workflows.RunResult{Outcome: workflows.OutcomeSucceeded, RepositoryResult: "done"}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	now := time.Now()
	run, err := srv.Client.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflows.RepoWorkflowID(106), TaskQueue: srv.Config.TaskQueue},
		workflows.RepoWorkflowName, &workflows.RepoState{
			RepoID: 106, Slug: "boop-e2e/gated", DefaultBranch: "main", InstallationID: 1,
			DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
		})
	if err != nil {
		t.Fatal(err)
	}
	waitState(ctx, t, srv.Client, 106, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, srv.Client, 106, workflows.EventSignal, workflows.Event{Reason: workflows.EventReasonEffects, Priority: workflows.PriorityHigh})
	for ctx.Err() == nil && runs.Load() < 2 {
		time.Sleep(200 * time.Millisecond)
	}
	waitState(ctx, t, srv.Client, 106, func(s *workflows.RepoState) bool { return s.Iterations >= 2 && s.LastRun != nil })
	if err := srv.Client.TerminateWorkflow(ctx, workflows.RepoWorkflowID(106), "", "recorded"); err != nil {
		t.Fatal(err)
	}
	write(ctx, t, srv.Client, run, "repo-security-policy.json")
}

// TestRecordImageHistories writes the image baselines (IMPL-0007 14.6,
// 14.7): an effect pass with image effects on, whose image branch
// resolves, runs one ImageScanWorkflow and matches, recorded in its idle
// wait; and that ImageScanWorkflow, its Job failing once then
// succeeding. It takes EffectSettle of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordImageHistories ./internal/workflows/
func TestRecordImageHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*workflows.EffectSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.EffectWorkflow, workflow.RegisterOptions{Name: workflows.EffectWorkflowName})
	w.RegisterWorkflowWithOptions(workflows.ImageScanWorkflow, workflow.RegisterOptions{Name: workflows.ImageScanWorkflowName})
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	const digest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	register(workflows.CollectPurlsActivity, func(context.Context, *workflows.CollectPurlsInput) (*workflows.CollectPurlsResult, error) {
		return &workflows.CollectPurlsResult{Runner: "grype", DBVersion: "2026-12-05T06:20:24Z", Images: true}, nil
	})
	register(workflows.ResolveImagesActivity, func(context.Context, *workflows.ResolveImagesInput) (*workflows.ResolveImagesResult, error) {
		return &workflows.ResolveImagesResult{
			Resolved: 2, MaxConcurrent: 2, Match: []string{"sha256:old"},
			Scan: []workflows.ImageScan{{Digest: digest, Repository: "docker.io/library/debian", Platform: "linux/amd64", Attempt: 1}},
		}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	var runs atomic.Int32
	register(workflows.RunImageScanActivity, func(context.Context, *workflows.ImageScan) (*workflows.ImageScanResult, error) {
		if runs.Add(1) == 1 {
			return nil, errors.New("image job failed: fetch exited 1")
		}
		return &workflows.ImageScanResult{Outcome: workflows.ImageScanSucceeded, SBOMKey: "sbom/image/x/syft.cyclonedx-json.json"}, nil
	})
	register(workflows.RecordImageActivity, func(context.Context, *workflows.RecordImageInput) (*workflows.RecordImageResult, error) {
		return &workflows.RecordImageResult{State: workflows.ImageStateScanned, Components: 88}, nil
	})
	register(workflows.MatchImagesActivity, func(_ context.Context, in *workflows.MatchImagesInput) (*workflows.MatchImagesResult, error) {
		return &workflows.MatchImagesResult{Matched: len(in.Digests)}, nil
	})
	register(workflows.RecordEffectsActivity, func(_ context.Context, in *workflows.RecordEffectsInput) (*workflows.RecordEffectsResult, error) {
		return &workflows.RecordEffectsResult{Repositories: len(in.RepoIDs), Changed: 1}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	opts := client.StartWorkflowOptions{ID: workflows.EffectWorkflowID, TaskQueue: srv.Config.TaskQueue}
	if _, err := srv.Client.SignalWithStartWorkflow(ctx, workflows.EffectWorkflowID, workflows.EffectsSignal,
		&workflows.EffectRequest{RepoIDs: []int64{11}}, opts, workflows.EffectWorkflowName, &workflows.EffectWorkflowInput{}); err != nil {
		t.Fatal(err)
	}
	run := srv.Client.GetWorkflow(ctx, workflows.EffectWorkflowID, "")
	// collect, resolve, match, record.
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 4 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "effects-images.json")
	child := srv.Client.GetWorkflow(ctx, workflows.ImageScanWorkflowID(digest), "")
	waitClosed(ctx, t, srv.Client, child, enumspb.WORKFLOW_EXECUTION_STATUS_COMPLETED)
	write(ctx, t, srv.Client, child, "image-scan.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.EffectWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// TestRecordAssessHistories writes the AssessWorkflow baseline
// (IMPL-0007 16.6): two requests merged over AssessSettle into one pass
// of two pages, each computed and recorded, then the wait for the next
// request or sweep, during which it is recorded. The run starts as if
// it had just swept, so the pass is the requests'. It takes AssessSettle
// of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordAssessHistories ./internal/workflows/
func TestRecordAssessHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*workflows.AssessSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.AssessWorkflow, workflow.RegisterOptions{Name: workflows.AssessWorkflowName})
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.ComputeSignalsInput) (*workflows.ComputeSignalsResult, error) {
		pr := workflows.PRAssessment{
			RepoID: in.RepoIDs[0], Number: 1, Branch: "renovate/lodash-4.x",
			Signals: &assess.Signals{UpdateType: "minor", CI: assess.CISuccess, DiffShape: assess.ShapeLockfile}, Digest: "d1",
		}
		if in.AfterRepo == 0 {
			return &workflows.ComputeSignalsResult{
				Assessed: []workflows.PRAssessment{pr}, Examined: 1, ComputedAt: at, More: true, AfterRepo: pr.RepoID, AfterNumber: 1,
			}, nil
		}
		pr.RepoID, pr.Signals, pr.Digest = in.RepoIDs[1], nil, ""
		pr.Outcome = &assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: at, Final: true}
		return &workflows.ComputeSignalsResult{Assessed: []workflows.PRAssessment{pr}, Examined: 1, ComputedAt: at}, nil
	}, activity.RegisterOptions{Name: workflows.ComputeSignalsActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.RecordAssessmentInput) (*workflows.RecordAssessmentResult, error) {
		return &workflows.RecordAssessmentResult{Assessed: len(in.Assessed)}, nil
	}, activity.RegisterOptions{Name: workflows.RecordAssessmentActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: srv.Config.TaskQueue}
	for _, id := range []int64{11, 12} {
		if _, err := srv.Client.SignalWithStartWorkflow(ctx, workflows.AssessWorkflowID, workflows.AssessSignal,
			&workflows.AssessRequest{RepoIDs: []int64{id}}, opts, workflows.AssessWorkflowName,
			&workflows.AssessWorkflowInput{LastSweep: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	run := srv.Client.GetWorkflow(ctx, workflows.AssessWorkflowID, "")
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 4 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "assess.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.AssessWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// TestRecordAssessClassifyHistories writes the classification baseline
// (IMPL-0007 17.6): a request's pass whose page asks for two updates'
// classifications, one ClassifyUpdate batch that records them, then the
// follow-up pass over the repositories whose pointers moved, and the
// wait. It takes twice AssessSettle of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordAssessClassifyHistories ./internal/workflows/
func TestRecordAssessClassifyHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*workflows.AssessSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.AssessWorkflow, workflow.RegisterOptions{Name: workflows.AssessWorkflowName})
	at := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	ref := &assess.ClassificationRef{PurlFrom: "pkg:npm/lodash@4.17.20", PurlTo: "pkg:npm/lodash@4.17.21", Classifier: "jev", PromptVersion: "v1"}
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.ComputeSignalsInput) (*workflows.ComputeSignalsResult, error) {
		pending, done := *ref, *ref
		pending.Status, done.Status = assess.ClassPending, assess.ClassClassified
		pr := workflows.PRAssessment{
			RepoID: 11, Number: 1, Branch: "renovate/lodash-4.x",
			Signals: &assess.Signals{UpdateType: "patch", CI: assess.CISuccess, DiffShape: assess.ShapeLockfile}, Digest: "d1",
			Classification: &pending,
		}
		res := &workflows.ComputeSignalsResult{Assessed: []workflows.PRAssessment{pr}, Examined: 1, ComputedAt: at}
		if slices.Contains(in.RepoIDs, 12) {
			// The first pass asks; the follow-up finds them recorded.
			res.Classify = []workflows.ClassifyRequest{
				{
					PurlFrom: ref.PurlFrom, PurlTo: ref.PurlTo, From: "4.17.20", To: "4.17.21", UpdateType: "patch", Public: true,
					Classifiers: []string{"jev", "haiku"}, RepoID: 11, Number: 1, RepoIDs: []int64{11}, Repos: 1,
				},
				{
					PurlFrom: "pkg:npm/left-pad@1.0.0", PurlTo: "pkg:npm/left-pad@2.0.0", From: "1.0.0", To: "2.0.0", UpdateType: "major",
					Public: true, Classifiers: []string{"jev"}, RepoID: 12, Number: 4, RepoIDs: []int64{12}, Fixes: 1, Repos: 1,
				},
			}
			return res, nil
		}
		res.Assessed[0].Classification = &done
		return res, nil
	}, activity.RegisterOptions{Name: workflows.ComputeSignalsActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.RecordAssessmentInput) (*workflows.RecordAssessmentResult, error) {
		return &workflows.RecordAssessmentResult{Assessed: len(in.Assessed)}, nil
	}, activity.RegisterOptions{Name: workflows.RecordAssessmentActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.ClassifyUpdateInput) (*workflows.ClassifyUpdateResult, error) {
		res := &workflows.ClassifyUpdateResult{}
		for _, r := range in.Requests {
			res.Classified += len(r.Classifiers)
			res.RepoIDs = append(res.RepoIDs, r.RepoIDs...)
		}
		return res, nil
	}, activity.RegisterOptions{Name: workflows.ClassifyUpdateActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: srv.Config.TaskQueue}
	if _, err := srv.Client.SignalWithStartWorkflow(ctx, workflows.AssessWorkflowID, workflows.AssessSignal,
		&workflows.AssessRequest{RepoIDs: []int64{11, 12}}, opts, workflows.AssessWorkflowName,
		&workflows.AssessWorkflowInput{LastSweep: time.Now()}); err != nil {
		t.Fatal(err)
	}
	run := srv.Client.GetWorkflow(ctx, workflows.AssessWorkflowID, "")
	// compute, record, classify; then the follow-up's compute and record.
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 5 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "assess-classify.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.AssessWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// TestRecordAssessScoresHistories writes the outcome scores baseline
// (IMPL-0009 9.5): a request's pass whose page decides a pull request,
// RecordAssessment reporting it decided as it does while Langfuse scores
// are on, and the PushScores the pass schedules for it behind
// assess-scores; then the wait. It takes AssessSettle of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordAssessScoresHistories ./internal/workflows/
func TestRecordAssessScoresHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*workflows.AssessSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	w := sdkworker.New(srv.Client, srv.Config.TaskQueue, sdkworker.Options{})
	w.RegisterWorkflowWithOptions(workflows.AssessWorkflow, workflow.RegisterOptions{Name: workflows.AssessWorkflowName})
	at := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC)
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.ComputeSignalsInput) (*workflows.ComputeSignalsResult, error) {
		pr := workflows.PRAssessment{
			RepoID: in.RepoIDs[0], Number: 1, Branch: "renovate/lodash-4.x",
			Outcome: &assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: at, Final: true}, Decided: true,
		}
		return &workflows.ComputeSignalsResult{Assessed: []workflows.PRAssessment{pr}, Examined: 1, ComputedAt: at}, nil
	}, activity.RegisterOptions{Name: workflows.ComputeSignalsActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.RecordAssessmentInput) (*workflows.RecordAssessmentResult, error) {
		res := &workflows.RecordAssessmentResult{Outcomes: len(in.Assessed)}
		for _, pa := range in.Assessed {
			res.Decided = append(res.Decided, workflows.DecidedPR{RepoID: pa.RepoID, Number: pa.Number, Outcome: pa.Outcome.Outcome})
		}
		return res, nil
	}, activity.RegisterOptions{Name: workflows.RecordAssessmentActivity})
	w.RegisterActivityWithOptions(func(_ context.Context, in *workflows.PushScoresInput) (*workflows.PushScoresResult, error) {
		return &workflows.PushScoresResult{Scores: 2 * len(in.Decided)}, nil
	}, activity.RegisterOptions{Name: workflows.PushScoresActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: srv.Config.TaskQueue}
	if _, err := srv.Client.SignalWithStartWorkflow(ctx, workflows.AssessWorkflowID, workflows.AssessSignal,
		&workflows.AssessRequest{RepoIDs: []int64{11}}, opts, workflows.AssessWorkflowName,
		&workflows.AssessWorkflowInput{LastSweep: time.Now()}); err != nil {
		t.Fatal(err)
	}
	run := srv.Client.GetWorkflow(ctx, workflows.AssessWorkflowID, "")
	// compute, record, push.
	for ctx.Err() == nil && completedActivities(ctx, t, srv.Client, run) < 3 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, srv.Client, run, "assess-scores.json")
	if err := srv.Client.TerminateWorkflow(ctx, workflows.AssessWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// Traceparents the traced recordings' signals carry.
const (
	recordParentA = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	recordParentB = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
)

// tracedClient dials srv with tracing on, sampling every unit into the
// returned in-memory exporter, so the recorded histories carry the
// interceptor's headers and the units' state.
func tracedClient(ctx context.Context, t *testing.T, srv *temporaltest.Server) (client.Client, *tracetest.InMemoryExporter) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	sampler := sdktrace.AlwaysSample()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sampler),
		sdktrace.WithIDGenerator(observability.IDGenerator()),
	)
	c, err := temporal.Dial(ctx, &srv.Config, temporal.DialOptions{Tracing: &temporal.Tracing{Provider: tp, Sampler: sampler}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, exp
}

// TestRecordTracedHistories writes the baselines recorded with tracing
// on (IMPL-0009 2.7): a RepoWorkflow that runs, takes an event and a
// recheck that carry traceparents, and runs again; and an AssessWorkflow
// pass over two requests that carry them. The untraced baselines stay,
// so both payload shapes replay. It takes AssessSettle of real time.
//
//	BOOPD_RECORD_HISTORIES=1 go test -tags integration -run TestRecordTracedHistories ./internal/workflows/
func TestRecordTracedHistories(t *testing.T) {
	if os.Getenv("BOOPD_RECORD_HISTORIES") != "1" {
		t.Skip("set BOOPD_RECORD_HISTORIES=1 to record the replay histories")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*workflows.AssessSettle)
	defer cancel()
	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	c, _ := tracedClient(ctx, t, srv)
	w := sdkworker.New(c, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	w.RegisterWorkflowWithOptions(workflows.AssessWorkflow, workflow.RegisterOptions{Name: workflows.AssessWorkflowName})
	registerTracedActivities(w)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	now := time.Now()
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflows.RepoWorkflowID(201), TaskQueue: srv.Config.TaskQueue},
		workflows.RepoWorkflowName, &workflows.RepoState{
			RepoID: 201, Slug: "boop-e2e/traced", DefaultBranch: "main", InstallationID: 1,
			DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
		})
	if err != nil {
		t.Fatal(err)
	}
	waitState(ctx, t, c, 201, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, c, 201, workflows.EventSignal, workflows.Event{
		Reason: workflows.EventReasonDashboard, DeliveryID: "d-1", TraceParent: recordParentA,
	})
	signal(ctx, t, c, 201, workflows.RecheckSignal, workflows.Recheck{
		Actor: "dg@example.com", RequestID: "req-1", TraceParent: recordParentB,
	})
	// The second run has finished once the last run started after it.
	waitState(ctx, t, c, 201, func(s *workflows.RepoState) bool {
		return s.Unit.Seq >= 2 && s.LastRun != nil && !s.LastRun.StartedAt.Before(s.Unit.Start)
	})
	if err := c.TerminateWorkflow(ctx, workflows.RepoWorkflowID(201), "", "recorded"); err != nil {
		t.Fatal(err)
	}
	write(ctx, t, c, run, "repo-traced-event-recheck.json")

	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: srv.Config.TaskQueue}
	for i, id := range []int64{11, 12} {
		tp := []string{recordParentA, recordParentB}[i]
		if _, err := c.SignalWithStartWorkflow(ctx, workflows.AssessWorkflowID, workflows.AssessSignal,
			&workflows.AssessRequest{RepoIDs: []int64{id}, TraceParent: tp}, opts, workflows.AssessWorkflowName,
			&workflows.AssessWorkflowInput{LastSweep: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	arun := c.GetWorkflow(ctx, workflows.AssessWorkflowID, "")
	for ctx.Err() == nil && completedActivities(ctx, t, c, arun) < 2 {
		time.Sleep(200 * time.Millisecond)
	}
	time.Sleep(time.Second)
	write(ctx, t, c, arun, "assess-traced.json")
	if err := c.TerminateWorkflow(ctx, workflows.AssessWorkflowID, "", "recorded"); err != nil {
		t.Fatal(err)
	}
}

// registerTracedActivities registers what the traced recordings' runs
// and pass call.
func registerTracedActivities(w sdkworker.Worker) {
	register := func(name string, fn any) {
		w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
	register(workflows.PlanRunActivity, func(context.Context, *workflows.PlanRunInput) (*workflows.RunPlan, error) {
		return &workflows.RunPlan{Profile: "default", Cadence: time.Hour, Settle: time.Second}, nil
	})
	register(workflows.AcquireBudgetActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	register(workflows.RunRenovateActivity, func(context.Context, *workflows.RunInput) (*workflows.RunResult, error) {
		return &workflows.RunResult{Outcome: workflows.OutcomeSucceeded, RepositoryResult: "done"}, nil
	})
	register(workflows.ComputeSignalsActivity, func(_ context.Context, in *workflows.ComputeSignalsInput) (*workflows.ComputeSignalsResult, error) {
		pr := workflows.PRAssessment{
			RepoID: in.RepoIDs[0], Number: 1, Branch: "renovate/lodash-4.x",
			Signals: &assess.Signals{UpdateType: "minor", CI: assess.CISuccess, DiffShape: assess.ShapeLockfile}, Digest: "d1",
		}
		return &workflows.ComputeSignalsResult{Assessed: []workflows.PRAssessment{pr}, Examined: 1, ComputedAt: time.Now()}, nil
	})
	register(
		workflows.RecordAssessmentActivity,
		func(_ context.Context, in *workflows.RecordAssessmentInput) (*workflows.RecordAssessmentResult, error) {
			return &workflows.RecordAssessmentResult{Assessed: len(in.Assessed)}, nil
		},
	)
}
