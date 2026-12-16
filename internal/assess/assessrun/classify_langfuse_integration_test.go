//go:build integration

package assessrun_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
)

// spanSink is an exporter that keeps every span, through shutdown.
type spanSink struct {
	mu    sync.Mutex
	spans []sdktrace.ReadOnlySpan
}

func (s *spanSink) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.spans = append(s.spans, spans...)
	return nil
}

func (*spanSink) Shutdown(context.Context) error { return nil }

func (s *spanSink) byPurlTo() map[string]map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]map[string]string{}
	for _, sp := range s.spans {
		attrs := map[string]string{}
		for _, kv := range sp.Attributes() {
			attrs[string(kv.Key)] = kv.Value.String()
		}
		out[attrs["langfuse.trace.metadata.purl_to"]+" "+attrs["langfuse.trace.metadata.classifier"]] = attrs
	}
	return out
}

// TestClassify_LangfuseContent (IMPL-0009 7.4): with content capture on,
// a private package goes to Langfuse only as far as it went to a
// classifier. The shown public classifier has remote endpoints only, so
// the fleet owner's own @acme/widgets is never sent to it and it has no
// trace for it; the private classifier allows private packages, so its
// call is recorded with the notes it was sent and the answer.
func TestClassify_LangfuseContent(t *testing.T) {
	t.Parallel()
	s := newSeeded(t)
	s.seedOpen(t)
	m := newModel(t, func(string) (int, string) { return http.StatusOK, chat(lowAnswer) })
	remote := classify.Endpoint{Name: "remote", URL: m.URL, Model: "jev-1"}
	public := newClassifier(t, "jev", classify.ProviderOpenAI, remote)
	private, err := classify.New(&classify.Options{
		Name: "open", Provider: classify.ProviderOpenAI, Endpoints: []classify.Endpoint{remote},
		MaxInputBytes: 16384, Timeout: 5 * time.Second, AllowPrivate: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	sink := &spanSink{}
	rec, err := langfuse.New(t.Context(), &langfuse.Options{CaptureContent: true, Exporter: sink})
	if err != nil {
		t.Fatal(err)
	}
	set := classify.NewSet(&classify.Plan{UsePublic: "jev", UsePrivate: "open", PublicRegistries: []string{"npm"}, MaxPerDay: 10},
		public, private)
	a := assessrun.New(&assessrun.Deps{
		Store: s.scan, Logger: quiet, Now: ticking(now),
		Classify: &assessrun.Classifying{Set: set, Store: s.scan, Recorder: rec},
	})
	if res := classifyPass(t, a); res == nil || res.Classified != 3 {
		t.Fatalf("ClassifyUpdate = %+v, want three classified", res)
	}
	if err := rec.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}

	traces := sink.byPurlTo()
	if len(traces) != 3 {
		t.Fatalf("recorded %d traces, want 3: %v", len(traces), keys(traces))
	}
	for k, attrs := range traces {
		widgets := strings.Contains(k, "widgets")
		if widgets && !strings.HasSuffix(k, " open") {
			t.Errorf("the private package was recorded for %s", k)
		}
		if !widgets && !strings.HasSuffix(k, " jev") {
			t.Errorf("a public package was recorded for %s", k)
		}
		if !strings.Contains(attrs["langfuse.observation.output"], `"classification"`) {
			t.Errorf("%s: output %.120s, want the classification", k, attrs["langfuse.observation.output"])
		}
	}
	for _, k := range keys(traces) {
		if strings.Contains(k, "widgets") && !strings.Contains(traces[k]["langfuse.observation.input"], "Adds a size option") {
			t.Errorf("%s: input %.120s, want the notes the classifier was sent", k, traces[k]["langfuse.observation.input"])
		}
	}
}

func keys(m map[string]map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
