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
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
)

// goldenDataset is the golden set's Langfuse dataset (DESIGN-0014 § The
// golden set as a Langfuse dataset).
const goldenDataset = "boopd-golden"

// The scores each run item gets.
const (
	scoreRiskMatch    = "breaking_risk_match"
	scoreQualityMatch = "notes_quality_match"
	scoreOnSchema     = "on_schema"
)

// goldenFlushTimeout bounds the recorder's flush at the end of a run.
const goldenFlushTimeout = 30 * time.Second

// TestGolden_Endpoint runs the golden set against a real endpoint, on
// every prompt change (IMPL-0007 17.12). It never runs in CI: it needs
// an endpoint, and a person reads its numbers.
//
//	BOOPD_GOLDEN_PROVIDER=openai-compatible BOOPD_GOLDEN_URL=http://localhost:8000/v1 \
//	BOOPD_GOLDEN_MODEL=jev [BOOPD_GOLDEN_KEY_FILE=...] go test -run TestGolden_Endpoint -v ./internal/classify/
//
// Jev through the System One API (BOOPD_GOLDEN_URL is the host):
//
//	BOOPD_GOLDEN_PROVIDER=systemone BOOPD_GOLDEN_URL=https://api.typesafe.ai \
//	BOOPD_GOLDEN_MODEL=jev-1.14.0 BOOPD_GOLDEN_KEY_FILE=... go test -run TestGolden_Endpoint -v ./internal/classify/
//
// With LANGFUSE_BASE_URL, LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY and
// BOOPD_LANGFUSE_PROJECT_ID set, the run is also recorded in Langfuse as
// a run of the boopd-golden dataset (IMPL-0009 8.2); `just
// golden-langfuse` runs it so. The pass or fail stays the test's own.
func TestGolden_Endpoint(t *testing.T) {
	url := os.Getenv("BOOPD_GOLDEN_URL")
	if url == "" {
		t.Skip("set BOOPD_GOLDEN_URL to run the golden set against an endpoint")
	}
	var key string
	if f := os.Getenv("BOOPD_GOLDEN_KEY_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		key = strings.TrimSpace(string(b))
	}
	provider := os.Getenv("BOOPD_GOLDEN_PROVIDER")
	if provider == "" {
		provider = classify.ProviderOpenAI
	}
	c, err := classify.New(&classify.Options{Name: "golden", Provider: provider, MaxInputBytes: 16384, Endpoints: []classify.Endpoint{
		{Name: "golden", URL: url, Model: os.Getenv("BOOPD_GOLDEN_MODEL"), APIKey: key},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var lf *goldenLangfuse
	if base := os.Getenv("LANGFUSE_BASE_URL"); base != "" {
		lf = newGoldenLangfuse(t, &goldenLangfuseOptions{
			URL:       base,
			PublicKey: os.Getenv("LANGFUSE_PUBLIC_KEY"),
			SecretKey: os.Getenv("LANGFUSE_SECRET_KEY"),
			ProjectID: os.Getenv("BOOPD_LANGFUSE_PROJECT_ID"),
			Provider:  provider,
			Run:       goldenRunName(t, provider, c.Version()),
		})
	}
	if got := runGolden(t, c, classify.LoadGolden(t), lf); got.offSchema > 0 {
		t.Errorf("%d answers off schema", got.offSchema)
	}
}

// goldenTally is a run's numbers.
type goldenTally struct {
	agree, quality, offSchema, tokens int
}

// runGolden classifies every case with c and logs each answer against
// its label. With lf, it records the run in Langfuse as well.
func runGolden(t *testing.T, c *classify.Client, set []classify.Golden, lf *goldenLangfuse) goldenTally {
	t.Helper()
	ctx := t.Context()
	lf.begin(ctx, t, set)
	var n goldenTally
	for i := range set {
		g := &set[i]
		start := time.Now()
		out, u, err := c.Classify(ctx, g.Input())
		end := time.Now()
		n.tokens += u.InputTokens
		switch {
		case errors.Is(err, classify.ErrOffSchema):
			n.offSchema++
			t.Logf("%s %s: off schema: %v", g.Package, g.To, err)
		case err != nil:
			t.Fatalf("%s %s: %v", g.Package, g.To, err)
		default:
			if out.BreakingRisk == g.BreakingRisk {
				n.agree++
			}
			if out.NotesQuality == g.NotesQuality {
				n.quality++
			}
			t.Logf("%-45s %-8s labelled %-7s %-7s answered %-7s %-7s %.2f %q", g.Package, g.To, g.BreakingRisk, g.NotesQuality,
				out.BreakingRisk, out.NotesQuality, out.Confidence, out.BreakingChanges)
		}
		lf.record(ctx, g, &goldenCall{out: out, usage: &u, err: err, start: start, end: end})
	}
	lf.finish(ctx, t)
	t.Logf("%s: risk %d of %d agree, notes quality %d, %d off schema, %d input tokens",
		c.Version(), n.agree, len(set), n.quality, n.offSchema, n.tokens)
	return n
}

// goldenRunName is the run's name: the provider, the version it asks
// under and the commit (`systemone-v1-76b58fc`). BOOPD_GOLDEN_COMMIT
// names the commit; otherwise it is the checkout's.
func goldenRunName(t *testing.T, provider, version string) string {
	t.Helper()
	commit := os.Getenv("BOOPD_GOLDEN_COMMIT")
	if commit == "" {
		b, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--short", "HEAD").Output()
		if err != nil {
			t.Fatalf("name the run's commit with BOOPD_GOLDEN_COMMIT: git rev-parse: %v", err)
		}
		commit = strings.TrimSpace(string(b))
	}
	return provider + "-" + version + "-" + commit
}

// goldenLangfuseOptions are where a golden run is recorded.
type goldenLangfuseOptions struct {
	URL, PublicKey, SecretKey, ProjectID string
	// Provider is the classifier's provider, a tag on each trace.
	Provider string
	// Run is the dataset run's name.
	Run string
}

// goldenLangfuse records a golden run as a run of the boopd-golden
// dataset: each call as a generation through the pipeline 2 recorder,
// linked to its item, with its scores. A nil *goldenLangfuse records
// nothing.
type goldenLangfuse struct {
	api      *langfuse.Client
	rec      *langfuse.Recorder
	provider string
	run      string
	calls    []goldenRecorded
}

// goldenCall is one case's call as runGolden saw it.
type goldenCall struct {
	out        classify.Output
	usage      *classify.Usage
	err        error
	start, end time.Time
}

// goldenRecorded is a recorded call, to link and score once the
// recorder has flushed.
type goldenRecorded struct {
	item  string
	trace trace.TraceID
	// scores are the call's boolean scores by name.
	scores map[string]bool
}

func newGoldenLangfuse(t *testing.T, o *goldenLangfuseOptions) *goldenLangfuse {
	t.Helper()
	if o.PublicKey == "" || o.SecretKey == "" || o.ProjectID == "" {
		t.Fatal("LANGFUSE_BASE_URL needs LANGFUSE_PUBLIC_KEY, LANGFUSE_SECRET_KEY and BOOPD_LANGFUSE_PROJECT_ID")
	}
	rec, err := langfuse.New(t.Context(), &langfuse.Options{
		URL: o.URL, ProjectID: o.ProjectID, SecretKey: o.SecretKey,
		// The golden set is synthetic: its content is the point of
		// the dataset view.
		Environment: "golden", Release: o.Run, CaptureContent: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("recording run %s of %s in Langfuse at %s", o.Run, goldenDataset, o.URL)
	return &goldenLangfuse{api: langfuse.NewClient(o.URL, o.PublicKey, o.SecretKey, nil), rec: rec, provider: o.Provider, run: o.Run}
}

// begin upserts the dataset and an item per case, so a changed case
// updates its item and a new run adds no items.
func (l *goldenLangfuse) begin(ctx context.Context, t *testing.T, set []classify.Golden) {
	t.Helper()
	if l == nil {
		return
	}
	if err := l.api.UpsertDataset(ctx, &langfuse.Dataset{
		Name:        goldenDataset,
		Description: "boopd's hand-labelled golden set (internal/classify/testdata/golden.json)",
	}); err != nil {
		t.Fatal(err)
	}
	for i := range set {
		g := &set[i]
		if err := l.api.UpsertDatasetItem(ctx, &langfuse.DatasetItem{
			DatasetName: goldenDataset,
			ID:          g.Name(),
			Input: map[string]string{
				"package": g.Package, "from": g.From, "to": g.To, "update_type": g.UpdateType, "notes": g.Notes,
			},
			ExpectedOutput: map[string]string{"breaking_risk": g.BreakingRisk, "notes_quality": g.NotesQuality},
		}); err != nil {
			t.Fatal(err)
		}
	}
}

// record records g's call as a generation under a trace of its own: the
// key's version is the run, so each run's traces are its own.
func (l *goldenLangfuse) record(ctx context.Context, g *classify.Golden, c *goldenCall) {
	if l == nil {
		return
	}
	k := langfuse.Key{PurlFrom: g.Package + "@" + g.From, PurlTo: g.Package + "@" + g.To, Classifier: "golden", Version: l.run}
	status := langfuse.StatusClassified
	onSchema := c.err == nil
	if !onSchema {
		status = langfuse.StatusFailed
	}
	l.rec.Record(ctx, &langfuse.Call{
		Key: k, Package: g.Package, Provider: l.provider, UpdateType: g.UpdateType, Public: true,
		Status: status, Err: c.err, Output: c.out, Usage: c.usage, Start: c.start, End: c.end,
	})
	scores := map[string]bool{scoreOnSchema: onSchema}
	if onSchema {
		scores[scoreRiskMatch] = c.out.BreakingRisk == g.BreakingRisk
		scores[scoreQualityMatch] = c.out.NotesQuality == g.NotesQuality
	}
	l.calls = append(l.calls, goldenRecorded{item: g.Name(), trace: langfuse.TraceID(&k), scores: scores})
}

// finish flushes the recorder, then links each call to its item and
// scores it. A score's ID is fixed by its trace and name, so running a
// commit again updates its scores.
func (l *goldenLangfuse) finish(ctx context.Context, t *testing.T) {
	t.Helper()
	if l == nil {
		return
	}
	flush, cancel := context.WithTimeout(context.WithoutCancel(ctx), goldenFlushTimeout)
	defer cancel()
	if err := l.rec.Shutdown(flush); err != nil {
		t.Errorf("flush the recorded calls: %v", err)
	}
	for _, c := range l.calls {
		item := &langfuse.DatasetRunItem{RunName: l.run, DatasetItemID: c.item, TraceID: c.trace.String()}
		if err := l.api.CreateDatasetRunItem(ctx, item); err != nil {
			t.Fatal(err)
		}
		for name, v := range c.scores {
			if err := l.api.CreateScore(ctx, &langfuse.Score{
				ID: langfuse.ScoreID(c.trace, name), TraceID: c.trace.String(), Name: name,
				Value: langfuse.BoolValue(v), DataType: langfuse.ScoreBoolean, Environment: "golden",
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}
