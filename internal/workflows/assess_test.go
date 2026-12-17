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
	"sync"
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
	// decide is the pull requests RecordAssessment reports decided, as
	// it does while Langfuse scores are on; nil reports none.
	decide func(*RecordAssessmentInput) []DecidedPR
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
		res := &RecordAssessmentResult{Assessed: len(in.Assessed)}
		if e.decide != nil {
			res.Decided = e.decide(in)
		}
		return res, nil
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

// holdClassify keeps one request per update with every repository that
// carries it, most fixes first, then most repositories, cut to
// ClassifyHold (IMPL-0007 17.8).
func TestHoldClassify(t *testing.T) {
	t.Parallel()
	req := func(to string, fixes, repos int, repo int64, cls ...string) ClassifyRequest {
		return ClassifyRequest{
			PurlFrom:    "pkg:npm/a@1",
			PurlTo:      "pkg:npm/a@" + to,
			Fixes:       fixes,
			Repos:       repos,
			RepoIDs:     []int64{repo},
			Classifiers: cls,
		}
	}
	held := holdClassify(nil, []ClassifyRequest{req("2", 0, 1, 1, "jev"), req("3", 0, 5, 2, "jev"), req("4", 2, 1, 3, "jev")})
	held = holdClassify(held, []ClassifyRequest{req("2", 0, 1, 7, "haiku"), req("2", 0, 1, 8, "jev")})
	order := make([]string, 0, len(held))
	for _, h := range held {
		order = append(order, h.PurlTo)
	}
	if !slices.Equal(order, []string{"pkg:npm/a@4", "pkg:npm/a@3", "pkg:npm/a@2"}) {
		t.Fatalf("order = %v", order)
	}
	if m := held[2]; !slices.Equal(m.RepoIDs, []int64{1, 7, 8}) || m.Repos != 3 || !slices.Equal(m.Classifiers, []string{"jev", "haiku"}) {
		t.Errorf("merged = %+v", m)
	}
	many := make([]ClassifyRequest, 0, ClassifyHold+20)
	for i := range ClassifyHold + 20 {
		many = append(many, req(fmt.Sprint(i), i%3, 1, int64(i)))
	}
	if got := holdClassify(nil, many); len(got) != ClassifyHold || got[0].Fixes != 2 {
		t.Errorf("held %d, first %+v", len(got), got[0])
	}
}

// classifyEnv is an assessEnv whose ComputeSignals asks for a
// classification of each update in todo, and whose ClassifyUpdate is
// classify.
func classifyEnv(
	t *testing.T,
	todo []ClassifyRequest,
	classify func(*ClassifyUpdateInput) *ClassifyUpdateResult,
) (*assessEnv, *[]ClassifyUpdateInput) {
	t.Helper()
	var batches []ClassifyUpdateInput
	e := newAssessEnv(t, func(in *ComputeSignalsInput) (*ComputeSignalsResult, error) {
		if !in.All {
			// The follow-up pass finds the classifications recorded.
			return &ComputeSignalsResult{Examined: len(in.RepoIDs)}, nil
		}
		return &ComputeSignalsResult{Examined: len(todo), Classify: todo}, nil
	})
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *ClassifyUpdateInput) (*ClassifyUpdateResult, error) {
		batches = append(batches, *in)
		return classify(in), nil
	}, activity.RegisterOptions{Name: ClassifyUpdateActivity})
	return e, &batches
}

func requests(n int) []ClassifyRequest {
	out := make([]ClassifyRequest, 0, n)
	for i := range n {
		out = append(out, ClassifyRequest{
			PurlFrom: "pkg:npm/p@1", PurlTo: fmt.Sprintf("pkg:npm/p@%03d", i), Classifiers: []string{"jev"},
			RepoIDs: []int64{int64(100 + i)}, Fixes: i % 2, Repos: 1,
		})
	}
	return out
}

// After the pages the pass asks ClassifyUpdate in batches, fixes first,
// and passes again over the repositories whose classifications were
// recorded (IMPL-0007 17.6).
func TestAssessWorkflow_Classifies(t *testing.T) {
	t.Parallel()
	todo := requests(2*ClassifyBatch + 3)
	e, batches := classifyEnv(t, todo, func(in *ClassifyUpdateInput) *ClassifyUpdateResult {
		res := &ClassifyUpdateResult{Classified: len(in.Requests)}
		for _, r := range in.Requests[:1] {
			res.RepoIDs = append(res.RepoIDs, r.RepoIDs...)
		}
		return res
	})
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v", err)
	}
	if len(*batches) != 3 || len((*batches)[0].Requests) != ClassifyBatch || len((*batches)[2].Requests) != 3 {
		t.Fatalf("batches = %d", len(*batches))
	}
	for _, r := range (*batches)[0].Requests {
		if r.Fixes != 1 {
			t.Errorf("first batch has %+v; the updates with fixes come first", r)
		}
	}
	// The follow-up pass is over the three batches' first repositories.
	var follow *ComputeSignalsInput
	for i := range e.computed {
		if !e.computed[i].All {
			follow = &e.computed[i]
		}
	}
	if follow == nil || len(follow.RepoIDs) != 3 {
		t.Errorf("follow-up = %+v", follow)
	}
}

// A batch that spends the budget stops the pass; the updates it did not
// reach are passed over again, so their pull requests are marked
// skipped. No request, no ClassifyUpdate (IMPL-0007 17.8).
func TestAssessWorkflow_ClassifyBudgetSpent(t *testing.T) {
	t.Parallel()
	todo := requests(3 * ClassifyBatch)
	e, batches := classifyEnv(t, todo, func(in *ClassifyUpdateInput) *ClassifyUpdateResult {
		return &ClassifyUpdateResult{Classified: 2, RepoIDs: in.Requests[0].RepoIDs, BudgetSpent: true, Stop: true}
	})
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v", err)
	}
	if len(*batches) != 1 {
		t.Fatalf("batches = %d, want 1", len(*batches))
	}
	var follow []int64
	for i := range e.computed {
		if !e.computed[i].All {
			follow = e.computed[i].RepoIDs
		}
	}
	// The first batch's first repository and every repository after the
	// batch.
	if len(follow) != 1+2*ClassifyBatch {
		t.Errorf("follow-up over %d repositories", len(follow))
	}

	none, noBatches := classifyEnv(t, nil, func(*ClassifyUpdateInput) *ClassifyUpdateResult {
		t.Error("ClassifyUpdate ran with no request")
		return &ClassifyUpdateResult{}
	})
	none.env.RegisterDelayedCallback(none.env.CancelWorkflow, time.Hour)
	none.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if len(*noBatches) != 0 {
		t.Error("ClassifyUpdate ran")
	}
}

// Unreachable endpoints stop the pass without a follow-up: nothing moved.
func TestAssessWorkflow_ClassifyUnavailable(t *testing.T) {
	t.Parallel()
	e, batches := classifyEnv(t, requests(2*ClassifyBatch), func(*ClassifyUpdateInput) *ClassifyUpdateResult {
		return &ClassifyUpdateResult{Stop: true}
	})
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if len(*batches) != 1 {
		t.Errorf("batches = %d, want 1", len(*batches))
	}
	for _, c := range e.computed {
		if !c.All {
			t.Errorf("a follow-up pass %+v with nothing recorded", c)
		}
	}
}

// pushEnv is newAssessEnv with PushScores, which records its inputs and
// fails while fail is set. The pass runs its pages' pushes concurrently,
// so the record is locked; pushed returns a copy of it.
func pushEnv(t *testing.T, decide func(*RecordAssessmentInput) []DecidedPR, fail bool) (e *assessEnv, pushed func() []PushScoresInput) {
	t.Helper()
	e = newAssessEnv(t, pagedCompute)
	e.decide = decide
	var (
		mu  sync.Mutex
		ins []PushScoresInput
	)
	e.env.RegisterActivityWithOptions(func(_ context.Context, in *PushScoresInput) (*PushScoresResult, error) {
		mu.Lock()
		ins = append(ins, *in)
		mu.Unlock()
		if fail {
			return nil, errors.New("langfuse down")
		}
		return &PushScoresResult{Scores: 2 * len(in.Decided)}, nil
	}, activity.RegisterOptions{Name: PushScoresActivity})
	return e, func() []PushScoresInput {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(ins)
	}
}

// decideFirst reports each page's first pull request decided clean.
func decideFirst(in *RecordAssessmentInput) []DecidedPR {
	pa := in.Assessed[0]
	return []DecidedPR{{RepoID: pa.RepoID, Number: pa.Number, Outcome: assess.OutcomeClean}}
}

// With scores on, each page whose RecordAssessment reports decided pull
// requests gets a PushScores for them (IMPL-0009 9.2, 9.5); the first
// sweep's two pages make two.
func TestAssessWorkflow_PushesScores(t *testing.T) {
	t.Parallel()
	e, pushed := pushEnv(t, decideFirst, false)
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v", err)
	}
	pushes := pushed()
	if len(pushes) != len(e.recorded) || len(pushes) != 2 {
		t.Fatalf("%d pushes for %d recorded pages, want one each", len(pushes), len(e.recorded))
	}
	want := DecidedPR{RepoID: 10, Number: 1, Outcome: assess.OutcomeClean}
	for _, in := range pushes {
		if len(in.Decided) != 1 || in.Decided[0] != want {
			t.Errorf("pushed %+v, want %+v", in.Decided, want)
		}
	}
}

// With scores off, RecordAssessment reports nothing decided and no
// PushScores is scheduled.
func TestAssessWorkflow_NoScoresWhenOff(t *testing.T) {
	t.Parallel()
	e, pushed := pushEnv(t, nil, false)
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v", err)
	}
	if n := len(pushed()); len(e.recorded) == 0 || n != 0 {
		t.Errorf("%d pushes over %d recorded pages, want none", n, len(e.recorded))
	}
}

// A failing PushScores is logged at the end of the pass and nothing
// else: the pass goes on to its next sweep.
func TestAssessWorkflow_ScoresFail(t *testing.T) {
	t.Parallel()
	e, pushed := pushEnv(t, decideFirst, true)
	e.env.RegisterDelayedCallback(e.env.CancelWorkflow, AssessSweepEvery+time.Hour)
	e.env.ExecuteWorkflow(AssessWorkflowName, &AssessWorkflowInput{})
	if err := e.env.GetWorkflowError(); !isCanceled(err) {
		t.Fatalf("workflow error = %v", err)
	}
	sweeps := 0
	for i := range e.computed {
		if e.computed[i].All && e.computed[i].AfterRepo == 0 {
			sweeps++
		}
	}
	if n := len(pushed()); sweeps != 2 || n < 2 {
		t.Errorf("%d sweeps and %d pushes, want the second sweep despite the failures", sweeps, n)
	}
}
