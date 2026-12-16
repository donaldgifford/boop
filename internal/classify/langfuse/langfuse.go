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

// Package langfuse records classifier calls in Langfuse, pipeline 2 of
// DESIGN-0014. A Recorder has a tracer provider of its own, separate
// from pipeline 1's: always on, with one OTLP/HTTP exporter to the
// project's /api/public/otel/v1/traces, and a trace ID derived from the
// classification's key, so the outcome can be scored on the same trace
// later without storing anything. Only boopd-scan links it.
package langfuse

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/observability"
)

// tracesPath is Langfuse's OTLP traces endpoint under its base URL.
const tracesPath = "/api/public/otel/v1/traces"

// The headers Langfuse wants on every export (DESIGN-0014 § What
// Langfuse accepts). Without the ingestion version, v4 can take ten
// minutes to show a trace.
const (
	HeaderProjectID        = "langfuse-project-id"
	HeaderIngestionVersion = "x-langfuse-ingestion-version"
	ingestionVersion       = "4"
)

// scopeName is the instrumentation scope of the recorder's spans.
const scopeName = "github.com/donaldgifford/boop/internal/classify/langfuse"

// Options are a Recorder's settings, from assessment.langfuse.
type Options struct {
	// URL is the Langfuse base URL.
	URL       string
	ProjectID string
	// SecretKey is the project's secret key, sent as the Bearer token.
	SecretKey string
	// Environment and Release are langfuse.environment and
	// langfuse.release on every trace.
	Environment string
	Release     string
	// CaptureContent records each call's request and response.
	CaptureContent bool
	// MeterProvider counts exported, failed and dropped spans under
	// pipeline="langfuse"; Logger logs a failing export. Either may be
	// nil.
	MeterProvider metric.MeterProvider
	Logger        *slog.Logger
	// Exporter replaces the OTLP exporter, in tests.
	Exporter sdktrace.SpanExporter
}

// Recorder records classifier calls. A nil *Recorder records nothing.
type Recorder struct {
	tp      *sdktrace.TracerProvider
	tracer  trace.Tracer
	capture bool
	env     string
	release string
}

// New builds a Recorder from o.
func New(ctx context.Context, o *Options) (*Recorder, error) {
	exp := o.Exporter
	if exp == nil {
		var err error
		if exp, err = newExporter(ctx, o); err != nil {
			return nil, err
		}
	}
	res := resource.NewSchemaless(
		attribute.String("service.name", "boopd-scan"),
		attribute.String("service.version", o.Release),
	)
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.AlwaysSample()),
		sdktrace.WithIDGenerator(keyIDs{}),
		sdktrace.WithResource(res),
		sdktrace.WithSpanProcessor(observability.NewBatchProcessor(exp, observability.PipelineLangfuse, o.MeterProvider, o.Logger)),
	)
	return &Recorder{
		tp:      tp,
		tracer:  tp.Tracer(scopeName),
		capture: o.CaptureContent,
		env:     o.Environment,
		release: o.Release,
	}, nil
}

// newExporter is the OTLP/HTTP exporter to o's project.
func newExporter(ctx context.Context, o *Options) (sdktrace.SpanExporter, error) {
	if o.URL == "" || o.ProjectID == "" || o.SecretKey == "" {
		return nil, errors.New("langfuse: url, project ID and secret key are required")
	}
	exp, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(strings.TrimRight(o.URL, "/")+tracesPath),
		otlptracehttp.WithHeaders(map[string]string{
			"Authorization":        "Bearer " + o.SecretKey,
			HeaderProjectID:        o.ProjectID,
			HeaderIngestionVersion: ingestionVersion,
		}),
		otlptracehttp.WithTimeout(observability.SpanExportTimeout),
	)
	if err != nil {
		return nil, fmt.Errorf("langfuse: otlp http exporter: %w", err)
	}
	return exp, nil
}

// Shutdown flushes the recorded calls and stops the exporter.
func (r *Recorder) Shutdown(ctx context.Context) error {
	if r == nil {
		return nil
	}
	return r.tp.Shutdown(ctx)
}

// Key is a classification's key: the update and the classifier and the
// version it asks under. A classification is asked once per key.
type Key struct {
	PurlFrom, PurlTo    string
	Classifier, Version string
}

// TraceID is k's Langfuse trace ID: the first 16 bytes of SHA-256 over
// the key (DESIGN-0014 § Outcomes as scores).
func TraceID(k *Key) trace.TraceID {
	h := sha256.New()
	for _, s := range []string{k.PurlFrom, k.PurlTo, k.Classifier, k.Version} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	var id trace.TraceID
	copy(id[:], h.Sum(nil))
	return id
}

type keyContext struct{}

// withKey carries k to the ID generator.
func withKey(ctx context.Context, k *Key) context.Context {
	return context.WithValue(ctx, keyContext{}, TraceID(k))
}

// keyIDs takes a root span's trace ID from the key on the context, and
// draws span IDs at random.
type keyIDs struct{}

var _ sdktrace.IDGenerator = keyIDs{}

func (keyIDs) NewIDs(ctx context.Context) (trace.TraceID, trace.SpanID) {
	id, ok := ctx.Value(keyContext{}).(trace.TraceID)
	if !ok {
		_, _ = rand.Read(id[:]) // crypto/rand.Read does not fail
	}
	return id, newSpanID()
}

func (keyIDs) NewSpanID(context.Context, trace.TraceID) trace.SpanID { return newSpanID() }

func newSpanID() trace.SpanID {
	var id trace.SpanID
	_, _ = rand.Read(id[:]) // crypto/rand.Read does not fail
	return id
}
