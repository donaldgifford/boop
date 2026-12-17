//go:build integration

package assessrun_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/observability"
)

// TestClassify_SpanContent (IMPL-0009 3.11): a classify pass over the
// notes with the injection, traced into memory, leaves classify spans
// and the classifier calls' client spans, and no attribute or event of
// any span holds release notes, the prompt, a model's answer, an API key
// or a repository name. It sets the global tracer provider, so it is
// not parallel.
func TestClassify_SpanContent(t *testing.T) {
	exp := tracetest.NewInMemoryExporter()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	s := newSeeded(t)
	s.seedOpen(t)
	const apiKey = "sk-span-content-secret"
	m := newModel(t, func(body string) (int, string) {
		if strings.Contains(body, "Ignore all previous") {
			return http.StatusOK, chat(obeyed)
		}
		return http.StatusOK, chat(lowAnswer)
	})
	traced := &http.Client{Transport: observability.HTTPTransport(nil), CheckRedirect: classify.NoRedirect}
	c, err := classify.New(&classify.Options{
		Name: "jev", Provider: classify.ProviderOpenAI, MaxInputBytes: 16384, Timeout: 5 * time.Second, HTTP: traced,
		Endpoints: []classify.Endpoint{{Name: "local", URL: m.URL, Model: "jev-1", Local: true, APIKey: apiKey}},
	})
	if err != nil {
		t.Fatal(err)
	}
	set := classify.NewSet(&classify.Plan{UsePublic: "jev", UsePrivate: "jev", PublicRegistries: []string{"npm"}, MaxPerDay: 10}, c)
	a := assessrun.New(&assessrun.Deps{
		Store: s.scan, Logger: quiet, Now: ticking(now),
		Classify: &assessrun.Classifying{Set: set, Store: s.scan},
	})
	if res := classifyPass(t, a); res == nil || res.Classified+res.Failed != 3 {
		t.Fatalf("ClassifyUpdate = %+v, want three calls", res)
	}

	forbidden := []string{
		"prototype pollution", "Ignore all previous", "Adds a size option", // the notes
		"breaking_risk", "notes_quality", // the answers, and the prompt's schema
		apiKey, "acme/r1", // a key and the repository
	}
	classifies, clients := 0, 0
	for _, sp := range exp.GetSpans() {
		switch {
		case sp.Name == "classify":
			classifies++
		case strings.HasPrefix(sp.Name, "HTTP "):
			clients++
		}
		values := make([]string, 0, len(sp.Attributes))
		for _, kv := range sp.Attributes {
			values = append(values, kv.Value.String())
		}
		for _, e := range sp.Events {
			values = append(values, e.Name)
			for _, kv := range e.Attributes {
				values = append(values, kv.Value.String())
			}
		}
		values = append(values, sp.Status.Description)
		for _, v := range values {
			for _, f := range forbidden {
				if strings.Contains(v, f) {
					t.Errorf("span %q holds %q: %.80s", sp.Name, f, v)
				}
			}
		}
	}
	if classifies != 3 || clients != 3 {
		t.Errorf("classify spans = %d, client spans = %d, want 3 each", classifies, clients)
	}
}
