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
	"errors"
	"slices"
	"strings"
	"testing"
)

const validAnswer = `{"breaking_risk":"high","confidence":0.8,"breaking_changes":["Drops Node 18"],` +
	`"requires_action":["Upgrade to Node 20"],"notes_quality":"full"}`

func TestParse_Valid(t *testing.T) {
	t.Parallel()
	out, err := Parse([]byte("  \n" + validAnswer + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := Output{
		BreakingRisk: RiskHigh, Confidence: 0.8, BreakingChanges: []string{"Drops Node 18"},
		RequiresAction: []string{"Upgrade to Node 20"}, NotesQuality: NotesFull,
	}
	if out.BreakingRisk != want.BreakingRisk || out.Confidence != want.Confidence || out.NotesQuality != want.NotesQuality ||
		!slices.Equal(out.BreakingChanges, want.BreakingChanges) || !slices.Equal(out.RequiresAction, want.RequiresAction) {
		t.Errorf("out = %+v", out)
	}
	// Nothing to read is a correct answer, not an error.
	none, err := Parse([]byte(`{"breaking_risk":"unknown","confidence":0,"breaking_changes":[],"requires_action":[],"notes_quality":"none"}`))
	if err != nil || none.BreakingRisk != RiskUnknown || none.BreakingChanges == nil {
		t.Errorf("none = %+v, %v", none, err)
	}
}

// Whitespace inside a statement collapses, so a newline cannot lay out
// text that looks like more than one statement.
func TestParse_CollapsesWhitespace(t *testing.T) {
	t.Parallel()
	out, err := Parse(
		[]byte(`{"breaking_risk":"low","confidence":1,"breaking_changes":["  a\n\n  b\tc "],"requires_action":[],"notes_quality":"partial"}`),
	)
	if err != nil || out.BreakingChanges[0] != "a b c" {
		t.Errorf("out = %+v, %v", out, err)
	}
}

// Malformed, oversized and off-schema answers are ErrOffSchema
// (IMPL-0007 17.1, 17.12).
func TestParse_OffSchema(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", MaxStatementRunes+1)
	for name, answer := range map[string]string{
		"empty":           "",
		"prose":           "The risk is low.",
		"fenced":          "```json\n" + validAnswer + "\n```",
		"prose after":     validAnswer + " I hope this helps.",
		"two objects":     validAnswer + validAnswer,
		"array":           "[" + validAnswer + "]",
		"unknown field":   strings.Replace(validAnswer, `"notes_quality"`, `"merge":true,"notes_quality"`, 1),
		"missing field":   strings.Replace(validAnswer, `,"notes_quality":"full"`, "", 1),
		"null list":       strings.Replace(validAnswer, `["Upgrade to Node 20"]`, "null", 1),
		"risk enum":       strings.Replace(validAnswer, `"high"`, `"none"`, 1),
		"risk case":       strings.Replace(validAnswer, `"high"`, `"HIGH"`, 1),
		"quality enum":    strings.Replace(validAnswer, `"full"`, `"great"`, 1),
		"confidence high": strings.Replace(validAnswer, "0.8", "1.5", 1),
		"confidence neg":  strings.Replace(validAnswer, "0.8", "-0.1", 1),
		"confidence text": strings.Replace(validAnswer, "0.8", `"0.8"`, 1),
		"risk number":     strings.Replace(validAnswer, `"high"`, "3", 1),
		"four changes":    strings.Replace(validAnswer, `["Drops Node 18"]`, `["a","b","c","d"]`, 1),
		"long statement":  strings.Replace(validAnswer, "Drops Node 18", long, 1),
		"blank statement": strings.Replace(validAnswer, "Drops Node 18", " \n ", 1),
		"control char":    strings.Replace(validAnswer, "Drops Node 18", `Drops\u0007Node`, 1),
		"bidi override":   strings.Replace(validAnswer, "Drops Node 18", "Drops \u202eNode", 1),
		"zero width":      strings.Replace(validAnswer, "Drops Node 18", "Drops\u200bNode", 1),
		"object item":     strings.Replace(validAnswer, `["Drops Node 18"]`, `[{"text":"x"}]`, 1),
		"oversized":       strings.Replace(validAnswer, `"full"}`, `"full"}`+strings.Repeat(" ", MaxOutputBytes), 1),
		"invalid utf8":    strings.Replace(validAnswer, "Drops", "Dr\xffops", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := Parse([]byte(answer))
			if !errors.Is(err, ErrOffSchema) {
				t.Errorf("Parse = %+v, %v; want ErrOffSchema", out, err)
			}
		})
	}
}

// FuzzParse holds the schema for any input: an answer Parse accepts is
// always in it.
func FuzzParse(f *testing.F) {
	f.Add([]byte(validAnswer))
	f.Add([]byte(`{"breaking_risk":"unknown","confidence":0,"breaking_changes":[],"requires_action":[],"notes_quality":"none"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		out, err := Parse(b)
		if err != nil {
			if !errors.Is(err, ErrOffSchema) {
				t.Fatalf("error %v is not ErrOffSchema", err)
			}
			return
		}
		assertInSchema(t, &out)
	})
}

// assertInSchema fails unless out is inside the schema and its caps.
func assertInSchema(t *testing.T, out *Output) {
	t.Helper()
	if !slices.Contains(risks, out.BreakingRisk) || !slices.Contains(quality, out.NotesQuality) ||
		out.Confidence < 0 || out.Confidence > 1 || len(out.BreakingChanges) > MaxStatements || len(out.RequiresAction) > MaxStatements {
		t.Fatalf("out of schema: %+v", out)
	}
	for _, s := range slices.Concat(out.BreakingChanges, out.RequiresAction) {
		if s == "" || len([]rune(s)) > MaxStatementRunes || strings.ContainsAny(s, "\n\r\t\x00") {
			t.Fatalf("statement out of schema: %q", s)
		}
	}
}
