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
	"fmt"
	"strconv"
	"time"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store/db"
)

// applyUpdateAssessed keeps a pull request's newest signals (DESIGN-0011
// § Data Model); older signals change nothing.
func applyUpdateAssessed(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*UpdateAssessed](e)
	if err != nil {
		return err
	}
	s := &d.Signals
	updates, err := jsonValue(s.Updates, "[]")
	if err != nil {
		return err
	}
	number := d.Number
	if number == 0 {
		number = e.PRNumber
	}
	var class []byte
	if d.Classification != nil {
		if class, err = json.Marshal(d.Classification); err != nil {
			return err
		}
	}
	p := db.UpsertPRSignalsParams{
		RepoID: e.RepoID, Number: i32(number), Branch: d.Branch, UpdateType: s.UpdateType,
		Additions: i32p(s.Additions), Deletions: i32p(s.Deletions), ChangedFiles: i32p(s.ChangedFiles),
		DiffShape: orString(s.DiffShape, assess.ShapeUnknown), Ci: orString(s.CI, assess.CIUnknown),
		FleetMerged: i32(s.Fleet.Merged), FleetReverted: i32(s.Fleet.Reverted), FleetClosed: i32(s.Fleet.Closed),
		FleetOpen: i32(s.Fleet.Open), FleetOpenSince: s.Fleet.OpenSince,
		Fixes: i32p(s.Fixes), Introduces: i32p(s.Introduces), Updates: updates, Digest: d.Digest,
		Classification: class, ComputedAt: orTime(d.ComputedAt, e.OccurredAt),
	}
	if s.Distance != nil {
		p.Majors, p.Minors, p.Patches = i32p(&s.Distance.Majors), i32p(&s.Distance.Minors), i32p(&s.Distance.Patches)
	}
	return q.UpsertPRSignals(ctx, p)
}

// applyUpdateOutcome keeps a pull request's newest outcome; an older
// one changes nothing.
func applyUpdateOutcome(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*UpdateOutcome](e)
	if err != nil {
		return err
	}
	number := d.Number
	if number == 0 {
		number = e.PRNumber
	}
	evidence := d.Evidence
	if evidence == nil {
		evidence = []string{}
	}
	return q.UpsertUpdateOutcome(ctx, db.UpsertUpdateOutcomeParams{
		RepoID: e.RepoID, Number: i32(number), Outcome: d.Outcome.Outcome, DecidedAt: d.DecidedAt, Final: d.Final,
		HumanCommits: i32(d.HumanCommits), Evidence: evidence, RecordedAt: orTime(d.RecordedAt, e.OccurredAt),
	})
}

func orString(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

// AssessCandidate is one pull request an assessment pass looks at, with
// what is recorded of it.
type AssessCandidate struct {
	RepoID   int64
	Number   int
	Branch   string
	State    string
	OpenedAt *time.Time
	MergedAt *time.Time
	ClosedAt *time.Time
	// Additions, Deletions, ChangedFiles and Checks are what GitHub last
	// said; Checks is empty until the reconcile reads it.
	Additions, Deletions, ChangedFiles *int
	Checks                             string
	// SignalsDigest is the digest of its recorded signals, empty for
	// none; StoredUpdates are their updates.
	SignalsDigest string
	StoredUpdates []assess.Update
	// Outcome is its recorded outcome, nil for none.
	Outcome *assess.Outcome
	// Classification is its recorded classification pointer, nil for
	// none.
	Classification *assess.ClassificationRef
}

// AssessCandidates pages the pull requests a pass looks at, after
// (afterRepo, afterNumber): every open one, every one with no signals,
// and every one whose outcome is not final. A nil repoIDs is every
// repository.
func (s *Store) AssessCandidates(ctx context.Context, repoIDs []int64, afterRepo int64, afterNumber, limit int) ([]AssessCandidate, error) {
	rows, err := db.New(s.pool).AssessCandidates(ctx, db.AssessCandidatesParams{
		RepoIds: repoIDs, AfterRepo: afterRepo, AfterNumber: i32(afterNumber), Lim: i32(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("read assessment candidates: %w", err)
	}
	out := make([]AssessCandidate, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		c := AssessCandidate{
			RepoID: r.RepoID, Number: int(r.Number), Branch: r.Branch, State: r.State,
			OpenedAt: r.OpenedAt, MergedAt: r.MergedAt, ClosedAt: r.ClosedAt,
			Additions: intp(r.Additions), Deletions: intp(r.Deletions), ChangedFiles: intp(r.ChangedFiles),
			Checks: deref(r.Checks), SignalsDigest: deref(r.SignalsDigest),
		}
		if len(r.SignalsUpdates) > 0 {
			if err := json.Unmarshal(r.SignalsUpdates, &c.StoredUpdates); err != nil {
				return nil, fmt.Errorf("decode signals of %d#%d: %w", r.RepoID, r.Number, err)
			}
		}
		if len(r.SignalsClassification) > 0 {
			if err := json.Unmarshal(r.SignalsClassification, &c.Classification); err != nil {
				return nil, fmt.Errorf("decode classification of %d#%d: %w", r.RepoID, r.Number, err)
			}
		}
		if r.Outcome != nil && r.OutcomeDecidedAt != nil {
			c.Outcome = &assess.Outcome{
				Outcome: *r.Outcome, DecidedAt: *r.OutcomeDecidedAt, Final: r.OutcomeFinal != nil && *r.OutcomeFinal,
				HumanCommits: int(deref(r.OutcomeHumanCommits)), Evidence: r.OutcomeEvidence,
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// RepoBranch is one branch of one repository.
type RepoBranch struct {
	RepoID int64
	Branch string
}

// AssessUpdate is one proposed update as the assessment reads it.
type AssessUpdate struct {
	assess.Update
	CurrentValue, NewValue string
}

// AssessBranchUpdates are the proposed updates on branches, by branch.
func (s *Store) AssessBranchUpdates(ctx context.Context, branches []RepoBranch) (map[RepoBranch][]AssessUpdate, error) {
	out := map[RepoBranch][]AssessUpdate{}
	if len(branches) == 0 {
		return out, nil
	}
	ids, names := splitBranches(branches)
	rows, err := db.New(s.pool).AssessBranchUpdates(ctx, db.AssessBranchUpdatesParams{RepoIds: ids, Branches: names})
	if err != nil {
		return nil, fmt.Errorf("read branch updates: %w", err)
	}
	for i := range rows {
		r := &rows[i]
		k := RepoBranch{r.RepoID, r.Branch}
		out[k] = append(out[k], AssessUpdate{
			Update: assess.Update{
				PackageFile: r.PackageFile, PackageName: r.PackageName, DepName: r.DepName, Manager: r.Manager,
				Datasource: r.Datasource, UpdateType: r.UpdateType, From: r.FromVersion, To: r.ToVersion,
				PurlFrom: deref(r.PurlFrom), PurlTo: deref(r.PurlTo),
			},
			CurrentValue: r.CurrentValue, NewValue: r.NewValue,
		})
	}
	return out, nil
}

// RunUpdates are the updates the newest run.finished up to before
// proposed on a branch: a merged or closed pull request's, once its
// branch has left branch_updates. None when no run proposed one.
func (s *Store) RunUpdates(ctx context.Context, repoID int64, branch string, before time.Time) ([]AssessUpdate, error) {
	rows, err := db.New(s.pool).RunUpdatesForBranch(ctx, db.RunUpdatesForBranchParams{RepoID: &repoID, Before: before, Branch: branch})
	if err != nil {
		return nil, fmt.Errorf("read run updates of %d %s: %w", repoID, branch, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	var d RunFinished
	if err := json.Unmarshal(rows[0], &d); err != nil {
		return nil, fmt.Errorf("decode run.finished of %d: %w", repoID, err)
	}
	var out []AssessUpdate
	for i := range d.Updates {
		u := &d.Updates[i]
		if u.Branch != branch {
			continue
		}
		out = append(out, AssessUpdate{
			Update: assess.Update{
				PackageFile: u.PackageFile, PackageName: u.PackageName, DepName: u.DepName, Manager: u.Manager,
				Datasource: u.Datasource, UpdateType: u.UpdateType, From: u.FromVersion, To: u.ToVersion,
				PurlFrom: deref(purlOf(u.Datasource, u.PackageName, u.FromVersion)),
				PurlTo:   deref(purlOf(u.Datasource, u.PackageName, u.ToVersion)),
			},
			CurrentValue: u.CurrentValue, NewValue: u.NewValue,
		})
	}
	return out, nil
}

// BranchEffectCount is what a branch's updates fix and introduce.
type BranchEffectCount struct {
	Fixes, Introduces int
}

// AssessBranchEffects counts the advisories each branch fixes and
// introduces; a branch with no effect has no entry.
func (s *Store) AssessBranchEffects(ctx context.Context, branches []RepoBranch) (map[RepoBranch]BranchEffectCount, error) {
	out := map[RepoBranch]BranchEffectCount{}
	if len(branches) == 0 {
		return out, nil
	}
	ids, names := splitBranches(branches)
	rows, err := db.New(s.pool).AssessBranchEffects(ctx, db.AssessBranchEffectsParams{RepoIds: ids, Branches: names})
	if err != nil {
		return nil, fmt.Errorf("read branch effects: %w", err)
	}
	for i := range rows {
		out[RepoBranch{rows[i].RepoID, rows[i].Branch}] = BranchEffectCount{Fixes: int(rows[i].Fixes), Introduces: int(rows[i].Introduces)}
	}
	return out, nil
}

// FleetPullRequests are the assessed pull requests that carried an
// update, across the fleet.
func (s *Store) FleetPullRequests(ctx context.Context, key assess.UpdateKey) ([]assess.FleetPR, error) {
	needle, err := json.Marshal([]assess.UpdateKey{key})
	if err != nil {
		return nil, err
	}
	rows, err := db.New(s.pool).FleetPullRequests(ctx, needle)
	if err != nil {
		return nil, fmt.Errorf("read fleet of %s %s: %w", key.Datasource, key.PackageName, err)
	}
	out := make([]assess.FleetPR, 0, len(rows))
	for i := range rows {
		out = append(out, assess.FleetPR{
			RepoID: rows[i].RepoID, Number: int(rows[i].Number), State: rows[i].State,
			OpenedAt: rows[i].OpenedAt, Outcome: deref(rows[i].Outcome),
		})
	}
	return out, nil
}

// revertSlack covers a run that started inside the revert window and
// finished after it.
const revertSlack = 24 * time.Hour

// OutcomeEvidence reads the events an outcome is decided from: the
// first that recorded the pull request in its state, the pushes to its
// branch and, for a merge, the repository's runs inside the revert
// window.
func (s *Store) OutcomeEvidence(ctx context.Context, c *AssessCandidate) (stateKey string, pushes []assess.Push, runs []assess.Run, err error) {
	q := db.New(s.pool)
	repo, number := c.RepoID, i32(c.Number)
	if c.State != assess.StateOpen {
		keys, err := q.PullRequestStateEvent(ctx, db.PullRequestStateEventParams{RepoID: &repo, Number: &number, State: c.State})
		if err != nil {
			return "", nil, nil, fmt.Errorf("read state event of %d#%d: %w", c.RepoID, c.Number, err)
		}
		if len(keys) > 0 {
			stateKey = keys[0]
		}
	}
	rows, err := q.PullRequestPushes(ctx, db.PullRequestPushesParams{RepoID: &repo, Number: &number})
	if err != nil {
		return "", nil, nil, fmt.Errorf("read pushes of %d#%d: %w", c.RepoID, c.Number, err)
	}
	for i := range rows {
		pushes = append(pushes, assess.Push{Key: rows[i].Key, Login: rows[i].ActorLogin, Type: rows[i].ActorType, Author: rows[i].Author})
	}
	if c.State != assess.StateMerged || c.MergedAt == nil {
		return stateKey, pushes, nil, nil
	}
	runs, err = runsAfter(ctx, q, repo, *c.MergedAt)
	return stateKey, pushes, runs, err
}

func runsAfter(ctx context.Context, q *db.Queries, repo int64, merged time.Time) ([]assess.Run, error) {
	rows, err := q.RunsFinishedBetween(ctx, db.RunsFinishedBetweenParams{
		RepoID: &repo, Since: merged, Until: merged.Add(assess.RevertWindow + revertSlack),
	})
	if err != nil {
		return nil, fmt.Errorf("read runs of %d: %w", repo, err)
	}
	var runs []assess.Run
	for i := range rows {
		var d RunFinished
		if err := json.Unmarshal(rows[i].Data, &d); err != nil {
			return nil, fmt.Errorf("decode %s: %w", rows[i].Key, err)
		}
		if d.ReportMissing {
			continue
		}
		r := assess.Run{Key: rows[i].Key, StartedAt: d.StartedAt}
		for j := range d.Dependencies {
			dep := &d.Dependencies[j]
			r.Dependencies = append(r.Dependencies, assess.RunDependency{
				PackageFile: dep.PackageFile, PackageName: dep.PackageName, Version: orString(dep.CurrentVersion, dep.CurrentValue),
			})
		}
		for j := range d.Updates {
			u := &d.Updates[j]
			r.Updates = append(
				r.Updates,
				assess.RunUpdate{PackageFile: u.PackageFile, PackageName: u.PackageName, From: u.FromVersion, To: u.ToVersion},
			)
		}
		runs = append(runs, r)
	}
	return runs, nil
}

// ReleaseNotes is the release-notes section of a pull request's newest
// delivery that carried one (DESIGN-0011 § Where release notes come
// from); empty when none did or the payload has gone with retention.
func (s *Store) ReleaseNotes(ctx context.Context, repoID int64, number int) (string, error) {
	rows, err := db.New(s.pool).LatestReleaseNotes(ctx, db.LatestReleaseNotesParams{RepoID: &repoID, Number: strconv.Itoa(number)})
	if err != nil {
		return "", fmt.Errorf("read release notes of %d#%d: %w", repoID, number, err)
	}
	if len(rows) == 0 {
		return "", nil
	}
	return rows[0], nil
}

// Assessment is a pull request's recorded signals and outcome, either
// nil when it has none.
type Assessment struct {
	Signals    *assess.Signals
	ComputedAt *time.Time
	Outcome    *assess.Outcome
	// ClassRef is the classification pointer of the newest signals, nil
	// for none; Classification its row, nil while it points at none.
	ClassRef       *assess.ClassificationRef
	Classification *Classification
}

// Classification is one update_classifications row as the API shows it.
type Classification struct {
	Status          string
	Error           string
	BreakingRisk    string
	Confidence      float64
	BreakingChanges []string
	RequiresAction  []string
	NotesQuality    string
	// Endpoint and Model are the endpoint that answered and the model
	// it named.
	Endpoint  string
	Model     string
	CreatedAt time.Time
}

// PullRequestAssessments are the assessments of some pull requests, by
// pull request; one with neither signals nor an outcome has no entry.
func (s *Store) PullRequestAssessments(ctx context.Context, refs []PRRef) (map[PRRef]*Assessment, error) {
	out := map[PRRef]*Assessment{}
	if len(refs) == 0 {
		return out, nil
	}
	ids, numbers := make([]int64, 0, len(refs)), make([]int32, 0, len(refs))
	for _, r := range refs {
		ids, numbers = append(ids, r.RepoID), append(numbers, i32(r.Number))
	}
	rows, err := db.New(s.pool).PullRequestAssessments(ctx, db.PullRequestAssessmentsParams{RepoIds: ids, Numbers: numbers})
	if err != nil {
		return nil, fmt.Errorf("read assessments: %w", err)
	}
	for i := range rows {
		a, err := assessmentOf(&rows[i])
		if err != nil {
			return nil, err
		}
		out[PRRef{RepoID: rows[i].RepoID, Number: int(rows[i].Number)}] = a
	}
	return out, nil
}

func assessmentOf(r *db.PullRequestAssessmentsRow) (*Assessment, error) {
	a := &Assessment{}
	if r.ComputedAt != nil {
		sig, err := signalsOf(r)
		if err != nil {
			return nil, err
		}
		a.ComputedAt, a.Signals = r.ComputedAt, sig
	}
	if r.Outcome != nil && r.DecidedAt != nil {
		a.Outcome = &assess.Outcome{
			Outcome: *r.Outcome, DecidedAt: *r.DecidedAt, Final: r.Final != nil && *r.Final,
			HumanCommits: int(deref(r.HumanCommits)), Evidence: r.Evidence,
		}
	}
	if len(r.Classification) > 0 {
		if err := json.Unmarshal(r.Classification, &a.ClassRef); err != nil {
			return nil, fmt.Errorf("decode classification of %d#%d: %w", r.RepoID, r.Number, err)
		}
	}
	if r.ClassStatus != nil && r.ClassCreatedAt != nil {
		a.Classification = &Classification{
			Status: *r.ClassStatus, Error: deref(r.ClassError), BreakingRisk: deref(r.BreakingRisk),
			Confidence: confidenceOf(deref(r.Confidence)), BreakingChanges: r.BreakingChanges, RequiresAction: r.RequiresAction,
			NotesQuality: deref(r.NotesQuality), Endpoint: deref(r.ClassEndpoint), Model: r.ClassModel,
			CreatedAt: *r.ClassCreatedAt,
		}
	}
	return a, nil
}

// signalsOf is the pr_signals half of r.
func signalsOf(r *db.PullRequestAssessmentsRow) (*assess.Signals, error) {
	sig := &assess.Signals{
		UpdateType: deref(r.UpdateType), Additions: intp(r.Additions), Deletions: intp(r.Deletions),
		ChangedFiles: intp(r.ChangedFiles), DiffShape: deref(r.DiffShape), CI: deref(r.Ci),
		Fleet: assess.Fleet{
			Merged: int(deref(r.FleetMerged)), Reverted: int(deref(r.FleetReverted)), Closed: int(deref(r.FleetClosed)),
			Open: int(deref(r.FleetOpen)), OpenSince: r.FleetOpenSince,
		},
		Fixes: intp(r.Fixes), Introduces: intp(r.Introduces),
	}
	if r.Majors != nil && r.Minors != nil && r.Patches != nil {
		sig.Distance = &assess.Distance{Majors: int(*r.Majors), Minors: int(*r.Minors), Patches: int(*r.Patches)}
	}
	if len(r.Updates) > 0 {
		if err := json.Unmarshal(r.Updates, &sig.Updates); err != nil {
			return nil, fmt.Errorf("decode signals of %d#%d: %w", r.RepoID, r.Number, err)
		}
	}
	// The lead's distance carries Other, which the columns do not.
	if lead := assess.Lead(sig.Updates); lead >= 0 && sig.Updates[lead].Distance != nil && sig.Distance != nil {
		sig.Distance.Other = sig.Updates[lead].Distance.Other
	}
	return sig, nil
}

func splitBranches(bs []RepoBranch) ([]int64, []string) {
	ids, names := make([]int64, 0, len(bs)), make([]string, 0, len(bs))
	for _, b := range bs {
		ids, names = append(ids, b.RepoID), append(names, b.Branch)
	}
	return ids, names
}

func intp(n *int32) *int {
	if n == nil {
		return nil
	}
	v := int(*n)
	return &v
}
