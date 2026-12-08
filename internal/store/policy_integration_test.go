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

package store_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// policyKindCases is policy.planned's apply case. Each plan is its own
// row, so the view is the newer plan's: an older plan recorded late
// adds its own row and leaves the newer one as it was.
func policyKindCases() []kindCase {
	const repo = 320
	planned := func(key string, at time.Time, mode string) store.Event {
		return ev(store.KindPolicyPlanned, key, at, repo, &store.PolicyPlanned{
			V: 1, RunID: key, Policy: "gated", Mode: "gate", EffectiveMode: mode,
		})
	}
	return []kindCase{{
		name: "policy.planned", role: storetest.RoleWorker,
		newer: planned("pp/new", newerAt, "gate"),
		older: planned("pp/old", olderAt, "annotate"),
		views: []view{{"policy_plans", fmt.Sprintf("repo_id = %d AND planned_at = '%s'", repo, newerAt.Format(time.RFC3339Nano))}},
		want:  `"effective_mode": "gate"`,
	}}
}

// prRelease reads a pull request's tier and released_by.
func prRelease(t *testing.T, f *effectFixture, repo int64, number int) (tier, by *string) {
	t.Helper()
	p := pool(t, f.srv.RoleDSN("boopd_ro"))
	err := p.QueryRow(t.Context(), `SELECT tier, released_by FROM pull_requests WHERE repo_id = $1 AND number = $2`,
		repo, number).Scan(&tier, &by)
	if err != nil {
		t.Fatal(err)
	}
	return tier, by
}

func str(p *string) string {
	if p == nil {
		return "<nil>"
	}
	return *p
}

// The worker reads a repository's policy facts; policy.planned records
// a plan, and each pull request takes its tier and released_by from the
// plan in force when it opened (IMPL-0007 15.8).
func TestPolicy_FactsPlansAndReleases(t *testing.T) {
	f := newEffectFixture(t)
	const repo, dbv = 701, "2026-12-05T06:20:24Z"
	f.repoWithBump(t, repo, 0)
	epss := 0.7
	adv := ev(store.KindAdvisoryUpdated, "adv/701", base, 0, &store.AdvisoryUpdated{
		V: 1, Source: "grype", ObservedAt: base,
		Advisories: []findings.Advisory{{ID: "CVE-2025-22869", Severity: findings.SeverityHigh, EPSS: &epss}},
	})
	if err := f.scan.Append(t.Context(), adv); err != nil {
		t.Fatal(err)
	}
	if err := f.scan.RecordPurlMatches(t.Context(), dbv, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}, cryptoTo: nil}); err != nil {
		t.Fatal(err)
	}
	f.pass(t, repo, dbv, base)
	dash := ev(store.KindDashboardUpdated, "dash/701", base.Add(time.Minute), repo, &store.DashboardUpdated{
		V: 1, Items: []store.DashboardItem{
			{Marker: "approve-branch", Branch: "renovate/crypto", Section: "Pending Approval", Title: "crypto"},
			{Marker: "approve-branch", Branch: "renovate/held", Section: "Pending Approval", Title: "held"},
		},
	})
	if err := f.ingest.Append(t.Context(), dash); err != nil {
		t.Fatal(err)
	}

	facts, err := f.worker.PolicyFacts(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Updates) != 1 || len(facts.Effects) != 1 {
		t.Fatalf("facts = %+v, want one update with one fix", facts)
	}
	fx := facts.Effects[0]
	if fx.Introduces || fx.Fix.AdvisoryID != "CVE-2025-22869" || fx.Fix.Severity != findings.SeverityHigh ||
		fx.Fix.EPSS != 0.7 || !fx.Fix.FirstSeen.Equal(base) {
		t.Errorf("effect = %+v, want the high fix with EPSS 0.7 first seen at base", fx)
	}
	if !facts.FindingsAt.Equal(base) || facts.DBVersion != dbv || facts.Previous != nil {
		t.Errorf("freshness = %v %q previous %v", facts.FindingsAt, facts.DBVersion, facts.Previous)
	}
	if seen := facts.DashboardSeen["renovate/crypto"]; !seen.Equal(base.Add(time.Minute)) {
		t.Errorf("dashboard seen = %v", seen)
	}

	// A pull request opened before any plan has no tier, and nothing
	// released it: none, not null (IMPL-0007 note of 2026-12-08).
	opened := func(key string, number int, branch string, at time.Time) store.Event {
		return ev(store.KindPROpened, key, at, repo, &store.PullRequest{
			V: 1, Number: number, Branch: branch, State: store.PRStateOpen, OpenedAt: &at, UpdatedAt: at,
		})
	}
	if err := f.ingest.Append(t.Context(), opened("pr/701/1", 1, "renovate/old", base.Add(2*time.Minute))); err != nil {
		t.Fatal(err)
	}
	if tier, by := prRelease(t, f, repo, 1); tier != nil || by == nil || *by != store.ReleasedByNone {
		t.Errorf("before a plan: tier %s released_by %s, want <nil> none", str(tier), str(by))
	}

	planAt := base.Add(time.Hour)
	planned := ev(store.KindPolicyPlanned, store.PolicyPlannedKey(repo, "run-1", "7"), planAt, repo, &store.PolicyPlanned{
		V: 1, RunID: "run-1", Policy: "gated", Mode: "gate", EffectiveMode: "gate",
		Plan: policy.Plan{
			Slots: 2, Reserved: 1, Overflow: 1, Open: 1, Free: 0,
			Released: []policy.Entry{
				{Branch: "renovate/old", Tier: policy.TierRoutine, Via: policy.ViaOpen},
				{Branch: "renovate/crypto", Tier: policy.TierCritical, Advisories: []string{"CVE-2025-22869"}, Via: policy.ViaSlot},
			},
			Held: []policy.Entry{{Branch: "renovate/held", Tier: policy.TierHigh, Reason: policy.HeldNoSlot}},
		},
		HeldTotal: 1,
	})
	if err := f.worker.Append(t.Context(), planned); err != nil {
		t.Fatal(err)
	}
	rec, err := f.worker.LatestPolicyPlan(t.Context(), repo)
	if err != nil || rec == nil || rec.Policy != "gated" || len(rec.Released) != 2 || len(rec.Held) != 1 ||
		rec.Released[1].Tier != policy.TierCritical || rec.HeldTotal != 1 || rec.Slots != 2 {
		t.Fatalf("LatestPolicyPlan = %+v, %v", rec, err)
	}

	// Released by the plan, held and ticked, an alert branch, and one the
	// plan did not name.
	tick := ev(store.KindDashboardTicked, "tick/701", planAt.Add(time.Minute), repo,
		&store.DashboardTicked{V: 1, Marker: "approve-branch", Branch: "renovate/held"})
	if err := f.ingest.Append(t.Context(), tick); err != nil {
		t.Fatal(err)
	}
	at := planAt.Add(2 * time.Minute)
	if err := f.ingest.Append(t.Context(),
		opened("pr/701/2", 2, "renovate/crypto", at),
		opened("pr/701/3", 3, "renovate/held", at),
		opened("pr/701/4", 4, "renovate/npm-lodash-vulnerability", at),
		opened("pr/701/5", 5, "renovate/other", at),
	); err != nil {
		t.Fatal(err)
	}
	for number, want := range map[int][2]string{
		2: {"critical", store.ReleasedByPolicy},
		3: {"high", store.ReleasedByTick},
		4: {"<nil>", store.ReleasedByAlert},
		5: {"<nil>", store.ReleasedByNone},
	} {
		if tier, by := prRelease(t, f, repo, number); str(tier) != want[0] || str(by) != want[1] {
			t.Errorf("PR %d: tier %s released_by %s, want %s %s", number, str(tier), str(by), want[0], want[1])
		}
	}

	// A newer plan drops plans more than 30 days older than it.
	later := ev(store.KindPolicyPlanned, store.PolicyPlannedKey(repo, "run-2", "7"), planAt.Add(31*24*time.Hour), repo,
		&store.PolicyPlanned{
			V: 1, RunID: "run-2", Policy: "gated", Mode: "gate", EffectiveMode: "annotate",
			FallbackReason: policy.FallbackDBStale,
		})
	if err := f.worker.Append(t.Context(), later); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := pool(t, f.srv.RoleDSN("boopd_ro")).QueryRow(t.Context(),
		`SELECT count(*) FROM policy_plans WHERE repo_id = $1`, repo).Scan(&n); err != nil || n != 1 {
		t.Errorf("plans after the newer one = %d, %v; want 1", n, err)
	}
	if rec, err := f.worker.LatestPolicyPlan(t.Context(), repo); err != nil || rec.FallbackReason != policy.FallbackDBStale ||
		rec.Released == nil || rec.Held == nil {
		t.Errorf("latest = %+v, %v; want the fallback with empty lists", rec, err)
	}
}
