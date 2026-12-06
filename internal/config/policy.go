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
	"path"
	"slices"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/hclkit/pkg/hclkit/ctytypes"
)

// Security policy (DESIGN-0010 § boopd.hcl): named security_policy
// blocks, policy_rule blocks that select one per repository, and
// default_security_policy for the rest. No policy is mode off.

// Policy defaults.
const (
	DefaultPolicySlots           = 5
	DefaultPolicyReservedRoutine = 1
	DefaultPolicyOverflow        = 2
	DefaultPolicyEPSSPromote     = 0.5
	DefaultPolicyMaxFindingsAge  = 168 * time.Hour
	DefaultPolicyMaxDBAge        = 72 * time.Hour
	// MaxPolicySlots bounds slots and overflow: the release set's rules
	// share security.effects.max_rules.
	MaxPolicySlots = 100
)

var (
	policyModeEnum   = ctytypes.Enum("security_policy.mode", policy.Modes())
	policyTierEnum   = ctytypes.Enum("security_policy.min_tier", policy.TierNames()[1:])
	policyAlertsEnum = ctytypes.Enum("security_policy.renovate_alerts", []string{policy.AlertsKeep, policy.AlertsDisable})
)

// SecurityPolicy is one security_policy block, defaulted.
type SecurityPolicy struct {
	Name string
	Mode policy.Mode
	// Settings are the slot numbers, min_tier and the two modifiers.
	Settings policy.Settings
	// RenovateAlerts is keep or disable; it defaults to keep, and to
	// disable in gate mode.
	RenovateAlerts string
	// MaxFindingsAge and MaxDBAge are the fallback's limits (DESIGN-0010
	// § Failing open).
	MaxFindingsAge time.Duration
	MaxDBAge       time.Duration
}

// Acts reports whether the policy changes a run's config: prioritize or
// gate.
func (p *SecurityPolicy) Acts() bool {
	return p != nil && (p.Mode == policy.ModePrioritize || p.Mode == policy.ModeGate)
}

// PolicyRule is one policy_rule: a repository matches when it matches
// every list the rule sets.
type PolicyRule struct {
	// Owners are account logins, compared without case.
	Owners []string
	// Repos are owner/name slugs, each a path.Match pattern, compared
	// without case.
	Repos  []string
	Policy string
}

// specificity is how specific r's match of slug is, 0 for no match: an
// exact repository beats a glob, and either beats an owner alone.
func (r *PolicyRule) specificity(slug string) int {
	slug = strings.ToLower(slug)
	owner, _, _ := strings.Cut(slug, "/")
	score := 0
	if len(r.Owners) > 0 {
		if !slices.ContainsFunc(r.Owners, func(o string) bool { return strings.EqualFold(o, owner) }) {
			return 0
		}
		score++
	}
	if len(r.Repos) > 0 {
		best := 0
		for _, p := range r.Repos {
			p = strings.ToLower(p)
			switch {
			case p == slug:
				best = max(best, 4)
			case strings.ContainsAny(p, "*?["):
				if ok, err := path.Match(p, slug); err == nil && ok {
					best = max(best, 2)
				}
			}
		}
		if best == 0 {
			return 0
		}
		score += best
	}
	return score
}

// PolicyFor is the policy for the repository slug (owner/name): the
// most specific matching rule's, the first in the file on a tie, else
// default_security_policy's; nil when neither names one, which is mode
// off.
func (c *Config) PolicyFor(slug string) *SecurityPolicy {
	name, best := c.DefaultPolicy, 0
	for i := range c.PolicyRules {
		if s := c.PolicyRules[i].specificity(slug); s > best {
			name, best = c.PolicyRules[i].Policy, s
		}
	}
	return c.Policy(name)
}

// Policy is the policy named name, or nil.
func (c *Config) Policy(name string) *SecurityPolicy {
	if name == "" {
		return nil
	}
	for _, p := range c.Policies {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// policiesAct reports whether any policy prioritizes or gates.
func (c *Config) policiesAct() bool {
	return slices.ContainsFunc(c.Policies, (*SecurityPolicy).Acts)
}

// policies builds the security_policy and policy_rule blocks.
func (b *builder) policies(cfg *Config, raw *fileSchema) {
	for i := range raw.SecurityPolicies {
		cfg.Policies = append(cfg.Policies, b.securityPolicy(&raw.SecurityPolicies[i]))
	}
	for i := range raw.PolicyRules {
		r := &raw.PolicyRules[i]
		cfg.PolicyRules = append(cfg.PolicyRules, PolicyRule{
			Owners: slices.Clone(r.Owners), Repos: slices.Clone(r.Repos), Policy: r.Policy,
		})
	}
	cfg.DefaultPolicy = deref(raw.DefaultSecurityPolicy)
}

func (b *builder) securityPolicy(in *securityPolicyBlock) *SecurityPolicy {
	minTier, _ := policy.ParseTier(b.enum(policyTierEnum, in.MinTier, policy.TierLow.String()))
	p := &SecurityPolicy{
		Name: in.Name,
		Mode: policy.Mode(b.enum(policyModeEnum, in.Mode, string(policy.ModeOff))),
		Settings: policy.Settings{
			Slots:            derefOr(in.Slots, DefaultPolicySlots),
			ReservedRoutine:  derefOr(in.ReservedRoutine, DefaultPolicyReservedRoutine),
			Overflow:         derefOr(in.Overflow, DefaultPolicyOverflow),
			MinTier:          minTier,
			EPSSPromote:      derefOr(in.EPSSPromote, DefaultPolicyEPSSPromote),
			IntroducesDemote: derefOr(in.IntroducesDemote, true),
		},
		MaxFindingsAge: b.duration(in.MaxFindingsAge, DefaultPolicyMaxFindingsAge),
		MaxDBAge:       b.duration(in.MaxDBAge, DefaultPolicyMaxDBAge),
	}
	alerts := policy.AlertsKeep
	if p.Mode == policy.ModeGate {
		alerts = policy.AlertsDisable
	}
	p.RenovateAlerts = b.enum(policyAlertsEnum, in.RenovateAlerts, alerts)
	return p
}

// validatePolicies checks the policy blocks: unique names, usable
// numbers, reserved_routine below slots, rules and the default naming a
// declared policy, and effects on for a policy that acts on them.
func (b *builder) validatePolicies(cfg *Config, raw *fileSchema) {
	seen := map[string]bool{}
	for i := range raw.SecurityPolicies {
		in := &raw.SecurityPolicies[i]
		if seen[in.Name] {
			b.errorf(in.DefRange, "Duplicate security policy", "security_policy %q is declared twice.", in.Name)
		}
		seen[in.Name] = true
		b.validatePolicy(cfg, in, cfg.Policy(in.Name))
	}
	for i := range raw.PolicyRules {
		r := &raw.PolicyRules[i]
		if len(r.Owners) == 0 && len(r.Repos) == 0 {
			b.errorf(r.DefRange, "Empty policy rule", "A policy_rule needs owners, repos or both.")
		}
		for _, p := range r.Repos {
			if _, err := path.Match(p, ""); err != nil || strings.Count(p, "/") != 1 {
				b.errorf(r.ReposRange, "Invalid repository pattern",
					"policy_rule.repos entry %q must be owner/name, with * ? or [ ] as a glob.", p)
			}
		}
		if !seen[r.Policy] {
			b.errorf(r.PolicyRange, "Unknown security policy", "policy_rule names security_policy %q, which is not declared.", r.Policy)
		}
	}
	if d := raw.DefaultSecurityPolicy; d != nil && !seen[*d] {
		b.errorf(raw.DefaultPolicyRange, "Unknown security policy",
			"default_security_policy names security_policy %q, which is not declared.", *d)
	}
}

func (b *builder) validatePolicy(cfg *Config, in *securityPolicyBlock, p *SecurityPolicy) {
	s := &p.Settings
	if in.Slots != nil && (s.Slots < 1 || s.Slots > MaxPolicySlots) {
		b.errorf(in.SlotsRange, "Invalid slots", "security_policy.slots must be between 1 and %d.", MaxPolicySlots)
	}
	if in.Overflow != nil && (s.Overflow < 0 || s.Overflow > MaxPolicySlots) {
		b.errorf(in.OverflowRange, "Invalid overflow", "security_policy.overflow must be between 0 and %d.", MaxPolicySlots)
	}
	switch {
	case s.ReservedRoutine < 0:
		b.errorf(in.ReservedRoutineRange, "Invalid reserved_routine", "security_policy.reserved_routine must not be negative.")
	case s.ReservedRoutine >= s.Slots:
		rng := in.ReservedRoutineRange
		if in.ReservedRoutine == nil {
			rng = in.SlotsRange
		}
		b.errorf(rng, "Invalid reserved_routine",
			"security_policy %q reserves %d of %d slots for routine updates; reserved_routine must be below slots.",
			p.Name, s.ReservedRoutine, s.Slots)
	}
	if s.EPSSPromote < 0 || s.EPSSPromote > 1 {
		b.errorf(in.EPSSPromoteRange, "Invalid epss_promote", "security_policy.epss_promote must be between 0 (off) and 1.")
	}
	if p.Mode != policy.ModeOff && !cfg.Security.Effects.Enabled {
		b.errorf(in.DefRange, "Security policy without effects",
			"security_policy %q in mode %q reads what security.effects computes; set effects { enabled = true } or mode %q.",
			p.Name, p.Mode, policy.ModeOff)
	}
}
