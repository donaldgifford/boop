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

package config_test

import (
	"maps"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

// base is the smallest valid file.
const base = minimalApp + storeApp

const tracingOn = `telemetry {
  tracing {
    enabled  = true
    endpoint = "http://alloy.alloy.svc:4318"
  }
}
`

const langfuseOn = `  langfuse {
    enabled    = true
    url        = "https://langfuse.example"
    project_id = "proj"
    public_key = "pk-lf-file"
    secret_key_secret_ref {
      name = "boopd-langfuse"
      key  = "secret-key"
    }
  }
`

// withLangfuse puts block inside the classifiers fixture's assessment.
func withLangfuse(block string) string {
	return minimalApp + securedStore + scanning + storeApp + strings.TrimSuffix(classifiers, "}\n") + block + "}\n"
}

// parseEnv parses src with env as the whole environment; diags is the
// diagnostics' text.
func parseEnv(t *testing.T, src string, env map[string]string) (cfg *config.Config, diags string) {
	t.Helper()
	cfg, d := config.Parse("telemetry.hcl", []byte(src), config.WithGetenv(func(k string) string { return env[k] }))
	var b strings.Builder
	_, _ = d.WriteTo(&b)
	return cfg, b.String()
}

func TestTelemetry_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, base)
	want := config.Tracing{
		Protocol:   config.ProtocolHTTPProtobuf,
		Sampler:    config.SamplerParentBasedTraceIDRatio,
		SamplerArg: 0.1,
		Jobs:       true,
	}
	if got := cfg.Telemetry.Tracing; !tracingEqual(&got, &want) {
		t.Errorf("tracing = %+v, want %+v", got, want)
	}
	if l := cfg.Assessment.Langfuse; l.Enabled || !l.CaptureContent || !l.Scores {
		t.Errorf("langfuse = %+v, want off, capturing content, with scores", l)
	}
}

// Environment over boopd.hcl over defaults (DESIGN-0014 § Settings and
// precedence).
func TestTelemetry_TracingPrecedence(t *testing.T) {
	t.Parallel()
	file := base + `telemetry {
  tracing {
    enabled             = true
    endpoint            = "http://file.alloy.svc:4318"
    protocol            = "grpc"
    sampler             = "always_on"
    sampler_arg         = 0.5
    resource_attributes = { "deployment.environment" = "file", "team" = "boop" }
    jobs                = false
  }
}
`
	tests := []struct {
		name string
		src  string
		env  map[string]string
		want config.Tracing
	}{
		{
			name: "file",
			src:  file,
			want: config.Tracing{
				Enabled: true, Endpoint: "http://file.alloy.svc:4318", Protocol: "grpc", Sampler: "always_on", SamplerArg: 0.5,
				ResourceAttributes: map[string]string{"deployment.environment": "file", "team": "boop"},
			},
		},
		{
			name: "environment",
			src:  base,
			env: map[string]string{
				"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "http://env:4318",
				"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc", "OTEL_TRACES_SAMPLER": "traceidratio", "OTEL_TRACES_SAMPLER_ARG": "0.25",
				"OTEL_SERVICE_NAME": "boopd-dev", "OTEL_RESOURCE_ATTRIBUTES": "deployment.environment=dev,note=a%20b",
				"OTEL_EXPORTER_OTLP_HEADERS": "authorization=Bearer x",
			},
			want: config.Tracing{
				Enabled: true, Endpoint: "http://env:4318", Protocol: "grpc", Sampler: "traceidratio", SamplerArg: 0.25,
				ServiceName: "boopd-dev", Jobs: true, Headers: config.NewSecret([]byte("authorization=Bearer x")),
				ResourceAttributes: map[string]string{"deployment.environment": "dev", "note": "a b"},
			},
		},
		{
			name: "both",
			src:  file,
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": "http://general:4318", "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "http://traces:4318/v1/traces",
				"OTEL_EXPORTER_OTLP_PROTOCOL": "grpc", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL": "http/protobuf",
				"OTEL_TRACES_SAMPLER_ARG": "1", "OTEL_RESOURCE_ATTRIBUTES": "deployment.environment=prod",
			},
			want: config.Tracing{
				Enabled: true, Endpoint: "http://traces:4318/v1/traces", SignalEndpoint: true, Protocol: "http/protobuf",
				Sampler: "always_on", SamplerArg: 1,
				ResourceAttributes: map[string]string{"deployment.environment": "prod", "team": "boop"},
			},
		},
		{
			name: "exporter none",
			src:  file,
			env:  map[string]string{"OTEL_TRACES_EXPORTER": "none"},
			want: config.Tracing{
				Endpoint: "http://file.alloy.svc:4318", Protocol: "grpc", Sampler: "always_on", SamplerArg: 0.5,
				ResourceAttributes: map[string]string{"deployment.environment": "file", "team": "boop"},
			},
		},
		{
			name: "sdk disabled",
			src:  file,
			env:  map[string]string{"OTEL_SDK_DISABLED": "true", "OTEL_TRACES_EXPORTER": "otlp"},
			want: config.Tracing{
				Endpoint: "http://file.alloy.svc:4318", Protocol: "grpc", Sampler: "always_on", SamplerArg: 0.5,
				ResourceAttributes: map[string]string{"deployment.environment": "file", "team": "boop"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, diags := parseEnv(t, tt.src, tt.env)
			if cfg == nil {
				t.Fatalf("parse: %s", diags)
			}
			if got := cfg.Telemetry.Tracing; !tracingEqual(&got, &tt.want) {
				t.Errorf("tracing = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestTelemetry_LangfusePrecedence(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, withLangfuse(langfuseOn))
	if l := cfg.Assessment.Langfuse; !l.Enabled || l.URL != "https://langfuse.example" || l.ProjectID != "proj" ||
		l.PublicKey != "pk-lf-file" || l.SecretKeySecretRef == nil || !l.CaptureContent || !l.Scores {
		t.Errorf("file langfuse = %+v", l)
	}

	env := map[string]string{
		"BOOPD_LANGFUSE_ENABLED": "true", "LANGFUSE_BASE_URL": "https://lf.env", "BOOPD_LANGFUSE_PROJECT_ID": "env-proj",
		"LANGFUSE_PUBLIC_KEY": "pk-lf-env", "LANGFUSE_SECRET_KEY": " sk-lf-env\n", "BOOPD_LANGFUSE_CAPTURE_CONTENT": "false",
		"BOOPD_LANGFUSE_ENVIRONMENT": "dev",
	}
	for name, src := range map[string]string{"environment": withLangfuse(""), "both": withLangfuse(langfuseOn)} {
		cfg, diags := parseEnv(t, src, env)
		if cfg == nil {
			t.Fatalf("%s: parse: %s", name, diags)
		}
		l := cfg.Assessment.Langfuse
		if !l.Enabled || l.URL != "https://lf.env" || l.ProjectID != "env-proj" || l.PublicKey != "pk-lf-env" ||
			l.SecretKey.Reveal() != "sk-lf-env" || l.CaptureContent || l.Environment != "dev" {
			t.Errorf("%s: langfuse = %+v", name, l)
		}
	}

	off, diags := parseEnv(t, withLangfuse(langfuseOn), map[string]string{"BOOPD_LANGFUSE_ENABLED": "false"})
	if off == nil || off.Assessment.Langfuse.Enabled {
		t.Errorf("BOOPD_LANGFUSE_ENABLED=false left langfuse on: %s", diags)
	}
}

func TestTelemetry_Errors(t *testing.T) {
	t.Parallel()
	langfuse := func(attrs string) string {
		return withLangfuse("  langfuse {\n    enabled = true\n" + attrs + "  }\n")
	}
	const key = "    secret_key_secret_ref {\n      name = \"lf\"\n      key  = \"k\"\n    }\n"
	tests := []struct {
		name string
		src  string
		env  map[string]string
		want string
	}{
		{"no endpoint", base + "telemetry {\n  tracing {\n    enabled = true\n  }\n}\n", nil, "No tracing endpoint"},
		{
			"bad endpoint",
			base,
			map[string]string{"OTEL_TRACES_EXPORTER": "otlp", "OTEL_EXPORTER_OTLP_ENDPOINT": "alloy:4318"},
			"Invalid tracing endpoint",
		},
		{"bad protocol", base + tracingOn, map[string]string{"OTEL_EXPORTER_OTLP_PROTOCOL": "http/json"}, "Invalid tracing protocol"},
		{"bad sampler", base + tracingOn, map[string]string{"OTEL_TRACES_SAMPLER": "jaeger_remote"}, "Invalid tracing sampler"},
		{"ratio above one", base + tracingOn, map[string]string{"OTEL_TRACES_SAMPLER_ARG": "2"}, "Invalid tracing sampler_arg"},
		{"ratio not a number", base, map[string]string{"OTEL_TRACES_SAMPLER_ARG": "most"}, "Invalid OTEL_TRACES_SAMPLER_ARG"},
		{"bad exporter", base, map[string]string{"OTEL_TRACES_EXPORTER": "zipkin"}, "Invalid OTEL_TRACES_EXPORTER"},
		{"bad boolean", base, map[string]string{"OTEL_SDK_DISABLED": "maybe"}, "Invalid OTEL_SDK_DISABLED"},
		{"bad attributes", base, map[string]string{"OTEL_RESOURCE_ATTRIBUTES": "novalue"}, "Invalid OTEL_RESOURCE_ATTRIBUTES"},
		{
			"langfuse without classifiers",
			base,
			map[string]string{
				"BOOPD_LANGFUSE_ENABLED":    "true",
				"LANGFUSE_BASE_URL":         "https://lf",
				"BOOPD_LANGFUSE_PROJECT_ID": "p",
				"LANGFUSE_SECRET_KEY":       "s",
				"LANGFUSE_PUBLIC_KEY":       "p",
			},
			"Langfuse without classifiers",
		},
		{
			"langfuse http",
			langfuse("    url = \"http://langfuse.example\"\n    project_id = \"p\"\n    public_key = \"pk\"\n" + key),
			nil,
			"Endpoint not https",
		},
		{"langfuse no url", langfuse("    project_id = \"p\"\n    public_key = \"pk\"\n" + key), nil, "No Langfuse url"},
		{"langfuse no project", langfuse("    url = \"https://lf\"\n    public_key = \"pk\"\n" + key), nil, "No Langfuse project"},
		{"langfuse no key", langfuse("    url = \"https://lf\"\n    project_id = \"p\"\n    public_key = \"pk\"\n"), nil, "No Langfuse secret key"},
		{"langfuse no public key", langfuse("    url = \"https://lf\"\n    project_id = \"p\"\n" + key), nil, "No Langfuse public key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg, diags := parseEnv(t, tt.src, tt.env)
			if cfg != nil || !strings.Contains(diags, tt.want) {
				t.Errorf("diagnostics = %q, want %q", diags, tt.want)
			}
		})
	}

	ok := map[string]string{
		"in-cluster http":   langfuse("    url = \"http://langfuse-web.langfuse.svc:3000\"\n    project_id = \"p\"\n    public_key = \"pk\"\n" + key),
		"no scores":         langfuse("    url = \"https://lf\"\n    project_id = \"p\"\n    scores = false\n" + key),
		"tracing disabled":  base + "telemetry {\n  tracing {\n    protocol = \"carrier-pigeon\"\n  }\n}\n",
		"langfuse disabled": withLangfuse("  langfuse {\n    url = \"ftp://nowhere\"\n  }\n"),
	}
	for name, src := range ok {
		if cfg, diags := parseEnv(t, src, nil); cfg == nil {
			t.Errorf("%s: %s", name, diags)
		}
	}
}

func TestTelemetry_ReadSecrets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := withLangfuse(langfuseOn) + `telemetry {
  tracing {
    enabled  = true
    endpoint = "http://alloy.alloy.svc:4318"
    headers_secret_ref {
      name = "boopd-otlp"
      key  = "headers"
    }
  }
}
`
	cfg := parseOK(t, src)
	cfg.SecretsDir = dir
	if err := cfg.ReadTracingSecrets(); err == nil || !strings.Contains(err.Error(), "tracing headers") {
		t.Errorf("ReadTracingSecrets() with no file = %v", err)
	}
	if err := cfg.ReadLangfuseSecret(); err == nil || !strings.Contains(err.Error(), "langfuse secret key") {
		t.Errorf("ReadLangfuseSecret() with no file = %v", err)
	}
	writeSecret(t, dir, "boopd-otlp", "headers", "authorization=Bearer t\n")
	writeSecret(t, dir, "boopd-langfuse", "secret-key", " sk-lf-file\n")
	if err := cfg.ReadTracingSecrets(); err != nil {
		t.Fatal(err)
	}
	if err := cfg.ReadLangfuseSecret(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Telemetry.Tracing.Headers.Reveal(); got != "authorization=Bearer t" {
		t.Errorf("headers = %q", got)
	}
	if got := cfg.Assessment.Langfuse.SecretKey.Reveal(); got != "sk-lf-file" {
		t.Errorf("secret key = %q", got)
	}

	// The environment's values win: no file is read.
	env, diags := parseEnv(t, src, map[string]string{"OTEL_EXPORTER_OTLP_HEADERS": "a=b", "LANGFUSE_SECRET_KEY": "sk-env"})
	if env == nil {
		t.Fatal(diags)
	}
	env.SecretsDir = t.TempDir()
	if err := env.ReadTracingSecrets(); err != nil || env.Telemetry.Tracing.Headers.Reveal() != "a=b" {
		t.Errorf("headers = %q, err %v", env.Telemetry.Tracing.Headers.Reveal(), err)
	}
	if err := env.ReadLangfuseSecret(); err != nil || env.Assessment.Langfuse.SecretKey.Reveal() != "sk-env" {
		t.Errorf("secret key = %q, err %v", env.Assessment.Langfuse.SecretKey.Reveal(), err)
	}
}

// tracingEqual compares two Tracing values, the headers by content.
func tracingEqual(a, b *config.Tracing) bool {
	return a.Enabled == b.Enabled && a.Endpoint == b.Endpoint && a.SignalEndpoint == b.SignalEndpoint &&
		a.Protocol == b.Protocol && a.Sampler == b.Sampler && a.SamplerArg == b.SamplerArg &&
		a.ServiceName == b.ServiceName && a.Jobs == b.Jobs && a.Headers.Reveal() == b.Headers.Reveal() &&
		maps.Equal(a.ResourceAttributes, b.ResourceAttributes) && (a.HeadersSecretRef == nil) == (b.HeadersSecretRef == nil)
}

// TestTracingFromEnv (IMPL-0009 4.5): a Job step traces when jobspec set
// an endpoint, with jobspec's settings, and not otherwise.
func TestTracingFromEnv(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		env     map[string]string
		enabled bool
		wantErr bool
	}{
		{name: "no endpoint"},
		{
			name: "jobspec's",
			env: map[string]string{
				"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel:4318", "OTEL_EXPORTER_OTLP_PROTOCOL": "grpc",
				"OTEL_TRACES_SAMPLER": "always_on", "OTEL_SERVICE_NAME": "boopd-scan",
				"OTEL_RESOURCE_ATTRIBUTES": "boop.workflow_id=scan%2F1",
			},
			enabled: true,
		},
		{
			name:    "sdk disabled",
			env:     map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel:4318", "OTEL_SDK_DISABLED": "true"},
			enabled: false,
		},
		{
			name:    "bad attributes",
			env:     map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http://otel:4318", "OTEL_RESOURCE_ATTRIBUTES": "novalue"},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := config.TracingFromEnv(func(k string) string { return tt.env[k] })
			if (err != nil) != tt.wantErr {
				t.Fatalf("TracingFromEnv err = %v, want error %v", err, tt.wantErr)
			}
			if got.Enabled != tt.enabled {
				t.Errorf("TracingFromEnv Enabled = %v, want %v", got.Enabled, tt.enabled)
			}
			if tt.name == "jobspec's" && (got.Protocol != "grpc" || got.Sampler != "always_on" ||
				got.ServiceName != "boopd-scan" || got.ResourceAttributes["boop.workflow_id"] != "scan/1") {
				t.Errorf("TracingFromEnv = %+v", got)
			}
		})
	}
}

// TestConfig_JobTracing (IMPL-0009 4.1, 4.6): a Job traces only with
// tracing and jobs on, its activity sampled and no headers to hand it.
func TestConfig_JobTracing(t *testing.T) {
	t.Parallel()
	on := config.Tracing{Enabled: true, Jobs: true, Endpoint: "http://otel:4318", Protocol: config.ProtocolHTTPProtobuf}
	attrs := map[string]string{"boop.run_id": "r:1"}
	tests := []struct {
		name    string
		edit    func(*config.Tracing)
		sampled bool
		want    bool
	}{
		{name: "on and sampled", edit: func(*config.Tracing) {}, sampled: true, want: true},
		{name: "unsampled", edit: func(*config.Tracing) {}},
		{name: "tracing off", edit: func(tr *config.Tracing) { tr.Enabled = false }, sampled: true},
		{name: "jobs off", edit: func(tr *config.Tracing) { tr.Jobs = false }, sampled: true},
		{
			name:    "headers secret ref",
			edit:    func(tr *config.Tracing) { tr.HeadersSecretRef = &config.SecretRef{Name: "otlp", Key: "headers"} },
			sampled: true,
		},
		{name: "headers", edit: func(tr *config.Tracing) { tr.Headers = config.NewSecret([]byte("a=b")) }, sampled: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			cfg := &config.Config{Telemetry: config.Telemetry{Tracing: on}}
			tt.edit(&cfg.Telemetry.Tracing)
			got := cfg.JobTracing(tt.sampled, attrs, "tp")
			if (got != nil) != tt.want {
				t.Fatalf("JobTracing(%v) = %+v, want set %v", tt.sampled, got, tt.want)
			}
			if got != nil && (got.Endpoint != on.Endpoint || got.Protocol != on.Protocol ||
				got.ResourceAttributes["boop.run_id"] != "r:1" || got.TraceParent != "tp") {
				t.Errorf("JobTracing = %+v", got)
			}
		})
	}
}
