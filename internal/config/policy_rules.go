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

package config

import (
	"encoding/json"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Renovate options a policy sets (DESIGN-0010 § Telling Renovate).
const (
	optPRConcurrentLimit      = "prConcurrentLimit"
	optVulnerabilityAlerts    = "vulnerabilityAlerts"
	optOSVVulnerabilityAlerts = "osvVulnerabilityAlerts"
)

// RuleMatchable reports whether a generated rule can match u alone: it
// has the values its matchers need (INV-0007). A branch with an upgrade
// that is not cannot be released by a rule.
func RuleMatchable(u *effects.Proposed) bool {
	_, ok := matcherKey(u)
	return ok
}

// PolicyRules builds the rules for a policy's entries, in their order:
// for every upgrade of each entry's branch a rule with the upgrade's
// matchers and prPriority from the entry's tier (routine sets none).
// With release, each also sets dependencyDashboardApproval false, which
// releases it from the gate; Renovate releases a branch only when every
// upgrade in it is (INV-0007). A rule names its file when an upgrade of
// another branch has the same matchers. The rules go in the run's
// global config, never in force, like the annotation rules.
func PolicyRules(updates []effects.Proposed, entries []policy.Entry, release bool) []workflows.PackageRule {
	byBranch := make(map[string][]int)
	byKey := make(map[ruleKey][]string)
	for i := range updates {
		u := &updates[i]
		byBranch[u.Branch] = append(byBranch[u.Branch], i)
		if key, ok := matcherKey(u); ok {
			byKey[key] = append(byKey[key], u.Branch)
		}
	}
	var out []workflows.PackageRule
	seen := make(map[string]bool)
	for _, e := range entries {
		for _, i := range byBranch[e.Branch] {
			u := &updates[i]
			key, ok := matcherKey(u)
			if !ok {
				continue
			}
			split := false
			for _, b := range byKey[key] {
				split = split || b != u.Branch
			}
			var r workflows.PackageRule
			setMatchers(&r, u, split)
			if release {
				r.DependencyDashboardApproval = new(false)
			}
			if p := e.Tier.Priority(); p > 0 {
				r.PRPriority = new(p)
			}
			if !release && r.PRPriority == nil {
				continue
			}
			b, err := json.Marshal(&r)
			if err != nil || seen[string(b)] {
				continue
			}
			seen[string(b)] = true
			out = append(out, r)
		}
	}
	return out
}

// PolicyOptions is what a run's policy adds to its config, outside the
// rules: the approval gate for the global config, and the options it
// forces. Only prConcurrentLimit, slots plus overflow, so a
// repository's own limit cannot block a release, and with
// renovate_alerts = "disable" both alert options off (INV-0007: a forced
// gate would beat every rule, so the gate is not forced). A nil policy
// adds nothing.
func PolicyOptions(p *workflows.RunPolicy) (gate bool, force map[string]any) {
	if p == nil {
		return false, nil
	}
	force = make(map[string]any)
	if p.PRConcurrentLimit > 0 {
		force[optPRConcurrentLimit] = p.PRConcurrentLimit
	}
	if p.DisableAlerts {
		force[optVulnerabilityAlerts] = map[string]any{"enabled": false}
		force[optOSVVulnerabilityAlerts] = false
	}
	if len(force) == 0 {
		force = nil
	}
	return p.Gate, force
}
