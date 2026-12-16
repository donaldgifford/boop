package activities

import (
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/donaldgifford/boop/internal/workflows"
)

// boop.run_id is the store's run ID, and each proposed update with a
// purl on both sides is one span event carrying its key.
func TestRunSpan(t *testing.T) {
	t.Parallel()
	if got := runKey("exec-1", 3); got != "exec-1:3" {
		t.Errorf("runKey() = %q, want exec-1:3", got)
	}
	exp := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp))
	_, span := tp.Tracer("t").Start(t.Context(), "RunActivity:RunRenovate")
	addUpdateEvents(span, []workflows.UpdateTuple{
		{Datasource: "npm", PackageName: "lodash", CurrentVersion: "4.17.20", NewVersion: "4.17.21", UpdateType: "patch", Manager: "npm"},
		{Datasource: "no-such-datasource", PackageName: "x", CurrentVersion: "1", NewVersion: "2"},
	})
	span.End()

	events := exp.GetSpans()[0].Events
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	key := ""
	for _, kv := range events[0].Attributes {
		if kv.Key == "boop.update.key" {
			key = kv.Value.AsString()
		}
	}
	if want := "pkg:npm/lodash@4.17.20 -> pkg:npm/lodash@4.17.21"; key != want {
		t.Errorf("boop.update.key = %q, want %q", key, want)
	}
}
