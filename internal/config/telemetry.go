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

package config

import "maps"

// Tracing protocols and samplers (DESIGN-0014 § boopd.hcl).
const (
	ProtocolHTTPProtobuf = "http/protobuf"
	ProtocolGRPC         = "grpc"

	SamplerAlwaysOn                = "always_on"
	SamplerAlwaysOff               = "always_off"
	SamplerTraceIDRatio            = "traceidratio"
	SamplerParentBasedAlwaysOn     = "parentbased_always_on"
	SamplerParentBasedAlwaysOff    = "parentbased_always_off"
	SamplerParentBasedTraceIDRatio = "parentbased_traceidratio"
)

// Tracing defaults.
const (
	DefaultTracingProtocol   = ProtocolHTTPProtobuf
	DefaultTracingSampler    = SamplerParentBasedTraceIDRatio
	DefaultTracingSamplerArg = 0.1
)

// Telemetry is the telemetry block, after the environment is applied
// over it (DESIGN-0014 § Settings and precedence).
type Telemetry struct {
	Tracing Tracing
}

// Tracing is pipeline 1: OpenTelemetry traces from every process to an
// OTLP endpoint. Off by default.
type Tracing struct {
	Enabled bool
	// Endpoint is the OTLP endpoint. A base endpoint has the signal's
	// path (/v1/traces) appended for http/protobuf; one from
	// OTEL_EXPORTER_OTLP_TRACES_ENDPOINT is used as it is, and
	// SignalEndpoint says so.
	Endpoint       string
	SignalEndpoint bool
	// Protocol is http/protobuf or grpc.
	Protocol string
	// Sampler is one of the specification's sampler names, SamplerArg
	// its ratio where it takes one.
	Sampler    string
	SamplerArg float64
	// ServiceName overrides the process's own name; empty keeps it.
	ServiceName string
	// ResourceAttributes are added to every process's resource.
	ResourceAttributes map[string]string
	// Jobs traces Renovate and scan Jobs whose activity is sampled.
	Jobs bool
	// HeadersSecretRef names a file of OTLP headers (key=value pairs,
	// comma separated); Headers holds them once read, or from
	// OTEL_EXPORTER_OTLP_HEADERS.
	HeadersSecretRef *SecretRef
	Headers          Secret
}

// Langfuse is assessment.langfuse, pipeline 2: every classifier call
// recorded in a Langfuse project. Off by default.
type Langfuse struct {
	Enabled   bool
	URL       string
	ProjectID string
	PublicKey string
	// SecretKeySecretRef names the project's secret key; SecretKey holds
	// it once read, or from LANGFUSE_SECRET_KEY.
	SecretKeySecretRef *SecretRef
	SecretKey          Secret
	// CaptureContent records each call's request and response.
	CaptureContent bool
	Environment    string
	// Scores pushes pull request outcomes as scores.
	Scores bool
}

func buildTelemetry(in *telemetryBlock) Telemetry {
	var tr *tracingBlock
	if in != nil {
		tr = in.Tracing
	}
	if tr == nil {
		tr = &tracingBlock{}
	}
	return Telemetry{Tracing: Tracing{
		Enabled:            derefOr(tr.Enabled, false),
		Endpoint:           derefOr(tr.Endpoint, ""),
		Protocol:           derefOr(tr.Protocol, DefaultTracingProtocol),
		Sampler:            derefOr(tr.Sampler, DefaultTracingSampler),
		SamplerArg:         derefOr(tr.SamplerArg, DefaultTracingSamplerArg),
		ResourceAttributes: maps.Clone(tr.ResourceAttributes),
		Jobs:               derefOr(tr.Jobs, true),
		HeadersSecretRef:   secretRef(tr.HeadersSecretRef),
	}}
}

func buildLangfuse(in *langfuseBlock) Langfuse {
	if in == nil {
		in = &langfuseBlock{}
	}
	return Langfuse{
		Enabled:            derefOr(in.Enabled, false),
		URL:                derefOr(in.URL, ""),
		ProjectID:          derefOr(in.ProjectID, ""),
		PublicKey:          derefOr(in.PublicKey, ""),
		SecretKeySecretRef: secretRef(in.SecretKeySecretRef),
		CaptureContent:     derefOr(in.CaptureContent, true),
		Environment:        derefOr(in.Environment, ""),
		Scores:             derefOr(in.Scores, true),
	}
}
