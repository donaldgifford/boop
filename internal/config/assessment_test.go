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

	"github.com/donaldgifford/boop/internal/config"
)

const assessmentOn = "assessment {\n  enabled = true\n}\n"

// Assessment is off by default and on with scans and its block
// (IMPL-0007 16.6).
func TestAssessment_Capability(t *testing.T) {
	t.Parallel()
	if cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp); cfg.Assessment.Enabled || cfg.Capabilities().Assessment {
		t.Errorf("assessment = %+v, capability %v; want off by default", cfg.Assessment, cfg.Capabilities().Assessment)
	}
	off := parseOK(t, minimalApp+securedStore+scanning+storeApp+"assessment {}\n")
	if off.Capabilities().Assessment {
		t.Error("an empty assessment block turned the capability on")
	}
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+assessmentOn)
	if !cfg.Assessment.Enabled || !cfg.Capabilities().Assessment {
		t.Errorf("assessment = %+v, capability %v; want on", cfg.Assessment, cfg.Capabilities().Assessment)
	}
	if caps := cfg.Capabilities(); caps.Effects || caps.Policy {
		t.Errorf("assessment turned on %+v", caps)
	}
}

func TestAssessment_NeedsScans(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ src, want string }{
		"no security": {minimalApp + securedStore + storeApp + assessmentOn, "needs security"},
		"no scans":    {minimalApp + securedStore + "security {\n  enabled = true\n}\n" + storeApp + assessmentOn, "runs on boopd-scan"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("assessment.hcl", []byte(tt.src))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
}

// classifiers is the design's example (DESIGN-0011 § boopd.hcl) with
// placeholder hosts.
const classifiers = `assessment {
  enabled = true

  classifier "haiku" {
    provider = "anthropic"
    model    = "claude-haiku-5-5"
    api_key_secret_ref {
      name = "boopd-classifier"
      key  = "anthropic"
    }
  }

  classifier "jev" {
    provider = "openai-compatible"
    model    = "jev"

    endpoint "jev" {
      url = "https://api.jev.example/v1"
      api_key_secret_ref {
        name = "boopd-classifier"
        key  = "jev"
      }
    }

    endpoint "opencode" {
      url   = "https://opencode.example/v1"
      model = "jev-oc"
    }

    endpoint "in-cluster" {
      url   = "http://models.models.svc:8000/v1"
      local = true
    }

    use = ["in-cluster", "jev", "opencode"]
  }

  classifier "local" {
    provider = "openai-compatible"
    model    = "small-local-model"
    url      = "http://models.models.svc:8000/v1"
    local    = true
  }

  use_public  = "jev"
  use_private = "local"
  shadow      = ["haiku"]
}
`

// The classifier blocks decode into use order, with the shorthand as one
// endpoint and the Anthropic URL by default (IMPL-0007 17.4).
func TestAssessment_Classifiers(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+classifiers)
	a := &cfg.Assessment
	if !a.Classifying() || a.UsePublic != "jev" || a.UsePrivate != "local" || len(a.Shadow) != 1 {
		t.Fatalf("assessment = %+v", a)
	}
	if a.MaxPerDay != config.DefaultMaxPerDay || a.MaxInputBytes != config.DefaultMaxInputBytes ||
		strings.Join(a.PublicRegistries, ",") != "npm,pypi,golang,cargo,gem,maven,nuget" {
		t.Errorf("defaults = %d %d %v", a.MaxPerDay, a.MaxInputBytes, a.PublicRegistries)
	}
	if got := strings.Join(a.Shown(), ","); got != "jev,local" {
		t.Errorf("shown = %s", got)
	}
	haiku := a.Classifier("haiku")
	if len(haiku.Endpoints) != 1 || haiku.Endpoints[0].URL != config.DefaultAnthropicURL || haiku.Endpoints[0].Local ||
		haiku.Endpoints[0].APIKeySecretRef.Key != "anthropic" || haiku.Endpoints[0].Model != "claude-haiku-5-5" {
		t.Errorf("haiku = %+v", haiku.Endpoints[0])
	}
	order := make([]string, 0, 3)
	for _, e := range a.Classifier("jev").Endpoints {
		order = append(order, e.Name+":"+e.Model)
	}
	if got := strings.Join(order, ","); got != "in-cluster:jev,jev:jev,opencode:jev-oc" {
		t.Errorf("jev endpoints = %s", got)
	}
	if e := a.Classifier("local").Endpoints[0]; !e.Local || e.Name != "local" || e.APIKeySecretRef != nil {
		t.Errorf("local = %+v", e)
	}
}

// A systemone classifier (DESIGN-0011 § A System One classifier) needs no
// url: it reaches TypeSafe's API by default. Like any hosted endpoint, a
// url it names must be https.
func TestAssessment_SystemOne(t *testing.T) {
	t.Parallel()
	const jev = `assessment {
  enabled = true

  classifier "jev" {
    provider          = "systemone"
    model             = "jev-1.14.0"
    max_spend_per_day = 1.00
    api_key_secret_ref {
      name = "boopd-classifier"
      key  = "typesafe"
    }
  }

  shadow = ["jev"]
}
`
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+jev)
	c := cfg.Assessment.Classifier("jev")
	if !cfg.Assessment.Classifying() || c.Provider != config.ProviderSystemOne || len(c.Endpoints) != 1 {
		t.Fatalf("jev = %+v", c)
	}
	if c.MaxSpendPerDay != 1 || c.InputPrice != config.DefaultSystemOneInputPrice || c.OutputPrice != 0 {
		t.Errorf("jev spend = %v at %v and %v a million tokens", c.MaxSpendPerDay, c.InputPrice, c.OutputPrice)
	}
	if e := c.Endpoints[0]; e.URL != config.DefaultSystemOneURL || e.Local || e.Model != "jev-1.14.0" || e.APIKeySecretRef.Key != "typesafe" {
		t.Errorf("jev endpoint = %+v", e)
	}
	private := strings.Replace(jev, "  shadow = [\"jev\"]", "  use_public  = \"jev\"\n  use_private = \"jev\"", 1)
	if _, diags := config.Parse("assessment.hcl", []byte(minimalApp+securedStore+scanning+storeApp+private)); !diags.HasErrors() {
		t.Error("use_private named a hosted classifier without allow_private")
	}
	private = strings.Replace(private, "max_spend_per_day = 1.00", "max_spend_per_day = 1.00\n    allow_private     = true", 1)
	if cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+private); !cfg.Assessment.Classifier("jev").AllowPrivate {
		t.Error("allow_private did not decode")
	}
	plain := strings.Replace(jev, `model             = "jev-1.14.0"`, "model    = \"jev-1.14.0\"\n    url      = \"http://api.typesafe.ai\"", 1)
	_, diags := config.Parse("assessment.hcl", []byte(minimalApp+securedStore+scanning+storeApp+plain))
	var b strings.Builder
	_, _ = diags.WriteTo(&b)
	if !diags.HasErrors() || !strings.Contains(b.String(), "must be https") {
		t.Errorf("diagnostics = %q, want must be https", b.String())
	}
}

// Classifiers alone classify nothing: the plan has to name one.
func TestAssessment_ClassifiersOffWithoutPlan(t *testing.T) {
	t.Parallel()
	src := strings.Replace(classifiers, "  use_public  = \"jev\"\n  use_private = \"local\"\n  shadow      = [\"haiku\"]\n", "", 1)
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+src)
	if cfg.Assessment.Classifying() || !cfg.Capabilities().Assessment {
		t.Errorf("classifying = %v, assessment %v", cfg.Assessment.Classifying(), cfg.Capabilities().Assessment)
	}
	off := parseOK(t, minimalApp+securedStore+scanning+storeApp+strings.Replace(classifiers, "enabled = true", "enabled = false", 1))
	if off.Assessment.Classifying() {
		t.Error("a disabled assessment classifies")
	}
}

func TestAssessment_ClassifierErrors(t *testing.T) {
	t.Parallel()
	base := minimalApp + securedStore + scanning + storeApp
	wrap := func(body string) string { return "assessment {\n  enabled = true\n" + body + "}\n" }
	const oai = "  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n    url = \"https://a.example/v1\"\n  }\n"
	for name, tt := range map[string]struct{ src, want string }{
		"provider":    {wrap("  classifier \"a\" {\n    provider = \"bard\"\n    model = \"m\"\n    url = \"https://a.example\"\n  }\n"), `or "systemone"`},
		"no url":      {wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n  }\n"), "needs a url"},
		"http hosted": {wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n    url = \"http://a.example\"\n  }\n"), "must be https"},
		"url creds":   {wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n    url = \"https://u:p@a.example\"\n  }\n"), "must not carry credentials"},
		"duplicate":   {wrap(oai + oai), "declared twice"},
		"unknown use": {wrap(oai + "  use_public = \"b\"\n"), "names no classifier"},
		"private not local": {
			wrap(oai + "  use_private = \"a\"\n"), "no endpoint with local = true",
		},
		"shown shadow": {wrap(oai + "  use_public = \"a\"\n  shadow = [\"a\"]\n"), "is shown"},
		"both forms": {
			wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n    url = \"https://a.example\"\n" +
				"    endpoint \"e\" {\n      url = \"https://e.example\"\n    }\n  }\n"), "one or the other",
		},
		"use unknown endpoint": {
			wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n" +
				"    endpoint \"e\" {\n      url = \"https://e.example\"\n    }\n    use = [\"f\"]\n  }\n"), "which is no endpoint block",
		},
		"max per day": {wrap(oai + "  max_per_day = 0\n"), "Invalid max_per_day"},
		"spend without price": {
			wrap("  classifier \"a\" {\n    provider = \"openai-compatible\"\n    model = \"m\"\n    url = \"https://a.example/v1\"\n" +
				"    max_spend_per_day = 1\n  }\n"), "needs input_price_per_mtok",
		},
		"negative price": {
			wrap("  classifier \"a\" {\n    provider = \"systemone\"\n    model = \"m\"\n    input_price_per_mtok = -1\n  }\n"),
			"input_price_per_mtok must be zero or more",
		},
		"max input bytes": {wrap(oai + "  max_input_bytes = 10\n"), "Invalid max_input_bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("assessment.hcl", []byte(base+tt.src))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
}

// ReadClassifierSecrets reads each endpoint's key, trimmed, and reports
// a missing one by classifier and endpoint.
func TestAssessment_ReadClassifierSecrets(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+classifiers)
	cfg.SecretsDir = dir
	err := cfg.ReadClassifierSecrets()
	if err == nil || !strings.Contains(err.Error(), `classifier "haiku" endpoint "haiku" key`) ||
		!strings.Contains(err.Error(), `classifier "jev" endpoint "jev" key`) {
		t.Fatalf("err = %v", err)
	}
	writeSecret(t, dir, "boopd-classifier", "anthropic", "sk-a\n")
	writeSecret(t, dir, "boopd-classifier", "jev", " sk-j ")
	if err := cfg.ReadClassifierSecrets(); err != nil {
		t.Fatal(err)
	}
	if got := cfg.Assessment.Classifier("haiku").Endpoints[0].APIKey.Reveal(); got != "sk-a" {
		t.Errorf("haiku key = %q", got)
	}
	if got := cfg.Assessment.Classifier("jev").Endpoints[1].APIKey.Reveal(); got != "sk-j" {
		t.Errorf("jev key = %q", got)
	}
}

// The classifier capability is on only with a shown classifier: one in
// use_public or use_private. Shadow alone, or assessment with no
// classifier, leaves it off (IMPL-0007 note of 2026-12-08).
func TestAssessment_ClassifierCapability(t *testing.T) {
	t.Parallel()
	base := minimalApp + securedStore + scanning + storeApp
	if c := parseOK(t, base+assessmentOn).Capabilities(); !c.Assessment || c.Classifier {
		t.Errorf("assessment without classifiers = %+v, want assessment only", c)
	}
	if c := parseOK(t, base+classifiers).Capabilities(); !c.Classifier {
		t.Errorf("shown classifiers = %+v, want classifier on", c)
	}
	shadowOnly := strings.Replace(classifiers, "  use_public  = \"jev\"\n  use_private = \"local\"\n", "", 1)
	if c := parseOK(t, base+shadowOnly).Capabilities(); !c.Assessment || c.Classifier {
		t.Errorf("shadow only = %+v, want classifier off", c)
	}
	privateOnly := strings.Replace(classifiers, "  use_public  = \"jev\"\n", "", 1)
	if c := parseOK(t, base+privateOnly).Capabilities(); !c.Classifier {
		t.Errorf("use_private only = %+v, want classifier on", c)
	}
	off := strings.Replace(classifiers, "enabled = true", "enabled = false", 1)
	if c := parseOK(t, base+off).Capabilities(); c.Assessment || c.Classifier {
		t.Errorf("assessment off = %+v, want both off", c)
	}
}
