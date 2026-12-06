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

package workflows

import (
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// A pull source pulls, then checks for stale findings; a push source
// only checks; a failed pull still checks, so a silent source drains,
// then fails the pass (IMPL-0007 10.8, 10.10).
func TestImportWorkflow(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		pull    bool
		pullErr error
	}{
		"pull":        {pull: true},
		"push":        {},
		"pull failed": {pull: true, pullErr: errors.New("osv is down")},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(scanT0)
			env.RegisterWorkflowWithOptions(ImportWorkflow, workflow.RegisterOptions{Name: ImportWorkflowName})
			pulls := 0
			env.RegisterActivityWithOptions(func(_ context.Context, in *PullSourceInput) (*PullSourceResult, error) {
				pulls++
				if in.Source != "osv" || !in.At.Equal(scanT0) {
					t.Errorf("PullSource input = %+v", in)
				}
				if tt.pullErr != nil {
					return nil, temporal.NewNonRetryableApplicationError("pull", "test", tt.pullErr)
				}
				return &PullSourceResult{Documents: 2, Applied: 2, Cursor: "c"}, nil
			}, activity.RegisterOptions{Name: PullSourceActivity})
			var checked []CheckSourceStaleInput
			env.RegisterActivityWithOptions(func(_ context.Context, in *CheckSourceStaleInput) (*SourceStaleResult, error) {
				checked = append(checked, *in)
				return &SourceStaleResult{Due: 1, Recorded: true}, nil
			}, activity.RegisterOptions{Name: CheckSourceStaleActivity})

			env.ExecuteWorkflow(ImportWorkflowName, &ImportWorkflowInput{Source: "osv", Pull: tt.pull})
			if want := map[bool]int{true: 1, false: 0}[tt.pull]; pulls != want {
				t.Errorf("pulls = %d, want %d", pulls, want)
			}
			if len(checked) != 1 || checked[0].Source != "osv" || !checked[0].At.Equal(scanT0) {
				t.Errorf("stale checks = %+v", checked)
			}
			var res ImportResult
			err := env.GetWorkflowResult(&res)
			if tt.pullErr != nil {
				if err == nil {
					t.Fatal("a failed pull did not fail the pass")
				}
				return
			}
			if err != nil || !res.Stale.Recorded || (res.Pull != nil) != tt.pull {
				t.Fatalf("result = %+v, %v", res, err)
			}
			if tt.pull && res.Pull.Cursor != "c" {
				t.Errorf("pull = %+v", res.Pull)
			}
		})
	}
}

// A push source applies what a lost signal left received, older than
// PendingImportAge, then checks for stale findings; it never pulls
// (IMPL-0007 11.1).
func TestImportWorkflow_PushSweep(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(scanT0)
	env.RegisterWorkflowWithOptions(ImportWorkflow, workflow.RegisterOptions{Name: ImportWorkflowName})
	var swept []ApplyPendingInput
	env.RegisterActivityWithOptions(func(_ context.Context, in *ApplyPendingInput) (*ApplyPendingResult, error) {
		swept = append(swept, *in)
		return &ApplyPendingResult{Applied: 1, Rejected: 1}, nil
	}, activity.RegisterOptions{Name: ApplyPendingImportsActivity})
	env.RegisterActivityWithOptions(func(context.Context, *PullSourceInput) (*PullSourceResult, error) {
		t.Error("a push source pulled")
		return &PullSourceResult{}, nil
	}, activity.RegisterOptions{Name: PullSourceActivity})
	env.RegisterActivityWithOptions(func(context.Context, *CheckSourceStaleInput) (*SourceStaleResult, error) {
		return &SourceStaleResult{}, nil
	}, activity.RegisterOptions{Name: CheckSourceStaleActivity})

	env.ExecuteWorkflow(ImportWorkflowName, &ImportWorkflowInput{Source: "ci", Push: true})
	var res ImportResult
	if err := env.GetWorkflowResult(&res); err != nil {
		t.Fatal(err)
	}
	if len(swept) != 1 || swept[0].Source != "ci" || !swept[0].Before.Equal(scanT0.Add(-PendingImportAge)) {
		t.Errorf("sweeps = %+v", swept)
	}
	if res.Pending == nil || res.Pending.Applied != 1 || res.Pending.Rejected != 1 || res.Pull != nil {
		t.Errorf("result = %+v", res)
	}
}

// ImportPushWorkflow applies each signalled document once, in the order
// the push API signalled them, survives a failed apply, and completes
// after ImportPushIdle without a signal (IMPL-0007 11.1).
func TestImportPushWorkflow(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(scanT0)
	env.RegisterWorkflowWithOptions(ImportPushWorkflow, workflow.RegisterOptions{Name: ImportPushWorkflowName})
	var applied []string
	env.RegisterActivityWithOptions(func(_ context.Context, in *ApplyImportInput) (*ApplyImportResult, error) {
		if in.Source != "ci" {
			t.Errorf("ApplyImport source = %q", in.Source)
		}
		applied = append(applied, in.ID)
		if in.ID == "bad" {
			return nil, temporal.NewNonRetryableApplicationError("object gone", "test", nil)
		}
		return &ApplyImportResult{Outcome: "applied"}, nil
	}, activity.RegisterOptions{Name: ApplyImportActivity})

	env.RegisterDelayedCallback(func() {
		env.SignalWorkflow(ImportReceivedSignal, "a")
		env.SignalWorkflow(ImportReceivedSignal, "bad")
		env.SignalWorkflow(ImportReceivedSignal, "b")
	}, time.Second)
	env.RegisterDelayedCallback(func() { env.SignalWorkflow(ImportReceivedSignal, "c") }, 5*time.Minute)
	env.ExecuteWorkflow(ImportPushWorkflowName, &ImportPushInput{Source: "ci", Pending: []string{"first"}})

	if !env.IsWorkflowCompleted() {
		t.Fatal("the workflow did not complete when idle")
	}
	if err := env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if got := strings.Join(applied, ","); got != "first,a,bad,b,c" {
		t.Errorf("applied %s, want first,a,bad,b,c", got)
	}
}

// After ImportPushContinueAfter documents the workflow continues as new
// with the rest still to apply.
func TestImportPushWorkflow_ContinueAsNew(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(ImportPushWorkflow, workflow.RegisterOptions{Name: ImportPushWorkflowName})
	env.RegisterActivityWithOptions(func(context.Context, *ApplyImportInput) (*ApplyImportResult, error) {
		return &ApplyImportResult{Outcome: "applied"}, nil
	}, activity.RegisterOptions{Name: ApplyImportActivity})
	pending := make([]string, ImportPushContinueAfter+2)
	for i := range pending {
		pending[i] = strconv.Itoa(i)
	}
	env.ExecuteWorkflow(ImportPushWorkflowName, &ImportPushInput{Source: "ci", Pending: pending})

	var can *workflow.ContinueAsNewError
	if err := env.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want ContinueAsNew", err)
	}
	var next ImportPushInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatal(err)
	}
	if next.Source != "ci" || strings.Join(next.Pending, ",") != pending[ImportPushContinueAfter]+","+pending[ImportPushContinueAfter+1] {
		t.Errorf("continued with %+v", next)
	}
}
