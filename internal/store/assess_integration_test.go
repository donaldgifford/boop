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

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

func assessKindCases() []kindCase {
	const repo = 330
	assessed := func(key string, at time.Time, ci string) store.Event {
		e := ev(store.KindUpdateAssessed, key, at, repo, &store.UpdateAssessed{
			V: 1, Number: 4, Branch: "renovate/x", ComputedAt: at, Digest: key,
			Signals: assess.Signals{UpdateType: "minor", DiffShape: assess.ShapeManifest, CI: ci, Updates: []assess.Update{}},
		})
		e.PRNumber = 4
		return e
	}
	outcome := func(key string, at time.Time, o string) store.Event {
		e := ev(store.KindUpdateOutcome, key, at, repo, &store.UpdateOutcome{
			V: 1, Number: 4, Outcome: assess.Outcome{Outcome: o, DecidedAt: base, Final: true, Evidence: []string{"pr/330/4"}},
			RecordedAt: at,
		})
		e.PRNumber = 4
		return e
	}
	return []kindCase{
		{
			name: "update.assessed", role: storetest.RoleScan,
			newer: assessed("ua/new", newerAt, assess.CISuccess),
			older: assessed("ua/old", olderAt, assess.CIFailure),
			views: []view{{"pr_signals", fmt.Sprintf("repo_id = %d", repo)}},
			want:  `"ci": "success"`,
		},
		{
			name: "update.outcome", role: storetest.RoleScan,
			newer: outcome("uo/new", newerAt, assess.OutcomeReverted),
			older: outcome("uo/old", olderAt, assess.OutcomeClean),
			views: []view{{"update_outcomes", fmt.Sprintf("repo_id = %d", repo)}},
			want:  `"outcome": "reverted"`,
		},
	}
}

// assessPR records a bot pull request in state at at, as ingest
// would.
func assessPR(t *testing.T, f *effectFixture, repo int64, number int, state string, at time.Time) {
	t.Helper()
	opened := base
	d := &store.PullRequest{
		V: 1, Number: number, Branch: "renovate/crypto", State: state, Title: "Update crypto", OpenedAt: &opened, UpdatedAt: at,
		Author: "boop-bot[bot]",
	}
	switch state {
	case store.PRStateMerged:
		d.MergedAt, d.ClosedAt = &at, &at
	case store.PRStateClosed:
		d.ClosedAt = &at
	}
	kind := store.KindPROpened
	if state != store.PRStateOpen {
		kind = store.KindPRClosed
		if state == store.PRStateMerged {
			kind = store.KindPRMerged
		}
	}
	e := ev(kind, fmt.Sprintf("pr/%d/%d/%s", repo, number, state), at, repo, d)
	e.Source, e.PRNumber = store.SourceWebhook, number
	if err := f.ingest.Append(t.Context(), e); err != nil {
		t.Fatal(err)
	}
}

// The reads ComputeSignals makes: candidates, the updates of a branch
// and of a merged pull request's run, the fleet, the outcome evidence
// and the release notes (IMPL-0007 16.4, 16.5).
func TestAssess_Reads(t *testing.T) {
	f := newEffectFixture(t)
	f.repoWithBump(t, 501, 7)
	f.repoWithBump(t, 502, 3)
	assessPR(t, f, 501, 7, store.PRStateOpen, base)
	assessPR(t, f, 502, 3, store.PRStateMerged, base.Add(time.Hour))

	// A human pushes to the open one.
	push := ev(store.KindPRSynchronized, "pr/501/7/push", base.Add(time.Minute), 501, &store.PullRequest{
		V: 1, Number: 7, Branch: "renovate/crypto", State: "open", Author: "boop-bot[bot]", UpdatedAt: base.Add(time.Minute),
	})
	push.Source, push.PRNumber, push.Actor = store.SourceWebhook, 7, store.Actor{Login: "alice", Type: store.ActorUser}
	if err := f.ingest.Append(t.Context(), push); err != nil {
		t.Fatal(err)
	}

	cands, err := f.scan.AssessCandidates(t.Context(), nil, 0, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 2 || cands[0].RepoID != 501 || cands[1].State != store.PRStateMerged {
		t.Fatalf("AssessCandidates = %+v, want 501#7 open and 502#3 merged", cands)
	}
	page, err := f.scan.AssessCandidates(t.Context(), []int64{502}, 0, 0, 10)
	if err != nil || len(page) != 1 {
		t.Fatalf("AssessCandidates(502) = %v, %v", page, err)
	}

	ups, err := f.scan.AssessBranchUpdates(t.Context(), []store.RepoBranch{{RepoID: 501, Branch: "renovate/crypto"}})
	if err != nil {
		t.Fatal(err)
	}
	if u := ups[store.RepoBranch{RepoID: 501, Branch: "renovate/crypto"}]; len(u) != 1 || u[0].PurlTo != cryptoTo {
		t.Errorf("AssessBranchUpdates = %+v, want the crypto bump", ups)
	}
	runUps, err := f.scan.RunUpdates(t.Context(), 502, "renovate/crypto", base.Add(time.Hour))
	if err != nil || len(runUps) != 1 || runUps[0].To != "v0.35.0" || runUps[0].PurlFrom != cryptoFrom {
		t.Errorf("RunUpdates = %+v, %v; want the crypto bump with its purls", runUps, err)
	}

	stateKey, pushes, runs, err := f.scan.OutcomeEvidence(t.Context(), &cands[1])
	if err != nil {
		t.Fatal(err)
	}
	if stateKey != "pr/502/3/merged" || len(pushes) != 0 || len(runs) != 0 {
		t.Errorf("OutcomeEvidence(merged) = %q, %v, %v", stateKey, pushes, runs)
	}
	_, pushes, _, err = f.scan.OutcomeEvidence(t.Context(), &cands[0])
	if err != nil || len(pushes) != 1 || !pushes[0].Human() {
		t.Errorf("OutcomeEvidence(open) pushes = %+v, %v; want alice's", pushes, err)
	}

	// Once 502#3 is assessed, it is the fleet history of 501#7's update.
	key := assess.UpdateKey{Datasource: "go", PackageName: "golang.org/x/crypto", From: "v0.31.0", To: "v0.35.0"}
	at := base.Add(2 * time.Hour)
	sig := ev(store.KindUpdateAssessed, "assess/502/3", at, 502, &store.UpdateAssessed{
		V: 1, Number: 3, Branch: "renovate/crypto", ComputedAt: at, Digest: "x",
		Signals: assess.Signals{Updates: []assess.Update{{
			PackageFile: "go.mod", PackageName: key.PackageName, Datasource: key.Datasource, From: key.From, To: key.To,
		}}},
	})
	sig.PRNumber = 3
	if err := f.scan.Append(t.Context(), sig); err != nil {
		t.Fatal(err)
	}
	fleet, err := f.scan.FleetPullRequests(t.Context(), key)
	if err != nil || len(fleet) != 1 || fleet[0].State != store.PRStateMerged {
		t.Errorf("FleetPullRequests = %+v, %v; want 502#3 merged", fleet, err)
	}

	got, err := f.scan.PullRequestAssessments(t.Context(), []store.PRRef{{RepoID: 502, Number: 3}, {RepoID: 501, Number: 7}})
	if err != nil {
		t.Fatal(err)
	}
	if a := got[store.PRRef{RepoID: 502, Number: 3}]; a == nil || a.Signals == nil || len(a.Signals.Updates) != 1 || a.Outcome != nil {
		t.Errorf("PullRequestAssessments(502#3) = %+v, want its signals and no outcome", a)
	}
	if _, ok := got[store.PRRef{RepoID: 501, Number: 7}]; ok {
		t.Error("PullRequestAssessments has 501#7, which has neither")
	}

	notes, err := f.scan.ReleaseNotes(t.Context(), 501, 7)
	if err != nil || notes != "" {
		t.Errorf("ReleaseNotes with no delivery = %q, %v", notes, err)
	}
}
