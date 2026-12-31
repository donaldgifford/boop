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

// wroteThenFailed is a run that pushed one branch and then ended with
// external-host-error, as RunRenovate returns it.
func wroteThenFailed() runReply {
	return appErr(ErrTypeInfrastructure, &RunResult{
		RepositoryResult: "external-host-error", Progress: Progress{BranchesChanged: 1},
		HostError: &HostError{Method: "PATCH", Host: "api.github.com", Path: "/repos/o/r/pulls/7", Code: "ECONNRESET"},
	})
}

func writeFailedCount(p *rwProbe) int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.counts[MetricReposWriteFailed+"{app=,event=}"]
}

// A run that pushed and then failed is not run again at once: the next
// run is a cadence later, the run is recorded as Failed, and from the
// second in a row it is counted. A Succeeded run clears the count
// (IMPL-0011 2.2, 2.4, 3.2).
func TestRepoWorkflow_WriteFailed(t *testing.T) {
	t.Parallel()
	p := newRW(t, wroteThenFailed(), wroteThenFailed(), succeeded(), wroteThenFailed())
	p.plan = &RunPlan{Profile: "default", Cadence: testCadence, Record: true}
	p.keepSeen(4 * testCadence)
	var first, second, cleared RepoState
	var countAfterFirst int64
	p.env.RegisterDelayedCallback(func() { first, countAfterFirst = p.query(), writeFailedCount(p) }, time.Hour)
	p.env.RegisterDelayedCallback(func() { second = p.query() }, testCadence+time.Hour)
	p.env.RegisterDelayedCallback(func() { cleared = p.query() }, 2*testCadence+time.Hour)
	if err := p.run(state(t0), 3*testCadence+time.Hour); err != nil && !isCanceled(err) {
		t.Fatalf("workflow: %v", err)
	}
	want := []time.Duration{testCadence, testCadence, testCadence}
	if got := gaps(p.runAt); !slices.Equal(got, want) {
		t.Fatalf("gaps between runs = %v, want a cadence each: no retry after a write", got)
	}
	if first.LastRun == nil || first.LastRun.Outcome != OutcomeFailed || first.LastRun.RepositoryResult != "external-host-error" ||
		first.LastRun.Progress.BranchesChanged != 1 {
		t.Errorf("last run after the first = %+v, want Failed, external-host-error, one branch", first.LastRun)
	}
	if first.WriteFailures != 1 || !first.NextDue.Equal(p.runAt[0].Add(testCadence)) {
		t.Errorf("after the first: WriteFailures %d NextDue %v, want 1 and start + cadence", first.WriteFailures, first.NextDue)
	}
	if countAfterFirst != 0 {
		t.Errorf("count after one write failure = %d, want 0", countAfterFirst)
	}
	if second.WriteFailures != 2 || cleared.WriteFailures != 0 {
		t.Errorf("WriteFailures = %d after the second, %d after a success; want 2, 0", second.WriteFailures, cleared.WriteFailures)
	}
	// The second counts; the fourth is the first of a new streak.
	if n := writeFailedCount(p); n != 1 {
		t.Errorf("write-failed count = %d, want 1", n)
	}
	if len(p.recordedRuns) < 2 || p.recordedRuns[0].Outcome != OutcomeFailed || p.recordedRuns[0].Result == nil ||
		p.recordedRuns[0].Result.HostError == nil {
		t.Errorf("recorded runs = %+v, want the first as Failed with its host error", p.recordedRuns)
	}
}

// A held repository still waits a whole cadence after such a run, not
// the schedule cadence: a push every two hours is what this stops
// (IMPL-0011 OQ3).
func TestRepoWorkflow_WriteFailedIgnoresScheduleCadence(t *testing.T) {
	t.Parallel()
	p := newRW(t, held(), wroteThenFailed(), succeeded())
	p.plan = schedulePlan(testScheduleCadence)
	p.keepSeen(3 * testCadence)
	if err := p.run(state(t0), testScheduleCadence+testCadence+time.Hour); err != nil && !isCanceled(err) {
		t.Fatalf("workflow: %v", err)
	}
	want := []time.Duration{testScheduleCadence, testCadence}
	if got := gaps(p.runAt); !slices.Equal(got, want) {
		t.Errorf("gaps between runs = %v, want %v", got, want)
	}
}

// An infrastructure error from a run that changed nothing keeps the
// back-off, as does every error on an execution from before the change
// (IMPL-0011 2.3, 2.1).
func TestRepoWorkflow_WriteFailedLeavesTheRest(t *testing.T) {
	t.Parallel()
	t.Run("no progress", func(t *testing.T) {
		t.Parallel()
		p := newRW(t, appErr(ErrTypeInfrastructure, &RunResult{RepositoryResult: "external-host-error"}), succeeded())
		p.keepSeen(2 * testCadence)
		if err := p.run(state(t0), time.Hour); err != nil && !isCanceled(err) {
			t.Fatalf("workflow: %v", err)
		}
		if got := gaps(p.runAt); !slices.Equal(got, []time.Duration{5 * time.Minute}) {
			t.Errorf("gaps between runs = %v, want the 5m back-off", got)
		}
	})
	t.Run("old version", func(t *testing.T) {
		t.Parallel()
		p := newRW(t, wroteThenFailed(), succeeded())
		p.env.OnGetVersion(writeFailedChange, workflow.DefaultVersion, 1).Return(workflow.DefaultVersion)
		p.keepSeen(2 * testCadence)
		var mid RepoState
		p.env.RegisterDelayedCallback(func() { mid = p.query() }, 2*time.Minute)
		if err := p.run(state(t0), time.Hour); err != nil && !isCanceled(err) {
			t.Fatalf("workflow: %v", err)
		}
		if got := gaps(p.runAt); !slices.Equal(got, []time.Duration{5 * time.Minute}) {
			t.Errorf("gaps between runs = %v, want the 5m back-off on the old version", got)
		}
		if mid.WriteFailures != 0 {
			t.Errorf("WriteFailures = %d on the old version, want 0", mid.WriteFailures)
		}
	})
}

// The count survives ContinueAsNew.
func TestRepoWorkflow_WriteFailedStateCarried(t *testing.T) {
	t.Parallel()
	p := newRW(t, wroteThenFailed())
	in := state(t0)
	in.Iterations = MaxIterations - 1
	in.WriteFailures = 1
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
	if next.WriteFailures != 2 || !next.NextDue.Equal(p.runAt[0].Add(testCadence)) {
		t.Errorf("carried WriteFailures %d NextDue %v, want 2 and start + cadence", next.WriteFailures, next.NextDue)
	}
	if n := writeFailedCount(p); n != 1 {
		t.Errorf("write-failed count = %d, want 1", n)
	}
}
