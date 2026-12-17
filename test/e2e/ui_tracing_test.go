//go:build e2e

package e2e

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestUI_Tracing (IMPL-0009 Phase 6): the store, the API and the UI
// installed with tracing pointed at stub-otlp, every trace sampled. A
// request for /api/v1/status through the BFF is one trace: the API's
// server span has the BFF's span as its parent. Like TestUI_Playwright
// it needs the boopd-ui image, so it runs only with BOOPD_E2E_UI=1.
func TestUI_Tracing(t *testing.T) {
	if os.Getenv("BOOPD_E2E_UI") != "1" {
		t.Skip("BOOPD_E2E_UI=1 runs the UI's e2e")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	h := installStore(ctx, t, func(ctx context.Context, t *testing.T, ch *chartHarness, values map[string]any) {
		t.Helper()
		ch.deployStubOTLP(ctx, t)
		ch.secret(ctx, t, "boopd-ui", map[string][]byte{
			"client-secret": []byte("client-secret"),
			"session-keys":  []byte("e2e-session-key-0123456789abcdef0123456789"),
		})
		values["boopd"].(map[string]any)["telemetry"] = map[string]any{"tracing": map[string]any{
			"enabled": true, "endpoint": "http://stub-otlp." + ch.env.Namespace + ".svc:4318", "sampler": "always_on",
		}}
		values["ui"] = map[string]any{
			"enabled": true, "replicaCount": 1,
			"image":          map[string]any{"repository": uiImageRepo, "tag": "dev", "pullPolicy": "Never"},
			"publicURL":      fmt.Sprintf("http://localhost:%d", uiLocalPort),
			"existingSecret": "boopd-ui",
			"oidc":           map[string]any{"issuer": fmt.Sprintf("https://mock-oidc.%s.svc:9443", ch.env.Namespace)},
			"extraEnv":       []any{map[string]any{"name": "NODE_EXTRA_CA_CERTS", "value": "/etc/boopd/e2e-ca/ca.crt"}},
			"extraVolumes":   []any{map[string]any{"name": "e2e-ca", "secret": map[string]any{"secretName": "e2e-ca"}}},
			"extraVolumeMounts": []any{
				map[string]any{"name": "e2e-ca", "mountPath": "/etc/boopd/e2e-ca", "readOnly": true},
			},
		}
	})

	// Through the API server's service proxy: the BFF proxies the public
	// status read without a session. Its answer does not matter here, the
	// trace does.
	raw, err := h.env.Clientset.CoreV1().Services(h.env.Namespace).
		ProxyGet("http", "boopd-ui", "80", "api/v1/status", nil).DoRaw(ctx)
	if err != nil {
		t.Logf("GET /api/v1/status through the BFF: %v: %.200s", err, raw)
	}

	var bff, api otlpSpan
	eventually(t, 2*time.Minute, "the BFF's span and the API's under it", func() bool {
		bff, api = otlpSpan{}, otlpSpan{}
		var spans []otlpSpan
		for _, rec := range h.otlpRecords(ctx, t) {
			spans = append(spans, rec.Spans...)
		}
		for i := range spans {
			if spans[i].Resource["service.name"] == "boopd-ui" && spans[i].Name == "GET /api/*" {
				bff = spans[i]
			}
		}
		for i := range spans {
			if bff.SpanID != "" && spans[i].Resource["service.name"] == "boopd-api" && spans[i].ParentSpanID == bff.SpanID {
				api = spans[i]
			}
		}
		return api.SpanID != ""
	})
	if api.TraceID != bff.TraceID {
		t.Errorf("the API span's trace %s is not the BFF's %s", api.TraceID, bff.TraceID)
	}
}
