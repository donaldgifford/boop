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

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// MaxScanIterations bounds the signals and scans a ScanWorkflow handles
// before it continues as new.
const MaxScanIterations = 500

// Scan activity options. RunScan runs once, like RunRenovate: the
// workflow decides every retry.
const (
	ScanScheduleToStart = 5 * time.Minute
	ScanStartToClose    = 58 * time.Minute
	ScanHeartbeat       = time.Minute
)

// scanRunOptions runs RunScan at priority p.
func scanRunOptions(ctx workflow.Context, p Priority, installationID int64) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		ScheduleToStartTimeout: ScanScheduleToStart,
		StartToCloseTimeout:    ScanStartToClose,
		HeartbeatTimeout:       ScanHeartbeat,
		RetryPolicy:            &temporal.RetryPolicy{MaximumAttempts: 1},
		Priority:               TaskPriority(p, installationID),
	})
}

// scanEntity is ScanWorkflow's state within one execution.
type scanEntity struct {
	s ScanState

	discovered workflow.ReceiveChannel
	event      workflow.ReceiveChannel
	rescan     workflow.ReceiveChannel

	// settle, minInterval and cadence are the last plan's.
	settle, minInterval, cadence time.Duration
	// acquires numbers acquire Updates for their UpdateIDs.
	acquires int
}

// ScanWorkflow is the per-repository scan entity, ID
// scan/github/<repository id>, on boopd-scan's queue (DESIGN-0007 §
// Components, § Triggers). Discovery passes of the scan Apps signal it
// discovered; it keeps every installation that reaches the repository.
// Ingest signals it event for a push to the default branch: a scan
// after settle, no sooner than min_interval after the last. An
// operator's rescan scans at once at normal priority; the cadence scans
// a repository nothing else has, at low priority. Each scan takes a
// lease from the planned installation's budget and one from
// capacity/scans, runs RunScan and records the result. It continues as
// new to bound its history and answers the state Query with its
// ScanState.
func ScanWorkflow(ctx workflow.Context, state *ScanState) error {
	w := &scanEntity{
		s:          *state,
		discovered: workflow.GetSignalChannel(ctx, DiscoveredSignal),
		event:      workflow.GetSignalChannel(ctx, EventSignal),
		rescan:     workflow.GetSignalChannel(ctx, RescanSignal),
	}
	if w.s.Platform == "" {
		w.s.Platform = Platform
	}
	if err := workflow.SetQueryHandler(ctx, StateQuery, func() (ScanState, error) { return w.s, nil }); err != nil {
		return err
	}
	if _, err := w.plan(ctx, PriorityLow, nil); err != nil {
		return err
	}
	if w.s.NextDue.IsZero() {
		// A repository with no scan yet is scanned soon, spread over the
		// min interval so a discovery pass does not start every scan at
		// once.
		w.s.NextDue = workflow.Now(ctx).Add(firstDueJitter(w.s.RepoID, w.minInterval))
	}

	for {
		if w.s.Iterations >= MaxScanIterations || workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
			return w.continueAsNew(ctx)
		}
		prio, reason, scan, err := w.wait(ctx)
		if err != nil {
			return err
		}
		if !scan {
			continue
		}
		sctx, unit := startUnit(ctx, UnitScan, &w.s.Unit, nil)
		err = w.scanOnce(sctx, prio, reason)
		unit.End(ctx, err)
		if err != nil {
			return err
		}
	}
}

// plan asks PlanScan for the installation and the timings. With
// installations nil it asks for the timings only.
func (w *scanEntity) plan(ctx workflow.Context, p Priority, insts []ScanInstallation) (*ScanPlan, error) {
	var plan ScanPlan
	err := workflow.ExecuteActivity(shortOptions(ctx, p, 0), PlanScanActivity, &PlanScanInput{
		RepoID: w.s.RepoID, Installations: insts,
	}).Get(ctx, &plan)
	if err != nil {
		return nil, fmt.Errorf("plan scan: %w", err)
	}
	w.settle, w.minInterval, w.cadence = plan.Settle, plan.MinInterval, plan.Cadence
	return &plan, nil
}

// drain applies every buffered signal.
func (w *scanEntity) drain(ctx workflow.Context) {
	now := workflow.Now(ctx)
	for {
		var d ScanDiscovered
		if !w.discovered.ReceiveAsync(&d) {
			break
		}
		w.s.Reaches(&d, now)
	}
	for {
		var e Event
		if !w.event.ReceiveAsync(&e) {
			break
		}
		w.s.Event(&e, now, w.settle, w.minInterval)
	}
	for {
		var rc Recheck
		if !w.rescan.ReceiveAsync(&rc) {
			break
		}
		w.s.Rescan = &rc
	}
}

// wait blocks until a scan is due and an installation reaches the
// repository, applying signals meanwhile; it returns the scan's
// priority and reason with scan set. It returns without scan when the
// execution should continue as new, and the error when ctx ends.
func (w *scanEntity) wait(ctx workflow.Context) (prio Priority, reason string, scan bool, err error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, "", false, err
		}
		w.drain(ctx)
		now := workflow.Now(ctx)
		at, prio, reason := w.s.due(now)
		reachable := len(w.s.Installations) > 0
		if reachable && !at.After(now) {
			return prio, reason, true, nil
		}
		if w.s.Iterations >= MaxScanIterations || workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
			return 0, "", false, nil
		}
		tctx, cancel := workflow.WithCancel(ctx)
		sel := workflow.NewSelector(ctx)
		if reachable {
			sel.AddFuture(workflow.NewTimer(tctx, at.Sub(now)), func(workflow.Future) {})
		}
		// Signals are received at the top of the loop.
		sel.AddReceive(w.discovered, func(workflow.ReceiveChannel, bool) {})
		sel.AddReceive(w.event, func(workflow.ReceiveChannel, bool) {})
		sel.AddReceive(w.rescan, func(workflow.ReceiveChannel, bool) {})
		sel.Select(ctx)
		cancel()
		w.s.Iterations++
	}
}

// scanOnce runs one scan: plan, leases, RunScan, report, record. The
// scan covers any pending event and rescan; those that arrive during it
// stay buffered and schedule the next.
func (w *scanEntity) scanOnce(ctx workflow.Context, prio Priority, reason string) error {
	cause := ""
	if w.s.Rescan != nil {
		cause = w.s.Rescan.RequestID
	}
	w.s.Rescan, w.s.EventDue, w.s.EventReason = nil, time.Time{}, ""
	w.s.Iterations++
	plan, err := w.plan(ctx, prio, w.s.Installations)
	if err != nil {
		var app *temporal.ApplicationError
		if errors.As(err, &app) && app.Type() == ErrTypeNoScanInstallation {
			workflow.GetLogger(ctx).Warn("no scan App reaches the repository", "repo_id", w.s.RepoID)
			w.s.Installations = nil
			w.s.NextDue = workflow.Now(ctx).Add(w.cadence)
			return nil
		}
		return w.failed(ctx, err)
	}

	l, err := w.acquire(ctx, prio, plan.InstallationID)
	if err != nil {
		return err
	}
	w.s.Scans++
	start := workflow.Now(ctx)
	in := &RunScanInput{
		ScanID: fmt.Sprintf("%d-%d", w.s.RepoID, start.Unix()), App: plan.App, InstallationID: plan.InstallationID,
		RepoID: w.s.RepoID, Slug: w.s.Slug, DefaultBranch: w.s.DefaultBranch, Attempt: w.s.Scans,
	}
	workflow.GetLogger(ctx).Info("scan-started", "repo_id", w.s.RepoID, "reason", reason, "priority", int(prio),
		"installation_id", plan.InstallationID)
	var res ScanRunResult
	runErr := workflow.ExecuteActivity(scanRunOptions(ctx, prio, plan.InstallationID), RunScanActivity, in).Get(ctx, &res)
	w.report(ctx, plan.InstallationID, l)
	if runErr == nil && res.Outcome == ScanFailed && res.Reason == ScanReasonUpload {
		// Nothing is recorded until the objects exist: the scan runs again
		// after the backoff (DESIGN-0007 § Failure handling).
		runErr = errors.New("the scan's upload failed")
	}
	if runErr != nil {
		return w.failed(ctx, runErr)
	}
	if res.Outcome == ScanSkipped {
		workflow.GetLogger(ctx).Warn("repository_event", "event", "scan-skipped", "repo_id", w.s.RepoID,
			"slug", w.s.Slug, "reason", res.Reason)
	}
	w.s.Failures = 0
	w.s.LastScan = &ScanSummary{
		ScanID: res.ScanID, CommitSHA: res.CommitSHA, Outcome: res.Outcome, Reason: res.Reason,
		StartedAt: res.StartedAt, FinishedAt: res.FinishedAt,
	}
	w.s.NextDue = start.Add(w.cadence)
	workflow.GetLogger(ctx).Info("scan-finished", "repo_id", w.s.RepoID, "outcome", res.Outcome, "reason", res.Reason,
		"commit", res.CommitSHA)
	if !plan.Record || res.Outcome == "" {
		return nil
	}
	err = workflow.ExecuteActivity(storeOptions(ctx, plan.InstallationID), RecordScanActivity, &RecordScanInput{
		InstallationID: plan.InstallationID, RepoID: w.s.RepoID, Result: res, CauseKey: cause,
	}).Get(ctx, nil)
	if err != nil {
		return err
	}
	w.matchNew(ctx, plan.MatchRunners, &res, cause)
	return nil
}

// matchNew matches a newly stored SBOM at once with each match runner,
// so a pushed vulnerable dependency does not wait for the hourly pass
// (DESIGN-0007 OQ8). It matches against the database the last pass
// recorded; a failure waits for that pass.
func (w *scanEntity) matchNew(ctx workflow.Context, runners []string, res *ScanRunResult, cause string) {
	if len(runners) == 0 || !slices.ContainsFunc(res.Objects, func(o ScanObject) bool { return strings.HasPrefix(o.Key, "sbom/") }) {
		return
	}
	for _, r := range runners {
		err := workflow.ExecuteActivity(matchOptions(ctx), MatchSBOMsActivity, &MatchSBOMsInput{
			Runner: r, Pass: res.ScanID, RepoID: w.s.RepoID, CauseKey: cause,
		}).Get(ctx, nil)
		if err != nil {
			workflow.GetLogger(ctx).Warn("matching the new SBOM failed; the next pass will", "repo_id", w.s.RepoID, "runner", r, "error", err)
		}
	}
}

// failed schedules the scan again after an activity error: min(5 min ×
// 2^n, cadence) from now. The error is logged, not returned: the entity
// lives on.
func (w *scanEntity) failed(ctx workflow.Context, err error) error {
	workflow.GetLogger(ctx).Warn("scan failed", "repo_id", w.s.RepoID, "failures", w.s.Failures+1, "error", err)
	w.s.NextDue = workflow.Now(ctx).Add(backoff(w.s.Failures, w.cadence))
	w.s.Failures++
	return nil
}

// acquire takes the installation's budget lease, then a capacity/scans
// lease. A scan denied capacity gives the budget lease back before it
// waits.
func (w *scanEntity) acquire(ctx workflow.Context, prio Priority, installationID int64) (leases, error) {
	denials := 0
	for {
		inst, err := w.acquireBudget(ctx, prio, installationID)
		if err != nil {
			return leases{}, err
		}
		res, err := w.tryAcquire(ctx, prio, installationID, AcquireCapacityActivity)
		if err == nil && res.Granted {
			return leases{installation: inst, capacity: res.LeaseID}, nil
		}
		if err != nil {
			workflow.GetLogger(ctx).Warn("acquire scan capacity failed", "error", err)
		}
		w.report(ctx, installationID, leases{installation: inst})
		if err := workflow.Sleep(ctx, capacityBackoff(denials, w.s.RepoID)); err != nil {
			return leases{}, err
		}
		denials++
	}
}

// acquireBudget takes a budget lease, sleeping to each retryAt.
func (w *scanEntity) acquireBudget(ctx workflow.Context, prio Priority, installationID int64) (string, error) {
	for {
		res, err := w.tryAcquire(ctx, prio, installationID, AcquireBudgetActivity)
		wait := backoffBase
		switch {
		case err != nil:
			workflow.GetLogger(ctx).Warn("acquire scan budget failed", "error", err)
		case res.Granted:
			return res.LeaseID, nil
		default:
			wait = max(res.RetryAt.Sub(workflow.Now(ctx)), time.Second)
		}
		if err := workflow.Sleep(ctx, wait); err != nil {
			return "", err
		}
	}
}

// tryAcquire sends one acquire through the named activity, with its own
// UpdateID.
func (w *scanEntity) tryAcquire(ctx workflow.Context, prio Priority, installationID int64, activity string) (AcquireResult, error) {
	holder := ScanWorkflowID(w.s.RepoID)
	w.acquires++
	var res AcquireResult
	err := workflow.ExecuteActivity(shortOptions(ctx, prio, installationID), activity, &AcquireInput{
		InstallationID: installationID,
		UpdateID:       fmt.Sprintf("%s/%s/acquire-%d", holder, workflow.GetInfo(ctx).WorkflowExecution.RunID, w.acquires),
		Request:        AcquireRequest{Holder: holder, Priority: prio},
	}).Get(ctx, &res)
	return res, err
}

// report closes the leases. A scan's spend is one mint and one tarball
// request; the budget reads /rate_limit itself, so the report carries
// no readings.
func (*scanEntity) report(ctx workflow.Context, installationID int64, l leases) {
	err := workflow.SignalExternalWorkflow(ctx, InstallationWorkflowID(installationID), "", ReportSignal,
		Report{LeaseID: l.installation}).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("report not delivered; the lease TTL will reclaim it", "lease", l.installation, "error", err)
	}
	if l.capacity == "" {
		return
	}
	err = workflow.SignalExternalWorkflow(ctx, ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: l.capacity}).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("capacity report not delivered; the lease TTL will reclaim it", "lease", l.capacity, "error", err)
	}
}

// continueAsNew carries the state over once buffered signals are
// applied.
func (w *scanEntity) continueAsNew(ctx workflow.Context) error {
	w.drain(ctx)
	next := w.s
	next.Iterations = 0
	return workflow.NewContinueAsNewError(ctx, ScanWorkflowName, &next)
}
