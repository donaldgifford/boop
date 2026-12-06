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
	"slices"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/donaldgifford/boop/internal/assess"
)

// AssessWorkflow options.
const (
	// AssessSettle is how long a pass waits after the first request for
	// more, so a burst of deliveries or a reconcile makes one pass.
	AssessSettle = time.Minute
	// AssessSweepEvery is how often AssessWorkflow passes over every
	// pull request, whatever it was asked: a merge's revert window and an
	// open pull request's 60 days end with no event, so only a sweep
	// decides those outcomes.
	AssessSweepEvery = 6 * time.Hour
	// AssessContinueAfter is how many passes one run makes before it
	// continues as new, which bounds its history.
	AssessContinueAfter = 100
	// AssessPage is how many pull requests one ComputeSignals reads, so
	// its result stays well under Temporal's payload limit.
	AssessPage = 100
	// ComputeSignalsStartToClose bounds one page's reads;
	// RecordAssessmentStartToClose one page's append.
	ComputeSignalsStartToClose   = 5 * time.Minute
	RecordAssessmentStartToClose = 2 * time.Minute
)

// AssessRequest asks AssessWorkflow for a pass over the pull requests of
// some repositories, or of every one.
type AssessRequest struct {
	RepoIDs []int64 `json:",omitempty"`
	All     bool    `json:",omitempty"`
}

// Empty reports a request for nothing.
func (r *AssessRequest) Empty() bool { return !r.All && len(r.RepoIDs) == 0 }

// Merge adds o to r: a request for every repository absorbs the rest.
func (r *AssessRequest) Merge(o *AssessRequest) {
	r.All = r.All || o.All
	if r.All {
		r.RepoIDs = nil
		return
	}
	r.RepoIDs = append(r.RepoIDs, o.RepoIDs...)
	slices.Sort(r.RepoIDs)
	r.RepoIDs = slices.Compact(r.RepoIDs)
}

// AssessWorkflowInput is AssessWorkflow's input: the requests a
// continued run carries over.
type AssessWorkflowInput struct {
	Pending AssessRequest
	// LastSweep is when the last pass over every pull request ran; zero
	// makes the first pass one.
	LastSweep time.Time
}

// ComputeSignalsInput is one page of a pass: the pull requests after
// (AfterRepo, AfterNumber).
type ComputeSignalsInput struct {
	AssessRequest
	AfterRepo   int64
	AfterNumber int
	Limit       int
}

// PRAssessment is what a pass found for one pull request: signals that
// differ from its recorded ones, an outcome that differs from its
// recorded one, or both.
type PRAssessment struct {
	RepoID  int64
	Number  int
	Branch  string
	Signals *assess.Signals `json:",omitempty"`
	Digest  string          `json:",omitempty"`
	Outcome *assess.Outcome `json:",omitempty"`
}

// ComputeSignalsResult is one page: the changed assessments, how many
// pull requests it read, and where the next page starts when More.
type ComputeSignalsResult struct {
	Assessed []PRAssessment `json:",omitempty"`
	Examined int
	// ComputedAt is the page's time, for its events' keys and guards.
	ComputedAt  time.Time
	More        bool
	AfterRepo   int64
	AfterNumber int
}

// RecordAssessmentInput is RecordAssessment's input.
type RecordAssessmentInput struct {
	Assessed   []PRAssessment
	ComputedAt time.Time
}

// RecordAssessmentResult is what RecordAssessment appended.
type RecordAssessmentResult struct {
	Assessed int
	Outcomes int
}

func computeSignalsOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ComputeSignalsStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func recordAssessmentOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: RecordAssessmentStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

// AssessWorkflow assesses pull requests without a model (DESIGN-0011 §
// Where it runs; IMPL-0007 Phase 16), one execution, assess, on
// boopd-scan's queue. Ingest signal-starts it with an AssessRequest when
// a bot pull request opens, changes or closes, and the boopd worker's
// reconcile after it synced a repository's pull requests. It waits
// AssessSettle for more, merges them, and makes one pass, a page at a
// time: ComputeSignals reads the store, with no network, and returns
// the signals and outcomes that changed; RecordAssessment appends them
// as update.assessed and update.outcome. Every AssessSweepEvery, and on
// its first pass, the pass is over every pull request: a merge's revert
// window and an open pull request's 60 days end with no event. A failed
// page is logged and ends the pass. It never completes on its own, and
// continues as new after AssessContinueAfter passes.
func AssessWorkflow(ctx workflow.Context, in *AssessWorkflowInput) error {
	ch := workflow.GetSignalChannel(ctx, AssessSignal)
	pending, lastSweep := in.Pending, in.LastSweep
	drain := func() {
		var r AssessRequest
		for ch.ReceiveAsync(&r) {
			pending.Merge(&r)
		}
	}
	for passes := 0; ; passes++ {
		drain()
		if passes >= AssessContinueAfter {
			return workflow.NewContinueAsNewError(ctx, AssessWorkflowName, &AssessWorkflowInput{Pending: pending, LastSweep: lastSweep})
		}
		if wait := AssessSweepEvery - workflow.Now(ctx).Sub(lastSweep); pending.Empty() && wait > 0 {
			waitForAssess(ctx, ch, &pending, wait)
		}
		if workflow.Now(ctx).Sub(lastSweep) >= AssessSweepEvery {
			pending.Merge(&AssessRequest{All: true})
		}
		if err := workflow.Sleep(ctx, AssessSettle); err != nil {
			return err
		}
		drain()
		req := pending
		pending = AssessRequest{}
		if req.All {
			lastSweep = workflow.Now(ctx)
		}
		assessPass(ctx, &req)
	}
}

// assessPass is one pass over req, a page at a time.
func assessPass(ctx workflow.Context, req *AssessRequest) {
	log := workflow.GetLogger(ctx)
	in := ComputeSignalsInput{AssessRequest: *req, Limit: AssessPage}
	examined, assessed, outcomes := 0, 0, 0
	for {
		var page ComputeSignalsResult
		if err := workflow.ExecuteActivity(computeSignalsOptions(ctx), ComputeSignalsActivity, &in).Get(ctx, &page); err != nil {
			log.Warn("compute signals failed", "all", req.All, "repositories", len(req.RepoIDs), "error", err)
			return
		}
		examined += page.Examined
		if len(page.Assessed) > 0 {
			var rec RecordAssessmentResult
			if err := workflow.ExecuteActivity(recordAssessmentOptions(ctx), RecordAssessmentActivity, &RecordAssessmentInput{
				Assessed: page.Assessed, ComputedAt: page.ComputedAt,
			}).Get(ctx, &rec); err != nil {
				log.Warn("record assessment failed", "pull_requests", len(page.Assessed), "error", err)
				return
			}
			assessed, outcomes = assessed+rec.Assessed, outcomes+rec.Outcomes
		}
		if !page.More {
			break
		}
		in.AfterRepo, in.AfterNumber = page.AfterRepo, page.AfterNumber
	}
	log.Info("assess-pass", "all", req.All, "repositories", len(req.RepoIDs), "examined", examined,
		"assessed", assessed, "outcomes", outcomes)
}

// waitForAssess waits up to d for a request and merges it into
// pending.
func waitForAssess(ctx workflow.Context, ch workflow.ReceiveChannel, pending *AssessRequest, d time.Duration) {
	timerCtx, cancel := workflow.WithCancel(ctx)
	defer cancel()
	got := false
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(ch, func(c workflow.ReceiveChannel, _ bool) {
		var r AssessRequest
		c.Receive(ctx, &r)
		pending.Merge(&r)
		got = true
	})
	sel.AddFuture(workflow.NewTimer(timerCtx, d), func(workflow.Future) {})
	sel.Select(ctx)
	if !got {
		var r AssessRequest
		for ch.ReceiveAsync(&r) {
			pending.Merge(&r)
		}
	}
}
