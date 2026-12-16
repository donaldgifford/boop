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

package classify_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
)

// offSchemaNotes marks the one golden case the fake model answers off
// schema.
const offSchemaNotes = "Drops support for Node 18"

// fakeGoldenLangfuse keeps what a golden run sends Langfuse: the
// dataset upserts, the items by ID, the run items by run, the scores by
// ID, and the authorization of each trace export.
type fakeGoldenLangfuse struct {
	mu       sync.Mutex
	datasets []string
	items    map[string]map[string]any
	runItems map[string][]map[string]any
	scores   map[string]map[string]any
	exports  []string
}

func newFakeGoldenLangfuse(t *testing.T) (*fakeGoldenLangfuse, string) {
	t.Helper()
	f := &fakeGoldenLangfuse{
		items:    map[string]map[string]any{},
		runItems: map[string][]map[string]any{},
		scores:   map[string]map[string]any{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/api/public/otel/v1/traces" {
			f.exports = append(f.exports, r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusOK)
			return
		}
		if u, p, ok := r.BasicAuth(); !ok || u != "pk-lf" || p != "sk-lf" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var body map[string]any
		if err := json.Unmarshal(b, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/api/public/v2/datasets":
			f.datasets = append(f.datasets, body["name"].(string))
		case "/api/public/dataset-items":
			f.items[body["id"].(string)] = body
		case "/api/public/dataset-run-items":
			run := body["runName"].(string)
			f.runItems[run] = append(f.runItems[run], body)
		case "/api/public/scores":
			f.scores[body["id"].(string)] = body
		default:
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// goldenModel answers every case high and full, and the one carrying
// offSchemaNotes with something that is not a classification.
func goldenModel(t *testing.T) *classify.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		answer := `{"breaking_risk":"high","confidence":0.9,"breaking_changes":[],"requires_action":[],"notes_quality":"full"}`
		if bytes.Contains(b, []byte(offSchemaNotes)) {
			answer = `{"verdict":"fine"}`
		}
		out, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": answer}, "finish_reason": "stop"}},
			"usage":   map[string]any{"prompt_tokens": 900, "completion_tokens": 40},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}))
	t.Cleanup(srv.Close)
	c, err := classify.New(&classify.Options{
		Name: "golden", Provider: classify.ProviderOpenAI, MaxInputBytes: 16384, Timeout: 5 * time.Second,
		Endpoints: []classify.Endpoint{{Name: "stub", URL: srv.URL, Model: "stub"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Two golden runs (IMPL-0009 8.4): each upserts the dataset and an item
// per case, links every call to its item under its own run with the
// key's trace ID, and scores it; the second adds a run, not items. An
// off-schema answer is scored on_schema only.
func TestGolden_Langfuse(t *testing.T) {
	t.Parallel()
	fake, url := newFakeGoldenLangfuse(t)
	c := goldenModel(t)
	set := classify.LoadGolden(t)
	runs := []string{"openai-compatible-" + c.Version() + "-aaaaaaa", "openai-compatible-" + c.Version() + "-bbbbbbb"}
	for _, run := range runs {
		lf := newGoldenLangfuse(t, &goldenLangfuseOptions{
			URL: url, PublicKey: "pk-lf", SecretKey: "sk-lf", ProjectID: "boop", Provider: classify.ProviderOpenAI, Run: run,
		})
		if n := runGolden(t, c, set, lf); n.offSchema != 1 {
			t.Fatalf("run %s: %d off schema, want 1", run, n.offSchema)
		}
	}

	fake.mu.Lock()
	defer fake.mu.Unlock()
	if len(fake.datasets) != 2 || fake.datasets[0] != goldenDataset {
		t.Errorf("dataset upserts %v, want %s twice", fake.datasets, goldenDataset)
	}
	if len(fake.items) != len(set) {
		t.Errorf("%d items, want one per case (%d)", len(fake.items), len(set))
	}
	if len(fake.exports) == 0 || fake.exports[0] != "Bearer sk-lf" {
		t.Errorf("trace exports %v, want the calls exported with the secret key", fake.exports)
	}
	if len(fake.runItems) != len(runs) {
		t.Errorf("%d runs, want %d", len(fake.runItems), len(runs))
	}
	wantScores := 0
	for _, run := range runs {
		items := fake.runItems[run]
		if len(items) != len(set) {
			t.Fatalf("run %s has %d items, want %d", run, len(items), len(set))
		}
		for i := range set {
			g := &set[i]
			checkGoldenCase(t, fake, run, g, items[i])
			wantScores += 3
			if bytes.Contains([]byte(g.Notes), []byte(offSchemaNotes)) {
				wantScores -= 2
			}
		}
	}
	if len(fake.scores) != wantScores {
		t.Errorf("%d scores, want %d", len(fake.scores), wantScores)
	}
}

// checkGoldenCase checks g's item, its run item in run and its scores.
func checkGoldenCase(t *testing.T, fake *fakeGoldenLangfuse, run string, g *classify.Golden, ri map[string]any) {
	t.Helper()
	item := fake.items[g.Name()]
	want := map[string]any{"breaking_risk": g.BreakingRisk, "notes_quality": g.NotesQuality}
	if item == nil || item["datasetName"] != goldenDataset || !equalJSON(item["expectedOutput"], want) {
		t.Errorf("item %s = %v, want the case labelled %v", g.Name(), item, want)
	}
	k := langfuse.Key{PurlFrom: g.Package + "@" + g.From, PurlTo: g.Package + "@" + g.To, Classifier: "golden", Version: run}
	tid := langfuse.TraceID(&k)
	if ri["datasetItemId"] != g.Name() || ri["traceId"] != tid.String() {
		t.Errorf("run %s item %v, want %s on trace %s", run, ri, g.Name(), tid)
	}
	onSchema := !bytes.Contains([]byte(g.Notes), []byte(offSchemaNotes))
	wantScores := map[string]bool{scoreOnSchema: onSchema}
	if onSchema {
		wantScores[scoreRiskMatch] = g.BreakingRisk == classify.RiskHigh
		wantScores[scoreQualityMatch] = g.NotesQuality == classify.NotesFull
	}
	for name, v := range wantScores {
		s := fake.scores[langfuse.ScoreID(tid, name)]
		if s == nil || s["traceId"] != tid.String() || s["name"] != name ||
			s["value"] != float64(langfuse.BoolValue(v)) || s["dataType"] != langfuse.ScoreBoolean {
			t.Errorf("run %s %s score %s = %v, want %t", run, g.Name(), name, s, v)
		}
	}
	if !onSchema && fake.scores[langfuse.ScoreID(tid, scoreRiskMatch)] != nil {
		t.Errorf("run %s %s: an off-schema answer is scored %s", run, g.Name(), scoreRiskMatch)
	}
}

func equalJSON(a, b any) bool {
	x, errA := json.Marshal(a)
	y, errB := json.Marshal(b)
	return errA == nil && errB == nil && bytes.Equal(x, y)
}
