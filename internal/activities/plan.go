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

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/profiles"
	"github.com/donaldgifford/boop/internal/renovate/unsafe"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// PlanRun resolves the next run's profile from the repository's extends
// and managers, and returns its app's cadence and the ingest settle and
// min_interval. The config file never
// travels in a payload, so RepoWorkflow asks here before each run.
//
// With a floor, PlanRun first lists the default branch's tree (one REST
// call) and adds the floor managers whose default patterns match to the
// known ones; a truncated listing counts as a match. A failed listing is
// logged and counted, and the plan resolves from the known managers
// (IMPL-0006 Phase 7). In report mode a floor-raised plan keeps the
// ordinary profile and says FloorRaised.
func (a *Activities) PlanRun(ctx context.Context, in *workflows.PlanRunInput) (*workflows.RunPlan, error) {
	app, err := a.appFor(ctx, in.InstallationID)
	if err != nil {
		return nil, err
	}
	res, err := a.resolver()
	if err != nil {
		return nil, err
	}
	cadence := app.Cadence
	if cadence <= 0 {
		cadence = config.DefaultCadence
	}
	plan := &workflows.RunPlan{
		Cadence:         cadence,
		ScheduleCadence: min(app.ScheduleCadence, cadence),
		Settle:          a.cfg.Ingest.Settle,
		MinInterval:     a.cfg.Ingest.MinInterval,
		Record:          a.cfg.Store.Enabled,
	}
	managers, truncated := in.Managers, false
	if res.HasFloor() && in.RepoID > 0 && in.DefaultBranch != "" {
		found, cut, err := a.detectFloor(ctx, in, res.FloorManagers())
		if err != nil {
			a.metrics.FloorDetectionError()
			activity.GetLogger(ctx).Warn("floor detection failed; resolving from known managers",
				"repo_id", in.RepoID, "error", err)
		}
		plan.FloorManagers, truncated = found, cut
		managers = union(managers, found)
	}
	profile, raised := res.Resolve(in.Extends, managers)
	if truncated && !raised {
		profile, raised = res.Raise(profile)
	}
	plan.FloorRaised = raised
	if raised {
		mode := a.cfg.FloorMode()
		for _, m := range raisedBy(managers, res.FloorManagers(), truncated) {
			a.metrics.FloorRaised(app.Name, m, mode)
		}
	}
	if raised && a.cfg.FloorMode() == config.FloorReport {
		// OQ7: report mode runs it as today and says what enforce would do.
		ordinary := res.ResolveRules(in.Extends, managers)
		activity.GetLogger(ctx).Info("floor would sandbox this repository; report mode runs it ordinary",
			"would_sandbox", true, "repo_id", in.RepoID, "profile", ordinary, "sandbox_profile", profile,
			"floor_managers", plan.FloorManagers, "truncated", truncated)
		profile = ordinary
	}
	plan.Profile, plan.Sandboxed = profile, res.Sandboxed(profile)
	a.generatedRules(ctx, in, plan)
	return plan, nil
}

// generatedRules sets the plan's policy decision and its package rules:
// the policy's first, as they share max_rules with the annotation
// rules, which get what is left (IMPL-0007 15.4).
func (a *Activities) generatedRules(ctx context.Context, in *workflows.PlanRunInput, plan *workflows.RunPlan) {
	var release []workflows.PackageRule
	if in.Policy {
		plan.Policy, release = a.planPolicy(ctx, in)
	}
	if in.Annotate {
		plan.PackageRules = a.annotationRules(ctx, in, a.cfg.MaxRules()-len(release))
	}
	if len(release) > 0 {
		plan.PackageRules = append(release, plan.PackageRules...)
	}
}

// annotationRules generates the repository's package rules from its
// update effects at the disclosure its visibility gets (IMPL-0007 13.2
// to 13.4), at most limit of them: max_rules less the policy's rules.
// Annotation never fails a plan: a failed read is logged and the run
// goes without rules, and a visibility GitHub would not give is taken
// as public, the narrower disclosure. A cap that dropped rules is
// logged and recorded as effects.capped.
func (a *Activities) annotationRules(ctx context.Context, in *workflows.PlanRunInput, limit int) []workflows.PackageRule {
	if a.annotate == nil || in.RepoID <= 0 || !a.cfg.Security.Annotate.On() {
		return nil
	}
	log := activity.GetLogger(ctx)
	updates, err := a.annotate.AnnotationUpdates(ctx, in.RepoID)
	if err != nil {
		log.Warn("read update effects failed; running without package rules", "repo_id", in.RepoID, "error", err)
		return nil
	}
	if !slices.ContainsFunc(updates, func(u effects.Proposed) bool { return u.FixesSomething() }) {
		return nil
	}
	private, err := a.repoPrivate(ctx, in)
	if err != nil {
		log.Warn("repository visibility unknown; annotating as public", "repo_id", in.RepoID, "error", err)
	}
	d := a.cfg.Security.Annotate.For(private)
	rules, dropped := a.cfg.AnnotationRulesUpTo(updates, d, limit)
	if len(dropped) > 0 {
		log.Warn("generated package rules capped", "repo_id", in.RepoID, "max_rules", a.cfg.MaxRules(), "limit", limit,
			"generated", len(rules)+len(dropped), "dropped", len(dropped))
		a.recordCapped(ctx, in, limit, len(rules)+len(dropped), dropped)
	}
	if len(rules) > 0 {
		log.Info("generated package rules", "repo_id", in.RepoID, "rules", len(rules), "disclosure", string(d))
	}
	return rules
}

// repoPrivate asks GitHub whether the repository is private.
func (a *Activities) repoPrivate(ctx context.Context, in *workflows.PlanRunInput) (bool, error) {
	api, err := a.installation(ctx, in.InstallationID)
	if err != nil {
		return false, err
	}
	return api.RepoPrivate(ctx, in.RepoID)
}

// recordCapped appends effects.capped when the store is on, with the
// annotation rules' limit; a failure is logged, as the run's log has the
// cap too.
func (a *Activities) recordCapped(ctx context.Context, in *workflows.PlanRunInput, limit, generated int, dropped []effects.UpdateKey) {
	if a.store == nil {
		return
	}
	e := store.Event{
		Key: store.EffectsCappedKey(in.RepoID, dropped), OccurredAt: a.now().UTC(), Kind: store.KindEffectsCapped,
		Source: store.SourceWorker, InstallationID: in.InstallationID, RepoID: in.RepoID,
		Summary: fmt.Sprintf("effects: %d package rules, %d dropped at max_rules %d", generated, len(dropped), limit),
		Data:    &store.EffectsCapped{V: 1, MaxRules: limit, Generated: generated, Dropped: dropped},
	}
	if err := a.store.Append(ctx, e); err != nil {
		activity.GetLogger(ctx).Warn("record effects.capped failed", "repo_id", in.RepoID, "error", err)
	}
}

// detectFloor lists the repository's tree and returns the floor managers
// whose default patterns match, and whether the listing was truncated.
func (a *Activities) detectFloor(ctx context.Context, in *workflows.PlanRunInput, floor []string) ([]string, bool, error) {
	api, err := a.installation(ctx, in.InstallationID)
	if err != nil {
		return nil, false, err
	}
	tree, err := api.ListTree(ctx, in.RepoID, in.DefaultBranch)
	if err != nil {
		return nil, false, err
	}
	return unsafe.MatchFloor(floor, tree.Paths), tree.Truncated, nil
}

// raisedBy names why the floor raised a plan, for
// boopd_floor_raised_total: the floor managers among managers, else the
// truncated listing, else the managers being unknown.
func raisedBy(managers, floor []string, truncated bool) []string {
	var out []string
	for _, m := range managers {
		if slices.Contains(floor, m) {
			out = append(out, m)
		}
	}
	switch {
	case len(out) > 0:
		return out
	case truncated:
		return []string{FloorTruncatedTree}
	default:
		return []string{FloorUnknownManagers}
	}
}

// union returns a with b's entries it lacks appended.
func union(a, b []string) []string {
	out := slices.Clone(a)
	for _, v := range b {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// resolver builds the profile resolver once.
func (a *Activities) resolver() (*profiles.Resolver, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.profiles == nil {
		r, err := a.cfg.Resolver()
		if err != nil {
			return nil, fmt.Errorf("profile resolver: %w", err)
		}
		a.profiles = r
	}
	return a.profiles, nil
}
