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
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

const (
	scanSettle      = time.Minute
	scanMinInterval = 15 * time.Minute
	scanCadence     = 168 * time.Hour
)

var scanT0 = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

// swProbe drives ScanWorkflow with scripted activities.
type swProbe struct {
	t   *testing.T
	env *testsuite.TestWorkflowEnvironment

	mu     sync.Mutex
	plans  []PlanScanInput
	noInst bool // PlanScan answers NoScanInstallation for a scan plan
	runs   []RunScanInput
	runAt  []time.Time
	runErr error
	result *ScanRunResult // RunScan answers this when set
	// matchRunners are the plan's match runners.
	matchRunners []string
	acquires     []AcquireRequest
	capDenials   int
	reports      []Report
	capReports   []Report
	recorded     []RecordScanInput
}

func newSW(t *testing.T) *swProbe {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(scanT0)
	env.RegisterWorkflowWithOptions(ScanWorkflow, workflow.RegisterOptions{Name: ScanWorkflowName})
	p := &swProbe{t: t, env: env}

	env.RegisterActivityWithOptions(func(_ context.Context, in *PlanScanInput) (*ScanPlan, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.plans = append(p.plans, *in)
		plan := &ScanPlan{
			Settle: scanSettle, MinInterval: scanMinInterval, Cadence: scanCadence, Record: true, MatchRunners: p.matchRunners,
		}
		if len(in.Installations) == 0 {
			return plan, nil
		}
		if p.noInst {
			return nil, temporal.NewNonRetryableApplicationError("none", ErrTypeNoScanInstallation, nil)
		}
		plan.App, plan.InstallationID = in.Installations[0].App, in.Installations[0].InstallationID
		return plan, nil
	}, activity.RegisterOptions{Name: PlanScanActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *AcquireInput) (*AcquireResult, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.acquires = append(p.acquires, in.Request)
		return &AcquireResult{Granted: true, LeaseID: "lease-" + in.UpdateID}, nil
	}, activity.RegisterOptions{Name: AcquireBudgetActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *AcquireInput) (*AcquireResult, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.capDenials > 0 {
			p.capDenials--
			return &AcquireResult{RetryAt: env.Now().Add(capWait)}, nil
		}
		return &AcquireResult{Granted: true, LeaseID: "cap-" + in.UpdateID}, nil
	}, activity.RegisterOptions{Name: AcquireCapacityActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *RunScanInput) (*ScanRunResult, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.runs = append(p.runs, *in)
		p.runAt = append(p.runAt, env.Now())
		if p.runErr != nil {
			return nil, temporal.NewNonRetryableApplicationError("boom", "test", p.runErr)
		}
		if p.result != nil {
			r := *p.result
			return &r, nil
		}
		return &ScanRunResult{
			ScanID: in.ScanID, CommitSHA: "abc", Outcome: ScanSucceeded,
			StartedAt: env.Now(), FinishedAt: env.Now(), Runners: []string{"syft"},
		}, nil
	}, activity.RegisterOptions{Name: RunScanActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *RecordScanInput) (*RecordScanResult, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.recorded = append(p.recorded, *in)
		return &RecordScanResult{}, nil
	}, activity.RegisterOptions{Name: RecordScanActivity})

	env.OnSignalExternalWorkflow(mock.Anything, InstallationWorkflowID(20), "", ReportSignal, mock.Anything).Return(
		func(_, _, _, _ string, arg any) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.reports = append(p.reports, arg.(Report))
			return nil
		})
	env.OnSignalExternalWorkflow(mock.Anything, ScanCapacityWorkflowID, "", ReportSignal, mock.Anything).Return(
		func(_, _, _, _ string, arg any) error {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.capReports = append(p.capReports, arg.(Report))
			return nil
		})
	env.SetTestTimeout(time.Minute)
	return p
}

func (p *swProbe) at(d time.Duration, f func()) { p.env.RegisterDelayedCallback(f, d) }

func (p *swProbe) signal(d time.Duration, name string, arg any) {
	p.at(d, func() { p.env.SignalWorkflow(name, arg) })
}

// run starts the workflow from st and cancels it at end.
func (p *swProbe) run(st *ScanState, end time.Duration) {
	p.at(end, p.env.CancelWorkflow)
	p.env.ExecuteWorkflow(ScanWorkflowName, st)
}

func (p *swProbe) query() ScanState {
	v, err := p.env.QueryWorkflow(StateQuery)
	if err != nil {
		p.t.Fatalf("query: %v", err)
	}
	var s ScanState
	if err := v.Get(&s); err != nil {
		p.t.Fatal(err)
	}
	return s
}

// reached is a state an installation already reaches, scanned at t0
// with the next cadence scan far off.
func reached() *ScanState {
	return &ScanState{
		RepoID: 7, Slug: "acme/api", DefaultBranch: "main",
		Installations: []ScanInstallation{{App: "boop-scan", InstallationID: 20, LastSeen: scanT0}},
		NextDue:       scanT0.Add(scanCadence),
		LastScan:      &ScanSummary{Outcome: ScanSucceeded, StartedAt: scanT0.Add(-time.Hour)},
		Scans:         3,
	}
}

func offsets(ts []time.Time) []time.Duration {
	out := make([]time.Duration, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Sub(scanT0))
	}
	return out
}

// Every installation whose pass lists the repository is kept, once,
// refreshed on each pass; with none, nothing is scanned.
func TestScanWorkflow_KeepsInstallations(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	send := func(at time.Duration, d ScanDiscovered) { p.signal(at, DiscoveredSignal, d) }
	send(time.Minute, ScanDiscovered{App: "scan-a", InstallationID: 10, Slug: "acme/api", DefaultBranch: "main"})
	send(2*time.Minute, ScanDiscovered{App: "scan-b", InstallationID: 20, Slug: "acme/api"})
	send(3*time.Minute, ScanDiscovered{App: "scan-a", InstallationID: 10, Slug: "acme/api-renamed"})
	var st ScanState
	p.at(4*time.Minute, func() { st = p.query() })
	p.run(&ScanState{RepoID: 7, NextDue: scanT0.Add(48 * time.Hour)}, 5*time.Minute)

	if len(st.Installations) != 2 || st.Slug != "acme/api-renamed" || st.DefaultBranch != "main" || st.Platform != Platform {
		t.Errorf("state = %+v, want both installations and the new slug", st)
	}
	if a := st.Installations[0]; a.App != "scan-a" || a.LastSeen.Sub(st.Installations[1].LastSeen) <= 0 {
		t.Errorf("installations = %+v, want scan-a refreshed after scan-b", st.Installations)
	}
	if len(p.runs) != 0 {
		t.Errorf("runs = %d before the cadence", len(p.runs))
	}
}

// A new repository is scanned soon after an installation reaches it,
// within the min interval's jitter, at low priority.
func TestScanWorkflow_FirstScan(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	p.signal(time.Minute, DiscoveredSignal, ScanDiscovered{App: "boop-scan", InstallationID: 20, Slug: "acme/api", DefaultBranch: "main"})
	p.run(&ScanState{RepoID: 7}, time.Hour)

	if len(p.runs) != 1 {
		t.Fatalf("runs = %d, want 1", len(p.runs))
	}
	if d := p.runAt[0].Sub(scanT0); d < time.Minute || d > scanMinInterval+time.Minute {
		t.Errorf("first scan at +%v, want within the min interval", d)
	}
	r := p.runs[0]
	if r.InstallationID != 20 || r.App != "boop-scan" || r.Slug != "acme/api" || r.Attempt != 1 {
		t.Errorf("RunScanInput = %+v", r)
	}
	if p.acquires[0].Priority != PriorityLow || p.acquires[0].Holder != ScanWorkflowID(7) {
		t.Errorf("acquire = %+v, want low priority for the scan entity", p.acquires[0])
	}
	if len(p.reports) != 1 || len(p.capReports) != 1 {
		t.Errorf("reports = %v, capacity reports = %v, want one each", p.reports, p.capReports)
	}
	if len(p.recorded) != 1 || p.recorded[0].Result.Outcome != ScanSucceeded {
		t.Errorf("recorded = %+v", p.recorded)
	}
}

// A push scans after settle; pushes within it merge into one scan.
func TestScanWorkflow_Settle(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	st := reached()
	st.LastScan.StartedAt = scanT0.Add(-24 * time.Hour)
	push := Event{Reason: EventReasonPush}
	p.signal(time.Minute, EventSignal, push)
	p.signal(time.Minute+20*time.Second, EventSignal, push)
	p.run(st, time.Hour)

	if want := []time.Duration{time.Minute + scanSettle}; !slices.Equal(offsets(p.runAt), want) {
		t.Errorf("scans at %v, want %v", offsets(p.runAt), want)
	}
}

// A push soon after a scan waits for min_interval from its start.
func TestScanWorkflow_MinInterval(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	st := reached()
	st.LastScan.StartedAt = scanT0
	p.signal(time.Minute, EventSignal, Event{Reason: EventReasonPush})
	p.run(st, time.Hour)

	if want := []time.Duration{scanMinInterval}; !slices.Equal(offsets(p.runAt), want) {
		t.Errorf("scans at %v, want %v", offsets(p.runAt), want)
	}
}

// With no push the cadence scans, and the next is a cadence later.
func TestScanWorkflow_Cadence(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	st := reached()
	st.NextDue = scanT0.Add(time.Hour)
	p.run(st, time.Hour+scanCadence+time.Minute)

	if want := []time.Duration{time.Hour, time.Hour + scanCadence}; !slices.Equal(offsets(p.runAt), want) {
		t.Errorf("scans at %v, want %v", offsets(p.runAt), want)
	}
}

// A rescan scans at once at normal priority, past min_interval, and
// records the request as the cause.
func TestScanWorkflow_Rescan(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	st := reached()
	st.LastScan.StartedAt = scanT0
	p.signal(time.Minute, RescanSignal, Recheck{Actor: "alice", RequestID: "req-1"})
	p.run(st, time.Hour)

	if want := []time.Duration{time.Minute}; !slices.Equal(offsets(p.runAt), want) {
		t.Fatalf("scans at %v, want %v", offsets(p.runAt), want)
	}
	if p.acquires[0].Priority != PriorityNormal || p.recorded[0].CauseKey != "req-1" {
		t.Errorf("acquire %+v, recorded cause %q", p.acquires[0], p.recorded[0].CauseKey)
	}
}

// A scan denied capacity returns its budget lease and waits.
func TestScanWorkflow_CapacityDenied(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	p.capDenials = 1
	p.signal(time.Minute, RescanSignal, Recheck{})
	p.run(reached(), time.Hour)

	if len(p.runs) != 1 || len(p.acquires) != 2 {
		t.Fatalf("runs = %d, budget acquires = %d, want 1 and 2", len(p.runs), len(p.acquires))
	}
	if len(p.reports) != 2 || len(p.capReports) != 1 {
		t.Errorf("reports = %d, capacity reports = %d, want the denied budget lease back", len(p.reports), len(p.capReports))
	}
	if d := p.runAt[0].Sub(scanT0); d <= time.Minute+capacityBackoffBase-time.Second {
		t.Errorf("scan at +%v, want after the capacity backoff", d)
	}
}

// A failed RunScan backs off and scans again; a plan that no App reaches
// forgets the installations.
func TestScanWorkflow_Failures(t *testing.T) {
	t.Parallel()
	t.Run("backoff", func(t *testing.T) {
		t.Parallel()
		p := newSW(t)
		p.runErr = errors.New("mint failed")
		p.signal(time.Minute, RescanSignal, Recheck{})
		p.run(reached(), time.Minute+backoffBase+2*backoffBase+time.Second)

		want := []time.Duration{time.Minute, time.Minute + backoffBase, time.Minute + 3*backoffBase}
		if !slices.Equal(offsets(p.runAt), want) {
			t.Errorf("scans at %v, want %v", offsets(p.runAt), want)
		}
		if len(p.recorded) != 0 {
			t.Errorf("recorded %d scans that failed", len(p.recorded))
		}
	})
	t.Run("no installation", func(t *testing.T) {
		t.Parallel()
		p := newSW(t)
		p.noInst = true
		p.signal(time.Minute, RescanSignal, Recheck{})
		var st ScanState
		p.at(2*time.Minute, func() { st = p.query() })
		p.run(reached(), 3*time.Minute)
		if len(p.runs) != 0 || len(st.Installations) != 0 || !st.NextDue.Equal(scanT0.Add(time.Minute+scanCadence)) {
			t.Errorf("runs %d, state %+v", len(p.runs), st)
		}
	})
}

// The workflow continues as new with its state and resets the count.
func TestScanWorkflow_ContinueAsNew(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	st := reached()
	st.Iterations = MaxScanIterations - 1
	p.signal(time.Minute, DiscoveredSignal, ScanDiscovered{App: "boop-scan", InstallationID: 20})
	p.env.ExecuteWorkflow(ScanWorkflowName, st)

	var can *workflow.ContinueAsNewError
	if err := p.env.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("err = %v, want continue-as-new", err)
	}
	var next ScanState
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatal(err)
	}
	if next.Iterations != 0 || next.Scans != 3 || len(next.Installations) != 1 || !next.NextDue.Equal(st.NextDue) {
		t.Errorf("next = %+v", next)
	}
}

// An upload failure records nothing and backs off; a skipped scan is
// recorded and waits for the cadence.
func TestScanWorkflow_FailedOutcomes(t *testing.T) {
	t.Parallel()
	t.Run("upload failed", func(t *testing.T) {
		t.Parallel()
		p := newSW(t)
		p.result = &ScanRunResult{ScanID: "s", Outcome: ScanFailed, Reason: ScanReasonUpload}
		p.signal(time.Minute, RescanSignal, Recheck{})
		p.run(reached(), time.Minute+backoffBase+time.Second)
		if want := []time.Duration{time.Minute, time.Minute + backoffBase}; !slices.Equal(offsets(p.runAt), want) {
			t.Errorf("scans at %v, want %v", offsets(p.runAt), want)
		}
		if len(p.recorded) != 0 {
			t.Errorf("recorded %d scans whose upload failed", len(p.recorded))
		}
	})
	t.Run("skipped", func(t *testing.T) {
		t.Parallel()
		p := newSW(t)
		p.result = &ScanRunResult{ScanID: "s", Outcome: ScanSkipped, Reason: ScanReasonTooLarge}
		p.signal(time.Minute, RescanSignal, Recheck{})
		var st ScanState
		p.at(time.Hour, func() { st = p.query() })
		p.run(reached(), 2*time.Hour)
		if len(p.runs) != 1 || len(p.recorded) != 1 || p.recorded[0].Result.Reason != ScanReasonTooLarge {
			t.Errorf("runs %d, recorded %+v", len(p.runs), p.recorded)
		}
		if st.LastScan == nil || st.LastScan.Outcome != ScanSkipped || !st.NextDue.Equal(scanT0.Add(time.Minute+scanCadence)) {
			t.Errorf("state = %+v", st)
		}
	})
}
