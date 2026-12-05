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
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// A pass checks the database, then matches against it; a failed check
// matches against the last recorded database (IMPL-0007 7.4).
func TestMatchWorkflow(t *testing.T) {
	t.Parallel()
	for name, checkErr := range map[string]error{"checked": nil, "check failed": errors.New("pull failed")} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var suite testsuite.WorkflowTestSuite
			suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(scanT0)
			env.RegisterWorkflowWithOptions(MatchWorkflow, workflow.RegisterOptions{Name: MatchWorkflowName})
			built := scanT0.Add(-time.Hour)
			env.RegisterActivityWithOptions(func(_ context.Context, in *CheckVulnDBInput) (*VulnDB, error) {
				if in.Pass != "20261205t1200" {
					t.Errorf("pass = %q", in.Pass)
				}
				if checkErr != nil {
					return nil, temporal.NewNonRetryableApplicationError("check", "test", checkErr)
				}
				return &VulnDB{Runner: in.Runner, Built: built}, nil
			}, activity.RegisterOptions{Name: CheckVulnDBActivity})
			var got MatchSBOMsInput
			env.RegisterActivityWithOptions(func(_ context.Context, in *MatchSBOMsInput) (*MatchResult, error) {
				got = *in
				return &MatchResult{Pending: 2, Matched: 2}, nil
			}, activity.RegisterOptions{Name: MatchSBOMsActivity})
			env.ExecuteWorkflow(MatchWorkflowName, &MatchWorkflowInput{Runner: "grype"})
			var res MatchResult
			if err := env.GetWorkflowResult(&res); err != nil || res.Matched != 2 {
				t.Fatalf("result = %+v, %v", res, err)
			}
			if got.Runner != "grype" || got.RepoID != 0 || (checkErr == nil) != (got.DB != nil) {
				t.Errorf("MatchSBOMs input = %+v", got)
			}
		})
	}
}

// A scan that stores an SBOM matches it at once with each match runner
// (IMPL-0007 7.5).
func TestScanWorkflow_MatchesNewSBOM(t *testing.T) {
	t.Parallel()
	p := newSW(t)
	p.result = &ScanRunResult{
		ScanID: "s", Outcome: ScanSucceeded, Objects: []ScanObject{{Runner: "syft", Key: "sbom/7/abc/syft.cyclonedx-json.json"}},
	}
	var matched []MatchSBOMsInput
	p.env.RegisterActivityWithOptions(func(_ context.Context, in *MatchSBOMsInput) (*MatchResult, error) {
		matched = append(matched, *in)
		return &MatchResult{}, nil
	}, activity.RegisterOptions{Name: MatchSBOMsActivity})
	p.matchRunners = []string{"grype"}
	p.signal(time.Minute, RescanSignal, Recheck{RequestID: "req-9"})
	p.run(reached(), time.Hour)
	if len(matched) != 1 || matched[0].RepoID != 7 || matched[0].Runner != "grype" || matched[0].CauseKey != "req-9" {
		t.Errorf("matched = %+v", matched)
	}
}
