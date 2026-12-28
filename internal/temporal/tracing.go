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

package temporal

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	otelcontrib "go.temporal.io/sdk/contrib/opentelemetry"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/observability"
)

// Instrumentation scopes of the Temporal spans and the unit roots.
const (
	TracerName     = "go.temporal.io/sdk"
	UnitTracerName = "github.com/donaldgifford/boop/internal/temporal"
)

// MaxUnitLinks caps the requests a unit links (IMPL-0009 OQ2).
const MaxUnitLinks = 32

// Tracing turns on pipeline 1 for Temporal (DESIGN-0014 § One trace per
// unit of work): Dial adds the SDK's tracing interceptor and the unit
// interceptor to the client, and every worker built from the client
// inherits both. nil leaves the client without interceptors.
type Tracing struct {
	// Provider is pipeline 1's tracer provider.
	Provider trace.TracerProvider
	// Sampler is the provider's sampler, which a unit asks whether its
	// computed trace ID is sampled, so the two agree.
	Sampler sdktrace.Sampler
}

// workflowSpanKey is the workflow context key the SDK's interceptor
// keeps the current span under. boopd owns it, so a unit can replace
// the span its activities parent to.
type workflowSpanKey struct{}

// unitTracerKey carries the UnitTracer into workflow code.
type unitTracerKey struct{}

func (t *Tracing) interceptors() ([]interceptor.ClientInterceptor, error) {
	ct, err := otelcontrib.NewTracer(otelcontrib.TracerOptions{
		Tracer:         t.Provider.Tracer(TracerName),
		SpanContextKey: workflowSpanKey{},
	})
	if err != nil {
		return nil, fmt.Errorf("temporal: tracer: %w", err)
	}
	unit := &unitTracer{contrib: ct, tracer: t.Provider.Tracer(UnitTracerName), sampler: t.Sampler}
	return []interceptor.ClientInterceptor{
		interceptor.NewTracingInterceptor(ct),
		&unitInterceptor{unit: unit},
	}, nil
}

// WorkerInterceptors are the interceptors Dial adds, as a workflow
// replayer takes them, so a replay test runs workflow code the way a
// tracing worker does.
func (t *Tracing) WorkerInterceptors() ([]interceptor.WorkerInterceptor, error) {
	ics, err := t.interceptors()
	if err != nil {
		return nil, err
	}
	out := make([]interceptor.WorkerInterceptor, 0, len(ics))
	for _, ic := range ics {
		if wi, ok := ic.(interceptor.WorkerInterceptor); ok {
			out = append(out, wi)
		}
	}
	return out, nil
}

// unitTracer starts and ends units; one per client.
type unitTracer struct {
	contrib interceptor.Tracer
	tracer  trace.Tracer
	sampler sdktrace.Sampler
}

// unitInterceptor puts the unitTracer on every workflow's context.
type unitInterceptor struct {
	interceptor.InterceptorBase
	unit *unitTracer
}

func (i *unitInterceptor) InterceptWorkflow(
	_ workflow.Context, next interceptor.WorkflowInboundInterceptor,
) interceptor.WorkflowInboundInterceptor {
	return &unitInbound{WorkflowInboundInterceptorBase: interceptor.WorkflowInboundInterceptorBase{Next: next}, unit: i.unit}
}

type unitInbound struct {
	interceptor.WorkflowInboundInterceptorBase
	unit *unitTracer
}

func (u *unitInbound) ExecuteWorkflow(ctx workflow.Context, in *interceptor.ExecuteWorkflowInput) (any, error) {
	return u.Next.ExecuteWorkflow(workflow.WithValue(ctx, unitTracerKey{}, u.unit), in)
}

// Unit is one unit of work's trace in a long-lived workflow: a run of a
// RepoWorkflow, a pass of AssessWorkflow. A nil Unit, from a workflow
// without tracing, does nothing.
type Unit struct {
	tracer  *unitTracer
	kind    string
	seq     int64
	tid     trace.TraceID
	sid     trace.SpanID
	sampled bool
	start   time.Time
	links   []trace.Link
	dropped int
}

// StartUnit gives the unit numbered seq of kind its own trace: the
// returned context carries a span context whose IDs are computed from
// the workflow ID, its run ID, kind and seq, so a replay computes the
// same ones, and every activity scheduled with the context is a
// descendant of it. Whether it is sampled follows from the trace ID by
// the provider's sampler. start, kept in workflow state, is when the
// unit began; traceparents are the requests that asked for it, linked
// (at most MaxUnitLinks), and dropped counts those already left out.
// With tracing off ctx is returned as it is.
func StartUnit(
	ctx workflow.Context, kind string, seq int64, start time.Time, traceparents []string, dropped int,
) (workflow.Context, *Unit) {
	ut, ok := ctx.Value(unitTracerKey{}).(*unitTracer)
	if !ok || ut == nil {
		return ctx, nil
	}
	info := workflow.GetInfo(ctx)
	tid, sid := unitIDs(info.WorkflowExecution.ID, info.WorkflowExecution.RunID, kind, seq)
	sampled := ut.sampler.ShouldSample(sdktrace.SamplingParameters{
		ParentContext: context.Background(), TraceID: tid, Name: kind, Kind: trace.SpanKindInternal,
	}).Decision == sdktrace.RecordAndSample
	var flags trace.TraceFlags
	if sampled {
		flags = trace.FlagsSampled
	}
	sc := trace.NewSpanContext(trace.SpanContextConfig{TraceID: tid, SpanID: sid, TraceFlags: flags, Remote: true})
	span := ut.contrib.SpanFromContext(trace.ContextWithSpanContext(context.Background(), sc))
	links, over := unitLinks(traceparents)
	u := &Unit{
		tracer: ut, kind: kind, seq: seq, tid: tid, sid: sid,
		sampled: sampled, start: start, links: links, dropped: dropped + over,
	}
	return workflow.WithValue(ctx, workflowSpanKey{}, span), u
}

// End emits the unit's root span when it is sampled: never while the
// workflow replays, since the original execution emitted it. That is at
// least once, not exactly once. A worker answers a query for a workflow
// it has not cached by running the history again, and the SDK does not
// always count the newest workflow task in it as replay; a retried
// workflow task runs again too. The repeat has the same trace and span
// IDs, so it is the same span reported twice, though its end can be a
// workflow task apart. err is the unit's failure, nil when it succeeded.
func (u *Unit) End(ctx workflow.Context, err error) {
	if u == nil || !u.sampled || workflow.IsReplaying(ctx) {
		return
	}
	info := workflow.GetInfo(ctx)
	sctx := observability.ContextWithIDs(context.Background(), u.tid, u.sid)
	_, span := u.tracer.tracer.Start(sctx, u.kind,
		trace.WithNewRoot(),
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithTimestamp(u.start),
		trace.WithLinks(u.links...),
		trace.WithAttributes(
			attribute.String("temporalWorkflowID", info.WorkflowExecution.ID),
			attribute.String("temporalRunID", info.WorkflowExecution.RunID),
			attribute.Int64("boop.unit.seq", u.seq),
			attribute.Int("boop.unit.links_dropped", u.dropped),
		),
	)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
	}
	span.End(trace.WithTimestamp(workflow.Now(ctx)))
}

// TraceID is the unit's trace ID; zero for a nil Unit.
func (u *Unit) TraceID() trace.TraceID {
	if u == nil {
		return trace.TraceID{}
	}
	return u.tid
}

// unitIDs computes a unit's trace and span IDs: the first 16 and next 8
// bytes of SHA-256 over the workflow ID, run ID, kind and seq.
func unitIDs(workflowID, runID, kind string, seq int64) (trace.TraceID, trace.SpanID) {
	h := sha256.New()
	for _, s := range []string{workflowID, runID, kind} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], uint64(seq)) //nolint:gosec // G115: a sequence number, never negative
	h.Write(n[:])
	sum := h.Sum(nil)
	var (
		tid trace.TraceID
		sid trace.SpanID
	)
	copy(tid[:], sum[:16])
	copy(sid[:], sum[16:24])
	return tid, sid
}

// unitLinks parses W3C traceparents into links, skipping invalid ones,
// keeping at most MaxUnitLinks and counting the valid ones it dropped.
func unitLinks(traceparents []string) (links []trace.Link, dropped int) {
	prop := propagation.TraceContext{}
	for _, tp := range traceparents {
		sc := trace.SpanContextFromContext(prop.Extract(context.Background(), propagation.MapCarrier{"traceparent": tp}))
		switch {
		case !sc.IsValid():
		case len(links) == MaxUnitLinks:
			dropped++
		default:
			links = append(links, trace.Link{SpanContext: sc})
		}
	}
	return links, dropped
}
