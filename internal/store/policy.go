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

package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store/db"
)

// Security policy (DESIGN-0010 § Data Model, IMPL-0007 15.8): the
// event policy.planned, its apply, the facts PlanRun reads, and the
// tier and released_by of a pull request.

// MaxPlanHeld caps the held entries policy.planned records; HeldTotal
// keeps the full count.
const MaxPlanHeld = 100

// planKeep is how long a repository's plans are kept before its newest.
const planKeep = 30 * 24 * time.Hour

// What released a pull request (DESIGN-0010 § Endpoints).
const (
	ReleasedByPolicy = "policy"
	ReleasedByTick   = "tick"
	ReleasedByAlert  = "renovate-alert"
	ReleasedByNone   = "none"
)

// alertBranchSuffix ends the branch of one of Renovate's
// vulnerability-alert pull requests: its branchTopic is
// {{datasource}}-{{depNameSanitized}}-vulnerability.
const alertBranchSuffix = "-vulnerability"

// AlertBranch reports whether branch is one of Renovate's
// vulnerability-alert branches.
func AlertBranch(branch string) bool { return strings.HasSuffix(branch, alertBranchSuffix) }

// PolicyPlanned is policy.planned: what PlanRun decided for one run
// (DESIGN-0010 § Explaining a decision).
type PolicyPlanned struct {
	V int `json:"v"`
	// RunID is the RepoWorkflow run that asked for the plan.
	RunID string `json:"run_id,omitempty"`
	// Policy is the resolved policy's name, Mode its mode, and
	// EffectiveMode the mode the run ran under.
	Policy        string `json:"policy"`
	Mode          string `json:"mode"`
	EffectiveMode string `json:"effective_mode"`
	// FallbackReason is set when the run fell back to annotate.
	FallbackReason string `json:"fallback_reason,omitempty"`
	// NotEnforced is set when the repository's own config sets
	// dependencyDashboardApproval, so gate ran as prioritize.
	NotEnforced string `json:"not_enforced,omitempty"`
	// Plan is the release set and the held queue (held capped at
	// MaxPlanHeld); in prioritize mode Released lists the prioritized
	// branches and Held is empty.
	Plan policy.Plan `json:"plan"`
	// HeldTotal is the held count before the cap.
	HeldTotal int `json:"held_total"`
	// Unplanned are branches whose pull request opened since the
	// previous plan without that plan releasing them or a person ticking
	// them.
	Unplanned []string `json:"unplanned,omitempty"`
}

// Version implements Data.
func (d *PolicyPlanned) Version() int { return d.V }

// PolicyPlannedKey is policy.planned's key: one per repository, run and
// plan activity, so a retried activity records once.
func PolicyPlannedKey(repoID int64, runID, activityID string) string {
	return fmt.Sprintf("policy:%d:%s:%s", repoID, runID, activityID)
}

// applyPolicyPlanned records the plan, drops the repository's plans
// more than 30 days older than it, and sets the release of any pull
// request already recorded as opened since it: a plan applied after such
// a pull request (a rebuild replays in time order, appends need not
// arrive in it) decides it the same either way.
func applyPolicyPlanned(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*PolicyPlanned](e)
	if err != nil {
		return err
	}
	p := &d.Plan
	released, err := json.Marshal(orEmptyEntries(p.Released))
	if err != nil {
		return fmt.Errorf("encode released: %w", err)
	}
	held, err := json.Marshal(orEmptyEntries(p.Held))
	if err != nil {
		return fmt.Errorf("encode held: %w", err)
	}
	unplanned, err := json.Marshal(orEmptyStrings(d.Unplanned))
	if err != nil {
		return fmt.Errorf("encode unplanned: %w", err)
	}
	err = q.UpsertPolicyPlan(ctx, db.UpsertPolicyPlanParams{
		RepoID: e.RepoID, PlannedAt: e.OccurredAt, RunID: d.RunID, Policy: d.Policy,
		Mode: d.Mode, EffectiveMode: d.EffectiveMode, FallbackReason: d.FallbackReason, NotEnforced: d.NotEnforced,
		Slots: i32(p.Slots), Reserved: i32(p.Reserved), Overflow: i32(p.Overflow),
		Open: i32(p.Open), OpenSecurity: i32(p.OpenSecurity), Free: i32(p.Free),
		Released: released, Held: held, HeldTotal: i32(max(d.HeldTotal, len(p.Held))), Unplanned: unplanned,
	})
	if err != nil {
		return err
	}
	if err := q.DeleteOldPolicyPlans(ctx, db.DeleteOldPolicyPlansParams{RepoID: e.RepoID, Before: e.OccurredAt.Add(-planKeep)}); err != nil {
		return err
	}
	prs, err := q.PullRequestsOpenedSince(ctx, db.PullRequestsOpenedSinceParams{RepoID: e.RepoID, At: e.OccurredAt})
	if err != nil {
		return err
	}
	for i := range prs {
		if err := setPullRequestRelease(ctx, q, e.RepoID, int(prs[i].Number), prs[i].Branch, prs[i].OpenedAt); err != nil {
			return err
		}
	}
	return nil
}

func orEmptyEntries(es []policy.Entry) []policy.Entry {
	if es == nil {
		return []policy.Entry{}
	}
	return es
}

// setPullRequestRelease sets the pull request's tier and released_by
// from the plan in force when it opened (DESIGN-0010 § Telling
// Renovate). A plan that released the branch is policy; one that held it
// is a tick when the dashboard shows it ticked; one of Renovate's alert
// branches is renovate-alert; anything else is none, with or without a
// plan (DESIGN-0010's four values; IMPL-0007 note of 2026-12-08). The
// tier is null when no plan names the branch.
func setPullRequestRelease(ctx context.Context, q *db.Queries, repoID int64, number int, branch string, openedAt time.Time) error {
	tier, by, err := pullRequestRelease(ctx, q, repoID, branch, openedAt)
	if err != nil {
		return err
	}
	return q.SetPullRequestRelease(ctx, db.SetPullRequestReleaseParams{
		RepoID: repoID, Number: i32(number), Tier: tier, ReleasedBy: by,
	})
}

func pullRequestRelease(ctx context.Context, q *db.Queries, repoID int64, branch string, at time.Time) (tier, by *string, err error) {
	if branch == "" {
		return nil, new(ReleasedByNone), nil
	}
	plan, err := q.PolicyPlanAt(ctx, db.PolicyPlanAtParams{RepoID: repoID, At: at})
	if errors.Is(err, pgx.ErrNoRows) {
		if AlertBranch(branch) {
			return nil, new(ReleasedByAlert), nil
		}
		return nil, new(ReleasedByNone), nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("plan of %d at %s: %w", repoID, at, err)
	}
	released, err := findEntry(plan.Released, branch)
	if err != nil {
		return nil, nil, err
	}
	result := ReleasedByNone
	e := released
	switch {
	case AlertBranch(branch):
		result = ReleasedByAlert
	case e != nil && plan.EffectiveMode == string(policy.ModeGate):
		result = ReleasedByPolicy
	case e == nil:
		if e, err = findEntry(plan.Held, branch); err != nil {
			return nil, nil, err
		}
		if e != nil {
			ticked, err := q.BranchTicked(ctx, db.BranchTickedParams{RepoID: repoID, Branch: branch})
			if err != nil {
				return nil, nil, fmt.Errorf("ticked %s: %w", branch, err)
			}
			if ticked {
				result = ReleasedByTick
			}
		}
	}
	if e != nil {
		tier = new(e.Tier.String())
	}
	return tier, &result, nil
}

// findEntry is branch's entry in a plan's encoded list, or nil.
func findEntry(raw json.RawMessage, branch string) (*policy.Entry, error) {
	var es []policy.Entry
	if err := json.Unmarshal(raw, &es); err != nil {
		return nil, fmt.Errorf("decode plan entries: %w", err)
	}
	if i := slices.IndexFunc(es, func(e policy.Entry) bool { return e.Branch == branch }); i >= 0 {
		return &es[i], nil
	}
	return nil, nil //nolint:nilnil // not in the list
}

// PolicyEffect is one fix or introduction of a proposed update, as the
// tier reads it.
type PolicyEffect struct {
	effects.UpdateKey
	// Introduces is set for an introduction, else it is a fix.
	Introduces bool
	Fix        policy.Fix
}

// PolicyPR is the newest pull request of a branch.
type PolicyPR struct {
	Number   int
	State    string
	OpenedAt time.Time
	// MergedAt is nil unless it merged.
	MergedAt *time.Time
	// Tier and ReleasedBy are its release: Tier is empty when no plan
	// names the branch, and ReleasedBy is none when nothing released it.
	Tier, ReleasedBy string
}

// PolicyFacts are what PlanRun decides a repository's policy from.
type PolicyFacts struct {
	// Updates are the proposed updates with their matchers and fixes.
	Updates []effects.Proposed
	// Effects are the package fixes and introductions with severity,
	// known-exploited, EPSS and first seen.
	Effects []PolicyEffect
	// PullRequests is the newest pull request of each branch.
	PullRequests map[string]PolicyPR
	// DashboardSeen is when the dashboard first listed each branch.
	DashboardSeen map[string]time.Time
	// FindingsAt is the newest successful scan or import; zero for none.
	FindingsAt time.Time
	// DBVersion is the database build the newest effects were computed
	// against; empty for none.
	DBVersion string
	// Previous is the repository's newest plan; nil for none.
	Previous *PlanRecord
}

// PolicyFacts reads one repository's facts for PlanRun.
func (s *Store) PolicyFacts(ctx context.Context, repoID int64) (*PolicyFacts, error) {
	ups, err := s.AnnotationUpdates(ctx, repoID)
	if err != nil {
		return nil, err
	}
	q := db.New(s.pool)
	out := &PolicyFacts{Updates: ups, PullRequests: map[string]PolicyPR{}, DashboardSeen: map[string]time.Time{}}
	effs, err := q.PolicyEffects(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("policy effects of %d: %w", repoID, err)
	}
	for i := range effs {
		r := &effs[i]
		f := policy.Fix{AdvisoryID: r.AdvisoryID, Severity: findings.ParseSeverity(r.Severity), KEV: r.Kev, EPSS: r.Epss}
		if !r.FirstSeenAt.Equal(time.Unix(0, 0)) {
			f.FirstSeen = r.FirstSeenAt
		}
		out.Effects = append(out.Effects, PolicyEffect{
			UpdateKey:  effects.UpdateKey{Branch: r.Branch, PackageFile: r.PackageFile, PackageName: r.PackageName},
			Introduces: r.Effect == string(effects.Introduces), Fix: f,
		})
	}
	prs, err := q.PolicyPullRequests(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("pull requests of %d: %w", repoID, err)
	}
	for i := range prs {
		r := &prs[i]
		out.PullRequests[r.Branch] = PolicyPR{
			Number: int(r.Number), State: r.State, OpenedAt: r.OpenedAt, MergedAt: r.MergedAt, Tier: r.Tier, ReleasedBy: r.ReleasedBy,
		}
	}
	seen, err := q.PolicyDashboardSeen(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("dashboard of %d: %w", repoID, err)
	}
	for i := range seen {
		out.DashboardSeen[seen[i].Branch] = seen[i].FirstSeenAt
	}
	fresh, err := q.PolicyFreshness(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("freshness of %d: %w", repoID, err)
	}
	if !fresh.FindingsAt.Equal(time.Unix(0, 0)) {
		out.FindingsAt = fresh.FindingsAt
	}
	out.DBVersion = fresh.DbVersion
	if out.Previous, err = s.LatestPolicyPlan(ctx, repoID); err != nil {
		return nil, err
	}
	return out, nil
}

// PlanRecord is one policy_plans row.
type PlanRecord struct {
	RepoID                              int64
	PlannedAt                           time.Time
	RunID, Policy, Mode, EffectiveMode  string
	FallbackReason, NotEnforced         string
	Slots, Reserved, Overflow           int
	Open, OpenSecurity, Free, HeldTotal int
	Released, Held                      []policy.Entry
	Unplanned                           []string
}

// LatestPolicyPlan is a repository's newest plan; nil for none.
func (s *Store) LatestPolicyPlan(ctx context.Context, repoID int64) (*PlanRecord, error) {
	r, err := db.New(s.pool).LatestPolicyPlan(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no plan is not an error
	}
	if err != nil {
		return nil, fmt.Errorf("latest plan of %d: %w", repoID, err)
	}
	out := &PlanRecord{
		RepoID: r.RepoID, PlannedAt: r.PlannedAt, RunID: r.RunID, Policy: r.Policy, Mode: r.Mode,
		EffectiveMode: r.EffectiveMode, FallbackReason: r.FallbackReason, NotEnforced: r.NotEnforced,
		Slots: int(r.Slots), Reserved: int(r.Reserved), Overflow: int(r.Overflow), Open: int(r.Open),
		OpenSecurity: int(r.OpenSecurity), Free: int(r.Free), HeldTotal: int(r.HeldTotal),
	}
	for _, f := range []struct {
		raw json.RawMessage
		v   any
	}{{r.Released, &out.Released}, {r.Held, &out.Held}, {r.Unplanned, &out.Unplanned}} {
		if err := json.Unmarshal(f.raw, f.v); err != nil {
			return nil, fmt.Errorf("decode plan of %d: %w", repoID, err)
		}
	}
	return out, nil
}

// PolicyRepositories runs PolicyRepositories within scope, which
// replaces p's own: the onboarded repositories by slug with their newest
// plans, for /policies.
func (s *Store) PolicyRepositories(
	ctx context.Context, scope Scope, p *db.PolicyRepositoriesParams,
) ([]db.PolicyRepositoriesRow, error) {
	q := *p
	q.AllOwners, q.Owners = scope.All, scope.owners()
	rows, err := db.New(s.pool).PolicyRepositories(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list policy repositories: %w", err)
	}
	return rows, nil
}

// RepositorySlugs are the slugs of the onboarded repositories in scope,
// for counting what each policy covers.
func (s *Store) RepositorySlugs(ctx context.Context, scope Scope) ([]string, error) {
	slugs, err := db.New(s.pool).RepositorySlugs(ctx, db.RepositorySlugsParams{AllOwners: scope.All, Owners: scope.owners()})
	if err != nil {
		return nil, fmt.Errorf("list repository slugs: %w", err)
	}
	return slugs, nil
}

// GatePlan is the held queue of a repository's newest plan, which ran
// under gate.
type GatePlan struct {
	PlannedAt time.Time
	Free      int
	// Held is keyed by branch.
	Held map[string]policy.Entry
}

// LatestGatePlans are the newest plans of repoIDs that ran under gate,
// by repository; a repository whose newest plan ran under another mode,
// or that has none, is absent.
func (s *Store) LatestGatePlans(ctx context.Context, repoIDs []int64) (map[int64]*GatePlan, error) {
	out := map[int64]*GatePlan{}
	if len(repoIDs) == 0 {
		return out, nil
	}
	rows, err := db.New(s.pool).LatestGatePlans(ctx, repoIDs)
	if err != nil {
		return nil, fmt.Errorf("latest gate plans: %w", err)
	}
	for i := range rows {
		r := &rows[i]
		var held []policy.Entry
		if err := json.Unmarshal(r.Held, &held); err != nil {
			return nil, fmt.Errorf("decode plan of %d: %w", r.RepoID, err)
		}
		gp := &GatePlan{PlannedAt: r.PlannedAt, Free: int(r.Free), Held: make(map[string]policy.Entry, len(held))}
		for _, e := range held {
			gp.Held[e.Branch] = e
		}
		out[r.RepoID] = gp
	}
	return out, nil
}
