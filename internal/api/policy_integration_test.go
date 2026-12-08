//go:build integration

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

package api_test

import (
	"net/http"
	"slices"
	"testing"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// policyEvents plan site (1) under gate before a pull request on its
// crypto branch opens, which the plan released; and ledger (3) under a
// plan that fell back.
func policyEvents() []store.Event {
	planned := func(repo, inst int64, run string, at time.Time, d *store.PolicyPlanned) store.Event {
		return store.Event{
			Key: store.PolicyPlannedKey(repo, run, "7"), OccurredAt: at, Kind: store.KindPolicyPlanned, Source: store.SourceWorker,
			InstallationID: inst, RepoID: repo, Summary: "policy planned", Data: d,
		}
	}
	opened := ago(30 * time.Minute)
	return []store.Event{
		planned(1, 10, "run-site", ago(time.Hour), &store.PolicyPlanned{
			V: 1, RunID: "run-site", Policy: "gated", Mode: "gate", EffectiveMode: "gate",
			Plan: policy.Plan{
				Slots: 2, Reserved: 1, Overflow: 1, Open: 1, OpenSecurity: 0, Free: 0,
				Released: []policy.Entry{
					{Branch: "renovate/lodash-4.x", Tier: policy.TierRoutine, Via: policy.ViaOpen},
					{Branch: "renovate/crypto", Tier: policy.TierCritical, Advisories: []string{"CVE-2025-22869"}, Via: policy.ViaSlot},
				},
				Held: []policy.Entry{
					{Branch: "renovate/net", Tier: policy.TierHigh, Advisories: []string{"CVE-2025-0001"}, Reason: policy.HeldNoSlot},
					{Branch: "renovate/net2", Tier: policy.TierHigh, Reason: policy.HeldNoSlot, Ahead: 1},
				},
			},
			HeldTotal: 2,
		}),
		{
			Key: "pr:crypto", OccurredAt: opened, Kind: store.KindPROpened, Source: store.SourceWebhook,
			InstallationID: 10, RepoID: 1, PRNumber: 9, Summary: "pull request",
			Data: &store.PullRequest{
				V: 1, Number: 9, Branch: "renovate/crypto", State: store.PRStateOpen, Title: "Update crypto",
				URL: "https://github.com/x/y/pull/9", OpenedAt: &opened, UpdatedAt: opened,
			},
		},
		{
			Key: "dash:1:policy", OccurredAt: ago(50 * time.Minute), Kind: store.KindDashboardUpdated, Source: store.SourceWebhook,
			InstallationID: 10, RepoID: 1, Summary: "dashboard updated",
			Data: &store.DashboardUpdated{V: 1, Items: []store.DashboardItem{
				{
					Marker: "approve-branch", Branch: "renovate/react-18.x", Section: "pending-approval",
					Title: "Update react to v18", Deps: []string{"react"},
				},
				{
					Marker: "approve-branch", Branch: "renovate/net2", Section: "pending-approval",
					Title: "Update net2", Deps: []string{"net2"},
				},
			}},
		},
		planned(3, 20, "run-ledger", ago(time.Hour), &store.PolicyPlanned{
			V: 1, RunID: "run-ledger", Policy: "gated", Mode: "gate", EffectiveMode: "annotate",
			FallbackReason: policy.FallbackFindingsStale,
		}),
	}
}

func policySeeded(t *testing.T) *store.Store {
	t.Helper()
	db := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), db.OwnerDSN(), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner, err := store.Open(t.Context(), db.OwnerDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(), slices.Concat(seedEvents(), policyEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return store.New(ro, "boopd_ro", nil)
}

// testPolicies: gated for acme-web/site and acme-pay, the default
// prioritize for the rest.
func testPolicies() boopapi.Policies {
	return boopapi.Policies{
		Items: []gen.Policy{
			{
				Name: "default", Mode: "prioritize", RenovateAlerts: "keep", Slots: 5, ReservedRoutine: 1, Overflow: 2,
				MinTier: "low", EpssPromote: 0.5, IntroducesDemote: true, MaxFindingsAgeSeconds: 604800, MaxDbAgeSeconds: 259200,
			},
			{
				Name: "gated", Mode: "gate", RenovateAlerts: "disable", Slots: 2, ReservedRoutine: 1, Overflow: 1,
				MinTier: "low", EpssPromote: 0.5, IntroducesDemote: true, MaxFindingsAgeSeconds: 604800, MaxDbAgeSeconds: 259200,
			},
		},
		Default: "default",
		Resolve: func(slug string) string {
			if slug == "acme-web/site" || slug == "acme-pay/ledger" {
				return "gated"
			}
			return "default"
		},
	}
}

// The policy reads (IMPL-0007 15.9): a repository's resolved policy and
// newest plan with the held queue's positions; the configured policies
// with what each covers in the caller's scope and a page of
// repositories; and tier and released_by on pull requests, as fields
// and filters.
func TestAPI_Policy(t *testing.T) {
	st := policySeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Policies = testPolicies()
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Effects: true, Policy: true}
	})

	t.Run("a repository's policy and plan", func(t *testing.T) {
		got := get[gen.RepositoryPolicy](t, a, "/repositories/1/policy", a.team)
		if got.Policy == nil || got.Policy.Name != "gated" || got.Policy.Slots != 2 {
			t.Fatalf("policy = %+v", got.Policy)
		}
		p := got.Plan
		if p == nil || p.Mode != "gate" || p.EffectiveMode != "gate" || p.Slots != 2 || p.Free != 0 || p.HeldTotal != 2 ||
			len(p.Released) != 2 || len(p.Held) != 2 || p.FallbackReason != nil {
			t.Fatalf("plan = %+v", p)
		}
		if r := p.Released[1]; r.Branch != "renovate/crypto" || r.Tier != "critical" || *r.Via != "slot" || r.Ahead != nil {
			t.Errorf("released[1] = %+v", r)
		}
		if h := p.Held[1]; h.Branch != "renovate/net2" || *h.Reason != "no-slot" || h.Ahead == nil || *h.Ahead != 1 {
			t.Errorf("held[1] = %+v", h)
		}
		// Never planned: the resolved policy and a null plan.
		cdn := get[gen.RepositoryPolicy](t, a, "/repositories/2/policy", a.team)
		if cdn.Policy == nil || cdn.Policy.Name != "default" || cdn.Plan != nil {
			t.Errorf("cdn = %+v", cdn)
		}
		// Out of scope is 404.
		if resp := a.client.Get("/repositories/3/policy", a.team); resp.Status != http.StatusNotFound {
			t.Errorf("ledger as team-web = %d, want 404", resp.Status)
		}
	})

	t.Run("the policies and their repositories", func(t *testing.T) {
		all := get[gen.PolicyList](t, a, "/policies", a.platform)
		if len(all.Policies) != 2 || all.Policies[0].Repositories != 1 || all.Policies[1].Repositories != 2 ||
			all.DefaultPolicy == nil || *all.DefaultPolicy != "default" {
			t.Fatalf("policies = %+v", all.Policies)
		}
		rows := make([]string, 0, len(all.Items))
		for _, r := range all.Items {
			s := r.Slug + " " + *r.Policy
			if r.EffectiveMode != nil {
				s += " " + *r.EffectiveMode
			}
			if r.FallbackReason != nil {
				s += " " + *r.FallbackReason
			}
			if r.SlotsInUse != nil {
				s += " " + string(rune('0'+*r.SlotsInUse)) + "/" + string(rune('0'+*r.Slots))
			}
			rows = append(rows, s)
		}
		want := []string{"acme-pay/ledger gated annotate findings-stale", "acme-web/cdn default", "acme-web/site gated gate 2/2"}
		if !slices.Equal(rows, want) {
			t.Errorf("repositories = %q, want %q", rows, want)
		}
		team := get[gen.PolicyList](t, a, "/policies", a.team)
		if team.Policies[0].Repositories != 1 || team.Policies[1].Repositories != 1 || len(team.Items) != 2 {
			t.Errorf("team-web = %+v", team)
		}
		page := get[gen.PolicyList](t, a, "/policies?limit=1", a.platform)
		if len(page.Items) != 1 || page.NextCursor == nil {
			t.Fatalf("page = %+v", page)
		}
		next := get[gen.PolicyList](t, a, "/policies?limit=1&cursor="+*page.NextCursor, a.platform)
		if len(next.Items) != 1 || next.Items[0].Slug != "acme-web/cdn" {
			t.Errorf("second page = %+v", next.Items)
		}
	})

	t.Run("held positions on dashboard items", func(t *testing.T) {
		got := get[gen.DashboardItemList](t, a, "/dashboard-items?repo=1", a.platform)
		held := map[string]*gen.HeldPosition{}
		for i := range got.Items {
			held[got.Items[i].Branch] = got.Items[i].Held
		}
		h, ok := held["renovate/net2"]
		if !ok || h == nil || h.Tier != "high" || h.Reason != "no-slot" || h.Ahead != 1 || h.Free != 0 || h.PlannedAt.IsZero() {
			t.Fatalf("net2 held = %+v", h)
		}
		// Not in the held queue: no position.
		if h, ok := held["renovate/react-18.x"]; !ok || h != nil {
			t.Errorf("react held = %+v (listed %v), want none", h, ok)
		}
	})

	t.Run("tier and released_by on pull requests", func(t *testing.T) {
		got := get[gen.PullRequestList](t, a, "/pull-requests?released_by=policy", a.platform)
		if len(got.Items) != 1 || got.Items[0].Number != 9 || got.Items[0].Tier == nil || *got.Items[0].Tier != "critical" ||
			*got.Items[0].ReleasedBy != "policy" {
			t.Fatalf("released_by=policy = %+v", got.Items)
		}
		if got := get[gen.PullRequestList](t, a, "/pull-requests?tier=critical", a.platform); len(got.Items) != 1 {
			t.Errorf("tier=critical = %+v", got.Items)
		}
		if got := get[gen.PullRequestList](t, a, "/pull-requests?tier=high", a.platform); len(got.Items) != 0 {
			t.Errorf("tier=high = %+v", got.Items)
		}
		// The detail carries them too: the pull request page's Tier.
		crypto := get[gen.PullRequestDetail](t, a, "/pull-requests/1/9", a.platform)
		if crypto.Tier == nil || *crypto.Tier != "critical" || crypto.ReleasedBy == nil || *crypto.ReleasedBy != store.ReleasedByPolicy {
			t.Errorf("site #9 detail tier %v released_by %v, want critical and policy", crypto.Tier, crypto.ReleasedBy)
		}
		// One opened before any plan has no tier and released_by none.
		pr := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform)
		if pr.Tier != nil || pr.ReleasedBy == nil || *pr.ReleasedBy != store.ReleasedByNone {
			t.Errorf("site #7 tier %v released_by %v, want no tier and none", pr.Tier, pr.ReleasedBy)
		}
	})
}

// Without policies configured /policies lists none and every
// repository's policy is null.
func TestAPI_PolicyNone(t *testing.T) {
	a := newSeededAPI(t, seeded(t))
	got := get[gen.PolicyList](t, a, "/policies", a.platform)
	if len(got.Policies) != 0 || got.DefaultPolicy != nil || len(got.Items) != 3 || got.Items[0].Policy != nil {
		t.Errorf("policies = %+v", got)
	}
	if rp := get[gen.RepositoryPolicy](t, a, "/repositories/1/policy", a.platform); rp.Policy != nil || rp.Plan != nil {
		t.Errorf("repository policy = %+v", rp)
	}
}

// With the policy capability off a held branch's dashboard item carries
// no position, though a gate plan holds it.
func TestAPI_PolicyHeldCapabilityOff(t *testing.T) {
	a := newSeededAPI(t, policySeeded(t), func(o *boopapi.Options) {
		o.Policies = testPolicies()
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Effects: true}
	})
	got := get[gen.DashboardItemList](t, a, "/dashboard-items?repo=1", a.platform)
	for _, it := range got.Items {
		if it.Held != nil {
			t.Errorf("%s held = %+v, want none", it.Branch, it.Held)
		}
	}
}
