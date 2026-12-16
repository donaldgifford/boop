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

package ingest

import (
	"context"
	"time"

	"github.com/google/go-github/v62/github"
	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/workflows"
)

// actionAssess is the metric label of an assess request.
const actionAssess = "assess"

// notifyAssess asks AssessWorkflow for a pass over rec's repository when
// rec is a recorded delivery about one of the bot's pull requests:
// opened, changed or closed, whoever sent it. It runs after the answer
// and the record, and is best effort: a failure is logged, never the
// delivery's outcome, and AssessWorkflow's sweep catches what it misses.
func (h *Handler) notifyAssess(ctx context.Context, rec *Record) {
	if !h.assess || !assessable(rec) {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.deadline)
	defer cancel()
	start := time.Now()
	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: workflows.ScanTaskQueue}
	_, err := h.temporal.SignalWithStartWorkflow(
		ctx,
		workflows.AssessWorkflowID,
		workflows.AssessSignal,
		&workflows.AssessRequest{
			RepoIDs:     []int64{rec.RepoID},
			TraceParent: observability.TraceParent(ctx),
		},
		opts,
		workflows.AssessWorkflowName,
		&workflows.AssessWorkflowInput{},
	)
	h.metrics.TemporalCall(actionAssess, time.Since(start))
	if err != nil {
		h.log.Warn("ask for an assessment; the next sweep covers it",
			"delivery_id", observability.LogSafe(rec.DeliveryID), "repo_id", rec.RepoID, "error", err)
	}
}

// assessable reports whether rec is a verified pull_request delivery
// about a pull request the bot opened, of an action the store records.
func assessable(rec *Record) bool {
	if rec.Event != "pull_request" || rec.RepoID == 0 || rec.Payload == nil || rec.Bot == "" || rec.Outcome == OutcomeRejected {
		return false
	}
	e, ok := rec.Payload.Typed.(*github.PullRequestEvent)
	if !ok || e.GetPullRequest().GetUser().GetLogin() != rec.Bot {
		return false
	}
	_, ok = prKinds[rec.Action]
	return ok
}
