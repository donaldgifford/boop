//go:build integration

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

package temporal_test

import (
	"context"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/temporal/temporaltest"
)

const (
	toyUnits    = 3
	toyKind     = "toy.unit"
	toySignal   = "next"
	toyActivity = "toyActivity"
)

// toyEntity runs toyUnits units, each an activity in its own trace,
// waiting for a signal between them, and returns the units' trace IDs.
func toyEntity(ctx workflow.Context) ([]string, error) {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{StartToCloseTimeout: time.Minute})
	next := workflow.GetSignalChannel(ctx, toySignal)
	var ids []string
	for seq := range int64(toyUnits) {
		uctx, unit := temporal.StartUnit(ctx, toyKind, seq, workflow.Now(ctx), nil, 0)
		err := workflow.ExecuteActivity(uctx, toyActivity).Get(uctx, nil)
		unit.End(ctx, err)
		if err != nil {
			return nil, err
		}
		ids = append(ids, unit.TraceID().String())
		if seq < toyUnits-1 {
			next.Receive(ctx, nil)
		}
	}
	return ids, nil
}

func toyActivityFn(context.Context) error { return nil }

// TestTracing_UnitSpike is IMPL-0009's spike (2.1): with the sticky
// cache off, so every workflow task replays from the start, each unit
// is its own trace, its activity spans descend from its root, the IDs a
// replay computes are the IDs the first execution used, and each root
// is emitted once.
func TestTracing_UnitSpike(t *testing.T) {
	srv := temporaltest.Start(t)
	exp := tracetest.NewInMemoryExporter()
	sampler := sdktrace.AlwaysSample()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp),
		sdktrace.WithSampler(sampler),
		sdktrace.WithIDGenerator(observability.IDGenerator()),
	)
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	c, err := temporal.Dial(t.Context(), &srv.Config, temporal.DialOptions{
		Tracing: &temporal.Tracing{Provider: tp, Sampler: sampler},
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(c.Close)

	worker.SetStickyWorkflowCacheSize(0)
	w := worker.New(c, "spike", worker.Options{})
	w.RegisterWorkflow(toyEntity)
	w.RegisterActivityWithOptions(toyActivityFn, activity.RegisterOptions{Name: toyActivity})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)

	run, err := c.ExecuteWorkflow(t.Context(), client.StartWorkflowOptions{ID: "spike/toy", TaskQueue: "spike"}, toyEntity)
	if err != nil {
		t.Fatal(err)
	}
	for range toyUnits - 1 {
		if err := c.SignalWorkflow(t.Context(), run.GetID(), run.GetRunID(), toySignal, nil); err != nil {
			t.Fatal(err)
		}
	}
	var ids []string
	if err := run.Get(t.Context(), &ids); err != nil {
		t.Fatal(err)
	}

	roots := make(map[trace.TraceID]tracetest.SpanStub)
	for _, s := range exp.GetSpans() {
		if s.Name != toyKind {
			continue
		}
		if _, dup := roots[s.SpanContext.TraceID()]; dup {
			t.Errorf("unit root %s emitted twice", s.SpanContext.TraceID())
		}
		roots[s.SpanContext.TraceID()] = s
	}
	if len(roots) != toyUnits || len(ids) != toyUnits {
		t.Fatalf("roots = %d, workflow trace IDs = %v, want %d distinct", len(roots), ids, toyUnits)
	}
	for _, id := range ids {
		tid, err := trace.TraceIDFromHex(id)
		if err != nil {
			t.Fatal(err)
		}
		root, ok := roots[tid]
		if !ok {
			t.Fatalf("trace %s from the workflow has no root span", id)
		}
		var start, runs int
		for _, s := range exp.GetSpans() {
			if s.SpanContext.TraceID() != tid {
				continue
			}
			switch {
			case strings.HasPrefix(s.Name, "StartActivity:"):
				start++
				if s.Parent.SpanID() != root.SpanContext.SpanID() {
					t.Errorf("trace %s: StartActivity parent = %s, want the unit root %s", id, s.Parent.SpanID(), root.SpanContext.SpanID())
				}
			case strings.HasPrefix(s.Name, "RunActivity:"):
				runs++
			}
		}
		if start != 1 || runs != 1 {
			t.Errorf("trace %s: StartActivity = %d, RunActivity = %d, want 1 each", id, start, runs)
		}
	}
}
