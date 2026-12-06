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
	"strings"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
)

const sources = `
security {
  enabled = true
}
source "osv" {
  adapter = "osv"
  mode    = "pull"
  every   = "6h"
  endpoint = "https://osv.internal.example"
}
source "ci-grype" {
  adapter     = "cyclonedx"
  mode        = "push"
  stale_after = "72h"
  limits {
    max_document   = "20Mi"
    max_components = 10
    max_findings   = 5
  }
}
`

func TestSources_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+sources+storeApp)

	if len(cfg.Sources) != 2 {
		t.Fatalf("sources = %+v", cfg.Sources)
	}
	osv := cfg.Source("osv")
	if osv == nil || osv.Adapter != "osv" || osv.Mode != config.SourcePull || osv.Every != 6*time.Hour ||
		osv.StaleAfter != config.DefaultSourceStaleAfter || osv.Endpoint != "https://osv.internal.example" ||
		osv.MaxDocument != 50<<20 || osv.MaxComponents != config.DefaultSourceMaxComponents ||
		osv.MaxFindings != config.DefaultSourceMaxFindings {
		t.Errorf("osv = %+v", osv)
	}
	ci := cfg.Source("ci-grype")
	if ci == nil || ci.Mode != config.SourcePush || ci.Every != config.DefaultSourceEvery || ci.StaleAfter != 72*time.Hour ||
		ci.MaxDocument != 20<<20 || ci.MaxComponents != 10 || ci.MaxFindings != 5 {
		t.Errorf("ci-grype = %+v", ci)
	}
	if cfg.Source("missing") != nil {
		t.Error("Source(missing) is not nil")
	}
	if c := cfg.Capabilities(); !c.Imports || !c.Findings {
		t.Errorf("capabilities = %+v, want imports and findings", c)
	}

	plain := parseOK(t, minimalApp+securedStore+"security {\n  enabled = true\n}\n"+storeApp)
	if plain.Capabilities().Imports {
		t.Error("imports is on with no source")
	}
}

func TestSources_Validation(t *testing.T) {
	t.Parallel()
	sec := "security {\n  enabled = true\n}\n"
	src := func(name, body string) string { return "source \"" + name + "\" {\n" + body + "}\n" }
	push := "  adapter = \"cyclonedx\"\n  mode = \"push\"\n"
	tests := map[string]struct{ src, want string }{
		"without security": {src("ci", push), "needs security"},
		"duplicate":        {sec + src("ci", push) + src("ci", push), "Duplicate source"},
		"bad name":         {sec + src("CI_Grype", push), "Invalid source name"},
		"runner's name":    {sec + src("grype", push), "has a scan runner's name"},
		"unknown adapter":  {sec + src("ci", "  adapter = \"snyk\"\n  mode = \"push\"\n"), "Unknown adapter"},
		"pull a format":    {sec + src("ci", "  adapter = \"sarif\"\n  mode = \"pull\"\n"), "pulls nothing"},
		"drop":             {sec + src("ci", "  adapter = \"spdx\"\n  mode = \"drop\"\n"), "not built yet"},
		"unknown mode":     {sec + src("ci", "  adapter = \"spdx\"\n  mode = \"poll\"\n"), "source.mode"},
		"no mode":          {sec + src("ci", "  adapter = \"spdx\"\n"), "mode"},
		"bad endpoint":     {sec + src("osv", "  adapter = \"osv\"\n  mode = \"pull\"\n  endpoint = \"ftp://x\"\n"), "Invalid endpoint"},
		"bad every":        {sec + src("ci", push+"  every = \"soon\"\n"), "every"},
		"bad max_document": {sec + src("ci", push+"  limits {\n    max_document = \"-1\"\n  }\n"), "Invalid max_document"},
		"bad max_findings": {sec + src("ci", push+"  limits {\n    max_findings = 0\n  }\n"), "Invalid max_findings"},
		"bad max_components": {
			sec + src("ci", push+"  limits {\n    max_components = 0\n  }\n"), "Invalid max_components",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("sources.hcl", []byte(minimalApp+securedStore+tt.src+storeApp))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics do not mention %q:\n%s", tt.want, b.String())
			}
		})
	}
}
