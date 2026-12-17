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

// ImportPushWorkflow options.
const (
	// ApplyImportStartToClose bounds one document's apply: a read of
	// the object, a decode and one transaction.
	ApplyImportStartToClose = 10 * time.Minute
	// ImportPushIdle is how long ImportPushWorkflow waits for the next
	// signal before it completes; the push API starts it again.
	ImportPushIdle = 10 * time.Minute
	// ImportPushContinueAfter is how many documents one run applies
	// before it continues as new, which bounds its history.
	ImportPushContinueAfter = 500
)

func applyImportOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ApplyImportStartToClose,
		RetryPolicy: &temporal.RetryPolicy{
			MaximumAttempts:        5,
			NonRetryableErrorTypes: []string{ErrTypeUnknownSource},
		},
		Priority: TaskPriority(PriorityNormal, 0),
	})
}

// ImportPushWorkflow applies a push source's documents (IMPL-0007 11.1),
// one at a time and in the order the push API signalled them: the API
// stores each document, records import.received and signal-starts this
// workflow, import/<source>/push, with the import's ID. Each is applied
// by ApplyImport in the scan worker, so the API's role never writes a
// finding. A document whose apply fails past its retries stays received,
// and the source's Schedule applies it later (ApplyPendingImports). The
// workflow completes after ImportPushIdle without a signal and continues
// as new after ImportPushContinueAfter documents.
func ImportPushWorkflow(ctx workflow.Context, in *ImportPushInput) error {
	log := workflow.GetLogger(ctx)
	ch := workflow.GetSignalChannel(ctx, ImportReceivedSignal)
	pending, unit := append([]string(nil), in.Pending...), in.Unit
	drain := func() {
		var id string
		for ch.ReceiveAsync(&id) {
			pending = append(pending, id)
		}
	}
	applied := 0
	for {
		drain()
		if len(pending) == 0 {
			if !waitForImport(ctx, ch, &pending) {
				drain()
				if len(pending) == 0 {
					return nil
				}
			}
			continue
		}
		if applied >= ImportPushContinueAfter {
			return workflow.NewContinueAsNewError(ctx, ImportPushWorkflowName,
				&ImportPushInput{Source: in.Source, Pending: pending, Unit: unit})
		}
		id := pending[0]
		pending = pending[1:]
		var res ApplyImportResult
		dctx, doc := startUnit(ctx, UnitImportDocument, &unit, nil)
		err := workflow.ExecuteActivity(applyImportOptions(dctx), ApplyImportActivity, &ApplyImportInput{Source: in.Source, ID: id}).
			Get(dctx, &res)
		doc.End(ctx, err)
		if err != nil {
			log.Warn("apply failed; the source's Schedule retries it", "source", in.Source, "import", id, "error", err)
		} else {
			log.Info("import-applied", "source", in.Source, "import", id, "outcome", res.Outcome, "already", res.Already)
		}
		applied++
	}
}

// waitForImport waits up to ImportPushIdle for a signal and adds its ID
// to pending; false when the wait ran out.
func waitForImport(ctx workflow.Context, ch workflow.ReceiveChannel, pending *[]string) bool {
	timerCtx, cancel := workflow.WithCancel(ctx)
	defer cancel()
	got := false
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(ch, func(c workflow.ReceiveChannel, _ bool) {
		var id string
		c.Receive(ctx, &id)
		*pending = append(*pending, id)
		got = true
	})
	sel.AddFuture(workflow.NewTimer(timerCtx, ImportPushIdle), func(workflow.Future) {})
	sel.Select(ctx)
	return got
}
