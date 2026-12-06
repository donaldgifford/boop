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

package api

import (
	"context"
	"slices"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
)

// Policies are the configured security policies, as /policies and
// /repositories/{id}/policy report them (DESIGN-0010 § Endpoints).
type Policies struct {
	// Items are the security_policy blocks in configuration order.
	Items []gen.Policy
	// Default is default_security_policy; empty when unset.
	Default string
	// Resolve names the policy a repository slug resolves to (the most
	// specific policy_rule, else Default); empty for none. Nil resolves
	// every repository to Default.
	Resolve func(slug string) string
}

// resolve is the configured policy for slug; nil for none.
func (p *Policies) resolve(slug string) *gen.Policy {
	name := p.Default
	if p.Resolve != nil {
		name = p.Resolve(slug)
	}
	for i := range p.Items {
		if p.Items[i].Name == name {
			return &p.Items[i]
		}
	}
	return nil
}

// policyRepoKey is /policies' sort key, the repositories' own.
type policyRepoKey = slugKey

// GetRepositoryPolicy is a repository's resolved policy and its newest
// plan.
func (s *server) GetRepositoryPolicy(
	ctx context.Context, req gen.GetRepositoryPolicyRequestObject,
) (gen.GetRepositoryPolicyResponseObject, error) {
	repo, err := s.visibleRepo(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	out := gen.RepositoryPolicy{RepoId: repo.ID, Slug: repo.Slug, Policy: s.opts.Policies.resolve(repo.Slug)}
	rec, err := s.opts.Reader.LatestPolicyPlan(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	if rec != nil {
		out.Plan = policyPlan(rec)
	}
	return gen.GetRepositoryPolicy200JSONResponse(out), nil
}

// ListPolicies lists the configured policies with the repositories in
// scope each covers, and a page of those repositories with their
// newest plans.
func (s *server) ListPolicies(ctx context.Context, req gen.ListPoliciesRequestObject) (gen.ListPoliciesResponseObject, error) {
	p := req.Params
	sc, err := scope(ctx, p.Owner)
	if err != nil {
		return nil, err
	}
	limit, err := limitOf(p.Limit)
	if err != nil {
		return nil, err
	}
	f := withoutPage(p, func(q *gen.ListPoliciesParams) { q.Cursor, q.Limit = nil, nil })
	q := db.PolicyRepositoriesParams{Lim: limit + 1}
	var after policyRepoKey
	if ok, err := afterKey(p.Cursor, &after, f); err != nil {
		return nil, err
	} else if ok {
		q.AfterSlug, q.AfterID = &after.Slug, &after.ID
	}

	pols := &s.opts.Policies
	summaries := make([]gen.PolicySummary, 0, len(pols.Items))
	if len(pols.Items) > 0 {
		slugs, err := s.opts.Reader.RepositorySlugs(ctx, sc.Store())
		if err != nil {
			return nil, err
		}
		covers := make(map[string]int, len(pols.Items))
		for _, slug := range slugs {
			if pol := pols.resolve(slug); pol != nil {
				covers[pol.Name]++
			}
		}
		for i := range pols.Items {
			summaries = append(summaries, policySummary(&pols.Items[i], covers[pols.Items[i].Name]))
		}
	}

	rows, err := s.opts.Reader.PolicyRepositories(ctx, sc.Store(), &q)
	if err != nil {
		return nil, err
	}
	rows, next, err := paged(rows, limit, func(r *db.PolicyRepositoriesRow) policyRepoKey {
		return policyRepoKey{Slug: r.SortSlug, ID: r.ID}
	}, f)
	if err != nil {
		return nil, err
	}
	items := make([]gen.PolicyRepository, 0, len(rows))
	for i := range rows {
		items = append(items, policyRepository(&rows[i], pols.resolve(rows[i].Slug)))
	}
	return gen.ListPolicies200JSONResponse{
		Policies: summaries, DefaultPolicy: ptrString(pols.Default), Items: items, NextCursor: next,
	}, nil
}

func policySummary(p *gen.Policy, repositories int) gen.PolicySummary {
	return gen.PolicySummary{
		Name: p.Name, Mode: p.Mode, RenovateAlerts: p.RenovateAlerts, Slots: p.Slots,
		ReservedRoutine: p.ReservedRoutine, Overflow: p.Overflow, MinTier: p.MinTier, EpssPromote: p.EpssPromote,
		IntroducesDemote: p.IntroducesDemote, MaxFindingsAgeSeconds: p.MaxFindingsAgeSeconds,
		MaxDbAgeSeconds: p.MaxDbAgeSeconds, Repositories: repositories,
	}
}

func policyRepository(r *db.PolicyRepositoriesRow, pol *gen.Policy) gen.PolicyRepository {
	out := gen.PolicyRepository{RepoId: r.ID, Owner: r.Owner, Slug: r.Slug}
	if pol != nil {
		out.Policy = &pol.Name
	}
	if !r.Planned {
		return out
	}
	planned, slots := r.PlannedAt, int(r.Slots)
	out.PlannedAt, out.PlannedPolicy, out.Mode = &planned, ptrString(r.Policy), ptrString(r.Mode)
	out.EffectiveMode, out.FallbackReason, out.NotEnforced = ptrString(r.EffectiveMode), ptrString(r.FallbackReason), ptrString(r.NotEnforced)
	if r.EffectiveMode == string(policy.ModeGate) {
		inUse, held := int(r.Released), int(r.HeldTotal)
		out.Slots, out.SlotsInUse, out.Held = &slots, &inUse, &held
	}
	return out
}

func policyPlan(r *store.PlanRecord) *gen.PolicyPlan {
	return &gen.PolicyPlan{
		PlannedAt: r.PlannedAt, RunId: r.RunID, Policy: r.Policy, Mode: r.Mode, EffectiveMode: r.EffectiveMode,
		FallbackReason: ptrString(r.FallbackReason), NotEnforced: ptrString(r.NotEnforced),
		Slots: r.Slots, Reserved: r.Reserved, Overflow: r.Overflow, Open: r.Open, OpenSecurity: r.OpenSecurity,
		Free: r.Free, Released: policyEntries(r.Released), Held: policyEntries(r.Held), HeldTotal: r.HeldTotal,
		Unplanned: nonNil(r.Unplanned),
	}
}

func policyEntries(in []policy.Entry) []gen.PolicyEntry {
	out := make([]gen.PolicyEntry, 0, len(in))
	for i := range in {
		e := &in[i]
		item := gen.PolicyEntry{Branch: e.Branch, Tier: e.Tier.String(), Via: ptrString(e.Via), Reason: ptrString(e.Reason)}
		if len(e.Advisories) > 0 {
			item.Advisories = &e.Advisories
		}
		if e.Reason != "" {
			ahead := e.Ahead
			item.Ahead = &ahead
		}
		out = append(out, item)
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// gatePlansOf are the newest gate plans of the repositories refs name;
// nil with the policy capability off.
func (s *server) gatePlansOf(ctx context.Context, refs []branchRef) (map[int64]*store.GatePlan, error) {
	if !s.opts.Capabilities.Policy || len(refs) == 0 {
		return nil, nil //nolint:nilnil // nil is "attach nothing", not an error
	}
	ids := make([]int64, 0, len(refs))
	for _, r := range refs {
		if !slices.Contains(ids, r.repo) {
			ids = append(ids, r.repo)
		}
	}
	return s.opts.Reader.LatestGatePlans(ctx, ids)
}

// heldPosition is branch's place in plan's held queue; nil when plan is
// nil or does not list it.
func heldPosition(plan *store.GatePlan, branch string) *gen.HeldPosition {
	if plan == nil {
		return nil
	}
	e, ok := plan.Held[branch]
	if !ok {
		return nil
	}
	out := &gen.HeldPosition{
		Tier: e.Tier.String(), Reason: e.Reason, Ahead: e.Ahead, Free: plan.Free, PlannedAt: plan.PlannedAt,
	}
	if len(e.Advisories) > 0 {
		out.Advisories = &e.Advisories
	}
	return out
}
