package langfuse

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

var testKey = Key{
	PurlFrom: "pkg:npm/left-pad@1.0.0", PurlTo: "pkg:npm/left-pad@2.0.0",
	Classifier: "jev", Version: "systemone-v1",
}

// A root span started under a key gets the key's trace ID, the same on
// every recorder, and a span under it keeps it.
func TestKeyIDs(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	r, err := New(context.Background(), &Options{Exporter: exp})
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	ctx, root := r.tracer.Start(withKey(context.Background(), &testKey), "classify", trace.WithNewRoot())
	_, child := r.tracer.Start(ctx, "child")
	child.End()
	root.End()
	// The in-memory exporter forgets its spans on shutdown.
	if err := r.tp.ForceFlush(context.Background()); err != nil {
		t.Fatalf("ForceFlush() = %v", err)
	}

	want := TraceID(&testKey)
	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("exported %d spans, want 2", len(spans))
	}
	for _, s := range spans {
		if got := s.SpanContext.TraceID(); got != want {
			t.Errorf("span %q trace ID = %s, want %s", s.Name, got, want)
		}
	}
	other := testKey
	other.Version = "systemone-v2"
	if TraceID(&other) == want {
		t.Error("TraceID ignores the version")
	}
	if !want.IsValid() {
		t.Errorf("TraceID(%+v) = %s, not a valid trace ID", testKey, want)
	}
}

func TestNew_RequiresSettings(t *testing.T) {
	t.Parallel()
	for _, o := range []Options{
		{ProjectID: "p", SecretKey: "s"},
		{URL: "https://langfuse.example.com", SecretKey: "s"},
		{URL: "https://langfuse.example.com", ProjectID: "p"},
	} {
		if _, err := New(context.Background(), &o); err == nil {
			t.Errorf("New(%+v) = nil error, want one", o)
		}
	}
}

// A nil Recorder is off.
func TestRecorder_Nil(t *testing.T) {
	t.Parallel()
	var r *Recorder
	if err := r.Shutdown(context.Background()); err != nil {
		t.Errorf("(*Recorder)(nil).Shutdown() = %v", err)
	}
}
