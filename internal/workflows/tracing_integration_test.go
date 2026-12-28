//go:build integration

package workflows_test

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/client"
	sdkworker "go.temporal.io/sdk/worker"

	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/temporal/temporaltest"
	"github.com/donaldgifford/boop/internal/workflows"
)

// TestTracing_RepoRuns (IMPL-0009 2.8): two runs of one RepoWorkflow are
// two traces; the run's activities descend from its unit root; with the
// sticky cache off, so every workflow task replays from the start, a
// run's later activities keep its trace ID; and a recheck's
// traceparent is a link on the run it asked for.
func TestTracing_RepoRuns(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	c, exp := tracedClient(ctx, t, srv)
	sdkworker.SetStickyWorkflowCacheSize(0)
	w := sdkworker.New(c, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	registerTracedActivities(w)
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()

	now := time.Now()
	if _, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflows.RepoWorkflowID(301), TaskQueue: srv.Config.TaskQueue},
		workflows.RepoWorkflowName, &workflows.RepoState{
			RepoID: 301, Slug: "boop-e2e/traced", DefaultBranch: "main", InstallationID: 1,
			DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now,
		}); err != nil {
		t.Fatal(err)
	}
	waitState(ctx, t, c, 301, func(s *workflows.RepoState) bool { return s.LastRun != nil })
	signal(ctx, t, c, 301, workflows.RecheckSignal, workflows.Recheck{Actor: "dg@example.com", RequestID: "req-1", TraceParent: recordParentB})
	waitState(ctx, t, c, 301, func(s *workflows.RepoState) bool {
		return s.Unit.Seq >= 2 && s.LastRun != nil && !s.LastRun.StartedAt.Before(s.Unit.Start)
	})
	if err := c.TerminateWorkflow(ctx, workflows.RepoWorkflowID(301), "", "done"); err != nil {
		t.Fatal(err)
	}

	spans := exp.GetSpans()
	byID := make(map[trace.SpanID]*tracetest.SpanStub, len(spans))
	// A unit's root is emitted at least once (temporal.Unit.End): the
	// queries waitState polls with can make the worker report it again,
	// under the same IDs. So roots are counted by span context.
	var roots []*tracetest.SpanStub
	seen := make(map[trace.TraceID]trace.SpanID)
	for i := range spans {
		s := &spans[i]
		byID[s.SpanContext.SpanID()] = s
		if s.Name != workflows.UnitRun {
			continue
		}
		tid, sid := s.SpanContext.TraceID(), s.SpanContext.SpanID()
		first, repeat := seen[tid]
		if repeat && first != sid {
			t.Errorf("trace %s has two run roots, %s and %s", tid, first, sid)
		}
		if !repeat {
			seen[tid] = sid
			roots = append(roots, s)
		}
	}
	if len(roots) != 2 {
		t.Fatalf("run roots = %d, want 2 in distinct traces", len(roots))
	}
	for i, root := range roots {
		tid := root.SpanContext.TraceID()
		for _, name := range []string{
			"StartActivity:" + workflows.AcquireBudgetActivity,
			"StartActivity:" + workflows.RunRenovateActivity,
			"RunActivity:" + workflows.RunRenovateActivity,
		} {
			s := findSpan(spans, tid, name)
			if s == nil {
				t.Errorf("run %d: no %s in its trace %s", i, name, tid)
				continue
			}
			if !descends(s, root, byID) {
				t.Errorf("run %d: %s does not descend from the unit root", i, name)
			}
		}
	}
	want, err := trace.TraceIDFromHex(recordParentB[3:35])
	if err != nil {
		t.Fatal(err)
	}
	if l := roots[1].Links; len(l) != 1 || l[0].SpanContext.TraceID() != want {
		t.Errorf("second run's links = %v, want the recheck's trace %s", l, want)
	}
	if len(roots[0].Links) != 0 {
		t.Errorf("first run's links = %v, want none", roots[0].Links)
	}
}

// findSpan is the first span named name in trace tid.
func findSpan(spans tracetest.SpanStubs, tid trace.TraceID, name string) *tracetest.SpanStub {
	for i := range spans {
		if spans[i].SpanContext.TraceID() == tid && spans[i].Name == name {
			return &spans[i]
		}
	}
	return nil
}

// descends reports whether s's parent chain reaches root.
func descends(s, root *tracetest.SpanStub, byID map[trace.SpanID]*tracetest.SpanStub) bool {
	for p := s.Parent.SpanID(); p.IsValid(); {
		if p == root.SpanContext.SpanID() {
			return true
		}
		next, ok := byID[p]
		if !ok {
			return false
		}
		p = next.Parent.SpanID()
	}
	return false
}
