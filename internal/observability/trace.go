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

package observability

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Export bounds shared by every span exporter (DESIGN-0014 § Failure
// isolation): a full queue drops spans rather than block the caller.
const (
	SpanQueueSize     = 2048
	SpanExportTimeout = 10 * time.Second
)

// Protocols and samplers, as config names them.
const (
	protocolGRPC = "grpc"

	samplerAlwaysOn                = "always_on"
	samplerAlwaysOff               = "always_off"
	samplerTraceIDRatio            = "traceidratio"
	samplerParentBasedAlwaysOn     = "parentbased_always_on"
	samplerParentBasedAlwaysOff    = "parentbased_always_off"
	samplerParentBasedTraceIDRatio = "parentbased_traceidratio"
)

// TracingConfig is pipeline 1's resolved settings (config.Tracing,
// after the environment): the commands map one into the other, so this
// package does not import config.
type TracingConfig struct {
	Enabled bool
	// Endpoint is the OTLP endpoint; SignalEndpoint says it already
	// names the traces path, so nothing is appended.
	Endpoint       string
	SignalEndpoint bool
	// Protocol is http/protobuf or grpc.
	Protocol   string
	Sampler    string
	SamplerArg float64
	// ServiceName overrides the process's own name when set.
	ServiceName string
	// Version is the build's version, service.version.
	Version            string
	ResourceAttributes map[string]string
	// Headers are sent with every export: comma separated key=value
	// pairs, values percent-encoded, as OTEL_EXPORTER_OTLP_HEADERS.
	Headers string
}

// Shutdown flushes and stops a tracer provider.
type Shutdown func(context.Context) error

// TraceOption tunes NewTracerProvider.
type TraceOption func(*traceOptions)

type traceOptions struct {
	mp  metric.MeterProvider
	log *slog.Logger
}

// WithTraceMetrics counts the pipeline's spans on mp's boopd meter.
func WithTraceMetrics(mp metric.MeterProvider) TraceOption {
	return func(o *traceOptions) { o.mp = mp }
}

// WithTraceLogger logs failed exports, at most once a minute.
func WithTraceLogger(log *slog.Logger) TraceOption {
	return func(o *traceOptions) { o.log = log }
}

// NewTracerProvider returns pipeline 1's tracer provider for the process
// named service, and its shutdown. With tracing off it is OpenTelemetry's
// no-op provider: no exporter, no goroutine, nothing recorded. With it
// on, spans are batched to the OTLP endpoint, and the W3C trace-context
// and baggage propagators are set globally. The caller sets the provider
// global and calls shutdown after the process stops.
func NewTracerProvider(ctx context.Context, cfg *TracingConfig, service string, opts ...TraceOption) (trace.TracerProvider, Shutdown, error) {
	if !cfg.Enabled {
		return noop.NewTracerProvider(), func(context.Context) error { return nil }, nil
	}
	exp, err := newSpanExporter(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	sampler, err := NewSampler(cfg.Sampler, cfg.SamplerArg)
	if err != nil {
		return nil, nil, err
	}
	res, err := newResource(cfg, service)
	if err != nil {
		return nil, nil, err
	}
	var o traceOptions
	for _, opt := range opts {
		opt(&o)
	}
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSpanProcessor(NewBatchProcessor(exp, PipelineTracing, o.mp, o.log)),
		sdktrace.WithSampler(sampler),
		sdktrace.WithResource(res),
		sdktrace.WithIDGenerator(IDGenerator()),
	)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	return tp, tp.Shutdown, nil
}

// StartTracing builds the process's tracer provider, sets it global,
// and returns a stop that flushes it within SpanExportTimeout, for a
// role to defer once it has stopped. With tracing off the global
// provider stays the no-op one.
func StartTracing(ctx context.Context, cfg *TracingConfig, service string, mp metric.MeterProvider, log *slog.Logger) (func(), error) {
	tp, shutdown, err := NewTracerProvider(ctx, cfg, service, WithTraceMetrics(mp), WithTraceLogger(log))
	if err != nil {
		return nil, err
	}
	otel.SetTracerProvider(tp)
	return func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), SpanExportTimeout)
		defer cancel()
		if err := shutdown(sctx); err != nil {
			log.Warn("tracer provider shutdown", "error", err)
		}
	}, nil
}

// newSpanExporter builds the OTLP exporter for cfg's protocol, with
// every option explicit so the SDK's own reading of OTEL_* (already
// resolved by config) cannot override it.
func newSpanExporter(ctx context.Context, cfg *TracingConfig) (sdktrace.SpanExporter, error) {
	headers, err := ParseHeaders(cfg.Headers)
	if err != nil {
		return nil, fmt.Errorf("observability: tracing headers: %w", err)
	}
	if cfg.Protocol == protocolGRPC {
		exp, err := otlptracegrpc.New(ctx,
			otlptracegrpc.WithEndpointURL(cfg.Endpoint),
			otlptracegrpc.WithHeaders(headers),
			otlptracegrpc.WithTimeout(SpanExportTimeout),
		)
		if err != nil {
			return nil, fmt.Errorf("observability: otlp grpc exporter: %w", err)
		}
		return exp, nil
	}
	endpoint := cfg.Endpoint
	if !cfg.SignalEndpoint {
		endpoint = strings.TrimRight(endpoint, "/") + "/v1/traces"
	}
	exp, err := otlptracehttp.New(ctx,
		otlptracehttp.WithEndpointURL(endpoint),
		otlptracehttp.WithHeaders(headers),
		otlptracehttp.WithTimeout(SpanExportTimeout),
	)
	if err != nil {
		return nil, fmt.Errorf("observability: otlp http exporter: %w", err)
	}
	return exp, nil
}

// NewSampler maps a specification sampler name to its sampler. A
// workflow's unit of work asks it whether a computed trace ID is
// sampled, so the unit and the provider agree.
func NewSampler(name string, arg float64) (sdktrace.Sampler, error) {
	switch name {
	case samplerAlwaysOn:
		return sdktrace.AlwaysSample(), nil
	case samplerAlwaysOff:
		return sdktrace.NeverSample(), nil
	case samplerTraceIDRatio:
		return sdktrace.TraceIDRatioBased(arg), nil
	case samplerParentBasedAlwaysOn:
		return sdktrace.ParentBased(sdktrace.AlwaysSample()), nil
	case samplerParentBasedAlwaysOff:
		return sdktrace.ParentBased(sdktrace.NeverSample()), nil
	case samplerParentBasedTraceIDRatio, "":
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(arg)), nil
	}
	return nil, fmt.Errorf("observability: unknown sampler %q", name)
}

// newResource is the process's resource: service.name, service.version
// and the configured attributes over the SDK's defaults.
func newResource(cfg *TracingConfig, service string) (*resource.Resource, error) {
	if cfg.ServiceName != "" {
		service = cfg.ServiceName
	}
	attrs := make([]attribute.KeyValue, 0, len(cfg.ResourceAttributes)+2)
	for k, v := range cfg.ResourceAttributes {
		attrs = append(attrs, attribute.String(k, v))
	}
	attrs = append(attrs, attribute.String("service.name", service))
	if cfg.Version != "" {
		attrs = append(attrs, attribute.String("service.version", cfg.Version))
	}
	res, err := resource.Merge(resource.Default(), resource.NewSchemaless(attrs...))
	if err != nil {
		return nil, fmt.Errorf("observability: resource: %w", err)
	}
	return res, nil
}

// ParseHeaders parses OTLP headers: comma separated key=value pairs,
// values percent-encoded. Empty is no headers.
func ParseHeaders(s string) (map[string]string, error) {
	out := make(map[string]string)
	for pair := range strings.SplitSeq(s, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("a header is not key=value")
		}
		dv, err := url.PathUnescape(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("header %q: %w", k, err)
		}
		out[k] = dv
	}
	return out, nil
}
