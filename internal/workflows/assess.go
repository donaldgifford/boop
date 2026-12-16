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
	"cmp"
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
	// ClassifyBatch is how many updates one ClassifyUpdate asks for,
	// ClassifyHold how many one pass keeps, the first by priority.
	ClassifyBatch = 10
	ClassifyHold  = 500
	// ClassifyUpdateStartToClose bounds one batch: each update may try
	// every endpoint of every classifier, each up to its timeout; it
	// heartbeats after each update.
	ClassifyUpdateStartToClose = 30 * time.Minute
	ClassifyUpdateHeartbeat    = 5 * time.Minute
	// PushScoresStartToClose bounds one page's scores: a post per score,
	// each up to the Langfuse client's ten-second timeout.
	PushScoresStartToClose = 10 * time.Minute
)

// assessClassifyChange is the GetVersion change ID of the classification
// stage at the end of a pass (IMPL-0007 17.6).
const assessClassifyChange = "assess-classify"

// assessScoresChange is the GetVersion change ID of the PushScores a
// page schedules for the outcomes it made final (IMPL-0009 9.2).
const assessScoresChange = "assess-scores"

// AssessRequest asks AssessWorkflow for a pass over the pull requests of
// some repositories, or of every one.
type AssessRequest struct {
	RepoIDs []int64 `json:",omitempty"`
	All     bool    `json:",omitempty"`
	// TraceParent is the sender's W3C traceparent; empty with tracing
	// off. Merge folds it into Links, which the pass links.
	TraceParent string     `json:",omitempty"`
	Links       TraceLinks `json:",omitzero"`
}

// Empty reports a request for nothing.
func (r *AssessRequest) Empty() bool { return !r.All && len(r.RepoIDs) == 0 }

// Merge adds o to r: a request for every repository absorbs the rest.
func (r *AssessRequest) Merge(o *AssessRequest) {
	r.Links.Add(r.TraceParent)
	r.Links.Add(o.TraceParent)
	r.Links.Merge(&o.Links)
	r.TraceParent = ""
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
	// Unit numbers the passes, each its own trace (IMPL-0009 2.5).
	Unit UnitState `json:",omitzero"`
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
	// Decided is an Outcome that is final where the recorded one was
	// not, or that names another outcome: one to score (IMPL-0009 9.3).
	Decided bool `json:",omitempty"`
	// Classification is the pointer recorded with Signals: the lead
	// update's shown classification, or why there is none.
	Classification *assess.ClassificationRef `json:",omitempty"`
}

// ClassifyRequest asks for one update's classifications (DESIGN-0011 §
// Classification): by the classifiers that have none recorded under the
// prompt version and budget left today. It names the pull request whose
// release notes are read; that is never sent to a model.
type ClassifyRequest struct {
	PurlFrom, PurlTo string
	// From, To and UpdateType are the update's, as the model is given
	// them.
	From, To, UpdateType string
	// Public is a package from a public registry; any other goes to
	// local endpoints only.
	Public      bool
	Classifiers []string
	// RepoID and Number are the pull request whose notes are read.
	RepoID int64
	Number int
	// RepoIDs are the repositories whose pull requests carry it, for the
	// pass that records the classification's pointer.
	RepoIDs []int64
	// Fixes and Repos order the requests when the budget is short: the
	// advisories the update fixes, then the repositories it reaches.
	Fixes, Repos int
}

// ClassifyUpdateInput is one batch of requests, in priority order.
type ClassifyUpdateInput struct {
	Requests []ClassifyRequest
}

// ClassifyUpdateResult is what a batch recorded.
type ClassifyUpdateResult struct {
	// Classified and Failed count the classifications recorded.
	Classified, Failed int
	// RepoIDs are the repositories whose pull requests' pointers moved:
	// a classification recorded, or the budget spent.
	RepoIDs []int64 `json:",omitempty"`
	// BudgetSpent is a classifier out of calls for the day; Stop is
	// every classifier the batch asked for out of calls or unreachable,
	// so the pass asks no more.
	BudgetSpent bool `json:",omitempty"`
	Stop        bool `json:",omitempty"`
}

// ComputeSignalsResult is one page: the changed assessments, how many
// pull requests it read, and where the next page starts when More.
type ComputeSignalsResult struct {
	Assessed []PRAssessment `json:",omitempty"`
	// Classify are the page's updates that need a classification, with a
	// classifier configured.
	Classify []ClassifyRequest `json:",omitempty"`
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
	// Decided are the pull requests whose outcome it made final, while
	// Langfuse scores are on; otherwise none (IMPL-0009 9.3).
	Decided []DecidedPR `json:",omitempty"`
}

// DecidedPR is a pull request and the outcome a pass made final.
type DecidedPR struct {
	RepoID  int64
	Number  int
	Outcome string
}

// PushScoresInput is one page's decided pull requests.
type PushScoresInput struct {
	Decided []DecidedPR
}

// PushScoresResult counts the scores pushed.
type PushScoresResult struct {
	Scores int
}

func computeSignalsOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ComputeSignalsStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func classifyUpdateOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ClassifyUpdateStartToClose,
		HeartbeatTimeout:    ClassifyUpdateHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func pushScoresOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: PushScoresStartToClose,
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
//
// With a classifier (IMPL-0007 Phase 17) ComputeSignals also returns the
// updates that need a classification. After the pages, the pass asks
// ClassifyUpdate for them in batches, those that fix the most advisories
// first, then those in the most repositories, and stops when the budget
// or the endpoints give out. The repositories whose classifications
// moved get a pass of their own next, which records the pointers.
//
// With Langfuse scores on (IMPL-0009 Phase 9), RecordAssessment reports
// the pull requests whose outcome a page made final, and the pass
// schedules PushScores for them. Nothing waits on it but the end of the
// pass, which logs what it pushed.
func AssessWorkflow(ctx workflow.Context, in *AssessWorkflowInput) error {
	ch := workflow.GetSignalChannel(ctx, AssessSignal)
	pending, lastSweep, unit := in.Pending, in.LastSweep, in.Unit
	drain := func() {
		var r AssessRequest
		for ch.ReceiveAsync(&r) {
			pending.Merge(&r)
		}
	}
	for passes := 0; ; passes++ {
		drain()
		if passes >= AssessContinueAfter {
			return workflow.NewContinueAsNewError(ctx, AssessWorkflowName,
				&AssessWorkflowInput{Pending: pending, LastSweep: lastSweep, Unit: unit})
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
		pctx, pass := startUnit(ctx, UnitAssessPass, &unit, &req.Links)
		again := assessPass(pctx, &req)
		pass.End(ctx, nil)
		if len(again) > 0 {
			pending.Merge(&AssessRequest{RepoIDs: again})
		}
	}
}

// assessPass is one pass over req, a page at a time, then the
// classification of what the pages asked for. It returns the
// repositories to pass over again for the classifications' pointers.
func assessPass(ctx workflow.Context, req *AssessRequest) []int64 {
	log := workflow.GetLogger(ctx)
	var scores scorePushes
	defer scores.wait(ctx)
	in := ComputeSignalsInput{AssessRequest: *req, Limit: AssessPage}
	examined, assessed, outcomes := 0, 0, 0
	var classify []ClassifyRequest
	for {
		var page ComputeSignalsResult
		if err := workflow.ExecuteActivity(computeSignalsOptions(ctx), ComputeSignalsActivity, &in).Get(ctx, &page); err != nil {
			log.Warn("compute signals failed", "all", req.All, "repositories", len(req.RepoIDs), "error", err)
			return nil
		}
		examined += page.Examined
		classify = holdClassify(classify, page.Classify)
		if len(page.Assessed) > 0 {
			var rec RecordAssessmentResult
			if err := workflow.ExecuteActivity(recordAssessmentOptions(ctx), RecordAssessmentActivity, &RecordAssessmentInput{
				Assessed: page.Assessed, ComputedAt: page.ComputedAt,
			}).Get(ctx, &rec); err != nil {
				log.Warn("record assessment failed", "pull_requests", len(page.Assessed), "error", err)
				return nil
			}
			assessed, outcomes = assessed+rec.Assessed, outcomes+rec.Outcomes
			scores.push(ctx, rec.Decided)
		}
		if !page.More {
			break
		}
		in.AfterRepo, in.AfterNumber = page.AfterRepo, page.AfterNumber
	}
	log.Info("assess-pass", "all", req.All, "repositories", len(req.RepoIDs), "examined", examined,
		"assessed", assessed, "outcomes", outcomes)
	if len(classify) == 0 {
		return nil
	}
	return classifyPass(ctx, classify)
}

// classifyPass asks ClassifyUpdate for reqs, in priority order, a batch
// at a time, until they are done or a batch says stop. It returns the
// repositories whose pointers moved: those of each recorded
// classification and, once the budget is spent, those of every update
// left, so their pull requests are marked skipped.
func classifyPass(ctx workflow.Context, reqs []ClassifyRequest) []int64 {
	if workflow.GetVersion(ctx, assessClassifyChange, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return nil
	}
	log := workflow.GetLogger(ctx)
	var again []int64
	classified, failed := 0, 0
	for start := 0; start < len(reqs); start += ClassifyBatch {
		batch := reqs[start:min(start+ClassifyBatch, len(reqs))]
		var res ClassifyUpdateResult
		if err := workflow.ExecuteActivity(classifyUpdateOptions(ctx), ClassifyUpdateActivity,
			&ClassifyUpdateInput{Requests: batch}).Get(ctx, &res); err != nil {
			log.Warn("classify update failed", "updates", len(batch), "error", err)
			break
		}
		classified, failed = classified+res.Classified, failed+res.Failed
		again = append(again, res.RepoIDs...)
		if res.Stop {
			if res.BudgetSpent {
				for i := start + len(batch); i < len(reqs); i++ {
					again = append(again, reqs[i].RepoIDs...)
				}
			}
			break
		}
	}
	slices.Sort(again)
	again = slices.Compact(again)
	log.Info("assess-classify", "updates", len(reqs), "classified", classified, "failed", failed, "repositories", len(again))
	return again
}

// scorePushes are the PushScores a pass scheduled.
type scorePushes []workflow.Future

// push schedules PushScores for decided, behind assessScoresChange; a
// history from before it has no decided pull requests to push.
func (p *scorePushes) push(ctx workflow.Context, decided []DecidedPR) {
	if len(decided) == 0 || workflow.GetVersion(ctx, assessScoresChange, workflow.DefaultVersion, 1) == workflow.DefaultVersion {
		return
	}
	*p = append(*p, workflow.ExecuteActivity(pushScoresOptions(ctx), PushScoresActivity, &PushScoresInput{Decided: decided}))
}

// wait waits for the pushes and logs them; a failed one is logged, not
// retried past its policy: the next decided outcome is pushed anyway.
func (p *scorePushes) wait(ctx workflow.Context) {
	if len(*p) == 0 {
		return
	}
	log := workflow.GetLogger(ctx)
	pushed, failed := 0, 0
	for _, f := range *p {
		var res PushScoresResult
		if err := f.Get(ctx, &res); err != nil {
			failed++
			log.Warn("push scores failed", "error", err)
			continue
		}
		pushed += res.Scores
	}
	log.Info("assess-scores", "pages", len(*p), "scores", pushed, "failed", failed)
}

// holdClassify adds a page's requests to held: one request per update,
// with every repository that carries it, ordered and cut to
// ClassifyHold (DESIGN-0011 § Budget).
func holdClassify(held, page []ClassifyRequest) []ClassifyRequest {
	for i := range page {
		r := page[i]
		j := slices.IndexFunc(held, func(h ClassifyRequest) bool { return h.PurlFrom == r.PurlFrom && h.PurlTo == r.PurlTo })
		if j < 0 {
			r.RepoIDs = slices.Clone(r.RepoIDs)
			held = append(held, r)
			continue
		}
		h := &held[j]
		h.RepoIDs = append(h.RepoIDs, r.RepoIDs...)
		slices.Sort(h.RepoIDs)
		h.RepoIDs = slices.Compact(h.RepoIDs)
		h.Fixes, h.Repos = max(h.Fixes, r.Fixes), max(h.Repos, r.Repos, len(h.RepoIDs))
		for _, c := range r.Classifiers {
			if !slices.Contains(h.Classifiers, c) {
				h.Classifiers = append(h.Classifiers, c)
			}
		}
	}
	slices.SortStableFunc(held, func(a, b ClassifyRequest) int {
		return cmp.Or(cmp.Compare(b.Fixes, a.Fixes), cmp.Compare(b.Repos, a.Repos),
			cmp.Compare(a.PurlFrom, b.PurlFrom), cmp.Compare(a.PurlTo, b.PurlTo))
	})
	if len(held) > ClassifyHold {
		held = held[:ClassifyHold]
	}
	return held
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
