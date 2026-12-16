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

package langfuse

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/classify"
)

// The statuses a call is recorded with, as assessrun records them.
const (
	StatusClassified  = "classified"
	StatusFailed      = "failed"
	StatusUnavailable = "unavailable"
)

// Langfuse observation levels.
const (
	levelDefault = "DEFAULT"
	levelWarning = "WARNING"
	levelError   = "ERROR"
)

// Call is one classifier call as ClassifyUpdate's ask knows it.
type Call struct {
	Key Key
	// Package is the package's purl without a version, the session.
	Package  string
	Provider string
	// Shadow is a shadow classifier's call; otherwise it is shown.
	Shadow     bool
	UpdateType string
	Public     bool
	// Status is StatusClassified, StatusFailed (off schema) or
	// StatusUnavailable (no endpoint answered); Err is the call's error.
	Status string
	Err    error
	Output classify.Output
	Usage  *classify.Usage
	// CostMicros is the call's cost in micro-dollars (Set.Cost), the
	// figure the spend cap adds.
	CostMicros int64
	Start, End time.Time
}

// Record exports c as a trace rooted at one generation, under its key's
// trace ID (DESIGN-0014 § What a Langfuse trace holds). When ctx holds a
// sampled pipeline 1 span, the generation links to it and names its
// trace ID. A call that made no request, ErrNoEndpoint, is not recorded
// by the caller.
func (r *Recorder) Record(ctx context.Context, c *Call) {
	if r == nil {
		return
	}
	attrs := r.attributes(c)
	opts := []trace.SpanStartOption{trace.WithNewRoot(), trace.WithSpanKind(trace.SpanKindClient), trace.WithTimestamp(c.Start)}
	if p := trace.SpanContextFromContext(ctx); p.IsValid() && p.IsSampled() {
		opts = append(opts, trace.WithLinks(trace.Link{SpanContext: p}))
		attrs = append(attrs, metadata("boopd_trace_id", p.TraceID().String()))
	}
	_, span := r.tracer.Start(withKey(ctx, &c.Key), "classify", append(opts, trace.WithAttributes(attrs...))...)
	span.End(trace.WithTimestamp(c.End))
}

// attributes are c's Langfuse attributes, without content.
func (r *Recorder) attributes(c *Call) []attribute.KeyValue {
	u := c.Usage
	if u == nil {
		u = &classify.Usage{}
	}
	role := "shown"
	if c.Shadow {
		role = "shadow"
	}
	tags := make([]string, 0, 4)
	for _, t := range []string{c.Key.Classifier, c.Provider, role, c.Key.Version} {
		if t != "" {
			tags = append(tags, t)
		}
	}
	level, message := levelDefault, ""
	switch c.Status {
	case StatusFailed:
		level = levelError
	case StatusUnavailable:
		level = levelWarning
	}
	if c.Err != nil {
		message = c.Err.Error()
	}
	attrs := []attribute.KeyValue{
		attribute.String("langfuse.trace.name", "classify"),
		attribute.String("langfuse.observation.type", "generation"),
		attribute.String("langfuse.session.id", c.Package),
		attribute.StringSlice("langfuse.trace.tags", tags),
		attribute.String("langfuse.observation.model.name", u.Model),
		attribute.String("langfuse.observation.usage_details", mustJSON(map[string]int{"input": u.InputTokens, "output": u.OutputTokens})),
		attribute.String("langfuse.observation.cost_details", mustJSON(map[string]float64{"total": float64(c.CostMicros) / 1e6})),
		attribute.String("langfuse.observation.level", level),
		metadata("classifier", c.Key.Classifier),
		metadata("endpoint", u.Endpoint),
		metadata("version", c.Key.Version),
		metadata("purl_from", c.Key.PurlFrom),
		metadata("purl_to", c.Key.PurlTo),
		metadata("update_type", c.UpdateType),
		metadata("public", strconv.FormatBool(c.Public)),
		metadata("status", c.Status),
		metadata("input_sha256", u.InputSHA256),
	}
	if message != "" {
		attrs = append(attrs, attribute.String("langfuse.observation.status_message", message))
	}
	if r.env != "" {
		attrs = append(attrs, attribute.String("langfuse.environment", r.env))
	}
	if r.release != "" {
		attrs = append(attrs, attribute.String("langfuse.release", r.release))
	}
	if c.Status == StatusClassified {
		attrs = append(attrs,
			metadata("breaking_risk", c.Output.BreakingRisk),
			metadata("confidence", strconv.FormatFloat(c.Output.Confidence, 'f', -1, 64)),
			metadata("notes_quality", c.Output.NotesQuality),
		)
	}
	if len(u.Skipped) > 0 {
		attrs = append(attrs, metadata("skipped_endpoints", mustJSON(u.Skipped)))
	}
	if r.capture {
		attrs = append(attrs, content(c, u)...)
	}
	return attrs
}

// content is c's input and output (DESIGN-0014 § Content capture): the
// request body the endpoint was sent, which holds the prompt or the
// System One state and questions, and its raw answer with the
// classification decided from it. Only a call that was made is
// recorded, so nothing here went further than the classifier did.
func content(c *Call, u *classify.Usage) []attribute.KeyValue {
	var attrs []attribute.KeyValue
	if len(u.Request) > 0 {
		attrs = append(attrs, attribute.String("langfuse.observation.input", string(u.Request)))
	}
	out := struct {
		Response       any              `json:"response,omitempty"`
		Classification *classify.Output `json:"classification,omitempty"`
	}{}
	switch {
	case json.Valid(u.Response):
		out.Response = json.RawMessage(u.Response)
	case len(u.Response) > 0:
		out.Response = string(u.Response)
	}
	if c.Status == StatusClassified {
		out.Classification = &c.Output
	}
	if out.Response != nil || out.Classification != nil {
		attrs = append(attrs, attribute.String("langfuse.observation.output", mustJSON(&out)))
	}
	return attrs
}

func metadata(k, v string) attribute.KeyValue {
	return attribute.String("langfuse.trace.metadata."+k, v)
}

// mustJSON is v as JSON; v is one of the plain types above, which always
// marshal (a response is held as a json.RawMessage only once valid).
func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}
