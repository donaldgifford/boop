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
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestEffectRequest_Merge(t *testing.T) {
	t.Parallel()
	r := EffectRequest{RepoIDs: []int64{3, 1}}
	r.Merge(&EffectRequest{RepoIDs: []int64{1, 2}})
	if !slices.Equal(r.RepoIDs, []int64{1, 2, 3}) || r.All {
		t.Errorf("merged = %+v", r)
	}
	r.Merge(&EffectRequest{All: true})
	if !r.All || r.RepoIDs != nil || r.Empty() {
		t.Errorf("merged with all = %+v", r)
	}
	if !(&EffectRequest{}).Empty() {
		t.Error("the zero request is not empty")
	}
}

// effectEnv is a test environment with EffectWorkflow and its three
// activities; collect answers CollectPurls.
type effectEnv struct {
	env       *testsuite.TestWorkflowEnvironment
	collected []CollectPurlsInput
	matched   []MatchPurlsInput
	recorded  []RecordEffectsInput
}

func newEffectEnv(t *testing.T, collect func(*CollectPurlsInput) (*CollectPurlsResult, error), matchErr error) *effectEnv {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	e := &effectEnv{env: suite.NewTestWorkflowEnvironment()}
	e.env.SetStartTime(scanT0)
	e.env.RegisterWorkflowWithOptions(EffectWorkflow, workflow.RegisterOptions{Name: EffectWorkflowName})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *CollectPurlsInput) (*CollectPurlsResult, error) {
		e.collected = append(e.collected, *in)
		return collect(in)
	}, activity.RegisterOptions{Name: CollectPurlsActivity})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *MatchPurlsInput) (*MatchPurlsResult, error) {
		e.matched = append(e.matched, *in)
		if matchErr != nil {
			return nil, matchErr
		}
		return &MatchPurlsResult{Matched: in.Batches[0].Count}, nil
	}, activity.RegisterOptions{Name: MatchPurlsActivity})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *RecordEffectsInput) (*RecordEffectsResult, error) {
		e.recorded = append(e.recorded, *in)
		return &RecordEffectsResult{Repositories: len(in.RepoIDs), Changed: 1}, nil
	}, activity.RegisterOptions{Name: RecordEffectsActivity})
	return e
}

// A burst of requests within EffectSettle makes one pass over their
// union; a request after it makes another; with nothing more the
// workflow completes after EffectIdle (IMPL-0007 12.5).
func TestEffectWorkflow_SettlesAndMerges(t *testing.T) {
	t.Parallel()
	e := newEffectEnv(t, func(in *CollectPurlsInput) (*CollectPurlsResult, error) {
		return &CollectPurlsResult{
			Runner: "grype", DBVersion: "2026-12-05T06:20:24Z", Purls: 2,
			Batches: []PurlBatch{{Key: "scan/purls/" + in.Pass + "/0.purls", Count: 2}},
		}, nil
	}, nil)
	e.env.RegisterDelayedCallback(func() {
		e.env.SignalWorkflow(EffectsSignal, &EffectRequest{RepoIDs: []int64{12}})
		e.env.SignalWorkflow(EffectsSignal, &EffectRequest{RepoIDs: []int64{11, 12}})
	}, 10*time.Second)
	e.env.RegisterDelayedCallback(func() {
		e.env.SignalWorkflow(EffectsSignal, &EffectRequest{All: true})
	}, 10*time.Minute)
	e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{10}}})

	if !e.env.IsWorkflowCompleted() {
		t.Fatal("the workflow did not complete when idle")
	}
	if err := e.env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if len(e.collected) != 2 || !slices.Equal(e.collected[0].RepoIDs, []int64{10, 11, 12}) || !e.collected[1].All {
		t.Fatalf("collected %+v, want {10,11,12} then all", e.collected)
	}
	if len(e.matched) != 2 || e.matched[0].DBVersion != "2026-12-05T06:20:24Z" || e.matched[0].Runner != "grype" ||
		e.matched[0].Pass != e.collected[0].Pass {
		t.Errorf("matched %+v", e.matched)
	}
	if len(e.recorded) != 2 || e.recorded[0].DBVersion != "2026-12-05T06:20:24Z" || !e.recorded[1].All {
		t.Errorf("recorded %+v", e.recorded)
	}
}

// With every purl cached there is no match Job; with no database yet
// nothing is recorded; a failed match still records, as unknown.
func TestEffectWorkflow_SkipsAndFailures(t *testing.T) {
	t.Parallel()
	t.Run("cached", func(t *testing.T) {
		t.Parallel()
		e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
			return &CollectPurlsResult{Runner: "grype", DBVersion: "v"}, nil
		}, nil)
		e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{1}}})
		if len(e.matched) != 0 || len(e.recorded) != 1 {
			t.Errorf("matched %d, recorded %d; want 0 and 1", len(e.matched), len(e.recorded))
		}
	})
	t.Run("no database", func(t *testing.T) {
		t.Parallel()
		e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) { return &CollectPurlsResult{}, nil }, nil)
		e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{All: true}})
		if err := e.env.GetWorkflowError(); err != nil || len(e.matched) != 0 || len(e.recorded) != 0 {
			t.Errorf("error %v, matched %d, recorded %d; want none", err, len(e.matched), len(e.recorded))
		}
	})
	t.Run("match failed", func(t *testing.T) {
		t.Parallel()
		e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
			return &CollectPurlsResult{Runner: "grype", DBVersion: "v", Purls: 1, Batches: []PurlBatch{{Key: "k", Count: 1}}}, nil
		}, temporal.NewNonRetryableApplicationError("job failed", "test", nil))
		e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{1}}})
		if err := e.env.GetWorkflowError(); err != nil || len(e.recorded) != 1 {
			t.Errorf("error %v, recorded %d; want a record after the failed match", err, len(e.recorded))
		}
	})
	t.Run("collect failed", func(t *testing.T) {
		t.Parallel()
		e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
			return nil, temporal.NewNonRetryableApplicationError("store down", "test", nil)
		}, nil)
		e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{1}}})
		if err := e.env.GetWorkflowError(); err != nil || len(e.recorded) != 0 {
			t.Errorf("error %v, recorded %d; want the pass dropped", err, len(e.recorded))
		}
	})
}

// After EffectContinueAfter passes the workflow continues as new with
// what is still pending.
func TestEffectWorkflow_ContinueAsNew(t *testing.T) {
	t.Parallel()
	e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
		return &CollectPurlsResult{Runner: "grype", DBVersion: "v"}, nil
	}, nil)
	for i := range EffectContinueAfter + 1 {
		e.env.RegisterDelayedCallback(func() {
			e.env.SignalWorkflow(EffectsSignal, &EffectRequest{RepoIDs: []int64{int64(i + 1)}})
		}, time.Duration(i)*2*EffectSettle+time.Second)
	}
	e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{})
	var can *workflow.ContinueAsNewError
	if err := e.env.GetWorkflowError(); !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want ContinueAsNew", err)
	}
	var next EffectWorkflowInput
	if err := converter.GetDefaultDataConverter().FromPayloads(can.Input, &next); err != nil {
		t.Fatal(err)
	}
	if len(e.recorded) != EffectContinueAfter || next.Pending.Empty() {
		t.Errorf("recorded %d passes, continued with %+v", len(e.recorded), next.Pending)
	}
}
