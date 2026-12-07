package workflows_test

import (
	"log/slog"
	"path/filepath"
	"testing"

	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/workflows"
)

// TestReplay_Histories replays every recorded history through today's
// workflow code, so a change that would break a running workflow fails
// here (IMPL-0004 OQ3). TestRecordReplayHistories records them.
func TestReplay_Histories(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "replay", "*.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no replay histories in testdata/replay")
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			r := worker.NewWorkflowReplayer()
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
		})
	}
}
