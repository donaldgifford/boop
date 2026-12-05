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
	"go.temporal.io/sdk/workflow"
)

// MaxScanIterations bounds the signals a ScanWorkflow handles before it
// continues as new.
const MaxScanIterations = 500

// ScanWorkflow is the per-repository scan entity, ID
// scan/github/<repository id>, on boopd-scan's queue (DESIGN-0007 §
// Components). Discovery passes of the scan Apps signal it discovered;
// it keeps every installation that reaches the repository. Ingest
// signals it event for a push to the default branch; it keeps the
// newest for the scan to come (Phase 6). It answers
// the state Query with its ScanState.
func ScanWorkflow(ctx workflow.Context, state *ScanState) error {
	s := *state
	if s.Platform == "" {
		s.Platform = Platform
	}
	if err := workflow.SetQueryHandler(ctx, StateQuery, func() (ScanState, error) { return s, nil }); err != nil {
		return err
	}

	discovered := workflow.GetSignalChannel(ctx, DiscoveredSignal)
	events := workflow.GetSignalChannel(ctx, EventSignal)
	sel := workflow.NewSelector(ctx)
	sel.AddReceive(discovered, func(c workflow.ReceiveChannel, _ bool) {
		var d ScanDiscovered
		c.Receive(ctx, &d)
		s.Reaches(&d, workflow.Now(ctx))
	})
	sel.AddReceive(events, func(c workflow.ReceiveChannel, _ bool) {
		var e Event
		c.Receive(ctx, &e)
		s.Event(&e, workflow.Now(ctx))
	})
	for {
		if s.Iterations >= MaxScanIterations || workflow.GetInfo(ctx).GetContinueAsNewSuggested() {
			for sel.HasPending() {
				sel.Select(ctx)
			}
			next := s
			next.Iterations = 0
			return workflow.NewContinueAsNewError(ctx, ScanWorkflowName, &next)
		}
		sel.Select(ctx)
		s.Iterations++
	}
}
