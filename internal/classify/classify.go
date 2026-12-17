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

// Package classify is the classifier of DESIGN-0011: a small model's
// reading of an update's release notes, as a closed shape. A Classifier
// sends one request with no tools to the first of its endpoints that
// answers, in its `use` order, and validates the answer strictly
// (Parse): anything outside the schema is ErrOffSchema, a failed
// classification, and is never retried on another endpoint. A private
// package is sent only to endpoints marked local.
//
// Input carries a package, two versions, an update type and the notes;
// it has no field for a repository, so no request can name one. The
// output is advice that is displayed, and nothing in boopd acts on it.
//
// Two providers: an OpenAI-compatible chat completions client, and an
// Anthropic Messages client, both plain net/http. Set holds the
// configured classifiers and answers which run for an update. boopd-scan
// links this package; boopd never does (cmd/boopd/imports_test.go).
package classify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The schema's enums (DESIGN-0011 § Classification).
const (
	RiskLow     = "low"
	RiskMedium  = "medium"
	RiskHigh    = "high"
	RiskUnknown = "unknown"

	NotesFull    = "full"
	NotesPartial = "partial"
	NotesNone    = "none"
)

// Caps on the output (DESIGN-0011 § Classification, § Untrusted input).
const (
	// MaxStatements is how many breaking_changes or requires_action an
	// answer may hold.
	MaxStatements = 3
	// MaxStatementRunes caps one statement, after its whitespace is
	// collapsed.
	MaxStatementRunes = 200
	// MaxOutputBytes caps the model's answer, before it is parsed.
	MaxOutputBytes = 4096
)

var (
	risks   = []string{RiskLow, RiskMedium, RiskHigh, RiskUnknown}
	quality = []string{NotesFull, NotesPartial, NotesNone}
)

// Errors a Classify call returns.
var (
	// ErrOffSchema is an answer outside the schema: malformed,
	// oversized, cut short, refused or with a value the schema does not
	// allow. It is a failed classification, recorded as one, and not
	// asked of another endpoint.
	ErrOffSchema = errors.New("classification off schema")
	// ErrUnavailable is every endpoint tried failing the way that moves
	// to the next one: a connection failure, a timeout, a 429 or a 5xx.
	ErrUnavailable = errors.New("no endpoint answered")
	// ErrNoEndpoint is a private package and a classifier with no local
	// endpoint: the update is not classified by it.
	ErrNoEndpoint = errors.New("no endpoint may receive this package")
)

// Classifier returns one classification for one update's notes
// (DESIGN-0011 § Providers).
type Classifier interface {
	// Name is the classifier's name in boopd.hcl.
	Name() string
	// Version is the prompt or question set it asks under, part of a
	// classification's key: a new one asks every update again.
	Version() string
	// Local reports whether input stays inside the deployment: every
	// endpoint is local.
	Local() bool
	// CanPrivate reports whether any endpoint is local, so a private
	// package can be classified at all.
	CanPrivate() bool
	// Classify asks for in's classification. Usage names the endpoint
	// that answered, also with ErrOffSchema.
	Classify(ctx context.Context, in *Input) (Output, Usage, error)
}

// Input is what the model is given (DESIGN-0011 § What the model is
// given): the package, the two versions, the update type and the
// release notes. It has no repository, owner, finding or credential.
type Input struct {
	// Package is the package's purl without a version.
	Package    string
	From, To   string
	UpdateType string
	// Notes is the release-notes section of a pull request body; the
	// prompt cuts it to the input cap.
	Notes string
	// Private sends the request to local endpoints only.
	Private bool
}

// Output is a classification (DESIGN-0011 § Classification). Parse is
// the only way one is made from a model's answer.
type Output struct {
	BreakingRisk    string   `json:"breaking_risk"`
	Confidence      float64  `json:"confidence"`
	BreakingChanges []string `json:"breaking_changes"`
	RequiresAction  []string `json:"requires_action"`
	NotesQuality    string   `json:"notes_quality"`
}

// Usage is what one Classify call cost and where it went. It is stored
// with the classification, so it holds no input text.
type Usage struct {
	// Endpoint answered; empty when none did.
	Endpoint string `json:"endpoint,omitempty"`
	// Model is the name the endpoint was asked for.
	Model        string `json:"model,omitempty"`
	InputTokens  int    `json:"input_tokens,omitempty"`
	OutputTokens int    `json:"output_tokens,omitempty"`
	// InputBytes is the size of the prompt sent; InputSHA256 its hash
	// (DESIGN-0011 OQ8: the hash is stored, never the input).
	InputBytes  int    `json:"input_bytes,omitempty"`
	InputSHA256 string `json:"-"`
	// Request is the body sent to the last endpoint tried, and Response
	// that endpoint's raw answer, for the Langfuse recorder's content
	// capture (DESIGN-0014 § Content capture). Like InputSHA256 they are
	// never stored; no request header, so no key, is in either.
	Request  []byte `json:"-"`
	Response []byte `json:"-"`
	// Skipped are the endpoints tried before the one that answered, or
	// all of them when none did, each with why it was passed over.
	Skipped []SkippedEndpoint `json:"skipped,omitempty"`
}

// SkippedEndpoint is one endpoint that could not answer.
type SkippedEndpoint struct {
	Endpoint string `json:"endpoint"`
	Reason   string `json:"reason"`
}

// rawOutput decodes an answer with every field required.
type rawOutput struct {
	BreakingRisk    *string   `json:"breaking_risk"`
	Confidence      *float64  `json:"confidence"`
	BreakingChanges *[]string `json:"breaking_changes"`
	RequiresAction  *[]string `json:"requires_action"`
	NotesQuality    *string   `json:"notes_quality"`
}

// Parse validates a model's answer against the schema and returns it,
// or an error wrapping ErrOffSchema. The answer must be one JSON object
// with exactly the five fields, nothing before or after it: no prose and
// no code fence. Each statement's whitespace is collapsed to single
// spaces; a statement that is then empty, longer than
// MaxStatementRunes, or holds a control or format character (bidi
// overrides included) fails the answer, as do more than MaxStatements
// of either list.
func Parse(answer []byte) (Output, error) {
	if len(answer) > MaxOutputBytes {
		return Output{}, offSchema("answer is %d bytes, more than %d", len(answer), MaxOutputBytes)
	}
	if !utf8.Valid(answer) {
		return Output{}, offSchema("answer is not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(answer)))
	dec.DisallowUnknownFields()
	var raw rawOutput
	if err := dec.Decode(&raw); err != nil {
		return Output{}, offSchema("not the schema's object: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Output{}, offSchema("text after the object")
	}
	switch {
	case raw.BreakingRisk == nil, raw.Confidence == nil, raw.BreakingChanges == nil,
		raw.RequiresAction == nil, raw.NotesQuality == nil:
		return Output{}, offSchema("a field is missing or null")
	case !slices.Contains(risks, *raw.BreakingRisk):
		return Output{}, offSchema("breaking_risk %q", clip(*raw.BreakingRisk))
	case !slices.Contains(quality, *raw.NotesQuality):
		return Output{}, offSchema("notes_quality %q", clip(*raw.NotesQuality))
	case math.IsNaN(*raw.Confidence) || *raw.Confidence < 0 || *raw.Confidence > 1:
		return Output{}, offSchema("confidence %v outside 0 to 1", *raw.Confidence)
	}
	changes, err := statements("breaking_changes", *raw.BreakingChanges)
	if err != nil {
		return Output{}, err
	}
	actions, err := statements("requires_action", *raw.RequiresAction)
	if err != nil {
		return Output{}, err
	}
	return Output{
		BreakingRisk: *raw.BreakingRisk, Confidence: *raw.Confidence,
		BreakingChanges: changes, RequiresAction: actions, NotesQuality: *raw.NotesQuality,
	}, nil
}

// statements checks and normalises one list of statements.
func statements(field string, in []string) ([]string, error) {
	if len(in) > MaxStatements {
		return nil, offSchema("%s has %d statements, more than %d", field, len(in), MaxStatements)
	}
	out := make([]string, 0, len(in))
	for i, s := range in {
		s = strings.Join(strings.Fields(s), " ")
		switch {
		case s == "":
			return nil, offSchema("%s[%d] is empty", field, i)
		case utf8.RuneCountInString(s) > MaxStatementRunes:
			return nil, offSchema("%s[%d] is longer than %d characters", field, i, MaxStatementRunes)
		case strings.ContainsFunc(s, unsafeRune):
			return nil, offSchema("%s[%d] holds a control or format character", field, i)
		}
		out = append(out, s)
	}
	return out, nil
}

// unsafeRune is a control, format (bidi overrides among them), private
// use or surrogate character, which no statement may hold.
func unsafeRune(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Co, unicode.Cs) }

func offSchema(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrOffSchema, fmt.Sprintf(format, args...))
}

// clip shortens a model-supplied value for an error message.
func clip(s string) string {
	const n = 32
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "..."
}

// schema is the output's JSON Schema, sent to providers that constrain
// output to one. Parse enforces what it cannot say (lengths, ranges).
var schema = func() map[string]any {
	typed := func(t string) map[string]any { return map[string]any{"type": t} }
	enum := func(vs []string) map[string]any {
		m := typed("string")
		m["enum"] = vs
		return m
	}
	list := func() map[string]any {
		m := typed("array")
		m["items"] = typed("string")
		return m
	}
	o := typed("object")
	o["additionalProperties"] = false
	o["required"] = []string{"breaking_risk", "confidence", "breaking_changes", "requires_action", "notes_quality"}
	o["properties"] = map[string]any{
		"breaking_risk":    enum(risks),
		"confidence":       typed("number"),
		"breaking_changes": list(),
		"requires_action":  list(),
		"notes_quality":    enum(quality),
	}
	return o
}()
