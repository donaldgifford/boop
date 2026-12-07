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

func newAssessHarness(assess bool) *harness {
	hs := &harness{temporal: &fakeTemporal{errs: map[Kind]error{}}, sink: &recordSink{}}
	hs.h = NewHandler(&Options{
		Config: testConfig(), Temporal: hs.temporal, TaskQueue: "boopd",
		Sink: hs.sink, Assess: assess,
	})
	return hs
}

// A delivery about one of the bot's pull requests asks AssessWorkflow
// for a pass over its repository on boopd-scan's queue, after any
// routed action; a human's pull request does not (IMPL-0007 16.6).
func TestHandler_Assess(t *testing.T) {
	t.Parallel()
	hs := newAssessHarness(true)
	for _, name := range []string{"pull-request-opened", "pull-request-closed-human", "pull-request-closed"} {
		if got := hs.deliver(t, "pull_request", "1", testSecret, payload(t, name)); got != http.StatusAccepted {
			t.Fatalf("%s status = %d", name, got)
		}
	}
	want := []string{
		"signalWithStart " + workflows.AssessWorkflowID,
		"signal repo/github/101",
		"signalWithStart " + workflows.AssessWorkflowID,
	}
	if strings.Join(hs.temporal.calls, ",") != strings.Join(want, ",") {
		t.Errorf("calls = %v, want %v", hs.temporal.calls, want)
	}
	if o := hs.temporal.opts[0]; o.TaskQueue != workflows.ScanTaskQueue || o.ID != workflows.AssessWorkflowID {
		t.Errorf("assess options = %+v", o)
	}
}

// A failed request is logged, never the delivery's answer or outcome;
// with the capability off nothing is asked.
func TestHandler_AssessBestEffort(t *testing.T) {
	t.Parallel()
	hs := newAssessHarness(true)
	hs.temporal.errs[KindSignalWithStart] = errors.New("temporal down")
	if got := hs.deliver(t, "pull_request", "1", testSecret, payload(t, "pull-request-opened")); got != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", got)
	}
	if rec := hs.only(t); rec.Outcome != OutcomeIgnored || len(rec.Actions) != 0 {
		t.Errorf("record = %s with %d actions, want ignored with none", rec.Outcome, len(rec.Actions))
	}

	off := newAssessHarness(false)
	if got := off.deliver(t, "pull_request", "1", testSecret, payload(t, "pull-request-opened")); got != http.StatusAccepted {
		t.Fatalf("status = %d, want 202", got)
	}
	if len(off.temporal.calls) != 0 {
		t.Errorf("calls with assessment off = %v", off.temporal.calls)
	}
}
