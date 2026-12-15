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
)

// EffectWorkflow options.
const (
	// EffectSettle is how long a pass waits after the first request for
	// more, so a burst of runs or a match pass over the fleet makes one
	// pass and the same bump in many repositories is matched once.
	EffectSettle = time.Minute
	// EffectIdle is how long EffectWorkflow waits for a request before
	// it completes; the next request starts it again.
	EffectIdle = 30 * time.Minute
	// EffectContinueAfter is how many passes one run makes before it
	// continues as new, which bounds its history.
	EffectContinueAfter = 100
	// CollectPurlsStartToClose bounds reading the purls and writing their
	// files; RecordEffectsStartToClose a pass over every repository.
	CollectPurlsStartToClose  = 10 * time.Minute
	RecordEffectsStartToClose = time.Hour
	// EffectHeartbeat is RecordEffects' heartbeat timeout.
	EffectHeartbeat = 2 * time.Minute
)

// EffectRequest asks EffectWorkflow for a pass (IMPL-0007 12.5): over
// some repositories after a run changed their proposed updates or a
// source synced their findings, or over every one after a new database.
type EffectRequest struct {
	RepoIDs []int64 `json:",omitempty"`
	All     bool    `json:",omitempty"`
}

// Empty reports a request for nothing.
func (r *EffectRequest) Empty() bool { return !r.All && len(r.RepoIDs) == 0 }

// Merge adds o to r: a request for every repository absorbs the rest.
func (r *EffectRequest) Merge(o *EffectRequest) {
	r.All = r.All || o.All
	if r.All {
		r.RepoIDs = nil
		return
	}
	r.RepoIDs = append(r.RepoIDs, o.RepoIDs...)
	slices.Sort(r.RepoIDs)
	r.RepoIDs = slices.Compact(r.RepoIDs)
}

// EffectWorkflowInput is EffectWorkflow's input: the requests a
// continued run carries over.
type EffectWorkflowInput struct {
	Pending EffectRequest
	// Unit numbers the passes' traces (IMPL-0009 2.5).
	Unit UnitState `json:",omitzero"`
}

// CollectPurlsInput is CollectPurls' input.
type CollectPurlsInput struct {
	EffectRequest
	// Pass names the purl objects and the match Jobs.
	Pass string
}

// PurlBatch is one object of purls, one per line, for a match Job.
type PurlBatch struct {
	Key    string
	SHA256 string
	Count  int
}

// CollectPurlsResult is the purls to match: none when every one is
// cached at the database, or when there is no database yet (DBVersion
// empty, and the pass stops).
type CollectPurlsResult struct {
	Runner    string
	DBVersion string
	Purls     int
	Batches   []PurlBatch `json:",omitempty"`
	// Images is set with image effects on: the pass runs its image
	// branch (DESIGN-0012).
	Images bool `json:",omitempty"`
}

// MatchPurlsInput is MatchPurls' input.
type MatchPurlsInput struct {
	Runner    string
	DBVersion string
	Pass      string
	Batches   []PurlBatch
}

// MatchPurlsResult is what MatchPurls cached.
type MatchPurlsResult struct {
	Matched int
	Failed  int
}

// RecordEffectsInput is RecordEffects' input.
type RecordEffectsInput struct {
	EffectRequest
	DBVersion string
}

// RecordEffectsResult is what RecordEffects recorded.
type RecordEffectsResult struct {
	Repositories int
	// Changed is how many got an effects.computed; the rest computed
	// what they already had.
	Changed int
}

func collectPurlsOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: CollectPurlsStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func matchPurlsOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: MatchStartToClose,
		HeartbeatTimeout:    MatchHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2, NonRetryableErrorTypes: []string{ErrTypeNoDBRunner}},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func recordEffectsOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: RecordEffectsStartToClose,
		HeartbeatTimeout:    EffectHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

// EffectWorkflow computes update effects (DESIGN-0009 § Computing V),
// one execution, effects, on boopd-scan's queue. A run.finished that
// changed a repository's proposed updates (the boopd worker's
// RecordRun), a findings.synced (RecordScan, MatchSBOMs, the importer)
// and a new vulnerability database (MatchSBOMs) signal-start it with an
// EffectRequest. It waits EffectSettle for more, merges them, and makes
// one pass: CollectPurls writes the purls not cached at the database to
// objects, MatchPurls matches them in a match Job and caches the
// answers fleet-wide, the image branch resolves, scans and matches the
// images of image updates when image effects are on (DESIGN-0012), and
// RecordEffects recomputes each repository and
// appends effects.computed where the answer changed. A failed match
// leaves those purls unmatched, so their effects are unknown until the
// next pass. It completes after EffectIdle without a request and
// continues as new after EffectContinueAfter passes.
func EffectWorkflow(ctx workflow.Context, in *EffectWorkflowInput) error {
	ch := workflow.GetSignalChannel(ctx, EffectsSignal)
	pending, unit := in.Pending, in.Unit
	drain := func() {
		var r EffectRequest
		for ch.ReceiveAsync(&r) {
			pending.Merge(&r)
		}
	}
	for passes := 0; ; passes++ {
		drain()
		if pending.Empty() {
			if !waitForEffects(ctx, ch, &pending) {
				return nil
			}
		}
		if passes >= EffectContinueAfter {
			return workflow.NewContinueAsNewError(ctx, EffectWorkflowName, &EffectWorkflowInput{Pending: pending, Unit: unit})
		}
		if err := workflow.Sleep(ctx, EffectSettle); err != nil {
			return err
		}
		drain()
		req := pending
		pending = EffectRequest{}
		pctx, pass := startUnit(ctx, UnitEffect, &unit, nil)
		effectPass(pctx, &req)
		pass.End(ctx, nil)
	}
}

// effectPass is one pass over req. Its failures are logged: the next
// request, or the next database, recomputes.
func effectPass(ctx workflow.Context, req *EffectRequest) {
	log := workflow.GetLogger(ctx)
	pass := "effects-" + MatchPass(workflow.Now(ctx))
	var col CollectPurlsResult
	if err := workflow.ExecuteActivity(collectPurlsOptions(ctx), CollectPurlsActivity,
		&CollectPurlsInput{EffectRequest: *req, Pass: pass}).Get(ctx, &col); err != nil {
		log.Warn("collect purls failed", "all", req.All, "repositories", len(req.RepoIDs), "error", err)
		return
	}
	if col.DBVersion == "" {
		log.Info("no vulnerability database yet; effects wait for the first match pass")
		return
	}
	if len(col.Batches) > 0 {
		var m MatchPurlsResult
		if err := workflow.ExecuteActivity(matchPurlsOptions(ctx), MatchPurlsActivity, &MatchPurlsInput{
			Runner: col.Runner, DBVersion: col.DBVersion, Pass: pass, Batches: col.Batches,
		}).Get(ctx, &m); err != nil {
			log.Warn("match purls failed; their effects stay unknown", "purls", col.Purls, "error", err)
		}
	}
	if workflow.GetVersion(ctx, imageEffectsChange, workflow.DefaultVersion, 1) == 1 && col.Images {
		imagePass(ctx, req, &col, pass)
	}
	var rec RecordEffectsResult
	if err := workflow.ExecuteActivity(recordEffectsOptions(ctx), RecordEffectsActivity,
		&RecordEffectsInput{EffectRequest: *req, DBVersion: col.DBVersion}).Get(ctx, &rec); err != nil {
		log.Warn("record effects failed", "error", err)
		return
	}
	log.Info("effects-pass", "db_version", col.DBVersion, "purls", col.Purls, "repositories", rec.Repositories,
		"changed", rec.Changed)
}

// waitForEffects waits up to EffectIdle for a request and merges it into
// pending; false when the wait ran out with none.
func waitForEffects(ctx workflow.Context, ch workflow.ReceiveChannel, pending *EffectRequest) bool {
	timerCtx, cancel := workflow.WithCancel(ctx)
	defer cancel()
	got := false
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(ch, func(c workflow.ReceiveChannel, _ bool) {
		var r EffectRequest
		c.Receive(ctx, &r)
		pending.Merge(&r)
		got = true
	})
	sel.AddFuture(workflow.NewTimer(timerCtx, EffectIdle), func(workflow.Future) {})
	sel.Select(ctx)
	if !got {
		var r EffectRequest
		for ch.ReceiveAsync(&r) {
			pending.Merge(&r)
			got = true
		}
	}
	return got
}
