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
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/observability"
)

// A server span is named by the inner route, not the path, and an
// outbound call made while serving it is its child.
func TestHTTPHandler_RouteNameAndClientChild(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(upstream.Close)
	client := &http.Client{Transport: observability.HTTPTransport(nil, otelhttp.WithTracerProvider(tp))}

	inner := http.NewServeMux()
	inner.HandleFunc("GET /api/v1/repos/{id}", func(w http.ResponseWriter, r *http.Request) {
		req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, upstream.URL+"/x?token=never", http.NoBody)
		if err != nil {
			t.Error(err)
			return
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Error(err)
			return
		}
		_ = resp.Body.Close()
		w.WriteHeader(http.StatusOK)
	})
	outer := http.NewServeMux()
	outer.Handle("/api/v1/", observability.HTTPHandler(inner, "api", otelhttp.WithTracerProvider(tp)))

	rec := httptest.NewRecorder()
	outer.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/v1/repos/42", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}

	var server, clientSpan *tracetest.SpanStub
	spans := exp.GetSpans()
	for i := range spans {
		switch spans[i].SpanKind {
		case trace.SpanKindServer:
			server = &spans[i]
		case trace.SpanKindClient:
			clientSpan = &spans[i]
		}
	}
	if server == nil || clientSpan == nil {
		t.Fatalf("spans = %d, want a server and a client span", len(spans))
	}
	if server.Name != "GET /api/v1/repos/{id}" {
		t.Errorf("server span name = %q, want the route", server.Name)
	}
	if clientSpan.Parent.SpanID() != server.SpanContext.SpanID() {
		t.Error("the client span is not the server span's child")
	}
}
