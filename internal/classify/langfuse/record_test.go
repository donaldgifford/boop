package langfuse

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/classify"
)

// recordOne records c on a fresh recorder and returns its one span.
func recordOne(ctx context.Context, t *testing.T, o *Options, c *Call) sdktrace.ReadOnlySpan {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	o.Exporter = exp
	r, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	r.Record(ctx, c)
	if err := r.tp.ForceFlush(ctx); err != nil {
		t.Fatal(err)
	}
	spans := exp.GetSpans().Snapshots()
	if len(spans) != 1 {
		t.Fatalf("recorded %d spans, want 1", len(spans))
	}
	return spans[0]
}

func attrMap(kvs []attribute.KeyValue) map[string]string {
	m := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		m[string(kv.Key)] = kv.Value.String()
	}
	return m
}

func testCall(status string, err error) *Call {
	start := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	return &Call{
		Key: testKey, Package: "pkg:npm/left-pad", Provider: "systemone", UpdateType: "major", Public: true,
		Status: status, Err: err,
		Output: classify.Output{BreakingRisk: classify.RiskHigh, Confidence: 0.8, NotesQuality: classify.NotesFull},
		Usage: &classify.Usage{
			Endpoint: "typesafe", Model: "jev-1.14.0", InputTokens: 900, OutputTokens: 40, InputSHA256: "abc",
			Skipped: []classify.SkippedEndpoint{{Endpoint: "local", Reason: "status 503"}},
		},
		CostMicros: 1500, Start: start, End: start.Add(2 * time.Second),
	}
}

// A classified call is one root generation under its key's trace ID,
// with the table's attributes, and none naming a repository.
func TestRecord_Classified(t *testing.T) {
	t.Parallel()
	c := testCall(StatusClassified, nil)
	s := recordOne(context.Background(), t, &Options{Environment: "prod", Release: "0.21.0"}, c)
	if s.Parent().IsValid() {
		t.Errorf("parent = %v, want a root", s.Parent())
	}
	if got, want := s.SpanContext().TraceID(), TraceID(&testKey); got != want {
		t.Errorf("trace ID = %s, want %s", got, want)
	}
	if !s.StartTime().Equal(c.Start) || !s.EndTime().Equal(c.End) {
		t.Errorf("span %v to %v, want %v to %v", s.StartTime(), s.EndTime(), c.Start, c.End)
	}
	got := attrMap(s.Attributes())
	for k, want := range map[string]string{
		"langfuse.trace.name":                       "classify",
		"langfuse.observation.type":                 "generation",
		"langfuse.session.id":                       "pkg:npm/left-pad",
		"langfuse.trace.tags":                       `["jev","systemone","shown","systemone-v1"]`,
		"langfuse.observation.model.name":           "jev-1.14.0",
		"langfuse.observation.usage_details":        `{"input":900,"output":40}`,
		"langfuse.observation.cost_details":         `{"total":0.0015}`,
		"langfuse.observation.level":                "DEFAULT",
		"langfuse.environment":                      "prod",
		"langfuse.release":                          "0.21.0",
		"langfuse.trace.metadata.classifier":        "jev",
		"langfuse.trace.metadata.endpoint":          "typesafe",
		"langfuse.trace.metadata.version":           "systemone-v1",
		"langfuse.trace.metadata.purl_from":         testKey.PurlFrom,
		"langfuse.trace.metadata.purl_to":           testKey.PurlTo,
		"langfuse.trace.metadata.update_type":       "major",
		"langfuse.trace.metadata.public":            "true",
		"langfuse.trace.metadata.status":            "classified",
		"langfuse.trace.metadata.breaking_risk":     "high",
		"langfuse.trace.metadata.confidence":        "0.8",
		"langfuse.trace.metadata.notes_quality":     "full",
		"langfuse.trace.metadata.input_sha256":      "abc",
		"langfuse.trace.metadata.skipped_endpoints": `[{"endpoint":"local","reason":"status 503"}]`,
	} {
		if got[k] != want {
			t.Errorf("%s = %q, want %q", k, got[k], want)
		}
	}
	for k := range got {
		if strings.Contains(k, "repo") || strings.Contains(k, "owner") || strings.Contains(k, "pull") ||
			k == "langfuse.trace.metadata.boopd_trace_id" {
			t.Errorf("attribute %s recorded", k)
		}
	}
}

// The level follows the status, with the error as the status message.
func TestRecord_Levels(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]string{StatusFailed: "ERROR", StatusUnavailable: "WARNING"} {
		s := recordOne(context.Background(), t, &Options{}, testCall(status, errors.New("why")))
		got := attrMap(s.Attributes())
		if got["langfuse.observation.level"] != want || got["langfuse.observation.status_message"] != "why" {
			t.Errorf("%s: level %q message %q, want %q and the error", status, got["langfuse.observation.level"],
				got["langfuse.observation.status_message"], want)
		}
		if _, ok := got["langfuse.trace.metadata.breaking_risk"]; ok {
			t.Errorf("%s: a classification's metadata recorded", status)
		}
	}
}

// Under a sampled pipeline 1 span the generation links to it and names
// its trace ID; it stays a root of its own trace.
func TestRecord_LinksPipelineOne(t *testing.T) {
	t.Parallel()
	p1 := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled,
	})
	s := recordOne(trace.ContextWithSpanContext(context.Background(), p1), t, &Options{}, testCall(StatusClassified, nil))
	if s.Parent().IsValid() || s.SpanContext().TraceID() != TraceID(&testKey) {
		t.Errorf("span %v under %v, want a root under the key's trace", s.SpanContext(), s.Parent())
	}
	if links := s.Links(); len(links) != 1 || links[0].SpanContext.SpanID() != p1.SpanID() {
		t.Errorf("links = %+v, want the pipeline 1 span", links)
	}
	if got := attrMap(s.Attributes())["langfuse.trace.metadata.boopd_trace_id"]; got != p1.TraceID().String() {
		t.Errorf("boopd_trace_id = %q, want %s", got, p1.TraceID())
	}
}

// With content capture the generation holds the request sent and the
// raw answer with the classification; without it, neither.
func TestRecord_Content(t *testing.T) {
	t.Parallel()
	c := testCall(StatusClassified, nil)
	c.Usage.Request = []byte(`{"model":"jev-1.14.0","state":{"release_notes":"Drops Node 18."}}`)
	c.Usage.Response = []byte(`{"answers":{}}`)
	got := attrMap(recordOne(context.Background(), t, &Options{CaptureContent: true}, c).Attributes())
	if got["langfuse.observation.input"] != string(c.Usage.Request) {
		t.Errorf("input = %q, want the request", got["langfuse.observation.input"])
	}
	want := `{"response":{"answers":{}},"classification":{"breaking_risk":"high","confidence":0.8,` +
		`"breaking_changes":null,"requires_action":null,"notes_quality":"full"}}`
	if got["langfuse.observation.output"] != want {
		t.Errorf("output = %s, want %s", got["langfuse.observation.output"], want)
	}

	got = attrMap(recordOne(context.Background(), t, &Options{}, c).Attributes())
	for _, k := range []string{"langfuse.observation.input", "langfuse.observation.output"} {
		if v, ok := got[k]; ok {
			t.Errorf("capture off: %s = %.80s", k, v)
		}
	}
}

// An unavailable call keeps what was sent and the error body, and has
// no classification.
func TestRecord_ContentUnavailable(t *testing.T) {
	t.Parallel()
	c := testCall(StatusUnavailable, errors.New("no endpoint answered"))
	c.Usage.Request = []byte(`{"messages":[]}`)
	c.Usage.Response = []byte("upstream timed out")
	got := attrMap(recordOne(context.Background(), t, &Options{CaptureContent: true}, c).Attributes())
	if got["langfuse.observation.output"] != `{"response":"upstream timed out"}` {
		t.Errorf("output = %s", got["langfuse.observation.output"])
	}
}
