package ingest

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/workflows"
)

// A delivery's span becomes the traceparent of the Event and Changed
// payloads it sends; without a span, or for other arguments, nothing
// changes.
func TestWithTraceParent(t *testing.T) {
	t.Parallel()
	tp := sdktrace.NewTracerProvider()
	ctx, span := tp.Tracer("t").Start(t.Context(), "delivery")
	defer span.End()
	parent := observability.TraceParent(ctx)
	if want := "00-" + span.SpanContext().TraceID().String() + "-" + span.SpanContext().SpanID().String() + "-01"; parent != want {
		t.Fatalf("TraceParent() = %q, want %q", parent, want)
	}
	if got := withTraceParent(workflows.Event{Reason: "x"}, parent).(workflows.Event); got.TraceParent != parent || got.Reason != "x" {
		t.Errorf("Event = %+v, want its reason and the traceparent", got)
	}
	if got := withTraceParent(workflows.Changed{}, parent).(workflows.Changed); got.TraceParent != parent {
		t.Errorf("Changed = %+v, want the traceparent", got)
	}
	if got := withTraceParent(&workflows.DiscoveryInput{}, parent); got.(*workflows.DiscoveryInput) == nil {
		t.Error("a discovery input changed")
	}
	if got := observability.TraceParent(context.Background()); got != "" {
		t.Errorf("TraceParent() without a span = %q, want empty", got)
	}
}
