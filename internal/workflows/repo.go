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
	"hash/fnv"
	"slices"
	"strconv"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// RepoWorkflow constants (DESIGN-0001 OQ10).
const (
	// MaxIterations is how many runs one execution makes before it
	// continues as new.
	MaxIterations = 100
	// StallLimit is how many zero-progress timeouts in a row are rerun
	// before the repository is recorded stalled.
	StallLimit = 3
	// RerunLimit caps reruns in a row after timeouts.
	RerunLimit = 5
	// AbsenceFactor times the discovery interval without a discovered
	// signal starts CheckRepo.
	AbsenceFactor = 3

	backoffBase    = 5 * time.Minute
	pendingBackoff = 30 * time.Minute

	// capacityBackoffBase doubles on each consecutive capacity denial up
	// to capacityBackoffMax (IMPL-0002 OQ6): a full cluster cap clears as
	// runs finish, unlike a pod that never starts.
	capacityBackoffBase = time.Minute
	capacityBackoffMax  = 30 * time.Minute

	// capacityLeaseChange gates the capacity lease, so RepoWorkflows
	// started before it replay without the AcquireCapacity activity.
	capacityLeaseChange = "capacity-lease"

	// sandboxChange gates NeedsSandbox handling and the Sandboxed search
	// attribute (IMPL-0006 task 8.3), so RepoWorkflows started before it
	// replay as they ran: a NeedsSandbox error backs off like any failure.
	sandboxChange = "sandbox-1"

	// annotateChange gates the generated package rules (IMPL-0007 13.2):
	// an execution at version 1 asks the plan before each run for them
	// and passes them to the run. RepoWorkflows started before it replay
	// as they ran; the change adds no command to their sequence.
	annotateChange = "annotate-rules"

	// policyChange gates the security policy (IMPL-0007 15.3): an
	// execution at version 1 asks the plan before each run for its
	// policy decision and passes it to the run. Earlier executions replay
	// as they ran; the change adds no command to their sequence.
	policyChange = "security-policy"

	// scheduleChange gates the schedule cadence and the stale signal
	// (IMPL-0010): an execution from before it keeps the one cadence,
	// and its history gains no command.
	scheduleChange = "schedule-cadence"

	// writeFailedChange gates the rule for a run that wrote and then
	// failed (IMPL-0011): an execution from before it retries such a
	// run as any infrastructure error, and its history gains no command.
	writeFailedChange = "write-failed-no-retry"
)

// repo is RepoWorkflow's state within one execution.
type repo struct {
	s       RepoState
	cadence time.Duration
	// scheduleCadence is the last plan's ScheduleCadence, and scheduleV
	// scheduleChange's version for this execution.
	scheduleCadence time.Duration
	scheduleV       workflow.Version
	// writeFailedV is writeFailedChange's version for this execution.
	writeFailedV workflow.Version

	discovered workflow.ReceiveChannel
	recheck    workflow.ReceiveChannel
	event      workflow.ReceiveChannel
	changed    workflow.ReceiveChannel

	// settle and minInterval schedule events, from the last PlanRun.
	settle, minInterval time.Duration
	// lastStart is the last run attempt's start, min_interval's base.
	lastStart time.Time
	// runReason is the event reason of the run wait returned for, if any.
	runReason string
	// onboarding is set for a workflow started by a changed signal until
	// CheckRepo confirms the repository.
	onboarding bool

	// nextCheck delays the absence check after a CheckRepo failure.
	nextCheck time.Time
	// acquires numbers acquire Updates for their UpdateIDs.
	acquires int
	phase    string
	// budgetWaitUntil is the end of the current budget wait; zero when
	// none. Only the state Query reads it.
	budgetWaitUntil time.Time

	// sandboxV is sandboxChange's version for this execution.
	sandboxV workflow.Version
	// sandboxed is the last plan's Sandboxed.
	sandboxed bool
	// floorManagers and wouldSandbox are the last plan's floor evidence,
	// passed to the run for its log (IMPL-0006 task 9.4).
	floorManagers []string
	wouldSandbox  bool
	// needsSandbox is set when the last run had no sandbox; the
	// repository waits in PhaseNeedsSandbox.
	needsSandbox bool

	// recordV is storeRecordChange's version; record is the last plan's
	// Record. records are store activities still in flight.
	recordV workflow.Version
	record  bool
	records []workflow.Future
	// backfillV is storeBackfillChange's version. adopt is set when a
	// discovered signal says the store is on and this execution neither
	// records nor has recorded its onboarding (it predates the
	// store-record gate, or the store was off when it started): it
	// continues as new, and the new execution backfills.
	backfillV workflow.Version
	adopt     bool

	// annotateV is annotateChange's version; rules are the last run
	// plan's generated package rules.
	annotateV workflow.Version
	rules     []PackageRule

	// policyV is policyChange's version; policy is the last run plan's
	// policy decision.
	policyV workflow.Version
	policy  *RunPolicy
}

// RepoWorkflow owns one repository: it waits for its due time, a
// recheck or a webhook event, takes a lease from the installation's
// budget, runs Renovate once per lease, reports the spend, and decides
// the next run from the outcome (DESIGN-0001 § RepoWorkflow, §
// Convergence and stall; DESIGN-0003 § RepoWorkflow: event and changed).
// It ends only when the repository is confirmed gone or offboarded, and
// continues as new to bound its history.
func RepoWorkflow(ctx workflow.Context, in *RepoState) error {
	r := &repo{
		s:          *in,
		discovered: workflow.GetSignalChannel(ctx, DiscoveredSignal),
		recheck:    workflow.GetSignalChannel(ctx, RecheckSignal),
		event:      workflow.GetSignalChannel(ctx, EventSignal),
		changed:    workflow.GetSignalChannel(ctx, ChangedSignal),
	}
	if r.s.Platform == "" {
		r.s.Platform = Platform
	}
	if r.s.LastRun != nil {
		r.lastStart = r.s.LastRun.StartedAt
	}
	if err := workflow.SetQueryHandler(ctx, StateQuery, func() (RepoView, error) { return r.view(ctx), nil }); err != nil {
		return err
	}
	r.sandboxV = workflow.GetVersion(ctx, sandboxChange, workflow.DefaultVersion, 1)
	r.recordV = workflow.GetVersion(ctx, storeRecordChange, workflow.DefaultVersion, 1)
	r.backfillV = workflow.GetVersion(ctx, storeBackfillChange, workflow.DefaultVersion, 1)
	r.annotateV = workflow.GetVersion(ctx, annotateChange, workflow.DefaultVersion, 1)
	r.policyV = workflow.GetVersion(ctx, policyChange, workflow.DefaultVersion, 1)
	r.scheduleV = workflow.GetVersion(ctx, scheduleChange, workflow.DefaultVersion, 1)
	r.writeFailedV = workflow.GetVersion(ctx, writeFailedChange, workflow.DefaultVersion, 1)
	if err := r.plan(ctx, PriorityNormal, false); err != nil {
		return err
	}
	r.firstDue(ctx)
	r.backfill(ctx)
	r.upsert(ctx, PhaseWaiting)

	for {
		if r.s.Iterations >= MaxIterations || workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
			return r.continueAsNew(ctx)
		}
		prio, end := r.wait(ctx)
		if end {
			r.flushRecords(ctx)
			return nil
		}
		if r.adopt {
			workflow.GetLogger(ctx).Info("continuing as new to record to the store", "repo_id", r.s.RepoID)
			return r.continueAsNew(ctx)
		}
		links := r.s.Links
		r.s.Links = TraceLinks{}
		rctx, run := startUnit(ctx, UnitRun, &r.s.Unit, &links)
		end, err := r.runOnce(rctx, prio)
		run.End(ctx, err)
		if err != nil {
			return err
		}
		if end {
			r.flushRecords(ctx)
			return nil
		}
		r.upsert(ctx, r.idlePhase())
	}
}

// view is the state Query's answer.
func (r *repo) view(ctx workflow.Context) RepoView {
	v := RepoView{RepoState: r.s, Phase: r.phase}
	switch {
	case r.phase == PhaseRunning:
		v.RunningSince = r.lastStart
	case r.phase == PhaseAcquiring && r.budgetWaitUntil.After(workflow.Now(ctx)):
		v.Phase, v.BudgetWaitUntil = PhaseWaitingBudget, r.budgetWaitUntil
	}
	return v
}

// idlePhase is the phase between runs: needs-sandbox after a run that
// had no sandbox, waiting otherwise.
func (r *repo) idlePhase() string {
	if r.needsSandbox {
		return PhaseNeedsSandbox
	}
	return PhaseWaiting
}

// firstDue sets a new execution's NextDue. A workflow started by
// SignalWithStart(changed) runs CheckRepo first and the changed's event
// schedules its first run, so it skips the jitter; others are jittered
// over the cadence. A first execution logs its onboarding.
func (r *repo) firstDue(ctx workflow.Context) {
	fresh := workflow.GetInfo(ctx).ContinuedExecutionRunID == "" && r.s.LastRun == nil
	scheduled := false
	switch {
	case r.changed.Len() > 0:
		r.onboarding = fresh
		if r.s.NextDue.IsZero() {
			r.s.NextDue = workflow.Now(ctx).Add(r.cadence)
			scheduled = true
		}
	case r.s.NextDue.IsZero():
		r.s.NextDue = workflow.Now(ctx).Add(firstDueJitter(r.s.RepoID, r.cadence))
		scheduled = true
	}
	if fresh && !r.onboarding {
		workflow.GetLogger(ctx).Info("onboarded", "repo_id", r.s.RepoID, "via", ViaDiscovery)
		r.noteOnboarded(ctx, ViaDiscovery, "")
	}
	if scheduled {
		r.noteScheduled(ctx, r.s.NextDue, PriorityNormal, "")
	}
}

// firstDueJitter spreads new repositories over the cadence by a hash of
// the repository id, so the fleet does not run at once and restarts do
// not cluster (OQ4).
func firstDueJitter(repoID int64, cadence time.Duration) time.Duration {
	if cadence <= 0 {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.FormatInt(repoID, 10)))
	return time.Duration(h.Sum64() % uint64(cadence)) //nolint:gosec // G115: below cadence, which is an int64
}

// plan asks PlanRun for the profile and cadence: config never travels in
// a payload, so resolution runs in an activity. forRun is the plan just
// before a run, which also asks for the generated package rules.
func (r *repo) plan(ctx workflow.Context, p Priority, forRun bool) error {
	var plan RunPlan
	in := &PlanRunInput{
		InstallationID: r.s.InstallationID, Extends: r.s.Extends, Managers: r.s.Managers,
		RepoID: r.s.RepoID, DefaultBranch: r.s.DefaultBranch,
		Annotate: forRun && r.annotateV >= 1,
	}
	if forRun && r.policyV >= 1 {
		in.Policy, in.Slug, in.OwnApproval = true, r.s.Slug, r.s.OwnApproval
	}
	err := workflow.ExecuteActivity(shortOptions(ctx, p, r.s.InstallationID), PlanRunActivity, in).Get(ctx, &plan)
	if err != nil {
		return fmt.Errorf("plan run: %w", err)
	}
	r.s.Profile, r.cadence = plan.Profile, plan.Cadence
	r.scheduleCadence = plan.ScheduleCadence
	r.settle, r.minInterval = plan.Settle, plan.MinInterval
	r.sandboxed = plan.Sandboxed
	r.floorManagers, r.wouldSandbox = plan.FloorManagers, plan.FloorRaised && !plan.Sandboxed
	r.record = plan.Record
	if r.annotateV >= 1 {
		r.rules = plan.PackageRules
	}
	if r.policyV >= 1 {
		r.policy = plan.Policy
	}
	return nil
}

// wait blocks until the repository is due, rechecked or an event's run
// is due. It applies discovered and event signals, handles changed
// signals and runs the absence check meanwhile; end is true when
// CheckRepo confirmed the repository gone or offboarded. A pending
// changed is handled before the due check, so a workflow it started runs
// CheckRepo before any run.
func (r *repo) wait(ctx workflow.Context) (prio Priority, end bool) {
	r.runReason = ""
	for {
		if c, ok := r.takeChanged(); ok {
			if r.handleChanged(ctx, &c) {
				return 0, true
			}
			continue
		}
		r.drainEvents(ctx)
		now := workflow.Now(ctx)
		if r.drainRecheck(ctx) {
			return PriorityHigh, false
		}
		at, atPrio, reason := r.due()
		if !at.After(now) {
			r.runReason = reason
			return atPrio, false
		}
		tctx, cancel := workflow.WithCancel(ctx)
		sel := workflow.NewSelector(ctx)
		fired := ""
		sel.AddFuture(workflow.NewTimer(tctx, at.Sub(now)), func(workflow.Future) { fired = "due" })
		if at, ok := r.absentAt(); ok {
			sel.AddFuture(workflow.NewTimer(tctx, max(at.Sub(now), 0)), func(workflow.Future) { fired = "absent" })
		}
		sel.AddReceive(r.recheck, func(c workflow.ReceiveChannel, _ bool) {
			var rc Recheck
			c.Receive(ctx, &rc)
			r.noteRecheck(ctx, &rc)
			fired = "recheck"
		})
		sel.AddReceive(r.discovered, func(c workflow.ReceiveChannel, _ bool) {
			var d Discovered
			c.Receive(ctx, &d)
			r.applyDiscovered(&d, workflow.Now(ctx))
			fired = "discovered"
		})
		// event and changed are received at the top of the loop.
		sel.AddReceive(r.event, func(workflow.ReceiveChannel, bool) { fired = "event" })
		sel.AddReceive(r.changed, func(workflow.ReceiveChannel, bool) { fired = "changed" })
		sel.Select(ctx)
		cancel()

		switch fired {
		case "due":
			r.runReason = reason
			return atPrio, false
		case "recheck":
			return PriorityHigh, false
		case "discovered":
			if r.adopt {
				return 0, false
			}
		case "absent":
			if gone := r.checkRepo(ctx); gone {
				return 0, true
			}
		}
	}
}

// drainRecheck consumes buffered rechecks, recording each; true when
// there was one. A recheck with no payload decodes to the zero Recheck.
func (r *repo) drainRecheck(ctx workflow.Context) bool {
	got := false
	for {
		var rc Recheck
		if !r.recheck.ReceiveAsync(&rc) {
			return got
		}
		got = true
		r.noteRecheck(ctx, &rc)
	}
}

func (r *repo) applyDiscovered(d *Discovered, now time.Time) {
	if d.Slug != "" {
		r.s.Slug = d.Slug
	}
	if d.DefaultBranch != "" {
		r.s.DefaultBranch = d.DefaultBranch
	}
	if d.InstallationID != 0 {
		r.s.InstallationID = d.InstallationID
	}
	if d.DiscoveryInterval > 0 {
		r.s.DiscoveryInterval = d.DiscoveryInterval
	}
	r.s.Extends = d.Extends
	r.s.OwnApproval = d.OwnApproval
	r.s.LastSeen = now
	r.nextCheck = time.Time{}
	if d.Record && !r.s.Recorded {
		r.adopt = true
	}
}

// absentAt is when the absence check is due: LastSeen + 3 × the
// discovery interval, or later after a failed check.
func (r *repo) absentAt() (time.Time, bool) {
	if r.s.DiscoveryInterval <= 0 || r.s.LastSeen.IsZero() {
		return time.Time{}, false
	}
	at := r.s.LastSeen.Add(AbsenceFactor * r.s.DiscoveryInterval)
	if r.nextCheck.After(at) {
		at = r.nextCheck
	}
	return at, true
}

// checkRepo runs CheckRepo after discovery stopped seeing the
// repository. Gone or no config ends the workflow; present refreshes the
// slug, branch and extends and resets LastSeen; a failure retries after
// another discovery interval, so an outage never looks like an
// offboarding.
func (r *repo) checkRepo(ctx workflow.Context) (gone bool) {
	res, err := r.check(ctx)
	now := workflow.Now(ctx)
	if err != nil {
		workflow.GetLogger(ctx).Warn("CheckRepo failed; keeping the repository", "error", err)
		r.nextCheck = now.Add(r.s.DiscoveryInterval)
		return false
	}
	switch res.State {
	case RepoGone, RepoNoConfig:
		workflow.GetLogger(ctx).Info("offboarded", "repo_id", r.s.RepoID, "reason", res.State, "state", res.State)
		r.noteOffboarded(ctx, res.State, "")
		return true
	default:
		workflow.GetMetricsHandler(ctx).Counter(MetricDiscoveryMissed).Inc(1)
		if res.Slug != "" {
			r.s.Slug, r.s.DefaultBranch = res.Slug, res.DefaultBranch
		}
		r.s.Extends = res.Extends
		r.s.OwnApproval = res.OwnApproval
		r.s.LastSeen = now
		r.nextCheck = time.Time{}
		return false
	}
}

// check runs the CheckRepo activity in the checking phase.
func (r *repo) check(ctx workflow.Context) (*CheckRepoResult, error) {
	r.upsert(ctx, PhaseChecking)
	defer func() { r.upsert(ctx, r.idlePhase()) }()
	var res CheckRepoResult
	err := workflow.ExecuteActivity(shortOptions(ctx, PriorityNormal, r.s.InstallationID), CheckRepoActivity,
		&CheckRepoInput{InstallationID: r.s.InstallationID, RepoID: r.s.RepoID}).Get(ctx, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// runOnce takes leases and runs until one attempt has an outcome the
// convergence table decides on. end is true when the outcome offboards
// the repository.
func (r *repo) runOnce(ctx workflow.Context, prio Priority) (end bool, err error) {
	// The run covers any pending event; events that arrive during it stay
	// buffered and schedule one more run after it.
	r.clearEvent()
	r.needsSandbox = false
	countEventRun(ctx, r.runReason)
	if err := r.plan(ctx, prio, true); err != nil {
		return false, err
	}
	backoffs := 0
	for {
		queued := workflow.Now(ctx)
		l, err := r.acquire(ctx, prio)
		if err != nil {
			return false, err
		}
		r.upsert(ctx, PhaseRunning)
		start := workflow.Now(ctx)
		r.lastStart = start
		r.s.Iterations++
		var res RunResult
		runErr := workflow.ExecuteActivity(runOptions(ctx, prio, r.s.InstallationID), RunRenovateActivity, &RunInput{
			RepoID: r.s.RepoID, Slug: r.s.Slug, DefaultBranch: r.s.DefaultBranch, InstallationID: r.s.InstallationID,
			Profile: r.s.Profile, LeaseID: l.installation, Attempt: r.s.Iterations,
			FloorManagers: r.floorManagers, WouldSandbox: r.wouldSandbox, PackageRules: r.rules, Policy: r.policy,
		}).Get(ctx, &res)

		a := attemptOf(runErr, &res)
		r.report(ctx, l, &a)
		if a.result != nil {
			r.s.Managers = mergeManagers(r.s.Managers, a.result.Managers)
		}
		switch {
		case a.outcome != "":
			rerun, offboard := r.decide(ctx, &a, start)
			r.recordRun(ctx, &a, queued, start)
			if offboard {
				r.noteOffboarded(ctx, a.result.RepositoryResult, "")
				return true, nil
			}
			if !rerun {
				r.noteScheduled(ctx, r.s.NextDue, PriorityNormal, r.dueReason())
				return false, nil
			}
		case a.needsSandbox && r.sandboxV >= 1:
			r.waitForSandbox(ctx, a.reason, start)
			r.noteScheduled(ctx, r.s.NextDue, PriorityNormal, "")
			return false, nil
		case a.rateLimited:
			r.upsert(ctx, PhaseBackoff)
			if err := workflow.Sleep(ctx, max(a.retryAt.Sub(workflow.Now(ctx)), 0)); err != nil {
				return false, err
			}
		case r.writeFailedV >= 1 && a.wroteThenFailed():
			r.writeFailed(ctx, &a, queued, start)
			return false, nil
		default:
			if err := r.backOff(ctx, &a, backoffs); err != nil {
				return false, err
			}
			backoffs++
		}
		r.upsert(ctx, PhaseAcquiring)
	}
}

// backOff sleeps before the nth retry of a run that failed without
// changing anything: up to a cadence, or pendingBackoff for a pod that
// never started.
func (r *repo) backOff(ctx workflow.Context, a *attempt, n int) error {
	r.upsert(ctx, PhaseBackoff)
	limit := r.cadence
	if a.pending {
		limit = pendingBackoff
	}
	return workflow.Sleep(ctx, backoff(n, limit))
}

// writeFailed handles a run that changed a branch or a pull request and
// then ended in an infrastructure error (IMPL-0011, issue #92). It is
// not run again at once, as a run that did nothing is: each retry would
// push again. It is recorded as Failed and the repository waits a whole
// cadence, never the schedule cadence. From the second such run in a
// row it is counted, for the alert.
func (r *repo) writeFailed(ctx workflow.Context, a *attempt, queued, start time.Time) {
	a.outcome, a.progress = OutcomeFailed, a.result.Progress
	r.s.LastRun = &RunSummary{
		Outcome: OutcomeFailed, RepositoryResult: a.result.RepositoryResult,
		StartedAt: start, FinishedAt: workflow.Now(ctx), Progress: a.progress,
	}
	r.s.NextDue = start.Add(r.cadence)
	r.s.ConsecutiveReruns = 0
	r.s.WriteFailures++
	workflow.GetLogger(ctx).Warn("repository_event",
		"event", EventWriteFailed, "repo_id", r.s.RepoID, "slug", r.s.Slug, "profile", r.s.Profile,
		"result", a.result.RepositoryResult, "reason", a.reason, "consecutive", r.s.WriteFailures)
	if r.s.WriteFailures >= WriteFailedAlertAfter {
		workflow.GetMetricsHandler(ctx).Counter(MetricReposWriteFailed).Inc(1)
	}
	r.recordRun(ctx, a, queued, start)
	r.noteScheduled(ctx, r.s.NextDue, PriorityNormal, "")
}

// waitForSandbox handles a run that had no sandbox (IMPL-0006 task
// 8.3): the repository_event line (OQ6), and no retry until the next
// cadence; a recheck runs it again at once.
func (r *repo) waitForSandbox(ctx workflow.Context, reason string, start time.Time) {
	workflow.GetLogger(ctx).Warn("repository_event",
		"event", PhaseNeedsSandbox, "repo_id", r.s.RepoID, "slug", r.s.Slug, "profile", r.s.Profile, "reason", reason)
	r.needsSandbox = true
	r.s.NextDue = start.Add(r.cadence)
	r.s.ConsecutiveReruns = 0
}

// held reports whether the next run is due on the schedule cadence:
// the last successful run held an update for its schedule, and the App
// has a schedule cadence shorter than its cadence.
func (r *repo) held() bool {
	return r.scheduleV >= 1 && !r.s.HeldSince.IsZero() && r.scheduleCadence > 0 && r.scheduleCadence < r.cadence
}

// nextCadence is the time from a run's start to the next: the schedule
// cadence while an update is held by a Renovate schedule, so a schedule
// window is met, and the cadence otherwise (IMPL-0010).
func (r *repo) nextCadence() time.Duration {
	if r.held() {
		return r.scheduleCadence
	}
	return r.cadence
}

// dueReason is the recorded reason of the run nextCadence scheduled.
func (r *repo) dueReason() string {
	if r.held() {
		return DueReasonSchedule
	}
	return ""
}

// noteHeld keeps HeldSince after a successful run: set from the first
// run that reports an update held by a schedule, cleared by one that
// reports none. A run with no parsed report says nothing either way.
// A streak older than ScheduleStaleAfter is counted and logged once:
// its window is never met, whatever the reason.
func (r *repo) noteHeld(ctx workflow.Context, a *attempt, start time.Time) {
	if r.scheduleV < 1 || a.result == nil || a.result.ReportMissing {
		return
	}
	if !ScheduleHeld(a.result.Tuples) {
		r.s.HeldSince, r.s.HeldStale = time.Time{}, false
		return
	}
	if r.s.HeldSince.IsZero() {
		r.s.HeldSince = start
	}
	if r.s.HeldStale || start.Sub(r.s.HeldSince) <= ScheduleStaleAfter {
		return
	}
	r.s.HeldStale = true
	workflow.GetMetricsHandler(ctx).Counter(MetricReposScheduleStale).Inc(1)
	workflow.GetLogger(ctx).Warn("repository_event",
		"event", EventScheduleStale, "repo_id", r.s.RepoID, "slug", r.s.Slug,
		"held_since", r.s.HeldSince.UTC().Format(time.RFC3339), "schedule_cadence", r.scheduleCadence.String())
}

// backoff is min(5 min × 2^n, limit).
func backoff(n int, limit time.Duration) time.Duration {
	d := backoffBase
	for range n {
		d *= 2
		if limit > 0 && d >= limit {
			return limit
		}
	}
	if limit > 0 && d > limit {
		return limit
	}
	return d
}

// attempt is one RunRenovate return, sorted into the four cases.
type attempt struct {
	// outcome is set for a RunResult or a timeout (TimedOut).
	outcome  Outcome
	result   *RunResult
	progress Progress
	pending  bool
	// rateLimited is a rate-limited error; retryAt is its pause.
	rateLimited bool
	retryAt     time.Time
	// needsSandbox is a NeedsSandbox error; reason is its message, as
	// it is for an infrastructure error.
	needsSandbox bool
	reason       string
	// infrastructure is an infrastructure error other than pending.
	infrastructure bool
}

// wroteThenFailed reports an infrastructure error from a run that had
// already changed a branch or a pull request: running it again would
// change them again.
func (a *attempt) wroteThenFailed() bool {
	return a.infrastructure && a.result != nil && a.result.Progress.BranchesChanged+a.result.Progress.PRsChanged > 0
}

// attemptOf sorts RunRenovate's return (DESIGN-0001 § RepoWorkflow step
// 3): a result; pending; a timeout with the last heartbeat's progress;
// any other error, rate-limited ones with their retryAt.
func attemptOf(err error, res *RunResult) attempt {
	if err == nil {
		return attempt{outcome: res.Outcome, result: res, progress: res.Progress}
	}
	var timeout *temporal.TimeoutError
	if errors.As(err, &timeout) {
		a := attempt{outcome: OutcomeTimedOut}
		if timeout.HasLastHeartbeatDetails() {
			if err := timeout.LastHeartbeatDetails(&a.progress); err != nil {
				a.progress = Progress{}
			}
		}
		return a
	}
	var a attempt
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) {
		return a
	}
	switch appErr.Type() {
	case ErrTypeNeedsSandbox:
		a.needsSandbox, a.reason = true, appErr.Message()
		var partial RunResult
		if appErr.Details(&partial) == nil {
			a.result = &partial
		}
	case ErrTypePending:
		a.pending = true
		var partial RunResult
		if appErr.Details(&partial) == nil {
			a.result = &partial
		}
	case ErrTypeRateLimited:
		var rl RateLimited
		var partial RunResult
		if appErr.Details(&rl, &partial) == nil {
			a.result = &partial
		} else if err := appErr.Details(&rl); err != nil {
			rl = RateLimited{}
		}
		a.rateLimited, a.retryAt = true, rl.RetryAt
	default:
		a.infrastructure, a.reason = appErr.Type() == ErrTypeInfrastructure, appErr.Message()
		var partial RunResult
		if appErr.Details(&partial) == nil {
			a.result = &partial
		}
	}
	return a
}

// leases are the grants one run holds: the installation's budget lease
// and, with a cluster cap, the CapacityWorkflow's.
type leases struct {
	installation string
	capacity     string
}

// acquire takes the installation lease, sleeping to each retryAt the
// budget returns, then a capacity lease. A run denied capacity gives the
// installation lease back before it waits, so a full cluster cap holds
// none of an installation's budget.
func (r *repo) acquire(ctx workflow.Context, prio Priority) (leases, error) {
	denials := 0
	for {
		inst, err := r.acquireFrom(ctx, prio, AcquireBudgetActivity)
		if err != nil {
			return leases{}, err
		}
		if workflow.GetVersion(ctx, capacityLeaseChange, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
			return leases{installation: inst}, nil
		}
		res, err := r.tryAcquire(ctx, prio, AcquireCapacityActivity)
		if err == nil && res.Granted {
			return leases{installation: inst, capacity: res.LeaseID}, nil
		}
		if err != nil {
			workflow.GetLogger(ctx).Warn("acquire capacity failed", "error", err)
		}
		r.report(ctx, leases{installation: inst}, &attempt{})
		r.upsert(ctx, PhaseWaitingCapacity)
		wait := capacityBackoff(denials, r.s.RepoID)
		if denials == 0 {
			r.noteState(ctx, KindRunCapacityDenied, "waiting for cluster capacity", workflow.Now(ctx).Add(wait))
		}
		if err := workflow.Sleep(ctx, wait); err != nil {
			return leases{}, err
		}
		denials++
		r.upsert(ctx, PhaseAcquiring)
	}
}

// acquireFrom takes a lease through the named acquire activity, sleeping
// to each retryAt it returns.
func (r *repo) acquireFrom(ctx workflow.Context, prio Priority, activity string) (string, error) {
	r.upsert(ctx, PhaseAcquiring)
	waited := false
	for {
		res, err := r.tryAcquire(ctx, prio, activity)
		var wait time.Duration
		switch {
		case err != nil:
			workflow.GetLogger(ctx).Warn("acquire failed", "error", err)
			wait = backoffBase
		case res.Granted:
			r.budgetWaitUntil = time.Time{}
			return res.LeaseID, nil
		default:
			wait = max(res.RetryAt.Sub(workflow.Now(ctx)), time.Second)
			if activity == AcquireBudgetActivity {
				r.budgetWaitUntil = workflow.Now(ctx).Add(wait)
			}
			if !waited && activity == AcquireBudgetActivity {
				r.noteState(ctx, KindRunBudgetWait, "waiting for the installation's rate-limit budget", res.RetryAt)
			}
			waited = true
		}
		if err := workflow.Sleep(ctx, wait); err != nil {
			return "", err
		}
	}
}

// tryAcquire sends one acquire through the named activity. Each call has
// its own UpdateID, so a retried activity returns the first answer and a
// new call asks again.
func (r *repo) tryAcquire(ctx workflow.Context, prio Priority, activity string) (AcquireResult, error) {
	holder := RepoWorkflowID(r.s.RepoID)
	r.acquires++
	var res AcquireResult
	err := workflow.ExecuteActivity(shortOptions(ctx, prio, r.s.InstallationID), activity, &AcquireInput{
		InstallationID: r.s.InstallationID,
		UpdateID:       fmt.Sprintf("%s/%s/acquire-%d", holder, workflow.GetInfo(ctx).WorkflowExecution.RunID, r.acquires),
		Request:        AcquireRequest{Holder: holder, Priority: prio},
	}).Get(ctx, &res)
	return res, err
}

// capacityBackoff is min(1 min × 2^n, 30 min) plus up to a tenth more,
// spread by the repository id so denied runs do not return together.
func capacityBackoff(n int, repoID int64) time.Duration {
	d := capacityBackoffBase
	for range n {
		d *= 2
		if d >= capacityBackoffMax {
			d = capacityBackoffMax
			break
		}
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.FormatInt(repoID, 10) + "/" + strconv.Itoa(n)))
	return d + time.Duration(h.Sum64()%uint64(d/10)) //nolint:gosec // G115: d/10 is a positive int64
}

// report closes the leases: the installation's with the run's readings
// when it has both, and a retryAt for a rate-limited run, and the
// capacity lease when there is one. The report is the budget's rate
// reading; it costs no /rate_limit call.
func (r *repo) report(ctx workflow.Context, l leases, a *attempt) {
	rep := Report{LeaseID: l.installation}
	if res := a.result; res != nil && res.RateBefore != nil && res.RateAfter != nil {
		rep.Before, rep.After = res.RateBefore, res.RateAfter
	}
	if a.rateLimited {
		rep.RetryAt = a.retryAt
	}
	err := workflow.SignalExternalWorkflow(ctx, InstallationWorkflowID(r.s.InstallationID), "", ReportSignal, rep).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("report not delivered; the lease TTL will reclaim it", "lease", l.installation, "error", err)
	}
	if l.capacity == "" {
		return
	}
	err = workflow.SignalExternalWorkflow(ctx, CapacityWorkflowID, "", ReportSignal, Report{LeaseID: l.capacity}).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("capacity report not delivered; the lease TTL will reclaim it", "lease", l.capacity, "error", err)
	}
}

// decide applies the convergence table to an attempt with an outcome.
// rerun asks for a new lease at once; offboard ends the workflow.
func (r *repo) decide(ctx workflow.Context, a *attempt, start time.Time) (rerun, offboard bool) {
	now := workflow.Now(ctx)
	r.s.LastRun = &RunSummary{Outcome: a.outcome, StartedAt: start, FinishedAt: now, Progress: a.progress}
	if a.result != nil {
		r.s.LastRun.RepositoryResult = a.result.RepositoryResult
	}
	cadence := func() {
		r.s.NextDue = start.Add(r.nextCadence())
		r.s.ConsecutiveReruns = 0
	}
	metrics := workflow.GetMetricsHandler(ctx)
	switch a.outcome {
	case OutcomeSucceeded:
		r.s.StallCount = 0
		r.s.WriteFailures = 0
		r.noteHeld(ctx, a, start)
		cadence()
	case OutcomeTimedOut:
		progressed := a.progress.BranchesChanged+a.progress.PRsChanged > 0
		switch {
		case progressed && r.s.ConsecutiveReruns < RerunLimit:
			r.s.ConsecutiveReruns++
			return true, false
		case progressed:
			metrics.Counter(MetricReposIncomplete).Inc(1)
			workflow.GetLogger(ctx).Info("incomplete: rerun cap reached", "repo_id", r.s.RepoID)
			cadence()
		case r.s.StallCount < StallLimit:
			r.s.StallCount++
			r.s.ConsecutiveReruns++
			return true, false
		default:
			metrics.Counter(MetricReposStalled).Inc(1)
			workflow.GetLogger(ctx).Warn("stalled: no progress", "repo_id", r.s.RepoID, "stall_count", r.s.StallCount)
			r.noteState(ctx, KindRunStalled, "stalled: no progress", time.Time{})
			cadence()
		}
	case OutcomeSkipped:
		if a.result != nil && slices.Contains(OffboardResults, a.result.RepositoryResult) {
			workflow.GetLogger(ctx).Info("offboarded", "repo_id", r.s.RepoID, "result", a.result.RepositoryResult)
			return false, true
		}
		cadence()
	default: // OutcomeFailed
		cadence()
	}
	return false, false
}

// mergeManagers is the sorted union: Managers only ever grows.
func mergeManagers(have, add []string) []string {
	out := slices.Clone(have)
	for _, m := range add {
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	slices.Sort(out)
	return out
}

// upsert records the phase and the search attributes.
func (r *repo) upsert(ctx workflow.Context, phase string) {
	if phase == r.phase && phase != PhaseWaiting {
		return
	}
	r.phase = phase
	updates := []temporal.SearchAttributeUpdate{
		SearchInstallationID.ValueSet(r.s.InstallationID),
		SearchProfile.ValueSet(r.s.Profile),
		SearchPhase.ValueSet(phase),
		SearchNextDue.ValueSet(r.s.NextDue),
	}
	if r.s.LastRun != nil {
		updates = append(updates, SearchLastOutcome.ValueSet(string(r.s.LastRun.Outcome)))
	}
	if r.sandboxV >= 1 {
		updates = append(updates, SearchSandboxed.ValueSet(r.sandboxed))
	}
	if err := workflow.UpsertTypedSearchAttributes(ctx, updates...); err != nil {
		workflow.GetLogger(ctx).Warn("search attribute upsert failed", "error", err)
	}
}

// continueAsNew carries the state, with any buffered signals applied: a
// changed runs its CheckRepo (and may end the workflow instead), an
// event schedules its run in the carried state, a discovered refreshes
// the state, a recheck makes the next run due now.
func (r *repo) continueAsNew(ctx workflow.Context) error {
	for {
		c, ok := r.takeChanged()
		if !ok {
			break
		}
		if r.handleChanged(ctx, &c) {
			return nil
		}
	}
	r.drainEvents(ctx)
	var d Discovered
	for r.discovered.ReceiveAsync(&d) {
		r.applyDiscovered(&d, workflow.Now(ctx))
	}
	if r.drainRecheck(ctx) {
		r.s.NextDue = workflow.Now(ctx)
	}
	r.flushRecords(ctx)
	next := r.s
	next.Iterations = 0
	return workflow.NewContinueAsNewError(ctx, RepoWorkflowName, &next)
}
