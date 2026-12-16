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

package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"

	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
)

// startTelemetry builds the process's meter provider, with the handler
// that serves it, and pipeline 1's tracer provider for service, set
// global (DESIGN-0014 § Pipeline 1). The role defers the stop it
// returns: it flushes the traces, then the meter provider.
func startTelemetry(
	ctx context.Context, cfg *config.Config, service string, log *slog.Logger, views ...sdkmetric.View,
) (*sdkmetric.MeterProvider, http.Handler, func(), error) {
	mp, handler, err := observability.NewMeterProvider(views...)
	if err != nil {
		return nil, nil, nil, err
	}
	stopMetrics := func() {
		if err := mp.Shutdown(context.WithoutCancel(ctx)); err != nil {
			log.Warn("meter provider shutdown", "error", err)
		}
	}
	if err := cfg.ReadTracingSecrets(); err != nil {
		stopMetrics()
		return nil, nil, nil, err
	}
	stopTracing, err := observability.StartTracing(ctx, cfg.Telemetry.Tracing.Observability(version), service, mp, log)
	if err != nil {
		stopMetrics()
		return nil, nil, nil, err
	}
	return mp, handler, func() {
		stopTracing()
		stopMetrics()
	}, nil
}

// startLangfuse builds pipeline 2's recorder while assessment.langfuse
// is on and the worker classifies (DESIGN-0014 § Pipeline 2); otherwise
// it is nil, which records nothing. The worker defers the stop, which
// runs once the worker has stopped and flushes the last calls.
func startLangfuse(ctx context.Context, cfg *config.Config, mp metric.MeterProvider, log *slog.Logger) (*langfuse.Recorder, func(), error) {
	l := &cfg.Assessment.Langfuse
	if !l.Enabled || !cfg.Capabilities().Assessment || !cfg.Assessment.Classifying() {
		return nil, func() {}, nil
	}
	rec, err := langfuse.New(ctx, &langfuse.Options{
		URL: l.URL, ProjectID: l.ProjectID, SecretKey: l.SecretKey.Reveal(),
		Environment: l.Environment, Release: version, CaptureContent: l.CaptureContent,
		MeterProvider: mp, Logger: log,
	})
	if err != nil {
		return nil, nil, err
	}
	log.Info("langfuse recorder on", "url", l.URL, "capture_content", l.CaptureContent)
	return rec, func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), langfuseFlushTimeout)
		defer cancel()
		if err := rec.Shutdown(sctx); err != nil {
			log.Warn("langfuse recorder shutdown", "error", err)
		}
	}, nil
}

// langfuseFlushTimeout bounds the last export at shutdown.
const langfuseFlushTimeout = 10 * time.Second

// withTracing is opts with, while tracing is on, the Temporal client's
// tracing interceptors on the global tracer provider startTelemetry set,
// asking the same sampler (DESIGN-0014 § One trace per unit of work).
func withTracing(cfg *config.Config, opts temporal.DialOptions) (temporal.DialOptions, error) {
	t := &cfg.Telemetry.Tracing
	if !t.Enabled {
		return opts, nil
	}
	sampler, err := observability.NewSampler(t.Sampler, t.SamplerArg)
	if err != nil {
		return opts, err
	}
	opts.Tracing = &temporal.Tracing{Provider: otel.GetTracerProvider(), Sampler: sampler}
	return opts, nil
}
