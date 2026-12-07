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

package activities

import (
	"context"
	"fmt"
	"slices"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// PolicyReader reads what a repository's security policy is decided
// from; *store.Store implements it.
type PolicyReader interface {
	PolicyFacts(ctx context.Context, repoID int64) (*store.PolicyFacts, error)
}

// policyDecision is one plan's policy outcome before it is recorded.
type policyDecision struct {
	pol   *config.SecurityPolicy
	run   *workflows.RunPolicy
	rules []workflows.PackageRule
	rec   *store.PolicyPlanned
	facts *store.PolicyFacts
}

// planPolicy decides the repository's security policy for its next run
// (DESIGN-0010, IMPL-0007 15.3 to 15.7). It returns nil when no policy
// prioritizes or gates the repository: the run's config is then what it
// was without one. A plan never fails on it: missing or stale security
// data falls back to annotate for the run, with the reason recorded,
// and sends neither the gate nor any release rule (§ Failing open).
// The rules come first in the run's packageRules, under the cap they
// share with the annotation rules.
func (a *Activities) planPolicy(ctx context.Context, in *workflows.PlanRunInput) (*workflows.RunPolicy, []workflows.PackageRule) {
	pol := a.cfg.PolicyFor(in.Slug)
	if !pol.Acts() || a.policy == nil || in.RepoID <= 0 {
		return nil, nil
	}
	d := &policyDecision{
		pol: pol,
		run: &workflows.RunPolicy{Name: pol.Name, Mode: string(pol.Mode)},
		rec: &store.PolicyPlanned{V: 1, RunID: activity.GetInfo(ctx).WorkflowExecution.RunID, Policy: pol.Name, Mode: string(pol.Mode)},
	}
	facts, err := a.policy.PolicyFacts(ctx, in.RepoID)
	if err != nil {
		activity.GetLogger(ctx).Warn("read policy facts failed; falling back to annotate", "repo_id", in.RepoID, "error", err)
		return a.finishPolicy(ctx, in, d.fallback(policy.FallbackStoreUnreachable))
	}
	d.facts = facts
	if reason := stale(facts, pol, a.now()); reason != "" {
		return a.finishPolicy(ctx, in, d.fallback(reason))
	}
	mode := pol.Mode
	if mode == policy.ModeGate && in.OwnApproval != "" {
		// The repository's config is applied after the global config, so
		// its own approval setting escapes the gate (INV-0007): run as
		// prioritize and say so.
		mode, d.run.NotEnforced, d.rec.NotEnforced = policy.ModePrioritize, in.OwnApproval, in.OwnApproval
	}
	cands := candidates(facts)
	alerts := pol.RenovateAlerts == policy.AlertsDisable
	switch mode {
	case policy.ModeGate:
		p := policy.Decide(cands, &pol.Settings)
		d.rec.Plan = p
		d.rules = config.PolicyRules(facts.Updates, newlyReleased(&p), true)
		d.run.Gate, d.run.PRConcurrentLimit, d.run.DisableAlerts = true, pol.Settings.Slots+pol.Settings.Overflow, alerts
		d.run.Released = p.ReleasedBranches()
	default:
		entries := policy.Prioritize(cands, &pol.Settings)
		d.rec.Plan = policy.Plan{Released: entries}
		d.rules = config.PolicyRules(facts.Updates, entries, false)
		d.run.DisableAlerts = alerts
		for _, e := range entries {
			d.run.Released = append(d.run.Released, e.Branch)
		}
	}
	if len(d.rules) > a.cfg.MaxRules() {
		activity.GetLogger(ctx).Warn("policy rules above max_rules; falling back to annotate",
			"repo_id", in.RepoID, "rules", len(d.rules), "max_rules", a.cfg.MaxRules())
		return a.finishPolicy(ctx, in, d.fallback(policy.FallbackRuleCap))
	}
	d.run.Mode, d.rec.EffectiveMode = string(mode), string(mode)
	d.rec.Unplanned = unplanned(facts)
	return a.finishPolicy(ctx, in, d)
}

// fallback turns d into annotate for the run, with reason: no gate, no
// limit, no alerts forced and no rules, but the plan is still recorded.
func (d *policyDecision) fallback(reason string) *policyDecision {
	annotate := string(policy.ModeAnnotate)
	d.run = &workflows.RunPolicy{Name: d.pol.Name, Mode: annotate, FallbackReason: reason}
	d.rules = nil
	d.rec.EffectiveMode, d.rec.FallbackReason, d.rec.NotEnforced = annotate, reason, ""
	d.rec.Plan = policy.Plan{}
	return d
}

// stale is the fallback reason when the repository's security data is
// too old to decide on, else "": no successful scan or import within
// max_findings_age, or effects not computed against a database newer
// than max_db_age.
func stale(f *store.PolicyFacts, pol *config.SecurityPolicy, now time.Time) string {
	if f.FindingsAt.IsZero() || now.Sub(f.FindingsAt) > pol.MaxFindingsAge {
		return policy.FallbackFindingsStale
	}
	built, err := time.Parse(time.RFC3339, f.DBVersion)
	if err != nil || now.Sub(built) > pol.MaxDBAge {
		return policy.FallbackDBStale
	}
	return ""
}

// finishPolicy records the plan as policy.planned, counts it, and
// returns the run's options and rules.
func (a *Activities) finishPolicy(
	ctx context.Context, in *workflows.PlanRunInput, d *policyDecision,
) (*workflows.RunPolicy, []workflows.PackageRule) {
	p := &d.rec.Plan
	d.rec.HeldTotal = len(p.Held)
	if len(p.Held) > store.MaxPlanHeld {
		p.Held = p.Held[:store.MaxPlanHeld]
	}
	a.policyMetrics(d)
	activity.GetLogger(ctx).Info("security policy planned", "repo_id", in.RepoID, "policy", d.pol.Name,
		"mode", d.run.Mode, "fallback", d.run.FallbackReason, "not_enforced", d.run.NotEnforced,
		"released", len(d.run.Released), "held", d.rec.HeldTotal, "rules", len(d.rules))
	a.recordPlanned(ctx, in, d.rec)
	return d.run, d.rules
}

// policyMetrics counts one plan (DESIGN-0010 § Metrics), and the time
// from finding to pull request of those opened or merged since the
// previous plan.
func (a *Activities) policyMetrics(d *policyDecision) {
	name := d.pol.Name
	if d.rec.FallbackReason != "" {
		a.metrics.PolicyFallback(name, d.rec.FallbackReason)
		return
	}
	if d.rec.NotEnforced != "" {
		a.metrics.PolicyNotEnforced(name, d.rec.NotEnforced)
	}
	if n := len(d.rec.Unplanned); n > 0 {
		a.metrics.PolicyUnplanned(name, n)
	}
	if d.rec.EffectiveMode == string(policy.ModeGate) {
		p := &d.rec.Plan
		var before []policy.Entry
		if prev := d.facts.Previous; prev != nil {
			before = prev.Released
		}
		released := map[string]int{}
		for _, e := range newlyReleased(p) {
			if !slices.ContainsFunc(before, func(b policy.Entry) bool { return b.Branch == e.Branch }) {
				released[e.Tier.String()]++
			}
		}
		for tier, n := range released {
			a.metrics.PolicyReleased(name, tier, n)
		}
		held := map[string]int{}
		for _, e := range p.Held {
			held[e.Tier.String()]++
		}
		for tier, n := range held {
			a.metrics.PolicyHeld(name, tier, n)
		}
		a.metrics.PolicySlotsInUse(name, p.Open+len(newlyReleased(p)))
	}
	a.policyLatency(d.facts)
}

// policyLatency observes, for each pull request a plan covered that
// opened or merged since the previous plan, the time from its branch's
// oldest open finding.
func (a *Activities) policyLatency(f *store.PolicyFacts) {
	if f == nil || f.Previous == nil {
		return
	}
	since := f.Previous.PlannedAt
	oldest := map[string]time.Time{}
	for i := range f.Effects {
		e := &f.Effects[i]
		if e.Introduces || e.Fix.FirstSeen.IsZero() {
			continue
		}
		if t, ok := oldest[e.Branch]; !ok || e.Fix.FirstSeen.Before(t) {
			oldest[e.Branch] = e.Fix.FirstSeen
		}
	}
	for branch, pr := range f.PullRequests {
		seen, ok := oldest[branch]
		if !ok || pr.Tier == "" {
			continue
		}
		if pr.OpenedAt.After(since) {
			a.metrics.PolicyLatency(pr.Tier, PolicyStageOpened, pr.OpenedAt.Sub(seen))
		}
		if pr.MergedAt != nil && pr.MergedAt.After(since) {
			a.metrics.PolicyLatency(pr.Tier, PolicyStageMerged, pr.MergedAt.Sub(seen))
		}
	}
}

// recordPlanned appends policy.planned when the store is on; a failure
// is logged, as the run's log has the plan too.
func (a *Activities) recordPlanned(ctx context.Context, in *workflows.PlanRunInput, rec *store.PolicyPlanned) {
	if a.store == nil {
		return
	}
	info := activity.GetInfo(ctx)
	e := store.Event{
		Key:        store.PolicyPlannedKey(in.RepoID, info.WorkflowExecution.RunID, info.ActivityID),
		OccurredAt: a.now().UTC(), Kind: store.KindPolicyPlanned, Source: store.SourceWorker,
		InstallationID: in.InstallationID, RepoID: in.RepoID,
		Summary: planSummary(rec),
		Data:    rec,
	}
	if err := a.store.Append(ctx, e); err != nil {
		activity.GetLogger(ctx).Warn("record policy.planned failed", "repo_id", in.RepoID, "error", err)
	}
}

// planSummary is policy.planned's timeline line.
func planSummary(rec *store.PolicyPlanned) string {
	switch {
	case rec.FallbackReason != "":
		return fmt.Sprintf("policy %s: fell back to annotate (%s)", rec.Policy, rec.FallbackReason)
	case rec.EffectiveMode == string(policy.ModeGate):
		return fmt.Sprintf("policy %s: gate, %d released, %d held, %d slots free",
			rec.Policy, len(newlyReleased(&rec.Plan)), rec.HeldTotal, rec.Plan.Free)
	default:
		s := fmt.Sprintf("policy %s: prioritize, %d prioritized", rec.Policy, len(rec.Plan.Released))
		if rec.NotEnforced != "" {
			s += ", gate not enforced (" + rec.NotEnforced + ")"
		}
		return s
	}
}

// newlyReleased is the plan's released entries without an open pull
// request: the ones the run's rules release.
func newlyReleased(p *policy.Plan) []policy.Entry {
	var out []policy.Entry
	for _, e := range p.Released {
		if e.Via != policy.ViaOpen {
			out = append(out, e)
		}
	}
	return out
}

// candidates are the repository's branches as the policy sees them:
// every branch with a proposed update or an open pull request, with what
// its upgrades fix and introduce, whether an upgrade lacks what a rule
// matches by, its pull request, whether it is one of Renovate's alert
// branches and when the dashboard first listed it. A branch whose newest
// pull request was closed unmerged is left out: Renovate does not open
// it again.
func candidates(f *store.PolicyFacts) []policy.Candidate {
	byBranch := map[string]*policy.Candidate{}
	get := func(branch string) *policy.Candidate {
		c, ok := byBranch[branch]
		if !ok {
			c = &policy.Candidate{Branch: branch, Alert: store.AlertBranch(branch), DashboardSeen: f.DashboardSeen[branch]}
			byBranch[branch] = c
		}
		return c
	}
	for i := range f.Updates {
		u := &f.Updates[i]
		c := get(u.Branch)
		c.Unmatchable = c.Unmatchable || !config.RuleMatchable(u)
	}
	for i := range f.Effects {
		e := &f.Effects[i]
		c, ok := byBranch[e.Branch]
		if !ok {
			continue
		}
		list := &c.Fixes
		if e.Introduces {
			list = &c.Introduces
		}
		if !slices.ContainsFunc(*list, func(x policy.Fix) bool { return x.AdvisoryID == e.Fix.AdvisoryID }) {
			*list = append(*list, e.Fix)
		}
	}
	for branch, pr := range f.PullRequests {
		switch pr.State {
		case store.PRStateOpen:
			get(branch).Open = true
		case store.PRStateClosed:
			delete(byBranch, branch)
		}
	}
	out := make([]policy.Candidate, 0, len(byBranch))
	for _, c := range byBranch {
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b policy.Candidate) int {
		switch {
		case a.Branch < b.Branch:
			return -1
		case a.Branch > b.Branch:
			return 1
		}
		return 0
	})
	return out
}

// unplanned are the pull requests opened since the previous gate plan
// that it neither released nor a person ticked, nor Renovate's alerts
// raised: a release the plan did not contain, such as one a preset's
// approval setting let through (DESIGN-0010 § Telling Renovate).
func unplanned(f *store.PolicyFacts) []string {
	prev := f.Previous
	if prev == nil || prev.EffectiveMode != string(policy.ModeGate) {
		return nil
	}
	var out []string
	for branch, pr := range f.PullRequests {
		if pr.State == store.PRStateOpen && pr.OpenedAt.After(prev.PlannedAt) && pr.ReleasedBy == store.ReleasedByNone {
			out = append(out, branch)
		}
	}
	slices.Sort(out)
	return out
}
