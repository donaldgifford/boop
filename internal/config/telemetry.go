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
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2"

	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/observability"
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

var (
	protocols = []string{ProtocolHTTPProtobuf, ProtocolGRPC}
	samplers  = []string{
		SamplerAlwaysOn, SamplerAlwaysOff, SamplerTraceIDRatio,
		SamplerParentBasedAlwaysOn, SamplerParentBasedAlwaysOff, SamplerParentBasedTraceIDRatio,
	}
)

// validateTelemetry checks the resolved tracing and Langfuse settings.
// A value from the environment has no place in the file, so its error
// points at the block, or at nothing when the file has none.
func (b *builder) validateTelemetry(cfg *Config, raw *fileSchema) {
	var tr tracingBlock
	if raw.Telemetry != nil && raw.Telemetry.Tracing != nil {
		tr = *raw.Telemetry.Tracing
	}
	if tr.HeadersSecretRef != nil {
		b.validateSecretRef(tr.HeadersSecretRef, "telemetry.tracing.headers_secret_ref")
	}
	if t := &cfg.Telemetry.Tracing; t.Enabled {
		b.validateTracing(t, &tr)
	}
	var lf langfuseBlock
	if raw.Assessment != nil && raw.Assessment.Langfuse != nil {
		lf = *raw.Assessment.Langfuse
	}
	if lf.SecretKeySecretRef != nil {
		b.validateSecretRef(lf.SecretKeySecretRef, "assessment.langfuse.secret_key_secret_ref")
	}
	if cfg.Assessment.Langfuse.Enabled {
		b.validateLangfuse(&cfg.Assessment, &lf)
	}
}

func (b *builder) validateTracing(t *Tracing, in *tracingBlock) {
	if t.Endpoint == "" {
		b.errorAt(in.DefRange, "No tracing endpoint", "telemetry.tracing needs an endpoint (or %s) when it is enabled.", EnvOTLPEndpoint)
	} else if u, err := url.Parse(t.Endpoint); err != nil || u.Host == "" || (u.Scheme != schemeHTTP && u.Scheme != schemeHTTPS) ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		b.errorAt(rangeOr(in.EndpointRange, in.DefRange), "Invalid tracing endpoint",
			"telemetry.tracing endpoint %q must be an absolute http or https URL without credentials, a query or a fragment.", t.Endpoint)
	}
	if !slices.Contains(protocols, t.Protocol) {
		b.errorAt(rangeOr(in.ProtocolRange, in.DefRange), "Invalid tracing protocol",
			"telemetry.tracing protocol %q must be %q or %q.", t.Protocol, ProtocolHTTPProtobuf, ProtocolGRPC)
	}
	if !slices.Contains(samplers, t.Sampler) {
		b.errorAt(rangeOr(in.SamplerRange, in.DefRange), "Invalid tracing sampler",
			"telemetry.tracing sampler %q must be one of %s.", t.Sampler, strings.Join(samplers, ", "))
	}
	if math.IsNaN(t.SamplerArg) || t.SamplerArg < 0 || t.SamplerArg > 1 {
		b.errorAt(rangeOr(in.SamplerArgRange, in.DefRange), "Invalid tracing sampler_arg",
			"telemetry.tracing sampler_arg %v must be between 0 and 1.", t.SamplerArg)
	}
}

func (b *builder) validateLangfuse(a *Assessment, in *langfuseBlock) {
	l := &a.Langfuse
	if !a.Enabled || len(a.Classifiers) == 0 {
		b.errorAt(in.DefRange, "Langfuse without classifiers",
			"assessment.langfuse records classifier calls; it needs assessment { enabled = true } and a classifier.")
	}
	if l.URL == "" {
		b.errorAt(in.DefRange, "No Langfuse url", "assessment.langfuse needs a url (or %s).", EnvLangfuseBaseURL)
	} else {
		inCluster := false
		if u, err := url.Parse(l.URL); err == nil {
			inCluster = clusterHost(u.Hostname())
		}
		b.validateEndpoint("assessment.langfuse", l.URL, inCluster, in.URLRange, nil, in.DefRange)
	}
	if l.ProjectID == "" {
		b.errorAt(in.DefRange, "No Langfuse project", "assessment.langfuse needs a project_id (or %s).", EnvLangfuseProjectID)
	}
	if l.SecretKeySecretRef == nil && l.SecretKey.IsZero() {
		b.errorAt(in.DefRange, "No Langfuse secret key",
			"assessment.langfuse needs secret_key_secret_ref (or %s).", EnvLangfuseSecretKey)
	}
	if l.Scores && l.PublicKey == "" {
		b.errorAt(in.DefRange, "No Langfuse public key",
			"assessment.langfuse needs a public_key (or %s) for scores; set scores = false to go without.", EnvLangfusePublicKey)
	}
}

// clusterHost reports whether h is a Service in the cluster:
// <svc>.<ns>.svc, optionally followed by the cluster domain.
func clusterHost(h string) bool {
	labels := strings.Split(h, ".")
	return len(labels) >= 3 && labels[2] == "svc"
}

// errorAt is errorf at r, or with no subject when r is empty (a value
// from the environment, in a file without the block).
func (b *builder) errorAt(r hcl.Range, summary, format string, args ...any) {
	if r.Filename == "" {
		b.diags = append(b.diags, &hcl.Diagnostic{Severity: hcl.DiagError, Summary: summary, Detail: fmt.Sprintf(format, args...)})
		return
	}
	b.errorf(r, summary, format, args...)
}

// Observability is t for observability.NewTracerProvider, with the
// build's version.
func (t *Tracing) Observability(version string) *observability.TracingConfig {
	return &observability.TracingConfig{
		Enabled:            t.Enabled,
		Endpoint:           t.Endpoint,
		SignalEndpoint:     t.SignalEndpoint,
		Protocol:           t.Protocol,
		Sampler:            t.Sampler,
		SamplerArg:         t.SamplerArg,
		ServiceName:        t.ServiceName,
		Version:            version,
		ResourceAttributes: maps.Clone(t.ResourceAttributes),
		Headers:            t.Headers.Reveal(),
	}
}

// TracingFromEnv is a Job step's tracing, read from the environment
// alone: a step has no boopd.hcl, only the variables jobspec set
// (IMPL-0009 4.5). It is on when an OTLP endpoint is set, unless
// OTEL_TRACES_EXPORTER=none or OTEL_SDK_DISABLED says otherwise.
func TracingFromEnv(getenv func(string) string) (Tracing, error) {
	t := buildTelemetry(nil).Tracing
	t.Enabled = firstEnv(getenv, EnvOTLPTracesEndpoint, EnvOTLPEndpoint) != ""
	var b builder
	b.applyTracingEnv(&t, getenv)
	if b.diags.HasErrors() {
		return Tracing{}, b.diags
	}
	return t, nil
}

// JobTracing is the OTLP settings for a Job whose activity span is
// sampled, or nil: tracing off, jobs off, the activity unsampled, or
// headers set, since a Job pod holds no credential but its repository
// token (DESIGN-0014 OQ14). attrs join the Job's spans to its run;
// traceParent, for boopd-scan's steps, is the activity span's.
func (c *Config) JobTracing(sampled bool, attrs map[string]string, traceParent string) *jobspec.Tracing {
	t := &c.Telemetry.Tracing
	if !t.Enabled || !t.Jobs || !sampled || t.HeadersSecretRef != nil || !t.Headers.IsZero() {
		return nil
	}
	return &jobspec.Tracing{
		Endpoint:           t.Endpoint,
		SignalEndpoint:     t.SignalEndpoint,
		Protocol:           t.Protocol,
		ResourceAttributes: attrs,
		TraceParent:        traceParent,
	}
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
