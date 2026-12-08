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
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/workflows"
)

func newEffectsHarness(effects bool) *harness {
	hs := &harness{temporal: &fakeTemporal{errs: map[Kind]error{}}, sink: &recordSink{}}
	hs.h = NewHandler(&Options{
		Config: testConfig(), Temporal: hs.temporal, TaskQueue: "boopd",
		Sink: hs.sink, Effects: effects,
	})
	return hs
}

// Closing one of the bot's pull requests asks EffectWorkflow for a pass
// over its repository on boopd-scan's queue, so a finding's bucket moves
// without waiting for Renovate's next run; opening one (a run already
// asks) and closing a human's do not (IMPL-0007 note of 2026-12-08).
func TestHandler_Effects(t *testing.T) {
	t.Parallel()
	hs := newEffectsHarness(true)
	for _, name := range []string{"pull-request-opened", "pull-request-closed-human", "pull-request-closed"} {
		if got := hs.deliver(t, "pull_request", "1", testSecret, payload(t, name)); got != http.StatusAccepted {
			t.Fatalf("%s status = %d", name, got)
		}
	}
	// The bot's closed pull request is routed to its RepoWorkflow too.
	want := []string{
		"signal repo/github/101",
		"signalWithStart " + workflows.EffectWorkflowID,
	}
	if strings.Join(hs.temporal.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", hs.temporal.calls, want)
	}
	if o := hs.temporal.opts[0]; o.TaskQueue != workflows.ScanTaskQueue || o.ID != workflows.EffectWorkflowID {
		t.Errorf("effects options = %+v", o)
	}
}

// A failed request is logged, never the delivery's answer or outcome;
// with the capability off nothing is asked.
func TestHandler_EffectsBestEffort(t *testing.T) {
	t.Parallel()
	hs := newEffectsHarness(true)
	hs.temporal.errs[KindSignalWithStart] = errors.New("temporal down")
	if got := hs.deliver(t, "pull_request", "1", testSecret, payload(t, "pull-request-closed")); got != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", got)
	}
	if rec := hs.only(t); rec.Outcome == OutcomeRejected || rec.Error != "" {
		t.Errorf("record = %s %q, want the delivery's own outcome", rec.Outcome, rec.Error)
	}

	off := newEffectsHarness(false)
	if got := off.deliver(t, "pull_request", "1", testSecret, payload(t, "pull-request-closed")); got != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", got)
	}
	for _, c := range off.temporal.calls {
		if strings.HasSuffix(c, " "+workflows.EffectWorkflowID) {
			t.Errorf("calls with effects off = %v, want no effects request", off.temporal.calls)
		}
	}
}
