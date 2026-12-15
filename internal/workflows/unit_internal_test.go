package workflows

import (
	"context"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
)

const (
	unitTestActivity = "unitTestActivity"
	// A request's traceparent, which the first unit links.
	unitTestParent = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
)

// unitTestWorkflow runs two units, each one activity, and returns its
// unit state and the units' trace IDs.
func unitTestWorkflow(ctx workflow.Context) (*unitTestResult, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	var res unitTestResult
	for i := range 2 {
		var links []string
		if i == 0 {
			links = []string{unitTestParent}
		}
		uctx, u := startUnit(ctx, UnitRun, &res.State, links)
		err := workflow.ExecuteActivity(uctx, unitTestActivity).Get(uctx, nil)
		u.End(ctx, err)
		if err != nil {
			return nil, err
		}
		if u != nil {
			res.Traces = append(res.Traces, u.TraceID().String())
		}
	}
	return &res, nil
}

type unitTestResult struct {
	State  UnitState
	Traces []string
}

func runUnitTestWorkflow(t *testing.T, ics []interceptor.WorkerInterceptor) *unitTestResult {
	t.Helper()
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{Interceptors: ics})
	env.RegisterWorkflow(unitTestWorkflow)
	env.RegisterActivityWithOptions(func(context.Context) error { return nil }, activity.RegisterOptions{Name: unitTestActivity})
	env.ExecuteWorkflow(unitTestWorkflow)
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var res unitTestResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatal(err)
	}
	return &res
}

// With tracing off, startUnit still numbers the units and hands back a
// nil Unit whose End does nothing.
func TestStartUnit_Untraced(t *testing.T) {
	t.Parallel()
	res := runUnitTestWorkflow(t, nil)
	if res.State.Seq != 2 || len(res.Traces) != 0 {
		t.Errorf("untraced: Seq = %d, traces = %v, want 2 and none", res.State.Seq, res.Traces)
	}
}

// With tracing on, each unit is its own trace with one root, the
// activity is its descendant, and the first root links the request.
func TestStartUnit_Traced(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	sampler := sdktrace.AlwaysSample()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sampler),
		sdktrace.WithIDGenerator(observability.IDGenerator()),
	)
	ics, err := (&temporal.Tracing{Provider: tp, Sampler: sampler}).WorkerInterceptors()
	if err != nil {
		t.Fatal(err)
	}
	res := runUnitTestWorkflow(t, ics)
	if res.State.Seq != 2 || len(res.Traces) != 2 || res.Traces[0] == res.Traces[1] {
		t.Fatalf("traced: Seq = %d, traces = %v, want 2 distinct", res.State.Seq, res.Traces)
	}
	spans := exp.GetSpans()
	for i, id := range res.Traces {
		var root *tracetest.SpanStub
		var starts []tracetest.SpanStub
		for j := range spans {
			s := &spans[j]
			if s.SpanContext.TraceID().String() != id {
				continue
			}
			switch {
			case s.Name == UnitRun:
				if root != nil {
					t.Errorf("trace %s has two roots", id)
				}
				root = s
			case strings.HasPrefix(s.Name, "StartActivity:"):
				starts = append(starts, *s)
			}
		}
		if root == nil || len(starts) != 1 {
			t.Fatalf("trace %s: root = %v, StartActivity spans = %d, want a root and one", id, root != nil, len(starts))
		}
		if starts[0].Parent.SpanID() != root.SpanContext.SpanID() {
			t.Errorf("trace %s: StartActivity parent = %s, want the root %s", id, starts[0].Parent.SpanID(), root.SpanContext.SpanID())
		}
		wantLinks := 0
		if i == 0 {
			wantLinks = 1
		}
		if len(root.Links) != wantLinks {
			t.Errorf("trace %s: links = %d, want %d", id, len(root.Links), wantLinks)
		} else if wantLinks == 1 && root.Links[0].SpanContext.TraceID() != mustTraceID(t, "0af7651916cd43dd8448eb211c80319c") {
			t.Errorf("trace %s links %s, want the request's trace", id, root.Links[0].SpanContext.TraceID())
		}
	}
}

func mustTraceID(t *testing.T, s string) trace.TraceID {
	t.Helper()
	id, err := trace.TraceIDFromHex(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}
