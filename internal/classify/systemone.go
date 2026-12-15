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
	"cmp"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

// A systemone classifier asks TypeSafe's System One API (Jev) typed
// questions about the release notes and decides the classification in
// code (DESIGN-0011 § A System One classifier). Jev judges; it does not
// write. Each judgment is one question with a probability for its
// answer, and decide is the truth table from those answers to
// breaking_risk, confidence and notes_quality. The statements are lines
// of the notes Jev judged to describe a breaking change or a required
// action, quoted and cleaned here, never generated text.

// QuestionsVersion is the question set a systemone classifier asks,
// questions/<QuestionsVersion>.json. Like PromptVersion it is part of a
// classification's key, and systemone_test.go pins its hash: a change to
// a question is a new file and a new version.
const QuestionsVersion = "systemone-v1"

// DefaultSystemOneURL is TypeSafe's API base URL.
const DefaultSystemOneURL = "https://api.typesafe.ai"

//go:embed questions/*.json
var questionFiles embed.FS

// A noul at or above nYes reads as yes and at or below nNo as no;
// between them the question is unsettled, and decide gives that its own
// row.
const (
	nYes = 0.7
	nNo  = 0.3
)

// Lines asked about one by one: at most maxLines, each at most
// maxLineBytes; longer lines are not candidates. They come on top of the
// input cap, which bounds the notes and the fixed questions.
const (
	maxLines     = 20
	maxLineBytes = 300
)

// The questions decide reads. The question set defines exactly these.
const (
	qRemoves   = "removes_or_renames"
	qDrops     = "drops_support"
	qStops     = "stops_working"
	qDefault   = "new_default"
	qWarning   = "new_warning"
	qDiffers   = "same_call_differs"
	qOnlyFixes = "only_fixes"
	qFewUsers  = "few_users"
	qCutOff    = "cut_off"
	qDetail    = "notes_detail"

	lineBreaks = "breaks"
	lineAction = "action"
)

// nouls are the fixed yes-or-no questions.
var nouls = []string{qRemoves, qDrops, qStops, qDefault, qWarning, qDiffers, qOnlyFixes, qFewUsers, qCutOff}

// notes_detail's levels, in its criteria's order.
const (
	detailNone = iota
	detailVague
	detailFull
	detailLevels
)

// questionSet is a questions file: the fixed questions, sent as written,
// and the text of each question asked of every candidate line.
type questionSet struct {
	Questions map[string]json.RawMessage `json:"questions"`
	Lines     map[string]string          `json:"line_questions"`
}

// questions is the question set of QuestionsVersion.
var questions = sync.OnceValues(func() (*questionSet, error) { return loadQuestions(QuestionsVersion) })

// loadQuestions reads questions/<v>.json and checks it defines the
// questions decide reads, and no others.
func loadQuestions(v string) (*questionSet, error) {
	b, err := questionFiles.ReadFile("questions/" + v + ".json")
	if err != nil {
		return nil, fmt.Errorf("questions %s: %w", v, err)
	}
	var qs questionSet
	if err := json.Unmarshal(b, &qs); err != nil {
		return nil, fmt.Errorf("questions %s: %w", v, err)
	}
	want := append(slices.Clone(nouls), qDetail)
	got := make([]string, 0, len(qs.Questions))
	for k := range qs.Questions {
		got = append(got, k)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) || len(qs.Lines) != 2 || qs.Lines[lineBreaks] == "" || qs.Lines[lineAction] == "" {
		return nil, fmt.Errorf("questions %s: defines %v and lines %d, not the questions the classifier reads", v, got, len(qs.Lines))
	}
	return &qs, nil
}

// systemOne is the System One API (DESIGN-0011 § A System One
// classifier).
type systemOne struct{}

func (systemOne) version() string { return QuestionsVersion }

// lineQuestion asks one question of one line, which it carries.
type lineQuestion struct {
	Type         string           `json:"type"`
	Instructions lineInstructions `json:"instructions"`
}

type lineInstructions struct {
	Question string `json:"question"`
	Line     string `json:"line"`
}

// lineName is the name of line i's question kind.
func lineName(i int, kind string) string { return "line" + strconv.Itoa(i) + "_" + kind }

// build is in's state and questions. The notes are cut, at a line where
// they can be, until the state and the fixed questions fit maxBytes;
// then each candidate line of what is left gets its two questions.
func (systemOne) build(in *Input, maxBytes int) (*Prompt, error) {
	qs, err := questions()
	if err != nil {
		return nil, err
	}
	fixed, err := json.Marshal(qs.Questions)
	if err != nil {
		return nil, err
	}
	msg := userMessage{Package: in.Package, From: in.From, To: in.To, UpdateType: in.UpdateType, ReleaseNotes: in.Notes}
	cut := false
	var state []byte
	for {
		if state, err = json.Marshal(&msg); err != nil {
			return nil, err
		}
		over := len(fixed) + len(state) - maxBytes
		if over <= 0 {
			break
		}
		if msg.ReleaseNotes == "" {
			return nil, fmt.Errorf("the request without notes is %d bytes, over the cap of %d", len(fixed)+len(state), maxBytes)
		}
		msg.ReleaseNotes, cut = cutLines(msg.ReleaseNotes, len(msg.ReleaseNotes)-over), true
	}
	lines := candidateLines(msg.ReleaseNotes)
	all := make(map[string]any, len(qs.Questions)+2*len(lines))
	for k, v := range qs.Questions {
		all[k] = v
	}
	for i, l := range lines {
		for kind, q := range qs.Lines {
			all[lineName(i, kind)] = lineQuestion{Type: "noul", Instructions: lineInstructions{Question: q, Line: l}}
		}
	}
	sys, err := json.Marshal(all)
	if err != nil {
		return nil, err
	}
	return &Prompt{System: string(sys), User: string(state), lines: lines, cut: cut}, nil
}

// cutLines is s cut to at most n bytes, at the end of a line when one
// ends within them, else on a UTF-8 boundary.
func cutLines(s string, n int) string {
	s = cut(s, n)
	if i := strings.LastIndexByte(s, '\n'); i > 0 {
		return s[:i]
	}
	return s
}

// bullet is a list item's marker.
var bullet = regexp.MustCompile(`^(?:[-*+]|\d+[.)])\s+`)

// candidateLines are the notes' lines a statement may quote: not blank,
// not a heading, without a list marker, whitespace collapsed, at most
// maxLineBytes and with no control or format character; at most
// maxLines of them, in order.
func candidateLines(notes string) []string {
	var out []string
	for raw := range strings.SplitSeq(notes, "\n") {
		s := strings.TrimSpace(raw)
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		s = strings.Join(strings.Fields(bullet.ReplaceAllString(s, "")), " ")
		if s == "" || len(s) > maxLineBytes || !utf8.ValidString(s) || strings.ContainsFunc(s, unsafeRune) {
			continue
		}
		out = append(out, s)
		if len(out) == maxLines {
			break
		}
	}
	return out
}

type systemOneRequest struct {
	Model     string          `json:"model"`
	State     json.RawMessage `json:"state"`
	Questions json.RawMessage `json:"questions"`
}

func (systemOne) request(ctx context.Context, ep *Endpoint, p *Prompt) (*http.Request, error) {
	req, err := postJSON(ctx, strings.TrimSuffix(ep.URL, "/")+"/v1/systemone", &systemOneRequest{
		Model: ep.Model, State: json.RawMessage(p.User), Questions: json.RawMessage(p.System),
	})
	if err != nil {
		return nil, err
	}
	if ep.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+ep.APIKey)
	}
	return req, nil
}

type systemOneAnswer struct {
	Type          string             `json:"type"`
	Noul          *float64           `json:"noul"`
	Probabilities map[string]float64 `json:"probabilities"`
}

type systemOneResponse struct {
	Answers map[string]systemOneAnswer `json:"answers"`
	Usage   struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// answer reads every question's answer and returns decide's
// classification as JSON, for Parse.
func (systemOne) answer(p *Prompt, body []byte) (string, int, int, error) {
	var r systemOneResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return "", 0, 0, offSchema("response is not a System One response")
	}
	in, out := r.Usage.InputTokens, r.Usage.OutputTokens
	a, err := readAnswers(p, r.Answers)
	if err != nil {
		return "", in, out, err
	}
	b, err := json.Marshal(decide(a))
	return string(b), in, out, err
}

// jevAnswers are one response's answers.
type jevAnswers struct {
	noul map[string]float64
	// detail is notes_detail's probability of each level.
	detail [detailLevels]float64
	// breaks and action are each candidate line's answers.
	breaks, action []float64
	lines          []string
	// cut is set when the notes were cut to the input cap.
	cut bool
}

// readAnswers checks the answers are exactly the questions p asked, each
// of its question's type with probabilities from 0 to 1.
func readAnswers(p *Prompt, got map[string]systemOneAnswer) (*jevAnswers, error) {
	if want := len(nouls) + 1 + 2*len(p.lines); len(got) != want {
		return nil, offSchema("%d answers to %d questions", len(got), want)
	}
	a := &jevAnswers{noul: map[string]float64{}, lines: p.lines, cut: p.cut}
	var err error
	for _, q := range nouls {
		if a.noul[q], err = noulOf(got, q); err != nil {
			return nil, err
		}
	}
	d, ok := got[qDetail]
	if !ok || d.Type != "score" || len(d.Probabilities) != detailLevels {
		return nil, offSchema("%s is not a score of %d levels", qDetail, detailLevels)
	}
	for i := range detailLevels {
		v, ok := d.Probabilities[strconv.Itoa(i)]
		if !ok || !probability(v) {
			return nil, offSchema("%s level %d has no probability", qDetail, i)
		}
		a.detail[i] = v
	}
	a.breaks, a.action = make([]float64, len(p.lines)), make([]float64, len(p.lines))
	for i := range p.lines {
		if a.breaks[i], err = noulOf(got, lineName(i, lineBreaks)); err != nil {
			return nil, err
		}
		if a.action[i], err = noulOf(got, lineName(i, lineAction)); err != nil {
			return nil, err
		}
	}
	return a, nil
}

// noulOf is question q's noul.
func noulOf(got map[string]systemOneAnswer, q string) (float64, error) {
	v, ok := got[q]
	if !ok || v.Type != "noul" || v.Noul == nil || !probability(*v.Noul) {
		return 0, offSchema("%s has no noul", q)
	}
	return *v.Noul, nil
}

func probability(v float64) bool { return !math.IsNaN(v) && v >= 0 && v <= 1 }

// decide is the truth table (DESIGN-0011 § A System One classifier).
// Its rows, in order:
//
//   - notes cut off, or saying nothing about the change: unknown;
//   - a hard break (removed or renamed, support dropped, or something
//     users wrote stops working) that only some users meet: medium;
//   - a hard break: high;
//   - a breaking change only some users meet: medium;
//   - a changed default, a new warning or a different result, unless
//     the notes are only fixes and additions: medium;
//   - a hard break unsettled, neither yes nor no: medium;
//   - otherwise low.
//
// Confidence is the probability of the answers that decided the row;
// the unsettled row's is 0.5. Statements are given for high and medium
// only.
func decide(a *jevAnswers) Output {
	hard := max(a.noul[qRemoves], a.noul[qDrops], a.noul[qStops])
	soft := max(a.noul[qDefault], a.noul[qWarning], a.noul[qDiffers])
	few, only, cutOff := a.noul[qFewUsers], a.noul[qOnlyFixes], a.noul[qCutOff]
	level := detailNone
	for i := range detailLevels {
		if a.detail[i] > a.detail[level] {
			level = i
		}
	}
	out := Output{NotesQuality: notesQuality(level, cutOff, a.cut), BreakingChanges: []string{}, RequiresAction: []string{}}
	switch {
	case cutOff >= nYes:
		out.BreakingRisk, out.Confidence = RiskUnknown, cutOff
	case level == detailNone:
		out.BreakingRisk, out.Confidence = RiskUnknown, a.detail[detailNone]
	case hard >= nYes && few >= nYes:
		out.BreakingRisk, out.Confidence = RiskMedium, min(hard, few)
	case hard >= nYes:
		out.BreakingRisk, out.Confidence = RiskHigh, min(hard, 1-few)
	case few >= nYes:
		out.BreakingRisk, out.Confidence = RiskMedium, few
	case soft >= nYes && only < nYes:
		out.BreakingRisk, out.Confidence = RiskMedium, min(soft, 1-only)
	case hard > nNo:
		out.BreakingRisk, out.Confidence = RiskMedium, 0.5
	default:
		out.BreakingRisk, out.Confidence = RiskLow, min(1-hard, 1-few, max(only, 1-soft))
	}
	if out.BreakingRisk == RiskHigh || out.BreakingRisk == RiskMedium {
		out.BreakingChanges, out.RequiresAction = pick(a.lines, a.breaks), pick(a.lines, a.action)
	}
	return out
}

// notesQuality is partial when the notes were cut, by the publisher or
// to the input cap; otherwise notes_detail's level.
func notesQuality(level int, cutOff float64, cut bool) string {
	switch {
	case cutOff >= nYes || cut:
		return NotesPartial
	case level == detailNone:
		return NotesNone
	case level == detailVague:
		return NotesPartial
	}
	return NotesFull
}

// pick is up to MaxStatements of lines whose answer is yes, likeliest
// first, as statements.
func pick(lines []string, p []float64) []string {
	idx := make([]int, 0, len(lines))
	for i := range lines {
		if p[i] >= nYes {
			idx = append(idx, i)
		}
	}
	slices.SortStableFunc(idx, func(x, y int) int { return cmp.Compare(p[y], p[x]) })
	out := []string{}
	for _, i := range idx {
		if s := statement(lines[i]); s != "" && len(out) < MaxStatements {
			out = append(out, s)
		}
	}
	return out
}

// mdLink is a Markdown link or image; its text is kept.
var mdLink = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)

// statement is a quoted line as plain text: links reduced to their
// text, whitespace collapsed, and cut to MaxStatementRunes with an
// ellipsis.
func statement(line string) string {
	s := strings.Join(strings.Fields(mdLink.ReplaceAllString(line, "$1")), " ")
	if r := []rune(s); len(r) > MaxStatementRunes {
		s = string(r[:MaxStatementRunes-1]) + "…"
	}
	return s
}
