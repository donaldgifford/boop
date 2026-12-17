package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

const example = "../../examples/boopd.hcl"

// classifying adds a classifier to the example's assessment block,
// which has none; loadExample then shows it for public packages.
const classifying = `assessment {
  enabled = true

  classifier "jev" {
    provider = "openai-compatible"
    model    = "jev"

    endpoint "jev" {
      url = "https://api.jev.example/v1"
    }
  }
`

// loadExample is the example file, classifying, for the scan role under
// env.
func loadExample(t *testing.T, env map[string]string) *config.Config {
	t.Helper()
	src, err := os.ReadFile(example)
	if err != nil {
		t.Fatal(err)
	}
	src = bytes.Replace(src, []byte("assessment {\n  enabled = true\n"), []byte(classifying), 1)
	src = bytes.Replace(src, []byte(`use_public        = ""`), []byte(`use_public        = "jev"`), 1)
	cfg, diags := config.Parse(example, src, config.WithGetenv(func(k string) string { return env[k] }))
	if diags.HasErrors() {
		for _, d := range diags.Diagnostics {
			t.Logf("%s: %s", d.Summary, d.Detail)
		}
		t.Fatalf("load %s: invalid", example)
	}
	return cfg.ForRole(config.RoleScan)
}

// The recorder is built only while Langfuse is on for a worker that
// classifies, and its stop flushes without error.
func TestStartLangfuse(t *testing.T) {
	t.Parallel()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	on := map[string]string{
		config.EnvLangfuseEnabled: "true", config.EnvLangfuseBaseURL: "https://langfuse.example.com",
		config.EnvLangfuseProjectID: "boop", config.EnvLangfuseSecretKey: "sk-lf-test", config.EnvLangfusePublicKey: "pk-lf-test",
	}
	cfg := loadExample(t, on)
	if !cfg.Capabilities().Assessment || !cfg.Assessment.Classifying() {
		t.Fatal("the example does not classify; the test needs it to")
	}
	rec, stop, err := startLangfuse(t.Context(), cfg, nil, log)
	if err != nil || rec == nil {
		t.Fatalf("startLangfuse(on) = %v, %v; want a recorder", rec, err)
	}
	stop()

	rec, stop, err = startLangfuse(t.Context(), loadExample(t, nil), nil, log)
	if err != nil || rec != nil {
		t.Errorf("startLangfuse(off) = %v, %v; want none", rec, err)
	}
	stop()
}
