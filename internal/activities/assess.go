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
	"fmt"
	"slices"

	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/workflows"
)

// AssessNotifier asks AssessWorkflow for a pass (IMPL-0007 16.6): the
// boopd worker's reconcile after it synced pull requests, and ingest
// after a bot pull request's delivery.
type AssessNotifier interface {
	NotifyAssess(ctx context.Context, req *workflows.AssessRequest) error
}

// Assess signal-starts AssessWorkflow, assess, on boopd-scan's queue.
type Assess struct {
	Temporal Starter
}

// NotifyAssess sends req to AssessWorkflow, starting it when it is not
// running. An empty request sends nothing.
func (a *Assess) NotifyAssess(ctx context.Context, req *workflows.AssessRequest) error {
	if req.Empty() {
		return nil
	}
	opts := client.StartWorkflowOptions{ID: workflows.AssessWorkflowID, TaskQueue: workflows.ScanTaskQueue}
	if _, err := a.Temporal.SignalWithStartWorkflow(ctx, workflows.AssessWorkflowID, workflows.AssessSignal, req, opts,
		workflows.AssessWorkflowName, &workflows.AssessWorkflowInput{}); err != nil {
		return fmt.Errorf("signal %s: %w", workflows.AssessWorkflowID, err)
	}
	return nil
}

// notifyAssess asks for a pass over the repositories of prs once they
// are recorded. It is best effort: AssessWorkflow's sweep catches what
// a lost request misses.
func (a *Activities) notifyAssess(ctx context.Context, repoIDs []int64) {
	if a.assess == nil || len(repoIDs) == 0 {
		return
	}
	ids := slices.Clone(repoIDs)
	slices.Sort(ids)
	req := &workflows.AssessRequest{RepoIDs: slices.Compact(ids)}
	if err := a.assess.NotifyAssess(ctx, req); err != nil {
		a.log.WarnContext(ctx, "ask for an assessment; the next sweep covers it", "repositories", len(req.RepoIDs), "error", err)
	}
}
