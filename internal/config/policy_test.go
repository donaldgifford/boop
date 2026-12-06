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
	"github.com/donaldgifford/boop/internal/policy"
)

// policyOn is effects on with the given policy blocks after them.
func policyOn(blocks string) string {
	return minimalApp + securedStore + effectsOn("") + storeApp + blocks
}

func TestPolicy_Defaults(t *testing.T) {
	t.Parallel()
	cfg := parseOK(t, policyOn("security_policy \"p\" {}\nsecurity_policy \"g\" {\n  mode = \"gate\"\n}\n"))
	p := cfg.Policy("p")
	want := config.SecurityPolicy{
		Name: "p", Mode: policy.ModeOff,
		Settings: policy.Settings{
			Slots: 5, ReservedRoutine: 1, Overflow: 2, MinTier: policy.TierLow, EPSSPromote: 0.5, IntroducesDemote: true,
		},
		RenovateAlerts: policy.AlertsKeep, MaxFindingsAge: 168 * time.Hour, MaxDBAge: 72 * time.Hour,
	}
	if p == nil || *p != want {
		t.Errorf("policy = %+v, want %+v", p, want)
	}
	if g := cfg.Policy("g"); g == nil || g.RenovateAlerts != policy.AlertsDisable || !g.Acts() {
		t.Errorf("gate policy = %+v, want renovate_alerts disable", g)
	}
	if p.Acts() {
		t.Error("an off policy acts")
	}
	if !cfg.Capabilities().Policy {
		t.Error("a gate policy leaves the policy capability off")
	}
	if parseOK(t, policyOn("security_policy \"p\" {\n  mode = \"annotate\"\n}\n")).Capabilities().Policy {
		t.Error("an annotate policy turns the policy capability on")
	}
	if cfg.PolicyFor("o/r") != nil {
		t.Error("no rule and no default resolved a policy")
	}
	if !parseOK(t, policyOn("security_policy \"g\" {\n  mode = \"prioritize\"\n}\n")).Capabilities().Policy {
		t.Error("a prioritize policy leaves the policy capability off")
	}
	// The example's policies parse; with no policy blocks the run is off.
	if parseOK(t, minimalApp+securedStore+effectsOn("")+storeApp).Capabilities().Policy {
		t.Error("policy capability on with no policy")
	}
}

func TestPolicy_Example(t *testing.T) {
	t.Parallel()
	cfg, diags := config.Load(examplePath)
	if diags.HasErrors() {
		t.Fatal(diags.Error())
	}
	g := cfg.PolicyFor("donaldgifford/boop")
	if g == nil || g.Name != "gated" || g.Settings.MinTier != policy.TierHigh || g.RenovateAlerts != policy.AlertsDisable {
		t.Errorf("donaldgifford/boop policy = %+v, want gated", g)
	}
	if d := cfg.PolicyFor("donaldgifford/x"); d == nil || d.Name != "default" || d.Mode != policy.ModePrioritize {
		t.Errorf("donaldgifford/x policy = %+v, want default", d)
	}
}

func TestPolicy_MostSpecificRuleWins(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	for _, n := range []string{"d", "owner", "glob", "exact", "both", "tie1", "tie2"} {
		b.WriteString("security_policy \"" + n + "\" {\n  mode = \"prioritize\"\n}\n")
	}
	b.WriteString(`
policy_rule {
  owners = ["Acme"]
  policy = "owner"
}
policy_rule {
  repos  = ["acme/web-*"]
  policy = "glob"
}
policy_rule {
  repos  = ["acme/web-app"]
  policy = "exact"
}
policy_rule {
  owners = ["acme"]
  repos  = ["acme/api"]
  policy = "both"
}
policy_rule {
  repos  = ["other/*"]
  policy = "tie1"
}
policy_rule {
  repos  = ["other/?ib"]
  policy = "tie2"
}
default_security_policy = "d"
`)
	cfg := parseOK(t, policyOn(b.String()))
	for slug, want := range map[string]string{
		"acme/web-app": "exact",
		"ACME/Web-App": "exact",
		"acme/web-ui":  "glob",
		"acme/api":     "both",
		"acme/cli":     "owner",
		"other/lib":    "tie1",
		"nobody/x":     "d",
	} {
		if got := cfg.PolicyFor(slug); got == nil || got.Name != want {
			t.Errorf("PolicyFor(%s) = %+v, want %s", slug, got, want)
		}
	}
}

func TestPolicy_Validation(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		src  string
		want string
	}{
		"reserved_routine at slots": {
			policyOn("security_policy \"p\" {\n  slots = 2\n  reserved_routine = 2\n}\n"), "reserved_routine must be below slots",
		},
		"reserved_routine above default slots": {
			policyOn("security_policy \"p\" {\n  reserved_routine = 5\n}\n"), "reserved_routine must be below slots",
		},
		"slots zero":        {policyOn("security_policy \"p\" {\n  slots = 0\n}\n"), "Invalid slots"},
		"negative overflow": {policyOn("security_policy \"p\" {\n  overflow = -1\n}\n"), "Invalid overflow"},
		"negative reserve":  {policyOn("security_policy \"p\" {\n  reserved_routine = -1\n}\n"), "must not be negative"},
		"epss above one":    {policyOn("security_policy \"p\" {\n  epss_promote = 1.5\n}\n"), "Invalid epss_promote"},
		"unknown tier":      {policyOn("security_policy \"p\" {\n  min_tier = \"severe\"\n}\n"), "security_policy.min_tier"},
		"routine as min":    {policyOn("security_policy \"p\" {\n  min_tier = \"routine\"\n}\n"), "security_policy.min_tier"},
		"unknown mode":      {policyOn("security_policy \"p\" {\n  mode = \"block\"\n}\n"), "security_policy.mode"},
		"unknown alerts":    {policyOn("security_policy \"p\" {\n  renovate_alerts = \"drop\"\n}\n"), "security_policy.renovate_alerts"},
		"duplicate name":    {policyOn("security_policy \"p\" {}\nsecurity_policy \"p\" {}\n"), "Duplicate security policy"},
		"rule names missing": {
			policyOn("security_policy \"p\" {}\npolicy_rule {\n  owners = [\"a\"]\n  policy = \"q\"\n}\n"),
			"Unknown security policy",
		},
		"empty rule": {policyOn("security_policy \"p\" {}\npolicy_rule {\n  policy = \"p\"\n}\n"), "Empty policy rule"},
		"repo not a slug": {
			policyOn("security_policy \"p\" {}\npolicy_rule {\n  repos = [\"boop\"]\n  policy = \"p\"\n}\n"),
			"must be owner/name",
		},
		"bad glob":        {policyOn("security_policy \"p\" {}\npolicy_rule {\n  repos = [\"a/[\"]\n  policy = \"p\"\n}\n"), "must be owner/name"},
		"default missing": {policyOn("security_policy \"p\" {}\ndefault_security_policy = \"q\"\n"), "default_security_policy names"},
		"bad duration":    {policyOn("security_policy \"p\" {\n  max_db_age = \"0s\"\n}\n"), "Invalid duration"},
		"policy without effects": {
			minimalApp + securedStore + scanning + storeApp + "security_policy \"p\" {\n  mode = \"annotate\"\n}\n",
			"reads what security.effects computes",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("policy.hcl", []byte(tt.src))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
	// An off policy needs no effects.
	parseOK(t, minimalApp+securedStore+scanning+storeApp+"security_policy \"p\" {}\n")
}
