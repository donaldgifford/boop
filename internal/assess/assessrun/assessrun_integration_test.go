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

package assessrun_test

import (
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
	"github.com/donaldgifford/boop/internal/workflows"
)

var (
	quiet = slog.New(slog.NewTextHandler(io.Discard, nil))
	t0    = time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	day   = 24 * time.Hour
	// now is when the passes run: past every merge's revert window.
	now = t0.Add(20 * day)
)

const bot = "boop-bot[bot]"

// seeded is a store with the fleet the outcome fixtures need, written as
// the worker and ingest write it.
type seeded struct {
	owner          *pgxpool.Pool
	worker, ingest *store.Store
	scan           *store.Store
}

func newSeeded(t *testing.T) *seeded {
	t.Helper()
	srv := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), srv.OwnerDSN(), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	open := func(dsn string) *pgxpool.Pool {
		p, err := store.Open(t.Context(), dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		return p
	}
	return &seeded{
		owner:  open(srv.OwnerDSN()),
		worker: store.New(open(srv.RoleDSN(storetest.RoleWorker)), storetest.RoleWorker, nil),
		ingest: store.New(open(srv.RoleDSN(storetest.RoleIngest)), storetest.RoleIngest, nil),
		scan:   store.New(open(srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil),
	}
}

func ev(kind store.Kind, key string, at time.Time, repo int64, data store.Data) store.Event {
	return store.Event{Key: key, OccurredAt: at, Kind: kind, Source: store.SourceWorker, InstallationID: 1, RepoID: repo, Summary: key, Data: data}
}

var (
	lodash = store.BranchUpdate{
		Branch: "renovate/lodash", PackageFile: "package.json", PackageName: "lodash", Manager: "npm", Datasource: "npm",
		UpdateType: "patch", FromVersion: "4.17.20", ToVersion: "4.17.21", CurrentValue: "4.17.20", NewValue: "4.17.21",
	}
	react = store.BranchUpdate{
		Branch: "renovate/react", PackageFile: "package.json", PackageName: "react", Manager: "npm", Datasource: "npm",
		UpdateType: "major", FromVersion: "17.0.2", ToVersion: "18.3.1", CurrentValue: "^17.0.2", NewValue: "^18.3.1",
	}
	axios = store.BranchUpdate{
		Branch: "renovate/axios", PackageFile: "package.json", PackageName: "axios", Manager: "npm", Datasource: "npm",
		UpdateType: "minor", FromVersion: "1.6.0", ToVersion: "1.7.2",
	}
)

func (s *seeded) onboard(t *testing.T, repo int64) {
	t.Helper()
	e := ev(store.KindRepoOnboarded, fmt.Sprintf("on/%d", repo), t0.Add(-100*day), repo,
		&store.Repository{V: 1, Owner: "acme", Slug: fmt.Sprintf("acme/r%d", repo)})
	if err := s.worker.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

// run records a run that started at at with the updates (their PR
// numbers set) and lodash at lodashAt.
func (s *seeded) run(t *testing.T, repo int64, key string, at time.Time, lodashAt string, ups ...store.BranchUpdate) {
	t.Helper()
	e := ev(store.KindRunFinished, key, at.Add(time.Minute), repo, &store.RunFinished{
		V:          1,
		RunID:      key,
		Owner:      "acme",
		Slug:       fmt.Sprintf("acme/r%d", repo),
		StartedAt:  at,
		FinishedAt: at.Add(time.Minute),
		Outcome:    store.RunSucceeded,
		Updates:    ups,
		Dependencies: []store.Dependency{
			{Manager: "npm", PackageFile: "package.json", PackageName: "lodash", Datasource: "npm", CurrentVersion: lodashAt},
		},
	})
	if err := s.worker.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

func with(u *store.BranchUpdate, pr int) store.BranchUpdate {
	out := *u
	out.PRNumber = pr
	return out
}

// pr records a pull request opened at opened and, unless open, merged
// or closed at at, as ingest would.
func (s *seeded) pr(t *testing.T, repo int64, number int, branch, state string, opened, at time.Time) {
	t.Helper()
	add, del, files := 3, 3, 2
	d := &store.PullRequest{
		V: 1, Number: number, Branch: branch, State: store.PRStateOpen, Title: "Update " + branch, OpenedAt: &opened,
		UpdatedAt: opened, Additions: &add, Deletions: &del, ChangedFiles: &files, Author: bot,
	}
	events := []store.Event{ev(store.KindPROpened, fmt.Sprintf("pr/%d/%d/opened", repo, number), opened, repo, d)}
	if state != store.PRStateOpen {
		c := *d
		c.State, c.UpdatedAt, c.ClosedAt = state, at, &at
		kind := store.KindPRClosed
		if state == store.PRStateMerged {
			c.MergedAt, kind = &at, store.KindPRMerged
		}
		events = append(events, ev(kind, fmt.Sprintf("pr/%d/%d/%s", repo, number, state), at, repo, &c))
	}
	for i := range events {
		events[i].Source, events[i].PRNumber = store.SourceWebhook, number
	}
	if err := s.ingest.Append(t.Context(), events...); err != nil {
		t.Fatal(err)
	}
}

// push records a push to a pull request's branch by login.
func (s *seeded) push(t *testing.T, repo int64, number int, branch, login, typ string, at time.Time) {
	t.Helper()
	e := ev(store.KindPRSynchronized, fmt.Sprintf("pr/%d/%d/push/%s", repo, number, login), at, repo, &store.PullRequest{
		V: 1, Number: number, Branch: branch, State: store.PRStateOpen, UpdatedAt: at, Author: bot,
	})
	e.Source, e.PRNumber, e.Actor = store.SourceWebhook, number, store.Actor{Login: login, Type: typ}
	if err := s.ingest.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

// checks records the reconcile's read of a pull request's checks.
func (s *seeded) checks(t *testing.T, repo int64, number int, branch, ci string, opened time.Time) {
	t.Helper()
	e := ev(store.KindPRSynced, fmt.Sprintf("reconcile/%d/%d", repo, number), opened.Add(time.Hour), repo, &store.PullRequest{
		V: 1, Number: number, Branch: branch, State: store.PRStateOpen, Title: "Update " + branch, OpenedAt: &opened,
		UpdatedAt: opened, Checks: ci,
	})
	e.PRNumber = number
	if err := s.worker.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

// seed is the fleet: the same lodash bump open in r1, merged after a
// human fix-up in r2, merged and reverted in r3; a clean react major in
// r2 and the same one open in r1; in r4 an axios pull request closed
// unmerged and another open for 70 days.
func (s *seeded) seed(t *testing.T) {
	t.Helper()
	for repo := int64(1); repo <= 4; repo++ {
		s.onboard(t, repo)
	}
	merged := t0.Add(time.Hour)
	s.run(t, 1, "run-1", t0, "4.17.20", with(&lodash, 1), with(&react, 2))
	s.run(t, 2, "run-2", t0, "4.17.20", with(&lodash, 5), with(&react, 6))
	s.run(t, 3, "run-3", t0, "4.17.20", with(&lodash, 7))
	s.run(t, 4, "run-4", t0.Add(-80*day), "", with(&axios, 3))

	s.pr(t, 1, 1, lodash.Branch, store.PRStateOpen, t0, t0)
	s.checks(t, 1, 1, lodash.Branch, assess.CISuccess, t0)
	s.pr(t, 1, 2, react.Branch, store.PRStateOpen, t0, t0)

	s.pr(t, 2, 5, lodash.Branch, store.PRStateMerged, t0, merged)
	s.push(t, 2, 5, lodash.Branch, bot, "bot", t0.Add(10*time.Minute))
	s.push(t, 2, 5, lodash.Branch, "alice", "user", t0.Add(20*time.Minute))
	s.pr(t, 2, 6, react.Branch, store.PRStateMerged, t0, merged)
	s.run(t, 2, "run-2b", t0.Add(2*day), "4.17.21")

	s.pr(t, 3, 7, lodash.Branch, store.PRStateMerged, t0, merged)
	// Two days later the lockfile is back at 4.17.20, and Renovate
	// proposes the bump again.
	s.run(t, 3, "run-3b", t0.Add(2*day), "4.17.20", with(&lodash, 0))

	s.pr(t, 4, 3, axios.Branch, store.PRStateClosed, t0.Add(-80*day), t0.Add(-75*day))
	s.pr(t, 4, 4, "renovate/other", store.PRStateOpen, t0.Add(-70*day), t0)
}

// pass runs one AssessWorkflow pass as the workflow does: pages of
// ComputeSignals, each recorded; it returns how many it recorded.
func pass(t *testing.T, a *assessrun.Activities, req *workflows.AssessRequest, limit int) int {
	t.Helper()
	in := &workflows.ComputeSignalsInput{AssessRequest: *req, Limit: limit}
	n := 0
	for {
		page, err := a.ComputeSignals(t.Context(), in)
		if err != nil {
			t.Fatalf("ComputeSignals: %v", err)
		}
		if len(page.Assessed) > 0 {
			res, err := a.RecordAssessment(t.Context(), &workflows.RecordAssessmentInput{Assessed: page.Assessed, ComputedAt: page.ComputedAt})
			if err != nil {
				t.Fatalf("RecordAssessment: %v", err)
			}
			n += res.Assessed + res.Outcomes
		}
		if !page.More {
			return n
		}
		in.AfterRepo, in.AfterNumber = page.AfterRepo, page.AfterNumber
	}
}

func (s *seeded) count(t *testing.T, q string, args ...any) int {
	t.Helper()
	var n int
	if err := s.owner.QueryRow(t.Context(), q, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (s *seeded) outcome(t *testing.T, repo int64, number int) (outcome string, final bool, humans int) {
	t.Helper()
	err := s.owner.QueryRow(t.Context(), `SELECT outcome, final, human_commits FROM update_outcomes WHERE repo_id = $1 AND number = $2`,
		repo, number).Scan(&outcome, &final, &humans)
	if err != nil {
		t.Fatalf("outcome of %d#%d: %v", repo, number, err)
	}
	return outcome, final, humans
}

func (s *seeded) state(t *testing.T) string {
	t.Helper()
	var out string
	err := s.owner.QueryRow(t.Context(), `SELECT
		(SELECT coalesce(jsonb_agg(p ORDER BY repo_id, number), '[]') FROM pr_signals p)::text ||
		(SELECT coalesce(jsonb_agg(o ORDER BY repo_id, number), '[]') FROM update_outcomes o)::text`).Scan(&out)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestAssess_SeededStore is Phase 16's success criteria over a seeded
// store: every open pull request has signals and every closed one an
// outcome; the outcome fixtures, with a revert and a human fix-up,
// land as defined; the fleet signal counts the other repositories; a
// pass that changes nothing records nothing; and a rebuild ends the same
// (IMPL-0007 16.4 to 16.8).
func TestAssess_SeededStore(t *testing.T) {
	s := newSeeded(t)
	s.seed(t)
	// Each page a second later, as passes are: an event's key carries
	// its page's time.
	clock := now
	a := assessrun.New(&assessrun.Deps{Store: s.scan, Logger: quiet, Now: func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}})

	// Small pages, so the pass pages. The second pass sees the first's
	// signals of the merged pull requests in the fleet counts.
	if n := pass(t, a, &workflows.AssessRequest{All: true}, 2); n == 0 {
		t.Fatal("the first pass recorded nothing")
	}
	pass(t, a, &workflows.AssessRequest{All: true}, 2)

	if n := s.count(t, `SELECT count(*) FROM pull_requests pr WHERE pr.state = 'open'
		AND NOT EXISTS (SELECT 1 FROM pr_signals s WHERE s.repo_id = pr.repo_id AND s.number = pr.number)`); n != 0 {
		t.Errorf("%d open pull requests have no signals", n)
	}
	if n := s.count(t, `SELECT count(*) FROM pull_requests pr WHERE pr.state <> 'open'
		AND NOT EXISTS (SELECT 1 FROM update_outcomes o WHERE o.repo_id = pr.repo_id AND o.number = pr.number)`); n != 0 {
		t.Errorf("%d closed pull requests have no outcome", n)
	}

	for _, c := range []struct {
		repo   int64
		number int
		want   string
		final  bool
		humans int
	}{
		{2, 5, assess.OutcomeFixedUp, true, 1},
		{2, 6, assess.OutcomeClean, true, 0},
		{3, 7, assess.OutcomeReverted, true, 0},
		{4, 3, assess.OutcomeAbandoned, true, 0},
		{4, 4, assess.OutcomeAbandoned, false, 0},
	} {
		got, final, humans := s.outcome(t, c.repo, c.number)
		if got != c.want || final != c.final || humans != c.humans {
			t.Errorf("%d#%d outcome = %s final %v humans %d, want %s final %v humans %d",
				c.repo, c.number, got, final, humans, c.want, c.final, c.humans)
		}
	}
	if n := s.count(t, `SELECT count(*) FROM update_outcomes WHERE repo_id = 1`); n != 0 {
		t.Errorf("r1's pull requests, open for less than 60 days, have %d outcomes", n)
	}

	// r1's lodash bump: merged in r2 and r3, reverted in r3; checks and
	// shape from the reconcile and the webhook.
	var merged, reverted, closed int
	var ci, shape, typ string
	err := s.owner.QueryRow(t.Context(), `SELECT fleet_merged, fleet_reverted, fleet_closed, ci, diff_shape, update_type
		FROM pr_signals WHERE repo_id = 1 AND number = 1`).Scan(&merged, &reverted, &closed, &ci, &shape, &typ)
	if err != nil {
		t.Fatal(err)
	}
	if merged != 2 || reverted != 1 || closed != 0 || ci != assess.CISuccess || shape != assess.ShapeManifestLockfile || typ != "patch" {
		t.Errorf("r1#1 signals: merged %d reverted %d closed %d ci %s shape %s type %s; want 2, 1, 0, success, %s, patch",
			merged, reverted, closed, ci, shape, typ, assess.ShapeManifestLockfile)
	}
	var majors int
	if err := s.owner.QueryRow(t.Context(), `SELECT majors, fleet_merged FROM pr_signals WHERE repo_id = 1 AND number = 2`).
		Scan(&majors, &merged); err != nil {
		t.Fatal(err)
	}
	if majors != 1 || merged != 1 {
		t.Errorf("r1#2 signals: majors %d, fleet merged %d; want 1 and 1 (r2's clean merge)", majors, merged)
	}

	// Nothing changed: nothing is recorded.
	before := s.state(t)
	if n := pass(t, a, &workflows.AssessRequest{All: true}, 100); n != 0 {
		t.Errorf("a pass over an unchanged store recorded %d events", n)
	}
	if n := pass(t, a, &workflows.AssessRequest{RepoIDs: []int64{1}}, 100); n != 0 {
		t.Errorf("a pass over r1 recorded %d events", n)
	}

	if _, err := store.Rebuild(t.Context(), s.owner, nil, 7, quiet); err != nil {
		t.Fatalf("Rebuild: %v", err)
	}
	if after := s.state(t); after != before {
		t.Errorf("rebuilt assessment differs:\n incremental %s\n     rebuilt %s", before, after)
	}
}

// A merge inside its revert window is provisional, and a revert later
// inside it replaces it with a final reverted (IMPL-0007 16.5).
func TestAssess_ProvisionalThenReverted(t *testing.T) {
	s := newSeeded(t)
	s.onboard(t, 9)
	s.run(t, 9, "run-9", t0, "4.17.20", with(&lodash, 1))
	merged := t0.Add(time.Hour)
	s.pr(t, 9, 1, lodash.Branch, store.PRStateMerged, t0, merged)

	clock := merged.Add(day)
	a := assessrun.New(&assessrun.Deps{Store: s.scan, Logger: quiet, Now: func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	}})
	pass(t, a, &workflows.AssessRequest{RepoIDs: []int64{9}}, 100)
	if got, final, _ := s.outcome(t, 9, 1); got != assess.OutcomeClean || final {
		t.Fatalf("inside the window: %s final %v, want clean, provisional", got, final)
	}

	s.run(t, 9, "run-9b", merged.Add(3*day), "4.17.19")
	clock = merged.Add(4 * day)
	pass(t, a, &workflows.AssessRequest{All: true}, 100)
	if got, final, _ := s.outcome(t, 9, 1); got != assess.OutcomeReverted || !final {
		t.Errorf("after a re-pin: %s final %v, want reverted, final", got, final)
	}
	// Final: no later pass looks at it again.
	clock = merged.Add(30 * day)
	if n := pass(t, a, &workflows.AssessRequest{All: true}, 100); n != 0 {
		t.Errorf("a pass after the final outcome recorded %d events", n)
	}
}
