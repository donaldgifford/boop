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

import (
	"bytes"
	"fmt"
	"maps"
	"net/url"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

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

// Environment variables applied over the file (DESIGN-0014
// § Environment). The OTEL_* names are the specification's; LANGFUSE_*
// are the Langfuse SDKs'; BOOPD_LANGFUSE_* name what no SDK does.
const (
	EnvOTELSDKDisabled        = "OTEL_SDK_DISABLED"
	EnvOTELTracesExporter     = "OTEL_TRACES_EXPORTER"
	EnvOTLPEndpoint           = "OTEL_EXPORTER_OTLP_ENDPOINT"
	EnvOTLPTracesEndpoint     = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	EnvOTLPProtocol           = "OTEL_EXPORTER_OTLP_PROTOCOL"
	EnvOTLPTracesProtocol     = "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"
	EnvOTLPHeaders            = "OTEL_EXPORTER_OTLP_HEADERS"
	EnvOTLPTracesHeaders      = "OTEL_EXPORTER_OTLP_TRACES_HEADERS"
	EnvOTELTracesSampler      = "OTEL_TRACES_SAMPLER"
	EnvOTELTracesSamplerArg   = "OTEL_TRACES_SAMPLER_ARG"
	EnvOTELServiceName        = "OTEL_SERVICE_NAME"
	EnvOTELResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"
	EnvLangfuseBaseURL        = "LANGFUSE_BASE_URL"
	EnvLangfusePublicKey      = "LANGFUSE_PUBLIC_KEY"
	EnvLangfuseSecretKey      = "LANGFUSE_SECRET_KEY"
	EnvLangfuseEnabled        = "BOOPD_LANGFUSE_ENABLED"
	EnvLangfuseProjectID      = "BOOPD_LANGFUSE_PROJECT_ID"
	EnvLangfuseCapture        = "BOOPD_LANGFUSE_CAPTURE_CONTENT"
	EnvLangfuseEnvironment    = "BOOPD_LANGFUSE_ENVIRONMENT"

	exporterOTLP = "otlp"
	exporterNone = "none"
)

// applyTelemetryEnv applies the environment over the telemetry and
// Langfuse settings the file gave: an empty variable is unset, a
// signal-specific variable wins over the general one, and
// OTEL_SDK_DISABLED=true turns tracing off whatever else says.
func (b *builder) applyTelemetryEnv(cfg *Config, getenv func(string) string) {
	b.applyTracingEnv(&cfg.Telemetry.Tracing, getenv)

	l := &cfg.Assessment.Langfuse
	l.Enabled = b.envBool(getenv, EnvLangfuseEnabled, l.Enabled)
	setFirst(&l.URL, getenv, EnvLangfuseBaseURL)
	setFirst(&l.PublicKey, getenv, EnvLangfusePublicKey)
	setFirst(&l.ProjectID, getenv, EnvLangfuseProjectID)
	setFirst(&l.Environment, getenv, EnvLangfuseEnvironment)
	l.CaptureContent = b.envBool(getenv, EnvLangfuseCapture, l.CaptureContent)
	if v := strings.TrimSpace(getenv(EnvLangfuseSecretKey)); v != "" {
		l.SecretKey = Secret{value: []byte(v)}
	}
}

func (b *builder) applyTracingEnv(t *Tracing, getenv func(string) string) {
	switch v := strings.ToLower(strings.TrimSpace(getenv(EnvOTELTracesExporter))); v {
	case "":
	case exporterOTLP:
		t.Enabled = true
	case exporterNone:
		t.Enabled = false
	default:
		b.envErrorf(EnvOTELTracesExporter, "%s %q must be %q or %q.", EnvOTELTracesExporter, v, exporterOTLP, exporterNone)
	}
	if v := getenv(EnvOTLPTracesEndpoint); v != "" {
		t.Endpoint, t.SignalEndpoint = v, true
	} else if v := getenv(EnvOTLPEndpoint); v != "" {
		t.Endpoint, t.SignalEndpoint = v, false
	}
	setFirst(&t.Protocol, getenv, EnvOTLPTracesProtocol, EnvOTLPProtocol)
	if v := firstEnv(getenv, EnvOTLPTracesHeaders, EnvOTLPHeaders); v != "" {
		t.Headers = Secret{value: []byte(v)}
	}
	setFirst(&t.Sampler, getenv, EnvOTELTracesSampler)
	if v := getenv(EnvOTELTracesSamplerArg); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			b.envErrorf(EnvOTELTracesSamplerArg, "%s %q is not a number.", EnvOTELTracesSamplerArg, v)
		} else {
			t.SamplerArg = f
		}
	}
	setFirst(&t.ServiceName, getenv, EnvOTELServiceName)
	if v := getenv(EnvOTELResourceAttributes); v != "" {
		attrs, err := parseResourceAttributes(v)
		if err != nil {
			b.envErrorf(EnvOTELResourceAttributes, "%s: %v.", EnvOTELResourceAttributes, err)
		}
		if t.ResourceAttributes == nil && len(attrs) > 0 {
			t.ResourceAttributes = make(map[string]string, len(attrs))
		}
		maps.Copy(t.ResourceAttributes, attrs)
	}
	if b.envBool(getenv, EnvOTELSDKDisabled, false) {
		t.Enabled = false
	}
}

// envBool is name parsed as a boolean, def when it is unset.
func (b *builder) envBool(getenv func(string) string, name string, def bool) bool {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return def
	}
	p, err := strconv.ParseBool(v)
	if err != nil {
		b.envErrorf(name, "%s %q must be true or false.", name, v)
		return def
	}
	return p
}

// envErrorf records an error in an environment variable, which has no
// place in the file to point at.
func (b *builder) envErrorf(name, format string, args ...any) {
	b.diags = append(b.diags, &hcl.Diagnostic{
		Severity: hcl.DiagError,
		Summary:  "Invalid " + name,
		Detail:   fmt.Sprintf(format, args...),
	})
}

// firstEnv is the first of names that is set.
func firstEnv(getenv func(string) string, names ...string) string {
	for _, n := range names {
		if v := getenv(n); v != "" {
			return v
		}
	}
	return ""
}

// setFirst sets *dst to the first of names that is set, if any is.
func setFirst(dst *string, getenv func(string) string, names ...string) {
	if v := firstEnv(getenv, names...); v != "" {
		*dst = v
	}
}

// parseResourceAttributes parses OTEL_RESOURCE_ATTRIBUTES: comma
// separated key=value pairs, each value percent-encoded.
func parseResourceAttributes(s string) (map[string]string, error) {
	out := make(map[string]string)
	for pair := range strings.SplitSeq(s, ",") {
		if strings.TrimSpace(pair) == "" {
			continue
		}
		k, v, ok := strings.Cut(pair, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, fmt.Errorf("%q is not key=value", pair)
		}
		dv, err := url.PathUnescape(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("value of %q: %w", k, err)
		}
		out[k] = dv
	}
	return out, nil
}

// ReadTracingSecrets reads tracing.headers_secret_ref into
// Tracing.Headers, unless OTEL_EXPORTER_OTLP_HEADERS already set them.
// Every process that traces calls it once at start; with tracing off or
// no ref it does nothing.
func (c *Config) ReadTracingSecrets() error {
	t := &c.Telemetry.Tracing
	if !t.Enabled || t.HeadersSecretRef == nil || !t.Headers.IsZero() {
		return nil
	}
	v, err := readSecret(t.HeadersSecretRef.Path(c.SecretsDir))
	if err != nil {
		return fmt.Errorf("tracing headers: %w", err)
	}
	t.Headers = Secret{value: bytes.TrimSpace(v.value)}
	return nil
}

// ReadLangfuseSecret reads langfuse.secret_key_secret_ref into
// Langfuse.SecretKey, unless LANGFUSE_SECRET_KEY already set it. Only
// boopd-scan's worker calls it, beside ReadClassifierSecrets.
func (c *Config) ReadLangfuseSecret() error {
	l := &c.Assessment.Langfuse
	if !l.Enabled || l.SecretKeySecretRef == nil || !l.SecretKey.IsZero() {
		return nil
	}
	v, err := readSecret(l.SecretKeySecretRef.Path(c.SecretsDir))
	if err != nil {
		return fmt.Errorf("langfuse secret key: %w", err)
	}
	l.SecretKey = Secret{value: bytes.TrimSpace(v.value)}
	return nil
}
