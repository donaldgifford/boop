package github_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// GitHub calls are client spans, and no span attribute carries the
// minted token or the App's JWT: both travel as headers. It sets the
// global tracer provider, so it is not parallel.
func TestGitHubSpans_NoToken(t *testing.T) { //nolint:paralleltest // sets the global tracer provider
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	const token = "ghs_spantest_secret"
	var jwt string
	_, srv := newAppServer(t, func(w http.ResponseWriter, r *http.Request, _ string) {
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/access_tokens"):
			jwt = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"` + token + `","expires_at":"2026-10-10T13:00:00Z"}`))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	})
	c := newTestAppClient(t, srv)
	tok, _, err := c.Mint(context.Background(), 42, []int64{1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Revoke(context.Background(), tok); err != nil {
		t.Fatal(err)
	}
	if jwt == "" {
		t.Fatal("the mint request carried no JWT")
	}

	clients := 0
	for _, s := range exp.GetSpans() {
		if s.SpanKind == trace.SpanKindClient {
			clients++
		}
		for _, kv := range s.Attributes {
			if v := kv.Value.String(); strings.Contains(v, token) || strings.Contains(v, jwt) {
				t.Errorf("span %q attribute %s carries a credential", s.Name, kv.Key)
			}
		}
	}
	if clients < 2 {
		t.Errorf("client spans = %d, want the mint and the revoke", clients)
	}
}
