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
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/workflows"
)

// policyUpdates are proposed() plus one more branch that upgrades
// golang at the same versions in build/Dockerfile, so its rule and the
// golang branch's name their files.
func policyUpdates() []effects.Proposed {
	ups := proposed()
	return append(ups, effects.Proposed{
		UpdateKey:  effects.UpdateKey{Branch: "renovate/all-patch", PackageFile: "build/Dockerfile", PackageName: "golang"},
		UpdateType: "patch", CurrentVersion: "1.27.2", CurrentValue: "1.27.2", NewValue: "1.27.4",
	})
}

// policyEntries release or prioritize every branch of policyUpdates.
func policyEntries() []policy.Entry {
	return []policy.Entry{
		{Branch: "renovate/golang.org-x-crypto-0.x", Tier: policy.TierCritical},
		{Branch: "renovate/lodash-4.x", Tier: policy.TierKEV},
		{Branch: "renovate/golang-1.x", Tier: policy.TierHigh},
		{Branch: "renovate/alpine-3.22", Tier: policy.TierLow},
		{Branch: "renovate/urllib3-2.x", Tier: policy.TierMedium},
		{Branch: "renovate/requests-2.x", Tier: policy.TierMedium},
		{Branch: "renovate/all-patch", Tier: policy.TierRoutine},
	}
}

// TestPolicyRules_Golden pins the release and the prioritize rules
// (IMPL-0007 15.5). Regenerate with -update.
func TestPolicyRules_Golden(t *testing.T) {
	t.Parallel()
	for name, release := range map[string]bool{"release": true, "prioritize": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rules := config.PolicyRules(policyUpdates(), policyEntries(), release)
			got, err := json.MarshalIndent(rules, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			golden(t, filepath.Join("testdata", "policy", name+".json"), append(got, '\n'))
		})
	}
}

// A release rule sets the approval off and the tier's priority; a
// routine branch is released without a priority and is left out of
// prioritize; an upgrade without the values a rule needs gets none; a
// branch no entry names gets no rule.
func TestPolicyRules_Shape(t *testing.T) {
	t.Parallel()
	ups := policyUpdates()
	for _, release := range []bool{true, false} {
		for _, r := range config.PolicyRules(ups, policyEntries(), release) {
			if release != (r.DependencyDashboardApproval != nil && !*r.DependencyDashboardApproval) {
				t.Errorf("release %t: rule %+v", release, r)
			}
			if len(r.MatchPackageNames) == 1 && r.MatchPackageNames[0] == "requests" {
				t.Errorf("rule for the unmatchable requests upgrade: %+v", r)
			}
			if !release && r.PRPriority == nil {
				t.Errorf("prioritize rule without a priority: %+v", r)
			}
		}
	}
	if got := config.PolicyRules(ups, nil, true); got != nil {
		t.Errorf("no entries = %+v", got)
	}
	if config.RuleMatchable(&ups[6]) || !config.RuleMatchable(&ups[0]) {
		t.Error("RuleMatchable: want requests without values unmatchable and crypto matchable")
	}
}

// PolicyOptions forces only the limit and, with disable, the alerts; the
// gate goes in the global config; no policy adds nothing (INV-0007).
func TestPolicyOptions(t *testing.T) {
	t.Parallel()
	if gate, force := config.PolicyOptions(nil); gate || force != nil {
		t.Errorf("nil policy = %t %v", gate, force)
	}
	if gate, force := config.PolicyOptions(&workflows.RunPolicy{Mode: "annotate", FallbackReason: policy.FallbackDBStale}); gate || force != nil {
		t.Errorf("fallback = %t %v, want nothing", gate, force)
	}
	gate, force := config.PolicyOptions(&workflows.RunPolicy{Mode: "gate", Gate: true, PRConcurrentLimit: 7, DisableAlerts: true})
	want := map[string]any{
		"prConcurrentLimit":      7,
		"vulnerabilityAlerts":    map[string]any{"enabled": false},
		"osvVulnerabilityAlerts": false,
	}
	if !gate || len(force) != len(want) || force["prConcurrentLimit"] != 7 || force["osvVulnerabilityAlerts"] != false {
		t.Errorf("gate = %t %v, want true %v", gate, force, want)
	}
	if _, ok := force["dependencyDashboardApproval"]; ok {
		t.Error("the gate is forced")
	}
	gate, force = config.PolicyOptions(&workflows.RunPolicy{Mode: "prioritize", DisableAlerts: true})
	if _, ok := force["vulnerabilityAlerts"]; gate || len(force) != 2 || !ok || force["osvVulnerabilityAlerts"] != false {
		t.Errorf("prioritize with disable = %t %v", gate, force)
	}
}
