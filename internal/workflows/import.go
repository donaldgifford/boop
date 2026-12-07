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
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Import activity options. A pull pages through its source and imports
// each document, heartbeating as it goes; the stale check is two
// queries and an append.
const (
	PullSourceStartToClose = time.Hour
	PullSourceHeartbeat    = 2 * time.Minute
	StaleCheckStartToClose = 5 * time.Minute
	// PendingImportAge is how long a pushed document stays only
	// received before the source's Schedule applies it: well past the
	// signal ImportPushWorkflow acts on.
	PendingImportAge = 10 * time.Minute
)

// ErrTypeUnknownSource is the import activities' non-retryable error
// type for a source the file no longer has.
const ErrTypeUnknownSource = "UnknownSource"

func pullSourceOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: PullSourceStartToClose,
		HeartbeatTimeout:    PullSourceHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3, NonRetryableErrorTypes: []string{ErrTypeUnknownSource}},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func staleCheckOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: StaleCheckStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3, NonRetryableErrorTypes: []string{ErrTypeUnknownSource}},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

// ImportWorkflow is one pass of a source, started by its import/<source>
// Schedule (DESIGN-0008 § The three ways in): a pull source's documents
// newer than its cursor, each imported on its own, or a push source's
// documents older than PendingImportAge that are still only received,
// each applied; then the stale check,
// which labels the source's findings unseen for stale_after and resolves
// the ones an earlier check labelled. A failed pull still runs the check,
// so a silent source drains, and then fails the pass.
func ImportWorkflow(ctx workflow.Context, in *ImportWorkflowInput) (*ImportResult, error) {
	at := workflow.Now(ctx).UTC()
	var res ImportResult
	var pullErr error
	if in.Push {
		var swept ApplyPendingResult
		pullErr = workflow.ExecuteActivity(pullSourceOptions(ctx), ApplyPendingImportsActivity,
			&ApplyPendingInput{Source: in.Source, Before: at.Add(-PendingImportAge)}).Get(ctx, &swept)
		if pullErr != nil {
			workflow.GetLogger(ctx).Warn("applying pending pushes failed; checking for stale findings", "source", in.Source, "error", pullErr)
		} else {
			res.Pending = &swept
		}
	}
	if in.Pull {
		var pulled PullSourceResult
		pullErr = workflow.ExecuteActivity(pullSourceOptions(ctx), PullSourceActivity, &PullSourceInput{Source: in.Source, At: at}).
			Get(ctx, &pulled)
		if pullErr != nil {
			workflow.GetLogger(ctx).Warn("pull failed; checking for stale findings", "source", in.Source, "error", pullErr)
		} else {
			res.Pull = &pulled
		}
	}
	err := workflow.ExecuteActivity(staleCheckOptions(ctx), CheckSourceStaleActivity, &CheckSourceStaleInput{Source: in.Source, At: at}).
		Get(ctx, &res.Stale)
	if err != nil {
		return nil, err
	}
	if pullErr != nil {
		return nil, pullErr
	}
	workflow.GetLogger(ctx).Info("import-pass", "source", in.Source, "pulled", res.Pull != nil,
		"stale_labelled", res.Stale.Due, "stale_recorded", res.Stale.Recorded)
	return &res, nil
}
