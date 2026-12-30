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
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/workflow"
)

const testScheduleCadence = 2 * time.Hour

// held is a successful run whose report has one update outside its
// schedule.
func held() runReply {
	r := succeeded()
	r.res.Tuples = []UpdateTuple{
		{BranchName: "renovate/lodash-4.x", BranchResult: "no-work"},
		{BranchName: "renovate/hono-5.x", BranchResult: BranchNotScheduled},
	}
	return r
}

// schedulePlan is PlanRun's answer for an App with a schedule cadence.
func schedulePlan(scheduleCadence time.Duration) *RunPlan {
	return &RunPlan{Profile: "default", Cadence: testCadence, ScheduleCadence: scheduleCadence, Record: true}
}

func staleCount(p *rwProbe) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[MetricReposScheduleStale+"{app=,event=}"]
}

// While a run reports an update held by a schedule the next run is a
// schedule cadence away, recorded with the reason; a run that holds
// nothing goes back to the cadence (IMPL-0010 3.3, 3.4).
func TestRepoWorkflow_ScheduleCadence(t *testing.T) {
	t.Parallel()
	p := newRW(t, held(), held(), succeeded(), succeeded())
	p.plan = schedulePlan(testScheduleCadence)
	p.keepSeen(3 * testCadence)
	var afterHeld, afterClear RepoState
	p.env.RegisterDelayedCallback(func() { afterHeld = p.query() }, time.Hour)
	p.env.RegisterDelayedCallback(func() { afterClear = p.query() }, 2*testScheduleCadence+time.Hour)
	if err := p.run(state(t0), 3*testCadence); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	want := []time.Duration{testScheduleCadence, testScheduleCadence, testCadence}
	// A fifth run, out of script, ends the workflow; the first four count.
	if got := gaps(p.runAt); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Fatalf("gaps between runs = %v, want %v first", got, want)
	}
	if !afterHeld.HeldSince.Equal(p.runAt[0]) || !afterHeld.NextDue.Equal(p.runAt[0].Add(testScheduleCadence)) {
		t.Errorf("after a held run: HeldSince %v NextDue %v, want the run's start %v and start + schedule cadence",
			afterHeld.HeldSince, afterHeld.NextDue, p.runAt[0])
	}
	if !afterClear.HeldSince.IsZero() || afterClear.HeldStale || !afterClear.NextDue.Equal(p.runAt[2].Add(testCadence)) {
		t.Errorf("after a clear run: HeldSince %v NextDue %v, want none and start + cadence", afterClear.HeldSince, afterClear.NextDue)
	}
	var reasons []string
	for i := range p.recorded {
		if e := &p.recorded[i]; e.Kind == KindRepoRunScheduled && e.Scheduled != nil {
			reasons = append(reasons, e.Scheduled.Reason)
		}
	}
	// One per run: the two held runs, then the two clear ones.
	if wantReasons := []string{DueReasonSchedule, DueReasonSchedule, "", ""}; len(reasons) < len(wantReasons) ||
		!slices.Equal(reasons[:len(wantReasons)], wantReasons) {
		t.Errorf("recorded schedule reasons = %q, want %q first", reasons, wantReasons)
	}
	if n := staleCount(p); n != 0 {
		t.Errorf("stale count = %d, want 0", n)
	}
}

// A run that fails inside a streak says nothing about the schedule: the
// repository stays on the schedule cadence.
func TestRepoWorkflow_ScheduleCadenceAcrossFailedRun(t *testing.T) {
	t.Parallel()
	p := newRW(t, held(), failedRun(), succeeded())
	p.plan = schedulePlan(testScheduleCadence)
	p.keepSeen(2 * testCadence)
	if err := p.run(state(t0), 2*testCadence); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	want := []time.Duration{testScheduleCadence, testScheduleCadence, testCadence}
	if got := gaps(p.runAt); !slices.Equal(got, want) {
		t.Errorf("gaps between runs = %v, want %v", got, want)
	}
}

// A run whose report did not parse says nothing either: it neither
// starts nor ends a streak.
func TestRepoWorkflow_ScheduleCadenceReportMissing(t *testing.T) {
	t.Parallel()
	missing := succeeded()
	missing.res.ReportMissing = true
	p := newRW(t, held(), missing, succeeded())
	p.plan = schedulePlan(testScheduleCadence)
	p.keepSeen(2 * testCadence)
	if err := p.run(state(t0), 2*testCadence); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	want := []time.Duration{testScheduleCadence, testScheduleCadence, testCadence}
	if got := gaps(p.runAt); !slices.Equal(got, want) {
		t.Errorf("gaps between runs = %v, want %v", got, want)
	}
}

// With the schedule cadence off, or not below the cadence, a held
// repository runs once per cadence.
func TestRepoWorkflow_ScheduleCadenceOff(t *testing.T) {
	t.Parallel()
	for name, sc := range map[string]time.Duration{"off": 0, "equal to the cadence": testCadence} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newRW(t, held(), held())
			p.plan = schedulePlan(sc)
			p.keepSeen(2 * testCadence)
			if err := p.run(state(t0), testCadence+testCadence/2); err != nil && !isCanceled(err) {
				t.Fatalf("workflow: %v", err)
			}
			if got := gaps(p.runAt); !slices.Equal(got, []time.Duration{testCadence}) {
				t.Errorf("gaps between runs = %v, want one cadence", got)
			}
		})
	}
}

// An execution from before the change keeps the one cadence and no
// held state.
func TestRepoWorkflow_ScheduleVersionGate(t *testing.T) {
	t.Parallel()
	p := newRW(t, held(), held())
	p.plan = schedulePlan(testScheduleCadence)
	p.env.OnGetVersion(scheduleChange, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
	p.keepSeen(2 * testCadence)
	var mid RepoState
	p.env.RegisterDelayedCallback(func() { mid = p.query() }, time.Hour)
	if err := p.run(state(t0), testCadence+testCadence/2); err != nil && !isCanceled(err) {
		t.Fatalf("workflow: %v", err)
	}
	if got := gaps(p.runAt); !slices.Equal(got, []time.Duration{testCadence}) {
		t.Errorf("gaps between runs = %v, want one cadence on the old version", got)
	}
	if !mid.HeldSince.IsZero() {
		t.Errorf("HeldSince = %v on the old version, want zero", mid.HeldSince)
	}
}

// A streak older than ScheduleStaleAfter is counted once; a run that
// holds nothing ends it, and the next streak can be counted again
// (IMPL-0010 4.1, 4.4).
func TestRepoWorkflow_ScheduleStale(t *testing.T) {
	t.Parallel()
	const sc = 12 * time.Hour
	// 17 runs twelve hours apart span eight days; the 18th is past it.
	n := int(ScheduleStaleAfter/sc) + 4
	script := make([]runReply, 0, n+3)
	for range n {
		script = append(script, held())
	}
	script = append(script, succeeded(), held(), held())
	p := newRW(t, script...)
	p.plan = schedulePlan(sc)
	total := time.Duration(n)*sc + 3*testCadence
	p.keepSeen(total)
	var before, at, cleared RepoState
	p.env.RegisterDelayedCallback(func() { before = p.query() }, ScheduleStaleAfter+time.Hour)
	p.env.RegisterDelayedCallback(func() { at = p.query() }, ScheduleStaleAfter+sc+time.Hour)
	p.env.RegisterDelayedCallback(func() { cleared = p.query() }, time.Duration(n)*sc+time.Hour)
	var countAtStale, countAtClear int64
	p.env.RegisterDelayedCallback(func() { countAtStale = staleCount(p) }, ScheduleStaleAfter+sc+time.Hour)
	p.env.RegisterDelayedCallback(func() { countAtClear = staleCount(p) }, time.Duration(n)*sc+time.Hour)
	if err := p.run(state(t0), total); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	if before.HeldStale {
		t.Errorf("HeldStale at exactly %v, want only past it", ScheduleStaleAfter)
	}
	if !at.HeldStale || !at.HeldSince.Equal(p.runAt[0]) || countAtStale != 1 {
		t.Errorf("past the threshold: HeldStale %v HeldSince %v count %d, want stale since the first run, counted once",
			at.HeldStale, at.HeldSince, countAtStale)
	}
	if countAtClear != 1 {
		t.Errorf("count at the end of the streak = %d, want still 1", countAtClear)
	}
	if cleared.HeldStale || !cleared.HeldSince.IsZero() {
		t.Errorf("after a clear run: HeldStale %v HeldSince %v, want reset", cleared.HeldStale, cleared.HeldSince)
	}
}

// A carried streak that is already old is counted by the next held
// run, and the held state survives ContinueAsNew (IMPL-0010 3.5).
func TestRepoWorkflow_ScheduleStateCarried(t *testing.T) {
	t.Parallel()
	p := newRW(t, held())
	p.plan = schedulePlan(testScheduleCadence)
	in := state(t0)
	in.Iterations = MaxIterations - 1
	in.HeldSince = t0.Add(-ScheduleStaleAfter - time.Hour)
	p.keepSeen(2 * testCadence)
	err := p.run(in, 2*testCadence)
	var can *workflow.ContinueAsNewError
	if !errors.As(err, &can) {
		t.Fatalf("workflow: %v, want ContinueAsNew", err)
	}
	var next RepoState
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatal(err)
	}
	if !next.HeldSince.Equal(in.HeldSince) || !next.HeldStale {
		t.Errorf("carried HeldSince %v HeldStale %v, want %v and true", next.HeldSince, next.HeldStale, in.HeldSince)
	}
	if !next.NextDue.Equal(p.runAt[0].Add(testScheduleCadence)) {
		t.Errorf("carried NextDue = %v, want start + schedule cadence", next.NextDue)
	}
	if n := staleCount(p); n != 1 {
		t.Errorf("stale count = %d, want 1", n)
	}
}
