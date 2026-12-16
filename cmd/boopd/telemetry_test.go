package main

import (
	"testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/temporal"
)

// With tracing off the Temporal client gets no interceptors; on, the
// tracing ones with the configured sampler, and the role's own options
// kept.
func TestWithTracing(t *testing.T) {
	t.Parallel()
	off := &config.Config{}
	opts, err := withTracing(off, temporal.DialOptions{Lazy: true})
	if err != nil || opts.Tracing != nil || !opts.Lazy {
		t.Errorf("withTracing(off) = %+v, %v; want no tracing, Lazy kept", opts, err)
	}
	on := &config.Config{Telemetry: config.Telemetry{Tracing: config.Tracing{
		Enabled: true, Sampler: config.SamplerTraceIDRatio, SamplerArg: 0.5,
	}}}
	opts, err = withTracing(on, temporal.DialOptions{Lazy: true})
	if err != nil || opts.Tracing == nil || opts.Tracing.Sampler == nil || opts.Tracing.Provider == nil || !opts.Lazy {
		t.Errorf("withTracing(on) = %+v, %v; want tracing with a sampler, Lazy kept", opts, err)
	}
	if _, err := withTracing(&config.Config{Telemetry: config.Telemetry{Tracing: config.Tracing{
		Enabled: true, Sampler: "nope",
	}}}, temporal.DialOptions{}); err == nil {
		t.Error("withTracing(unknown sampler) = nil error")
	}
}
