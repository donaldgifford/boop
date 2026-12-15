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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// questionHashes pins every question set. A question that changes is a
// new file and a new QuestionsVersion, so its classifications are asked
// again and the eval reports the two apart.
var questionHashes = map[string]string{
	"systemone-v1": "e44612a3a8f9b4e3f3e5acd34633aa60aada7e79a19be02620932c8c8c585406",
}

func TestQuestions_VersionsPinned(t *testing.T) {
	t.Parallel()
	files, err := fs.Glob(questionFiles, "questions/*.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != len(questionHashes) {
		t.Errorf("question files %v, pinned %d", files, len(questionHashes))
	}
	for v := range questionHashes {
		b, err := questionFiles.ReadFile("questions/" + v + ".json")
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if got := hex.EncodeToString(sum[:]); got != questionHashes[v] {
			t.Errorf("questions %s hash %s, pinned %q: a question set that changes is a new version", v, got, questionHashes[v])
		}
		if _, err := loadQuestions(v); err != nil {
			t.Error(err)
		}
	}
	if _, ok := questionHashes[QuestionsVersion]; !ok {
		t.Errorf("QuestionsVersion %s is not pinned", QuestionsVersion)
	}
}

// sentRequest is a System One request as the fake server reads it.
type sentRequest struct {
	Model     string                     `json:"model"`
	State     userMessage                `json:"state"`
	Questions map[string]json.RawMessage `json:"questions"`
}

func readSent(t *testing.T, body []byte) *sentRequest {
	t.Helper()
	var r sentRequest
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("request %s: %v", body, err)
	}
	return &r
}

// lineOf is the line a line question carries.
func lineOf(t *testing.T, q json.RawMessage) string {
	t.Helper()
	var lq lineQuestion
	if err := json.Unmarshal(q, &lq); err != nil {
		t.Fatal(err)
	}
	return lq.Instructions.Line
}

// jevReply answers every question in a request: each fixed noul from
// nouls (0.05 when absent), notes_detail from detail, and each line
// question by line(text, kind).
func jevReply(t *testing.T, nouls map[string]float64, detail [detailLevels]float64,
	line func(text, kind string) float64,
) func(*fakeRequest) (int, string) {
	t.Helper()
	return func(r *fakeRequest) (int, string) {
		sent := readSent(t, r.Body)
		ans := map[string]any{}
		for name, q := range sent.Questions {
			switch {
			case name == qDetail:
				ans[name] = map[string]any{
					"type": "score", "score": 1.0, "confidence": 0.9,
					"probabilities": map[string]float64{"0": detail[0], "1": detail[1], "2": detail[2]},
				}
			case strings.HasPrefix(name, "line"):
				kind := name[strings.LastIndexByte(name, '_')+1:]
				ans[name] = map[string]any{"type": "noul", "noul": line(lineOf(t, q), kind)}
			default:
				v, ok := nouls[name]
				if !ok {
					v = 0.05
				}
				ans[name] = map[string]any{"type": "noul", "noul": v}
			}
		}
		b, err := json.Marshal(map[string]any{
			"model": "jev-1.14.0", "answers": ans,
			"usage": map[string]int{"input_tokens": 1234, "output_tokens": 20},
		})
		if err != nil {
			t.Fatal(err)
		}
		return http.StatusOK, string(b)
	}
}

var fullNotes = [detailLevels]float64{0, 0.05, 0.95}

// testMaxInput is boopd.hcl's default input cap.
const testMaxInput = 16384

func newJev(t *testing.T, eps ...Endpoint) *Client {
	t.Helper()
	c, err := New(&Options{Name: "jev", Provider: ProviderSystemOne, Endpoints: eps, MaxInputBytes: testMaxInput})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A systemone classifier sends the state and every question to
// /v1/systemone with the key as a bearer token, and decides the
// classification from the answers: a hard break is high, and the lines
// judged breaking and required are its statements, likeliest first.
func TestSystemOne_Classify(t *testing.T) {
	t.Parallel()
	in := Input{
		Package:    "pkg:npm/example-http",
		From:       "3.4.1",
		To:         "4.0.0",
		UpdateType: "major",
		Notes:      "## 4.0.0\n### Breaking\n- Drops support for Node 18.\n- `request.get()` is removed; use [fetch](https://example.com/fetch).\n* Faster startup.",
	}
	m := newFakeModel(t, jevReply(t, map[string]float64{qRemoves: 0.99, qDrops: 0.98, qFewUsers: 0.1}, fullNotes,
		func(text, kind string) float64 {
			switch {
			case strings.HasPrefix(text, "Faster"):
				return 0.1
			case strings.HasPrefix(text, "Drops") && kind == lineAction:
				return 0.6
			case strings.HasPrefix(text, "Drops"):
				return 0.9
			}
			return 0.97
		}))
	c := newJev(t, Endpoint{Name: "typesafe", URL: m.URL + "/", Model: "jev-1.14.0", APIKey: "ts-key"})
	if c.Version() != QuestionsVersion {
		t.Errorf("version %q", c.Version())
	}
	out, u, err := c.Classify(t.Context(), &in)
	if err != nil {
		t.Fatal(err)
	}
	want := Output{
		BreakingRisk: RiskHigh, Confidence: 0.9, NotesQuality: NotesFull,
		BreakingChanges: []string{"`request.get()` is removed; use fetch.", "Drops support for Node 18."},
		RequiresAction:  []string{"`request.get()` is removed; use fetch."},
	}
	if !equalOutput(&out, &want) {
		t.Errorf("output %+v, want %+v", out, want)
	}
	if u.Endpoint != "typesafe" || u.Model != "jev-1.14.0" || u.InputTokens != 1234 || u.OutputTokens != 20 || u.InputSHA256 == "" {
		t.Errorf("usage %+v", u)
	}
	calls := m.calls()
	if len(calls) != 1 {
		t.Fatalf("%d calls", len(calls))
	}
	r := calls[0]
	if r.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer ts-key" {
		t.Errorf("request to %s with %q", r.Path, r.Header.Get("Authorization"))
	}
	sent := readSent(t, r.Body)
	if sent.Model != "jev-1.14.0" || sent.State.Package != in.Package || sent.State.ReleaseNotes != in.Notes ||
		sent.State.UpdateType != "major" || sent.State.From != "3.4.1" || sent.State.To != "4.0.0" {
		t.Errorf("sent %+v", sent)
	}
	// Ten fixed questions and two per candidate line; the headings are
	// not candidates.
	if len(sent.Questions) != 10+2*3 {
		t.Errorf("%d questions: %v", len(sent.Questions), slices.Sorted(maps.Keys(sent.Questions)))
	}
	if got := lineOf(t, sent.Questions["line2_breaks"]); got != "Faster startup." {
		t.Errorf("line2 %q", got)
	}
}

func equalOutput(a, b *Output) bool {
	return a.BreakingRisk == b.BreakingRisk && a.NotesQuality == b.NotesQuality &&
		a.Confidence > b.Confidence-0.005 && a.Confidence < b.Confidence+0.005 &&
		slices.Equal(a.BreakingChanges, b.BreakingChanges) && slices.Equal(a.RequiresAction, b.RequiresAction)
}

// The truth table, row by row (DESIGN-0011 § A System One classifier).
func TestDecide(t *testing.T) {
	t.Parallel()
	vague := [detailLevels]float64{0.1, 0.8, 0.1}
	nothing := [detailLevels]float64{0.9, 0.05, 0.05}
	for _, tc := range []struct {
		name   string
		nouls  map[string]float64
		detail [detailLevels]float64
		cut    bool
		risk   string
		conf   float64
		notes  string
	}{
		{"cut off", map[string]float64{qCutOff: 0.9, qRemoves: 0.95}, vague, false, RiskUnknown, 0.9, NotesPartial},
		{"says nothing", map[string]float64{qOnlyFixes: 0.7}, nothing, false, RiskUnknown, 0.9, NotesNone},
		{"hard break for some users", map[string]float64{qStops: 0.8, qFewUsers: 0.9}, fullNotes, false, RiskMedium, 0.8, NotesFull},
		{"hard break", map[string]float64{qDrops: 0.92, qFewUsers: 0.2}, fullNotes, false, RiskHigh, 0.8, NotesFull},
		{"some users", map[string]float64{qStops: 0.5, qFewUsers: 0.75}, fullNotes, false, RiskMedium, 0.75, NotesFull},
		{"new default", map[string]float64{qDefault: 0.99, qOnlyFixes: 0.1}, fullNotes, false, RiskMedium, 0.9, NotesFull},
		{"a fix that differs", map[string]float64{qDiffers: 0.8, qOnlyFixes: 0.9}, fullNotes, false, RiskLow, 0.9, NotesFull},
		{"unsettled", map[string]float64{qRemoves: 0.5}, fullNotes, false, RiskMedium, 0.5, NotesFull},
		{"fixes only", map[string]float64{qOnlyFixes: 0.95}, fullNotes, false, RiskLow, 0.95, NotesFull},
		{"vague", map[string]float64{qOnlyFixes: 0.8, qWarning: 0.25}, vague, false, RiskLow, 0.8, NotesPartial},
		{"cut to the cap", map[string]float64{qRemoves: 0.99}, fullNotes, true, RiskHigh, 0.95, NotesPartial},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := &jevAnswers{
				noul: map[string]float64{}, detail: tc.detail, cut: tc.cut,
				lines: []string{"Removes `x`."}, breaks: []float64{0.9}, action: []float64{0.2},
			}
			for _, q := range nouls {
				a.noul[q] = 0.05
			}
			maps.Copy(a.noul, tc.nouls)
			out := decide(a)
			if out.BreakingRisk != tc.risk || out.NotesQuality != tc.notes || out.Confidence < tc.conf-0.005 || out.Confidence > tc.conf+0.005 {
				t.Errorf("decided %s %.3f %s, want %s %.2f %s", out.BreakingRisk, out.Confidence, out.NotesQuality, tc.risk, tc.conf, tc.notes)
			}
			if shows := out.BreakingRisk == RiskHigh || out.BreakingRisk == RiskMedium; shows != (len(out.BreakingChanges) == 1) ||
				len(out.RequiresAction) != 0 {
				t.Errorf("%s statements %q %q", out.BreakingRisk, out.BreakingChanges, out.RequiresAction)
			}
		})
	}
}

// Candidate lines skip headings, blanks, lines too long and lines with a
// control or format character, lose their list markers, and stop at
// maxLines.
func TestCandidateLines(t *testing.T) {
	t.Parallel()
	notes := "# 2.0.0\n\n- Removes `x`.\n  *   Renames   `y`.\n1. Drops Node 18.\n2) Bidi \u202eevil\u202c here\n" +
		strings.Repeat("z", maxLineBytes+1) + "\nPlain line."
	want := []string{"Removes `x`.", "Renames `y`.", "Drops Node 18.", "Plain line."}
	if got := candidateLines(notes); !slices.Equal(got, want) {
		t.Errorf("lines %q, want %q", got, want)
	}
	many := strings.Repeat("- a change\n", maxLines+5)
	if got := candidateLines(many); len(got) != maxLines {
		t.Errorf("%d lines from %d", len(got), maxLines+5)
	}
}

// Notes over the input cap are cut at a line and marked cut, so the
// classification's notes quality is partial; a cap too small for the
// request with no notes is an error.
func TestSystemOne_BuildCap(t *testing.T) {
	t.Parallel()
	notes := strings.Repeat("- Removes an old function from the public API.\n", 400)
	p, err := systemOne{}.build(&Input{Package: "pkg:npm/x", From: "1.0.0", To: "2.0.0", UpdateType: "major", Notes: notes}, 8192)
	if err != nil {
		t.Fatal(err)
	}
	var st userMessage
	if err := json.Unmarshal([]byte(p.User), &st); err != nil {
		t.Fatal(err)
	}
	if !p.cut || !strings.HasSuffix(st.ReleaseNotes, "public API.") || len(st.ReleaseNotes) >= len(notes) {
		t.Errorf("cut %v to %d bytes ending %q", p.cut, len(st.ReleaseNotes), st.ReleaseNotes[max(0, len(st.ReleaseNotes)-20):])
	}
	qs, err := questions()
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := json.Marshal(qs.Questions)
	if err != nil {
		t.Fatal(err)
	}
	if len(fixed)+len(p.User) > 8192 || len(p.lines) != maxLines {
		t.Errorf("state and fixed questions %d bytes, %d lines", len(fixed)+len(p.User), len(p.lines))
	}
	if _, err := (systemOne{}).build(&Input{Notes: "x"}, 512); err == nil {
		t.Error("a 512-byte cap built a request")
	}
}

// An answer set that is not exactly the questions asked, of their types
// and in range, is off schema; it is not asked of the next endpoint.
func TestSystemOne_AnswersOffSchema(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		edit func(ans map[string]any)
	}{
		{"missing", func(ans map[string]any) { delete(ans, qStops) }},
		{"extra", func(ans map[string]any) { ans["automerge"] = map[string]any{"type": "noul", "noul": 1} }},
		{"wrong type", func(ans map[string]any) { ans[qDrops] = map[string]any{"type": "choice", "choice": "yes"} }},
		{"over one", func(ans map[string]any) { ans[qRemoves] = map[string]any{"type": "noul", "noul": 1.5} }},
		{"no noul", func(ans map[string]any) { ans["line0_breaks"] = map[string]any{"type": "noul"} }},
		{"detail level missing", func(ans map[string]any) {
			ans[qDetail] = map[string]any{"type": "score", "probabilities": map[string]float64{"0": 0.5, "1": 0.5}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			good := jevReply(t, nil, fullNotes, func(string, string) float64 { return 0.1 })
			m := newFakeModel(t, func(r *fakeRequest) (int, string) {
				_, body := good(r)
				var resp map[string]any
				if err := json.Unmarshal([]byte(body), &resp); err != nil {
					t.Fatal(err)
				}
				ans, ok := resp["answers"].(map[string]any)
				if !ok {
					t.Fatal("no answers")
				}
				tc.edit(ans)
				b, err := json.Marshal(resp)
				if err != nil {
					t.Fatal(err)
				}
				return http.StatusOK, string(b)
			})
			second := newFakeModel(t, jevReply(t, nil, fullNotes, func(string, string) float64 { return 0.1 }))
			c := newJev(t, Endpoint{Name: "a", URL: m.URL}, Endpoint{Name: "b", URL: second.URL})
			_, u, err := c.Classify(t.Context(), &testInput)
			if !errors.Is(err, ErrOffSchema) || u.Endpoint != "a" || len(second.calls()) != 0 {
				t.Errorf("err %v from %q, second asked %d times", err, u.Endpoint, len(second.calls()))
			}
		})
	}
}

// TypeSafe's 529 (overloaded) and 429 move to the next endpoint; a 401
// ends the call.
func TestSystemOne_Statuses(t *testing.T) {
	t.Parallel()
	ok := newFakeModel(t, jevReply(t, nil, fullNotes, func(string, string) float64 { return 0.1 }))
	for _, code := range []int{529, http.StatusTooManyRequests} {
		busy := newFakeModel(t, status(code))
		c := newJev(t, Endpoint{Name: "busy", URL: busy.URL}, Endpoint{Name: "ok", URL: ok.URL})
		out, u, err := c.Classify(t.Context(), &testInput)
		if err != nil || u.Endpoint != "ok" || out.BreakingRisk != RiskLow || len(u.Skipped) != 1 {
			t.Errorf("%d: %+v %+v %v", code, out, u, err)
		}
	}
	denied := newFakeModel(t, status(http.StatusUnauthorized))
	_, _, err := newJev(t, Endpoint{Name: "denied", URL: denied.URL}, Endpoint{Name: "ok", URL: ok.URL}).Classify(t.Context(), &testInput)
	var se *StatusError
	if !errors.As(err, &se) || se.Status != http.StatusUnauthorized {
		t.Errorf("401: %v", err)
	}
}

// A statement is plain text: a link keeps its text, and a long line is
// cut to MaxStatementRunes with an ellipsis, which Parse accepts.
func TestStatement(t *testing.T) {
	t.Parallel()
	if got := statement("See [the guide](https://x.example/g) and ![img](i.png)  now."); got != "See the guide and img now." {
		t.Errorf("statement %q", got)
	}
	long := statement(strings.Repeat("é", MaxStatementRunes+10))
	if utf8.RuneCountInString(long) != MaxStatementRunes || !strings.HasSuffix(long, "…") {
		t.Errorf("long statement has %d runes", utf8.RuneCountInString(long))
	}
	if _, err := statements("breaking_changes", []string{long}); err != nil {
		t.Error(err)
	}
}

// With allow_private a private package goes to a hosted endpoint, and
// the set shows the classifier for private packages; without it the
// package reaches no endpoint (DESIGN-0011 OQ4, amended 2026-12-09).
func TestAllowPrivate(t *testing.T) {
	t.Parallel()
	m := newFakeModel(t, jevReply(t, nil, fullNotes, func(string, string) float64 { return 0.1 }))
	in := testInput
	in.Private = true
	eps := []Endpoint{{Name: "typesafe", URL: m.URL, Model: "jev-1.14.0"}}
	closed := newJev(t, eps...)
	if _, _, err := closed.Classify(t.Context(), &in); !errors.Is(err, ErrNoEndpoint) || closed.CanPrivate() {
		t.Errorf("without allow_private: %v, can private %v", err, closed.CanPrivate())
	}
	open, err := New(&Options{Name: "jev", Provider: ProviderSystemOne, Endpoints: eps, MaxInputBytes: testMaxInput, AllowPrivate: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, u, err := open.Classify(t.Context(), &in); err != nil || u.Endpoint != "typesafe" {
		t.Errorf("with allow_private: %+v, %v", u, err)
	}
	set := NewSet(&Plan{UsePublic: "jev", UsePrivate: "jev", MaxPerDay: 1}, open)
	if set.Shown(false) != "jev" {
		t.Errorf("shown for private = %q", set.Shown(false))
	}
}
