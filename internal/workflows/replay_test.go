package workflows_test

import (
	"log/slog"
	"path/filepath"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.temporal.io/sdk/interceptor"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/workflows"
)

// TestReplay_Histories replays every recorded history through today's
// workflow code, so a change that would break a running workflow fails
// here (IMPL-0004 OQ3). TestRecordReplayHistories records them. Each
// replays twice: without interceptors, as with tracing off, and with
// the tracing interceptors Dial adds when it is on (IMPL-0009 2.3).
func TestReplay_Histories(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "replay", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no replay histories in testdata/replay")
	}
	modes := map[string][]interceptor.WorkerInterceptor{"untraced": nil, "traced": tracingInterceptors(t)}
	for _, f := range files {
		for mode, ics := range modes {
			t.Run(mode+"/"+filepath.Base(f), func(t *testing.T) {
				t.Parallel()
				replay(t, f, ics)
			})
		}
	}
}

// tracingInterceptors are Dial's, over a provider that samples every
// unit and keeps its spans in memory.
func tracingInterceptors(t *testing.T) []interceptor.WorkerInterceptor {
	t.Helper()
	sampler := sdktrace.AlwaysSample()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(tracetest.NewInMemoryExporter()),
		sdktrace.WithSampler(sampler),
		sdktrace.WithIDGenerator(observability.IDGenerator()),
	)
	ics, err := (&temporal.Tracing{Provider: tp, Sampler: sampler}).WorkerInterceptors()
	if err != nil {
		t.Fatal(err)
	}
	return ics
}

// replay replays the history in f with the interceptors ics.
func replay(t *testing.T, f string, ics []interceptor.WorkerInterceptor) {
	t.Helper()
	r, err := worker.NewWorkflowReplayerWithOptions(worker.WorkflowReplayerOptions{Interceptors: ics})
	if err != nil {
		t.Fatal(err)
	}
	workflows.Register(r)
	// boopd-scan's own; the others it shares are registered above.
	r.RegisterWorkflowWithOptions(workflows.ScanWorkflow, workflow.RegisterOptions{Name: workflows.ScanWorkflowName})
	r.RegisterWorkflowWithOptions(workflows.ImportWorkflow, workflow.RegisterOptions{Name: workflows.ImportWorkflowName})
	r.RegisterWorkflowWithOptions(workflows.ImportPushWorkflow, workflow.RegisterOptions{Name: workflows.ImportPushWorkflowName})
	r.RegisterWorkflowWithOptions(workflows.EffectWorkflow, workflow.RegisterOptions{Name: workflows.EffectWorkflowName})
	r.RegisterWorkflowWithOptions(workflows.ImageScanWorkflow, workflow.RegisterOptions{Name: workflows.ImageScanWorkflowName})
	r.RegisterWorkflowWithOptions(workflows.AssessWorkflow, workflow.RegisterOptions{Name: workflows.AssessWorkflowName})
	logger := log.NewStructuredLogger(slog.New(slog.DiscardHandler))
	if err := r.ReplayWorkflowHistoryFromJSONFile(logger, f); err != nil {
		t.Errorf("replay %s: %v", f, err)
	}
}
