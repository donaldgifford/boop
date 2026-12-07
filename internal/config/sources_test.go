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

// pushAndDependabot are a push source with two writers and a
// github-dependabot source over the scan App, with scanning on.
const pushAndDependabot = `
scans {
  namespace = "boopd-scan"
}
app "boop-scan" {
  role   = "scan"
  app_id = 2
  permissions = { contents = "read", metadata = "read", vulnerability_alerts = "read" }
  private_key_secret_ref {
    name = "boop-scan"
    key  = "key"
  }
}
source "ci" {
  adapter = "sarif"
  mode    = "push"
  writer {
    issuer   = "https://token.actions.githubusercontent.com"
    audience = "boopd-import"
    claim    = "repository_owner"
    owners   = ["DonaldGifford"]
    formats  = ["sarif", "cyclonedx"]
  }
  writer {
    issuer   = "https://idp.example.com/realms/boop"
    audience = "boopd-import"
    claim    = "owner"
    owners   = ["acme"]
  }
  limits {
    per_hour = 60
  }
}
source "dependabot" {
  adapter = "github-dependabot"
  mode    = "pull"
  app     = "boop-scan"
}
`

func TestSources_WritersAndApp(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+"security {\n  enabled = true\n}\n"+pushAndDependabot+storeApp)

	ci := cfg.Source("ci")
	if ci == nil || len(ci.Writers) != 2 || ci.PerHour != 60 {
		t.Fatalf("ci = %+v", ci)
	}
	gha := ci.Writers[0]
	if gha.Issuer != "https://token.actions.githubusercontent.com" || gha.Audience != "boopd-import" ||
		gha.Claim != "repository_owner" || strings.Join(gha.Owners, ",") != "donaldgifford" ||
		strings.Join(gha.Formats, ",") != "sarif,cyclonedx" {
		t.Errorf("writer = %+v, want owners lower-cased", gha)
	}
	if f := ci.Writers[1].Formats; strings.Join(f, ",") != "sarif" {
		t.Errorf("formats default to the adapter: %v", f)
	}
	if d := cfg.Source("dependabot"); d == nil || d.App != "boop-scan" || d.PerHour != config.DefaultSourcePerHour {
		t.Errorf("dependabot = %+v", d)
	}
}

func TestSources_WriterAndAppValidation(t *testing.T) {
	t.Parallel()
	sec := "security {\n  enabled = true\n}\n"
	scans := "scans {\n  namespace = \"boopd-scan\"\n}\n"
	scanApp := func(perms string) string {
		return "app \"boop-scan\" {\n  role = \"scan\"\n  app_id = 2\n  permissions = " + perms +
			"\n  private_key_secret_ref {\n    name = \"s\"\n    key = \"k\"\n  }\n}\n"
	}
	src := func(name, body string) string { return "source \"" + name + "\" {\n" + body + "}\n" }
	writer := func(attrs string) string {
		return "  writer {\n" + attrs + "  }\n"
	}
	good := "    issuer = \"https://token.actions.githubusercontent.com\"\n    audience = \"boopd\"\n" +
		"    claim = \"repository_owner\"\n    owners = [\"acme\"]\n"
	push := "  adapter = \"sarif\"\n  mode = \"push\"\n"
	dep := "  adapter = \"github-dependabot\"\n  mode = \"pull\"\n"
	tests := map[string]struct{ src, want string }{
		"writer on a pull source": {
			sec + src("osv", "  adapter = \"osv\"\n  mode = \"pull\"\n"+writer(good)),
			"Writer on a source that is not pushed",
		},
		"http issuer":            {sec + src("ci", push+writer(strings.Replace(good, "https://token", "http://token", 1))), "Invalid issuer"},
		"empty audience":         {sec + src("ci", push+writer(strings.Replace(good, "\"boopd\"", "\"\"", 1))), "Invalid audience"},
		"empty claim":            {sec + src("ci", push+writer(strings.Replace(good, "\"repository_owner\"", "\" \"", 1))), "Invalid claim"},
		"no owners":              {sec + src("ci", push+writer(strings.Replace(good, "[\"acme\"]", "[]", 1))), "Invalid owners"},
		"unknown format":         {sec + src("ci", push+writer(good+"    formats = [\"xml\"]\n")), "Unknown format"},
		"bad per_hour":           {sec + src("ci", push+"  limits {\n    per_hour = 0\n  }\n"), "Invalid per_hour"},
		"app on sarif":           {sec + src("ci", push+"  app = \"boop-scan\"\n"), "App on a source that reads no App"},
		"dependabot without app": {sec + src("dep", dep), "Missing app"},
		"unknown app":            {sec + src("dep", dep+"  app = \"nope\"\n"), "Unknown app"},
		"renovate app":           {sec + src("dep", dep+"  app = \"boop-bot\"\n"), "App is not a scan App"},
		"app without the alerts permission": {
			sec + scans + scanApp("{ contents = \"read\" }") + src("dep", dep+"  app = \"boop-scan\"\n"), "App cannot read Dependabot alerts",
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
