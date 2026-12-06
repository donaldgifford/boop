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
	"testing"

	"go.temporal.io/sdk/activity"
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
