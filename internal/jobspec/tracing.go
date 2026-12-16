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

package jobspec

import (
	"maps"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// OpenTelemetry's environment, as a Job's process reads it.
const (
	EnvOTLPEndpoint       = "OTEL_EXPORTER_OTLP_ENDPOINT"
	EnvOTLPTracesEndpoint = "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT"
	EnvOTLPProtocol       = "OTEL_EXPORTER_OTLP_PROTOCOL"
	EnvTracesSampler      = "OTEL_TRACES_SAMPLER"
	EnvServiceName        = "OTEL_SERVICE_NAME"
	EnvResourceAttributes = "OTEL_RESOURCE_ATTRIBUTES"
	EnvTraceParent        = "TRACEPARENT"
)

// The services a Job's spans carry: Renovate's, and boopd-scan's steps'.
const (
	RenovateServiceName = "renovate"
	ScanServiceName     = "boopd-scan"
)

// Tracing is the OTLP settings a Job's process traces with (DESIGN-0014
// § Renovate and scan Jobs). The activities set it only when Job
// tracing is on, their span is sampled and the endpoint needs no
// headers, so the pod holds no credential; nil traces nothing.
type Tracing struct {
	// Endpoint is the OTLP endpoint; SignalEndpoint says it already
	// names the traces path, so it goes in the traces variable.
	Endpoint       string
	SignalEndpoint bool
	// Protocol is http/protobuf or grpc, always set: Renovate's own
	// default is http/json.
	Protocol string
	// ResourceAttributes join the Job's spans to its run: boop.run_id,
	// boop.repo_id and boop.workflow_id.
	ResourceAttributes map[string]string
	// TraceParent is the activity span's W3C traceparent, the parent a
	// boopd-scan step starts its span under; empty sets none.
	TraceParent string
}

// Env is t's environment for a process named service, every span
// sampled: the activity already decided. nil gives none.
func (t *Tracing) Env(service string) []corev1.EnvVar {
	if t == nil {
		return nil
	}
	endpoint := EnvOTLPEndpoint
	if t.SignalEndpoint {
		endpoint = EnvOTLPTracesEndpoint
	}
	out := []corev1.EnvVar{
		{Name: endpoint, Value: t.Endpoint},
		{Name: EnvOTLPProtocol, Value: t.Protocol},
		{Name: EnvTracesSampler, Value: "always_on"},
		{Name: EnvServiceName, Value: service},
	}
	if len(t.ResourceAttributes) > 0 {
		out = append(out, corev1.EnvVar{Name: EnvResourceAttributes, Value: ResourceAttributes(t.ResourceAttributes)})
	}
	if t.TraceParent != "" {
		out = append(out, corev1.EnvVar{Name: EnvTraceParent, Value: t.TraceParent})
	}
	return out
}

// ResourceAttributes renders attrs as OTEL_RESOURCE_ATTRIBUTES: key=value
// pairs, sorted by key, comma separated, each value percent-encoded
// outside the characters a value may hold bare.
func ResourceAttributes(attrs map[string]string) string {
	pairs := make([]string, 0, len(attrs))
	for _, k := range slices.Sorted(maps.Keys(attrs)) {
		pairs = append(pairs, k+"="+encodeAttr(attrs[k]))
	}
	return strings.Join(pairs, ",")
}

func encodeAttr(v string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(v) {
		c := v[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~/:@", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&0xf])
	}
	return b.String()
}
