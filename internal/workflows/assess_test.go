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
	"fmt"
	"log/slog"
	"slices"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/assess"
)

func TestAssessRequest_Merge(t *testing.T) {
	t.Parallel()
	r := AssessRequest{RepoIDs: []int64{3, 1}}
	r.Merge(&AssessRequest{RepoIDs: []int64{1, 2}})
	if !slices.Equal(r.RepoIDs, []int64{1, 2, 3}) || r.All {
		t.Errorf("merged = %+v", r)
	}
	r.Merge(&AssessRequest{All: true})
	if !r.All || r.RepoIDs != nil || r.Empty() {
		t.Errorf("merged with all = %+v", r)
	}
	if !(&AssessRequest{}).Empty() {
		t.Error("the zero request is not empty")
	}
}

// assessEnv is a test environment with AssessWorkflow and its two
// activities; compute answers ComputeSignals.
type assessEnv struct {
	env      *testsuite.TestWorkflowEnvironment
	computed []ComputeSignalsInput
	recorded []RecordAssessmentInput
}

func newAssessEnv(t *testing.T, compute func(*ComputeSignalsInput) (*ComputeSignalsResult, error)) *assessEnv {
	t.Helper()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	e := &assessEnv{env: suite.NewTestWorkflowEnvironment()}
	e.env.SetStartTime(scanT0)
	e.env.RegisterWorkflowWithOptions(AssessWorkflow, workflow.RegisterOptions{Name: AssessWorkflowName})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *ComputeSignalsInput) (*ComputeSignalsResult, error) {
		e.computed = append(e.computed, *in)
		return compute(in)
	}, activity.RegisterOptions{Name: ComputeSignalsActivity})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *RecordAssessmentInput) (*RecordAssessmentResult, error) {
		e.recorded = append(e.recorded, *in)
		return &RecordAssessmentResult{Assessed: len(in.Assessed)}, nil
	}, activity.RegisterOptions{Name: RecordAssessmentActivity})
	return e
}

// pagedCompute answers a pass over every repository in two pages and
// any other in one, each with one changed pull request.
func pagedCompute(in *ComputeSignalsInput) (*ComputeSignalsResult, error) {
	one := []PRAssessment{{RepoID: 10, Number: 1, Signals: &assess.Signals{CI: assess.CISuccess}, Digest: "d"}}
	if in.All && in.AfterRepo == 0 {
		return &ComputeSignalsResult{Assessed: one, Examined: AssessPage, More: true, AfterRepo: 10, AfterNumber: 1}, nil
	}
	return &ComputeSignalsResult{Assessed: one, Examined: 1}, nil
}

// The first pass is a sweep over every pull request, paged; a request
// after it passes over its repositories; AssessSweepEvery after the
// first sweep comes the next, whatever was asked in between
// (IMPL-0007 16.6).
func TestAssessWorkflow_SweepsAndRequests(t *testing.T) {
	t.Parallel()
	e := newAssessEnv(t, pagedCompute)
	e.env.RegisterDelayedCallback(func() {
		e.env.SignalWorkflow(AssessSignal, &AssessRequest{RepoIDs: []int64{12}})
		e.env.SignalWorkflow(AssessSignal, &AssessRequest{RepoIDs: []int64{11, 12}})
	}, 10*time.Minute)
	e.env.RegisterDelayedCallback(func() {
		e.env.SignalWorkflow(AssessSignal, &AssessRequest{RepoIDs: []int64{13}})
	}, AssessSweepEvery+10*time.Minute)
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, AssessSweepEvery+time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{Pending: AssessRequest{RepoIDs: []int64{10}}})

	if err := e.env.GetWorkflowError(); err == nil || !isCanceled(err) {
		t.Fatalf("workflow error = %v, want canceled", err)
	}
	var got []string
	for _, c := range e.computed {
		if c.All {
			got = append(got, fmt.Sprintf("all@%d", c.AfterRepo))
		} else {
			got = append(got, fmt.Sprintf("repos%v", c.RepoIDs))
		}
	}
	// The first sweep absorbs the first request; the second sweep is due
	// AssessSweepEvery after the first, before 13's request, which makes
	// a pass of its own.
	want := []string{"all@0", "all@10", "repos[11 12]", "all@0", "all@10", "repos[13]"}
	if !slices.Equal(got, want) {
		t.Fatalf("passes = %v, want %v", got, want)
	}
	if len(e.recorded) != len(want) {
		t.Errorf("recorded %d pages, want %d", len(e.recorded), len(want))
	}
}

// A page that finds nothing changed records nothing; with no request a
// sweep every AssessSweepEvery, and the run continues as new after
// AssessContinueAfter passes with when it last swept.
func TestAssessWorkflow_ContinuesAsNew(t *testing.T) {
	t.Parallel()
	e := newAssessEnv(t, func(*ComputeSignalsInput) (*ComputeSignalsResult, error) {
		return &ComputeSignalsResult{Examined: 3}, nil
	})
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	err := e.env.GetWorkflowError()
	var can *workflow.ContinueAsNewError
	if !errors.As(err, &can) {
		t.Fatalf("workflow error = %v, want continue-as-new", err)
	}
	if len(e.computed) != AssessContinueAfter || len(e.recorded) != 0 {
		t.Errorf("computed %d, recorded %d; want %d and none", len(e.computed), len(e.recorded), AssessContinueAfter)
	}
	for _, c := range e.computed {
		if !c.All {
			t.Fatalf("a pass with no request was %+v, want a sweep", c)
		}
	}
}

// A failed page ends the pass; the next request makes a new one.
func TestAssessWorkflow_FailedPage(t *testing.T) {
	t.Parallel()
	e := newAssessEnv(t, func(in *ComputeSignalsInput) (*ComputeSignalsResult, error) {
		if in.All {
			return nil, errors.New("store down")
		}
		return &ComputeSignalsResult{Examined: 1}, nil
	})
	e.env.RegisterDelayedCallback(func() {
		e.env.SignalWorkflow(AssessSignal, &AssessRequest{RepoIDs: []int64{5}})
	}, time.Hour)
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, 2*time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v, want canceled", err)
	}
	last := e.computed[len(e.computed)-1]
	if last.All || !slices.Equal(last.RepoIDs, []int64{5}) || len(e.recorded) != 0 {
		t.Errorf("last pass %+v, recorded %d; want repository 5 after the failed sweep", last, len(e.recorded))
	}
}
