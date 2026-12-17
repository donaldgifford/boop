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
	"io"
	"log/slog"
	"strconv"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/observability"
)

// step is a Job step's role: it runs under ctx, which carries the
// step's span when the Job is traced.
type step func(ctx context.Context, args []string, stdout, stderr io.Writer) int

// runStep runs s as the step named name, traced when the Job's
// environment says so (IMPL-0009 4.5).
func runStep(name string, s step, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	ctx, end := startStep(context.Background(), name, getenv)
	code := s(ctx, args, stdout, stderr)
	end(code)
	return code
}

// startStep starts the step's span as a child of TRACEPARENT, the
// activity span the Job's builder handed down, on a tracer provider
// built from the environment jobspec set: a step has no boopd.hcl.
// end records the exit code and flushes the span before the process
// exits. Untraced, or with the environment unreadable, it does nothing:
// tracing never fails a step.
func startStep(ctx context.Context, name string, getenv func(string) string) (context.Context, func(code int)) {
	log := slog.Default()
	t, err := config.TracingFromEnv(getenv)
	if err != nil {
		log.WarnContext(ctx, "step tracing off", "error", err)
		return ctx, func(int) {}
	}
	if !t.Enabled {
		return ctx, func(int) {}
	}
	stop, err := observability.StartTracing(ctx, t.Observability(version), jobspec.ScanServiceName,
		noopmetric.NewMeterProvider(), log)
	if err != nil {
		log.WarnContext(ctx, "step tracing off", "error", err)
		return ctx, func(int) {}
	}
	parent := propagation.TraceContext{}.Extract(ctx, propagation.MapCarrier{
		"traceparent": getenv(jobspec.EnvTraceParent),
	})
	ctx, span := otel.Tracer("boopd-scan").Start(parent, "boopd-scan "+name, trace.WithSpanKind(trace.SpanKindInternal))
	return ctx, func(code int) {
		span.SetAttributes(attribute.Int("boop.step.exit_code", code))
		if code != exitOK {
			span.SetStatus(codes.Error, "exit "+strconv.Itoa(code))
		}
		span.End()
		stop()
	}
}
