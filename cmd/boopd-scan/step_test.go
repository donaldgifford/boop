package main

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// The activity span a Job's builder hands its steps.
const (
	activityTraceID = "0af7651916cd43dd8448eb211c80319c"
	activitySpanID  = "b7ad6b7169203331"
	activityParent  = "00-" + activityTraceID + "-" + activitySpanID + "-01"
)

// TestRunStep_Traced (IMPL-0009 4.5, 4.6): with the environment jobspec
// sets, a step runs under its own span, a child of TRACEPARENT, which
// is exported with the exit code before runStep returns. It sets the
// global tracer provider, so it is not parallel.
//
//nolint:paralleltest // StartTracing sets the global tracer provider.
func TestRunStep_Traced(t *testing.T) {
	prev := otel.GetTracerProvider()
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	var (
		mu    sync.Mutex
		spans []*tracepb.Span
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req coltracepb.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, rs := range req.GetResourceSpans() {
			for _, ss := range rs.GetScopeSpans() {
				spans = append(spans, ss.GetSpans()...)
			}
		}
	}))
	t.Cleanup(srv.Close)
	env := map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": srv.URL, "OTEL_EXPORTER_OTLP_PROTOCOL": "http/protobuf",
		"OTEL_TRACES_SAMPLER": "always_on", "OTEL_SERVICE_NAME": "boopd-scan", "TRACEPARENT": activityParent,
	}
	var inside trace.SpanContext
	code := runStep("upload", func(ctx context.Context, _ []string, _, _ io.Writer) int {
		inside = trace.SpanContextFromContext(ctx)
		return exitInvalid
	}, nil, io.Discard, io.Discard, func(k string) string { return env[k] })
	if code != exitInvalid {
		t.Fatalf("runStep = %d, want the step's %d", code, exitInvalid)
	}
	if got := inside.TraceID().String(); got != activityTraceID {
		t.Errorf("step's trace = %s, want the activity's %s", got, activityTraceID)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(spans) != 1 {
		t.Fatalf("exported %d spans, want the step's one", len(spans))
	}
	sp := spans[0]
	if sp.GetName() != "boopd-scan upload" {
		t.Errorf("span name = %q, want boopd-scan upload", sp.GetName())
	}
	if got := hex.EncodeToString(sp.GetTraceId()); got != activityTraceID {
		t.Errorf("span trace = %s, want %s", got, activityTraceID)
	}
	if got := hex.EncodeToString(sp.GetParentSpanId()); got != activitySpanID {
		t.Errorf("span parent = %s, want the activity span %s", got, activitySpanID)
	}
	if sp.GetStatus().GetCode() != tracepb.Status_STATUS_CODE_ERROR {
		t.Errorf("span status = %v, want error for a failed step", sp.GetStatus())
	}
}

// TestRunStep_Untraced: with no endpoint the step runs with no span.
func TestRunStep_Untraced(t *testing.T) {
	t.Parallel()
	env := map[string]string{"TRACEPARENT": activityParent}
	code := runStep("fetch", func(ctx context.Context, _ []string, _, _ io.Writer) int {
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			t.Errorf("untraced step has span %v", sc)
		}
		return exitOK
	}, nil, io.Discard, io.Discard, func(k string) string { return env[k] })
	if code != exitOK {
		t.Errorf("runStep = %d, want %d", code, exitOK)
	}
}
