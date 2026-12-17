//go:build integration

package assessrun_test

import (
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	collectortrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/observability"
)

// fakeLangfuse is Langfuse's OTLP endpoint: it decodes each protobuf
// export and keeps its path, headers and spans.
type fakeLangfuse struct {
	*httptest.Server

	mu      sync.Mutex
	paths   []string
	headers []http.Header
	spans   []*tracepb.Span
}

func newFakeLangfuse(t *testing.T) *fakeLangfuse {
	t.Helper()
	f := &fakeLangfuse{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		var req collectortrace.ExportTraceServiceRequest
		if err != nil || proto.Unmarshal(body, &req) != nil {
			http.Error(w, "not an OTLP protobuf export", http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.headers = append(f.headers, r.Header.Clone())
		for _, rs := range req.GetResourceSpans() {
			for _, ss := range rs.GetScopeSpans() {
				f.spans = append(f.spans, ss.GetSpans()...)
			}
		}
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/x-protobuf")
		out, _ := proto.Marshal(&collectortrace.ExportTraceServiceResponse{}) // an empty message marshals
		_, _ = w.Write(out)
	}))
	t.Cleanup(f.Close)
	return f
}

func spanAttrs(sp *tracepb.Span) map[string]string {
	out := make(map[string]string, len(sp.GetAttributes()))
	for _, kv := range sp.GetAttributes() {
		out[kv.GetKey()] = kv.GetValue().GetStringValue()
	}
	return out
}

// withGlobalTracer sets pipeline 1's global tracer provider for the test.
func withGlobalTracer(t *testing.T, tp *sdktrace.TracerProvider) {
	t.Helper()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
}

// TestClassify_LangfuseExport (IMPL-0009 7.6): a classify pass with the
// recorder pointed at a fake Langfuse exports, over OTLP/HTTP protobuf
// to /api/public/otel/v1/traces with the three headers, one root
// generation per call under the key's trace ID, linked to its sampled
// classify span. It sets the global tracer provider, so it is not
// parallel.
func TestClassify_LangfuseExport(t *testing.T) {
	p1 := tracetest.NewInMemoryExporter()
	withGlobalTracer(t, sdktrace.NewTracerProvider(sdktrace.WithSyncer(p1)))

	s := newSeeded(t)
	s.seedOpen(t)
	m := newModel(t, func(string) (int, string) { return http.StatusOK, chat(lowAnswer) })
	c := newClassifier(t, "jev", classify.ProviderOpenAI, classify.Endpoint{Name: "local", URL: m.URL, Model: "jev-1", Local: true})
	lf := newFakeLangfuse(t)
	rec, err := langfuse.New(t.Context(), &langfuse.Options{
		URL: lf.URL + "/", ProjectID: "boop", SecretKey: "sk-lf-test", Environment: "test", Release: "0.0.0-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	set := classify.NewSet(&classify.Plan{UsePublic: "jev", UsePrivate: "jev", PublicRegistries: []string{"npm"}, MaxPerDay: 10}, c)
	a := assessrun.New(&assessrun.Deps{
		Store: s.scan, Logger: quiet, Now: ticking(now),
		Classify: &assessrun.Classifying{Set: set, Store: s.scan, Recorder: rec},
	})
	if res := classifyPass(t, a); res == nil || res.Classified != 3 {
		t.Fatalf("ClassifyUpdate = %+v, want three classified", res)
	}
	if err := rec.Shutdown(t.Context()); err != nil {
		t.Fatalf("recorder shutdown: %v", err)
	}

	classifySpans := map[string]string{} // span ID -> trace ID
	for _, sp := range p1.GetSpans() {
		if sp.Name == "classify" {
			classifySpans[sp.SpanContext.SpanID().String()] = sp.SpanContext.TraceID().String()
		}
	}
	lf.mu.Lock()
	defer lf.mu.Unlock()
	if len(lf.paths) == 0 {
		t.Fatal("nothing exported to Langfuse")
	}
	for i, p := range lf.paths {
		h := lf.headers[i]
		if p != "/api/public/otel/v1/traces" || h.Get("Authorization") != "Bearer sk-lf-test" ||
			h.Get("langfuse-project-id") != "boop" || h.Get("x-langfuse-ingestion-version") != "4" {
			t.Errorf("export %d: %s with %v", i, p, h)
		}
	}
	if len(lf.spans) != 3 {
		t.Fatalf("exported %d generations, want 3", len(lf.spans))
	}
	for _, sp := range lf.spans {
		attrs := spanAttrs(sp)
		key := langfuse.Key{
			PurlFrom: attrs["langfuse.trace.metadata.purl_from"], PurlTo: attrs["langfuse.trace.metadata.purl_to"],
			Classifier: "jev", Version: c.Version(),
		}
		if got, want := hex.EncodeToString(sp.GetTraceId()), langfuse.TraceID(&key).String(); got != want {
			t.Errorf("%s: trace ID %s, want %s from the key", key.PurlTo, got, want)
		}
		if len(sp.GetParentSpanId()) != 0 || attrs["langfuse.observation.type"] != "generation" ||
			attrs["langfuse.trace.name"] != "classify" || attrs["langfuse.environment"] != "test" {
			t.Errorf("%s: parent %x, attributes %v; want a root generation", key.PurlTo, sp.GetParentSpanId(), attrs)
		}
		links := sp.GetLinks()
		if len(links) != 1 {
			t.Errorf("%s: %d links, want the classify span", key.PurlTo, len(links))
			continue
		}
		linked := hex.EncodeToString(links[0].GetSpanId())
		if tid, ok := classifySpans[linked]; !ok || attrs["langfuse.trace.metadata.boopd_trace_id"] != tid {
			t.Errorf("%s: link to %s, boopd_trace_id %s; want a classify span and its trace", key.PurlTo, linked,
				attrs["langfuse.trace.metadata.boopd_trace_id"])
		}
	}
}

// TestClassify_LangfuseDown (IMPL-0009 7.6): with the Langfuse and the
// tracing endpoints both refusing connections, a pass still records
// every classification, and the langfuse pipeline counts the spans it
// could not export. Not parallel: it sets the global tracer provider.
func TestClassify_LangfuseDown(t *testing.T) {
	down := httptest.NewServer(http.NotFoundHandler())
	refused := down.URL
	down.Close()

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	tp, stopTracing, err := observability.NewTracerProvider(t.Context(), &observability.TracingConfig{
		Enabled: true, Endpoint: refused, Protocol: "http/protobuf", Sampler: "always_on",
	}, "boopd-scan", observability.WithTraceMetrics(mp))
	if err != nil {
		t.Fatal(err)
	}
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = stopTracing(context.WithoutCancel(t.Context())) // the endpoint is down by design
	})

	s := newSeeded(t)
	s.seedOpen(t)
	m := newModel(t, func(string) (int, string) { return http.StatusOK, chat(lowAnswer) })
	c := newClassifier(t, "jev", classify.ProviderOpenAI, classify.Endpoint{Name: "local", URL: m.URL, Model: "jev-1", Local: true})
	rec, err := langfuse.New(t.Context(), &langfuse.Options{URL: refused, ProjectID: "boop", SecretKey: "sk-lf-test", MeterProvider: mp})
	if err != nil {
		t.Fatal(err)
	}
	set := classify.NewSet(&classify.Plan{UsePublic: "jev", UsePrivate: "jev", PublicRegistries: []string{"npm"}, MaxPerDay: 10}, c)
	a := assessrun.New(&assessrun.Deps{
		Store: s.scan, Logger: quiet, Now: ticking(now),
		Classify: &assessrun.Classifying{Set: set, Store: s.scan, Recorder: rec},
	})
	if res := classifyPass(t, a); res == nil || res.Classified != 3 {
		t.Fatalf("ClassifyUpdate = %+v, want three classified with both exporters down", res)
	}
	if n := s.count(t, "SELECT count(*) FROM update_classifications WHERE status = 'classified'"); n != 3 {
		t.Errorf("classified rows = %d, want 3", n)
	}
	_ = rec.Shutdown(t.Context()) // the export fails by design

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}
	lost := int64(0)
	for _, sm := range rm.ScopeMetrics {
		for _, met := range sm.Metrics {
			sum, ok := met.Data.(metricdata.Sum[int64])
			if met.Name != observability.TraceSpansExported || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				pipeline, _ := dp.Attributes.Value(attribute.Key("pipeline"))
				outcome, _ := dp.Attributes.Value(attribute.Key("outcome"))
				if pipeline.AsString() == observability.PipelineLangfuse && outcome.AsString() != observability.ExportOK {
					lost += dp.Value
				}
			}
		}
	}
	if lost < 3 {
		t.Errorf("langfuse spans failed or dropped = %d, want the 3 generations", lost)
	}
}
