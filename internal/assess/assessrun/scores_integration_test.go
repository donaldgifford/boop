//go:build integration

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

package assessrun_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// fakeScores is Langfuse's scores API: it keeps each score by ID, so a
// second post of one updates it, and answers status to every post.
type fakeScores struct {
	*httptest.Server
	mu     sync.Mutex
	status int
	posts  int
	scores map[string]map[string]any
}

func newFakeScores(t *testing.T) *fakeScores {
	t.Helper()
	f := &fakeScores{status: http.StatusOK, scores: map[string]map[string]any{}}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != "pk-lf" || p != "sk-lf" || r.URL.Path != "/api/public/scores" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var s map[string]any
		if err := json.Unmarshal(b, &s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.posts++
		if f.status != http.StatusOK {
			w.WriteHeader(f.status)
			return
		}
		f.scores[s["id"].(string)] = s
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(f.Close)
	return f
}

// scoreCounts counts LangfuseScore by outcome.
type scoreCounts struct {
	mu sync.Mutex
	n  map[string]int
}

func (c *scoreCounts) LangfuseScore(outcome string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n[outcome]++
}

// The pull request r1#1's lead update and its three classifications: a
// shown one in the schema, a shadow one answered unknown, and one off
// the schema.
var (
	scoredFrom, scoredTo = "pkg:npm/react@17.0.2", "pkg:npm/react@18.3.1"
	scored               = []store.NewClassification{
		{Classifier: "jev", PromptVersion: "q1", Status: assess.ClassClassified, BreakingRisk: "high"},
		{Classifier: "haiku", PromptVersion: "v1", Status: assess.ClassClassified, BreakingRisk: "unknown"},
		{Classifier: "qwen", PromptVersion: "v1", Status: assess.ClassFailed, Error: "off schema", BreakingRisk: "unknown"},
	}
)

// seedScored writes r1#1's signals with its pointer, r1#2's without one,
// and the lead update's classifications.
func (s *seeded) seedScored(t *testing.T) {
	t.Helper()
	ptr, err := json.Marshal(&assess.ClassificationRef{
		PurlFrom: scoredFrom, PurlTo: scoredTo, Classifier: "jev", PromptVersion: "q1", Status: assess.ClassClassified,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.owner.Exec(t.Context(), `INSERT INTO pr_signals (repo_id, number, classification, computed_at)
		VALUES (1, 1, $1, $2), (1, 2, NULL, $2)`, ptr, now); err != nil {
		t.Fatal(err)
	}
	for i := range scored {
		c := scored[i]
		c.PurlFrom, c.PurlTo, c.NotesQuality, c.CreatedAt = scoredFrom, scoredTo, "full", now
		if _, err := s.scan.RecordClassification(t.Context(), &c); err != nil {
			t.Fatal(err)
		}
	}
}

func traceOf(classifier, version string) trace.TraceID {
	return langfuse.TraceID(&langfuse.Key{PurlFrom: scoredFrom, PurlTo: scoredTo, Classifier: classifier, Version: version})
}

// PushScores (IMPL-0009 9.1, 9.5): a reverted pull request scores outcome
// on each of its lead update's classifications' traces, and
// breaking_risk_correct on the one in the schema with a risk; a pull
// request with no pointer scores nothing. Pushing again posts the same
// IDs, so Langfuse holds the same scores. A refused post fails the
// activity, for Temporal to retry, and is counted failed.
func TestPushScores_FakeLangfuse(t *testing.T) {
	s := newSeeded(t)
	s.seedScored(t)
	lf := newFakeScores(t)
	counts := &scoreCounts{n: map[string]int{}}
	a := assessrun.New(&assessrun.Deps{Store: s.scan, Logger: quiet, Scores: &assessrun.Scoring{
		Store: s.scan, Client: langfuse.NewClient(lf.URL, "pk-lf", "sk-lf", nil), Environment: "homelab", Metrics: counts,
	}})
	in := &workflows.PushScoresInput{Decided: []workflows.DecidedPR{
		{RepoID: 1, Number: 1, Outcome: assess.OutcomeReverted},
		{RepoID: 1, Number: 2, Outcome: assess.OutcomeClean},
	}}
	for range 2 {
		res, err := a.PushScores(t.Context(), in)
		if err != nil || res.Scores != 4 {
			t.Fatalf("PushScores() = %+v, %v; want 4 scores", res, err)
		}
	}

	lf.mu.Lock()
	if lf.posts != 8 || len(lf.scores) != 4 {
		t.Errorf("%d posts, %d scores held; want 8 posts of the same 4", lf.posts, len(lf.scores))
	}
	want := map[string]any{}
	for _, c := range scored {
		tid := traceOf(c.Classifier, c.PromptVersion)
		want[langfuse.ScoreID(tid, assessrun.ScoreOutcome)] = assess.OutcomeReverted
	}
	jev := traceOf("jev", "q1")
	want[langfuse.ScoreID(jev, assessrun.ScoreRiskCorrect)] = float64(1)
	for id, v := range want {
		got := lf.scores[id]
		if got == nil || got["value"] != v || got["environment"] != "homelab" || got["comment"] != "repository 1 #1" {
			t.Errorf("score %s = %v, want value %v", id, got, v)
		}
	}
	lf.status = http.StatusInternalServerError
	lf.mu.Unlock()

	if _, err := a.PushScores(t.Context(), in); err == nil {
		t.Error("PushScores() with Langfuse failing = nil error, want one to retry")
	}
	counts.mu.Lock()
	defer counts.mu.Unlock()
	if counts.n[observability.ExportOK] != 8 || counts.n[observability.ExportFailed] != 1 {
		t.Errorf("counted %v, want 8 ok and 1 failed", counts.n)
	}
}

// RecordAssessment reports a newly final outcome decided only while
// scores are on (IMPL-0009 9.3).
func TestRecordAssessment_Decided(t *testing.T) {
	s := newSeeded(t)
	final := &assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: now, Final: true}
	in := &workflows.RecordAssessmentInput{ComputedAt: now, Assessed: []workflows.PRAssessment{
		{RepoID: 1, Number: 1, Outcome: final, Decided: true},
		{RepoID: 1, Number: 2, Outcome: final},
	}}
	for _, scores := range []bool{false, true} {
		d := &assessrun.Deps{Store: s.scan, Logger: quiet}
		if scores {
			d.Scores = &assessrun.Scoring{}
		}
		res, err := assessrun.New(d).RecordAssessment(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		if scores {
			want = 1
		}
		if len(res.Decided) != want || (want == 1 && res.Decided[0] != (workflows.DecidedPR{RepoID: 1, Number: 1, Outcome: assess.OutcomeClean})) {
			t.Errorf("scores %t: decided %+v, want %d", scores, res.Decided, want)
		}
	}
}
