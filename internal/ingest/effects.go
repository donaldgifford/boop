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

	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/workflows"
)

// actionEffects is the metric label of an effects request.
const actionEffects = "effects"

// notifyEffects asks EffectWorkflow for a pass over rec's repository when
// rec is a recorded delivery closing one of the bot's pull requests,
// merged or not, so a finding's bucket moves (fixed-by-open-pr to
// fix-not-proposed, or on toward resolved) without waiting for
// Renovate's next run (IMPL-0007 note of 2026-12-08). Like notifyAssess
// it runs after the answer and the record and is best effort: a failure
// is logged, never the delivery's outcome, and the repository's next run
// or the next database asks again.
func (h *Handler) notifyEffects(ctx context.Context, rec *Record) {
	if !h.effects || !assessable(rec) || rec.Action != actionClosed {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), h.deadline)
	defer cancel()
	start := time.Now()
	opts := client.StartWorkflowOptions{ID: workflows.EffectWorkflowID, TaskQueue: workflows.ScanTaskQueue}
	_, err := h.temporal.SignalWithStartWorkflow(ctx, workflows.EffectWorkflowID, workflows.EffectsSignal,
		&workflows.EffectRequest{RepoIDs: []int64{rec.RepoID}}, opts, workflows.EffectWorkflowName, &workflows.EffectWorkflowInput{})
	h.metrics.TemporalCall(actionEffects, time.Since(start))
	if err != nil {
		h.log.Warn("ask for an effect pass; the next run or database covers it",
			"delivery_id", observability.LogSafe(rec.DeliveryID), "repo_id", rec.RepoID, "error", err)
	}
}
