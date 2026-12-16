//go:build e2e

package e2e

import (
	"context"
	"testing"
	"time"
)

// langfuseSecretKey is the Langfuse project's secret key in the e2e.
const langfuseSecretKey = "sk-lf-e2e"

// langfuseOn (IMPL-0009 7.7) gives the assessment a classifier answered
// by stub-otlp's model, and points Langfuse at stub-otlp, which records
// the recorder's exports like any other.
func langfuseOn(ctx context.Context, t *testing.T, h *chartHarness, values map[string]any) {
	t.Helper()
	h.deployStubOTLP(ctx, t)
	h.secret(ctx, t, "boopd-langfuse", map[string][]byte{"secret-key": []byte(langfuseSecretKey)})
	stub := "http://stub-otlp." + h.env.Namespace + ".svc:4318"
	values["boopd"].(map[string]any)["assessment"] = map[string]any{
		"enabled": true,
		"classifiers": map[string]any{"stub": map[string]any{
			"provider": "openai-compatible", "model": "stub",
			"endpoints": []any{map[string]any{"name": "stub-otlp", "url": stub + "/v1", "local": true}},
		}},
		"usePublic": "stub", "usePrivate": "stub",
		"langfuse": map[string]any{
			"enabled": true, "url": stub, "projectId": "boop-e2e", "publicKey": "pk-lf-e2e",
			"secretKeySecretRef": map[string]any{"name": "boopd-langfuse", "key": "secret-key"},
			"environment":        "e2e",
		},
	}
}

// assessmentLangfuseTrace (IMPL-0009 7.7): the open pull request's
// release notes are classified, and the call reaches Langfuse as a
// classify trace on /api/public/otel/v1/traces with the three headers.
func assessmentLangfuseTrace(ctx context.Context, t *testing.T, h *securityHarness) {
	t.Helper()
	var rec otlpRecord
	var gen otlpSpan
	eventually(t, 4*time.Minute, "a classify trace in Langfuse", func() bool {
		for _, r := range h.otlpRecords(ctx, t) {
			if r.Path != "/api/public/otel/v1/traces" {
				continue
			}
			for _, sp := range r.Spans {
				if sp.Name == "classify" && sp.Attributes["langfuse.observation.type"] == "generation" {
					rec, gen = r, sp
					return true
				}
			}
		}
		return false
	})
	for k, want := range map[string]string{
		"Authorization":                "Bearer " + langfuseSecretKey,
		"Langfuse-Project-Id":          "boop-e2e",
		"X-Langfuse-Ingestion-Version": "4",
	} {
		if rec.Headers[k] != want {
			t.Errorf("export header %s = %q, want %q", k, rec.Headers[k], want)
		}
	}
	if gen.ParentSpanID != "" || gen.Attributes["langfuse.trace.metadata.classifier"] != "stub" ||
		gen.Attributes["langfuse.environment"] != "e2e" || gen.Resource["service.name"] != "boopd-scan" {
		t.Errorf("generation %+v, want a root from the stub classifier", gen)
	}
}
