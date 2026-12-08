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

package activities

import (
	"context"
	"errors"
	"fmt"

	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// EffectNotifier asks EffectWorkflow for a pass (IMPL-0007 12.5). The
// boopd worker notifies after a run that changed a repository's
// proposed updates; boopd-scan after a findings set or a new database.
type EffectNotifier interface {
	NotifyEffects(ctx context.Context, req *workflows.EffectRequest) error
}

// Effects signal-starts EffectWorkflow, effects, on boopd-scan's queue.
type Effects struct {
	Temporal Starter
}

// NotifyEffects sends req to EffectWorkflow, starting it when it is not
// running. An empty request sends nothing.
func (e *Effects) NotifyEffects(ctx context.Context, req *workflows.EffectRequest) error {
	if req.Empty() {
		return nil
	}
	opts := client.StartWorkflowOptions{ID: workflows.EffectWorkflowID, TaskQueue: workflows.ScanTaskQueue}
	if _, err := e.Temporal.SignalWithStartWorkflow(ctx, workflows.EffectWorkflowID, workflows.EffectsSignal, req, opts,
		workflows.EffectWorkflowName, &workflows.EffectWorkflowInput{}); err != nil {
		return fmt.Errorf("signal %s: %w", workflows.EffectWorkflowID, err)
	}
	return nil
}

// UpdateComparer reports whether a run's proposed updates differ from
// the repository's recorded ones; *store.Store is one.
type UpdateComparer interface {
	BranchUpdatesChanged(ctx context.Context, repoID int64, updates []store.BranchUpdate) (bool, error)
}

// updatesChanged reports whether d would change the repository's
// branch_updates: false when the report is missing (the apply keeps the
// old ones) or the store cannot tell.
func (a *Activities) updatesChanged(ctx context.Context, repoID int64, d *store.RunFinished) bool {
	if a.effects == nil || d.ReportMissing {
		return false
	}
	cmp, ok := a.store.(UpdateComparer)
	if !ok {
		return false
	}
	changed, err := cmp.BranchUpdatesChanged(ctx, repoID, d.Updates)
	if err != nil {
		a.log.WarnContext(ctx, "compare proposed updates; effects wait for the next request", "repo_id", repoID, "error", err)
		return false
	}
	return changed
}

// notifyEffects asks for a pass over repoID. A failure is logged: the
// next request, or the next database, recomputes it.
func (a *Activities) notifyEffects(ctx context.Context, repoID int64) {
	if err := a.effects.NotifyEffects(ctx, &workflows.EffectRequest{RepoIDs: []int64{repoID}}); err != nil {
		a.log.WarnContext(ctx, "ask for effects", "repo_id", repoID, "error", err)
	}
}

// notifyClosedEffects asks for a pass over the repositories of pull
// requests the reconcile found closed or merged, so a finding's bucket
// moves without waiting for Renovate's next run (IMPL-0007 note of
// 2026-12-08); ingest asks the same on the webhook. Best effort: a
// failure is logged.
func (a *Activities) notifyClosedEffects(ctx context.Context, repoIDs []int64) {
	if a.effects == nil || len(repoIDs) == 0 {
		return
	}
	req := &workflows.EffectRequest{}
	req.Merge(&workflows.EffectRequest{RepoIDs: repoIDs})
	if err := a.effects.NotifyEffects(ctx, req); err != nil {
		a.log.WarnContext(ctx, "ask for effects after closed pull requests", "repositories", len(req.RepoIDs), "error", err)
	}
}

// RepoSignaler asks a repository's RepoWorkflow for its next run sooner.
// boopd-scan sends it when an effect pass finds a new critical or
// known-exploited fix, so the next run, with its policy plan and any
// annotation, comes sooner than the cadence's (IMPL-0007 13.5; with or
// without the annotation since the note of 2026-12-08).
type RepoSignaler interface {
	SignalRepo(ctx context.Context, repoID int64, e *workflows.Event) error
}

// Signaler is the client call Repos sends with; client.Client is one.
type Signaler interface {
	SignalWorkflow(ctx context.Context, workflowID, runID, signalName string, arg any) error
}

// Repos signals RepoWorkflows by repository id.
type Repos struct {
	Temporal Signaler
}

// SignalRepo sends e to repo/github/<repoID> as its event signal. A
// repository with no running workflow (not onboarded, or offboarded)
// has no run to bring forward, and is not an error.
func (r *Repos) SignalRepo(ctx context.Context, repoID int64, e *workflows.Event) error {
	err := r.Temporal.SignalWorkflow(ctx, workflows.RepoWorkflowID(repoID), "", workflows.EventSignal, e)
	var notFound *serviceerror.NotFound
	if errors.As(err, &notFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("signal %s: %w", workflows.RepoWorkflowID(repoID), err)
	}
	return nil
}
