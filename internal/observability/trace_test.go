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

package observability_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"

	"github.com/donaldgifford/boop/internal/observability"
)

// Off is free: the no-op provider, whose spans never record.
func TestNewTracerProvider_Off(t *testing.T) {
	t.Parallel()
	tp, shutdown, err := observability.NewTracerProvider(t.Context(), &observability.TracingConfig{}, "boopd")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := tp.(noop.TracerProvider); !ok {
		t.Errorf("provider = %T, want noop.TracerProvider", tp)
	}
	_, span := tp.Tracer("t").Start(t.Context(), "s")
	if span.IsRecording() {
		t.Error("a span from the off provider records")
	}
	span.End()
	if err := shutdown(t.Context()); err != nil {
		t.Errorf("shutdown() = %v", err)
	}
}

// On, spans reach the OTLP endpoint's traces path with the headers.
func TestNewTracerProvider_ExportsOTLP(t *testing.T) {
	t.Parallel()
	var (
		mu      sync.Mutex
		paths   []string
		headers []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		headers = append(headers, r.Header.Get("Authorization"))
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	cfg := &observability.TracingConfig{
		Enabled: true, Endpoint: srv.URL, Protocol: "http/protobuf", Sampler: "always_on",
		Headers: "Authorization=Bearer%20token", ResourceAttributes: map[string]string{"deployment.environment": "test"},
	}
	tp, shutdown, err := observability.NewTracerProvider(t.Context(), cfg, "boopd")
	if err != nil {
		t.Fatal(err)
	}
	_, span := tp.Tracer("t").Start(t.Context(), "s")
	if !span.IsRecording() {
		t.Fatal("a span from the on provider does not record")
	}
	span.End()
	if err := shutdown(t.Context()); err != nil {
		t.Fatalf("shutdown() = %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 1 || paths[0] != "/v1/traces" || headers[0] != "Bearer token" {
		t.Errorf("requests = %v with %v, want one to /v1/traces with the header", paths, headers)
	}
}

func TestNewTracerProvider_UnknownSampler(t *testing.T) {
	t.Parallel()
	cfg := &observability.TracingConfig{Enabled: true, Endpoint: "http://localhost:4318", Sampler: "jaeger_remote"}
	if _, _, err := observability.NewTracerProvider(t.Context(), cfg, "boopd"); err == nil {
		t.Error("NewTracerProvider() with an unknown sampler = nil error")
	}
}

// failingExporter fails every export.
type failingExporter struct{ tracetest.InMemoryExporter }

func (*failingExporter) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	return errors.New("refused")
}

// The processor counts ok and failed exports by pipeline.
func TestNewBatchProcessor_Counts(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name    string
		exp     sdktrace.SpanExporter
		outcome string
	}{
		{"ok", tracetest.NewInMemoryExporter(), observability.ExportOK},
		{"failed", &failingExporter{}, observability.ExportFailed},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			reader := sdkmetric.NewManualReader()
			mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(
				observability.NewBatchProcessor(tt.exp, observability.PipelineLangfuse, mp, nil)))
			for range 3 {
				_, s := tp.Tracer("t").Start(t.Context(), "s")
				s.End()
			}
			_ = tp.Shutdown(t.Context()) // the failing exporter fails the flush too
			if got := spansCounted(t, reader, observability.PipelineLangfuse, tt.outcome); got != 3 {
				t.Errorf("%s spans = %d, want 3", tt.outcome, got)
			}
		})
	}
}

// blockingExporter holds every export until release is closed.
type blockingExporter struct {
	tracetest.InMemoryExporter
	release chan struct{}
}

func (e *blockingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	<-e.release
	return e.InMemoryExporter.ExportSpans(ctx, spans)
}

// Past SpanQueueSize pending spans, a span is dropped and counted, not
// blocked on.
func TestNewBatchProcessor_DropsWhenFull(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	exp := &blockingExporter{release: make(chan struct{})}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(
		observability.NewBatchProcessor(exp, observability.PipelineTracing, mp, nil)))
	const extra = 10
	for range observability.SpanQueueSize + extra {
		_, s := tp.Tracer("t").Start(t.Context(), "s")
		s.End()
	}
	if got := spansCounted(t, reader, observability.PipelineTracing, observability.ExportDropped); got != extra {
		t.Errorf("dropped = %d, want %d", got, extra)
	}
	close(exp.release)
	if err := tp.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := spansCounted(t, reader, observability.PipelineTracing, observability.ExportOK); got != observability.SpanQueueSize {
		t.Errorf("exported = %d, want %d", got, observability.SpanQueueSize)
	}
}

func spansCounted(t *testing.T, reader *sdkmetric.ManualReader, pipeline, outcome string) int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	want := attribute.NewSet(attribute.String("pipeline", pipeline), attribute.String("outcome", outcome))
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != observability.TraceSpansExported {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				if dp.Attributes.Equals(&want) {
					return dp.Value
				}
			}
		}
	}
	return 0
}

// A record logged inside a recording span carries its IDs; outside one,
// or inside a non-recording span, it does not.
func TestNewLogger_TraceFields(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	log, err := observability.NewLogger(&buf, "info")
	if err != nil {
		t.Fatal(err)
	}
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tracetest.NewInMemoryExporter()))
	ctx, span := tp.Tracer("t").Start(t.Context(), "s")
	log.With("k", "v").InfoContext(ctx, "inside")
	span.End()
	log.InfoContext(t.Context(), "outside")
	nctx, nspan := noop.NewTracerProvider().Tracer("t").Start(t.Context(), "n")
	log.InfoContext(nctx, "not recording")
	nspan.End()

	dec := json.NewDecoder(&buf)
	sc := span.SpanContext()
	for i, want := range []trace.SpanContext{sc, {}, {}} {
		var rec map[string]any
		if err := dec.Decode(&rec); err != nil {
			t.Fatal(err)
		}
		tid, sid := rec["trace_id"], rec["span_id"]
		if !want.IsValid() {
			if tid != nil || sid != nil {
				t.Errorf("record %d (%v) has trace fields %v, %v", i, rec["msg"], tid, sid)
			}
			continue
		}
		if tid != want.TraceID().String() || sid != want.SpanID().String() || rec["k"] != "v" {
			t.Errorf("record %d = %v, want trace %s span %s", i, rec, want.TraceID(), want.SpanID())
		}
	}
}
