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

package classify

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
)

// golden is one hand-labelled update (DESIGN-0011 § Testing Strategy):
// synthetic packages and notes with a known breaking change, a known
// safe one, a deprecation, or nothing to read.
type golden struct {
	Package      string `json:"package"`
	From         string `json:"from"`
	To           string `json:"to"`
	UpdateType   string `json:"update_type"`
	Notes        string `json:"notes"`
	BreakingRisk string `json:"breaking_risk"`
	NotesQuality string `json:"notes_quality"`
}

func loadGolden(t *testing.T) []golden {
	t.Helper()
	b, err := os.ReadFile("testdata/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var out []golden
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The golden set is well formed: every label in the schema, every
// prompt under the default cap, and every risk and notes quality
// labelled at least once. Answering with the labels through a stub
// server round-trips them.
func TestGolden_Labels(t *testing.T) {
	t.Parallel()
	set := loadGolden(t)
	if len(set) < 24 {
		t.Fatalf("golden set has %d updates", len(set))
	}
	seen := map[string]bool{}
	for i := range set {
		g := &set[i]
		if !slices.Contains(risks, g.BreakingRisk) || !slices.Contains(quality, g.NotesQuality) ||
			(g.NotesQuality == NotesNone) != (g.BreakingRisk == RiskUnknown && strings.TrimSpace(g.Notes) == "") {
			t.Errorf("%s %s: labels %s/%s", g.Package, g.To, g.BreakingRisk, g.NotesQuality)
		}
		seen[g.BreakingRisk], seen[g.NotesQuality] = true, true
		reply := `{"breaking_risk":"` + g.BreakingRisk + `","confidence":0.9,"breaking_changes":[],"requires_action":[],"notes_quality":"` +
			g.NotesQuality + `"}`
		m := newFakeModel(t, func(*fakeRequest) (int, string) { return http.StatusOK, chatReply(reply) })
		out, u, err := newOpenAI(t, Endpoint{Name: "stub", URL: m.URL}).Classify(t.Context(), g.input())
		if err != nil || out.BreakingRisk != g.BreakingRisk || u.InputBytes > 16384 {
			t.Errorf("%s %s: %+v, %+v, %v", g.Package, g.To, out, u, err)
		}
	}
	for _, v := range slices.Concat(risks, quality) {
		if !seen[v] {
			t.Errorf("no golden update is labelled %s", v)
		}
	}
}

func (g *golden) input() *Input {
	return &Input{Package: g.Package, From: g.From, To: g.To, UpdateType: g.UpdateType, Notes: g.Notes}
}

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
		provider = ProviderOpenAI
	}
	c, err := New(&Options{Name: "golden", Provider: provider, MaxInputBytes: 16384, Endpoints: []Endpoint{
		{Name: "golden", URL: url, Model: os.Getenv("BOOPD_GOLDEN_MODEL"), APIKey: key},
	}})
	if err != nil {
		t.Fatal(err)
	}
	set := loadGolden(t)
	agree, quality, offSchema, tokens := 0, 0, 0, 0
	for i := range set {
		g := &set[i]
		out, u, err := c.Classify(t.Context(), g.input())
		tokens += u.InputTokens
		switch {
		case errors.Is(err, ErrOffSchema):
			offSchema++
			t.Logf("%s %s: off schema: %v", g.Package, g.To, err)
			continue
		case err != nil:
			t.Fatalf("%s %s: %v", g.Package, g.To, err)
		}
		if out.BreakingRisk == g.BreakingRisk {
			agree++
		}
		if out.NotesQuality == g.NotesQuality {
			quality++
		}
		t.Logf("%-45s %-8s labelled %-7s %-7s answered %-7s %-7s %.2f %q", g.Package, g.To, g.BreakingRisk, g.NotesQuality,
			out.BreakingRisk, out.NotesQuality, out.Confidence, out.BreakingChanges)
	}
	t.Logf("%s: risk %d of %d agree, notes quality %d, %d off schema, %d input tokens",
		c.Version(), agree, len(set), quality, offSchema, tokens)
	if offSchema > 0 {
		t.Errorf("%d answers off schema", offSchema)
	}
}
