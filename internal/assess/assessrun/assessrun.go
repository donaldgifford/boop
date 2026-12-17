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

// Package assessrun is AssessWorkflow's activities (DESIGN-0011 § Where
// it runs; IMPL-0007 16.6): ComputeSignals reads a page of pull
// requests from the store and computes their signals and outcomes with
// internal/assess, and RecordAssessment appends the ones that changed.
// Neither reaches the network. boopd-scan registers them, with the
// assessment capability on; boopd never links this package.
//
// With a classifier configured (IMPL-0007 Phase 17, classify.go),
// ComputeSignals also decides each open pull request's classification
// pointer and asks for the classifications its lead update lacks, and
// ClassifyUpdate, the only activity with egress to a model endpoint,
// asks the classifiers within the daily budget and records what they
// answer.
package assessrun

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Store is what the activities read and write; *store.Store is one.
type Store interface {
	AssessCandidates(ctx context.Context, repoIDs []int64, afterRepo int64, afterNumber, limit int) ([]store.AssessCandidate, error)
	AssessBranchUpdates(ctx context.Context, branches []store.RepoBranch) (map[store.RepoBranch][]store.AssessUpdate, error)
	RunUpdates(ctx context.Context, repoID int64, branch string, before time.Time) ([]store.AssessUpdate, error)
	AssessBranchEffects(ctx context.Context, branches []store.RepoBranch) (map[store.RepoBranch]store.BranchEffectCount, error)
	FleetPullRequests(ctx context.Context, key assess.UpdateKey) ([]assess.FleetPR, error)
	OutcomeEvidence(ctx context.Context, c *store.AssessCandidate) (string, []assess.Push, []assess.Run, error)
	Append(ctx context.Context, events ...store.Event) error
}

// Deps are the activities' dependencies.
type Deps struct {
	Store  Store
	Logger *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Classify is the classifiers and their store; nil classifies
	// nothing and registers no ClassifyUpdate.
	Classify *Classifying
	// Scores pushes outcomes to Langfuse; nil pushes none and registers
	// no PushScores.
	Scores *Scoring
}

// Activities are AssessWorkflow's activities.
type Activities struct {
	d *Deps
}

// New returns the activities over d.
func New(d *Deps) *Activities {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Activities{d: d}
}

// Register registers the activities under their workflows names.
func (a *Activities) Register(r activities.Registry) {
	r.RegisterActivityWithOptions(a.ComputeSignals, activity.RegisterOptions{Name: workflows.ComputeSignalsActivity})
	r.RegisterActivityWithOptions(a.RecordAssessment, activity.RegisterOptions{Name: workflows.RecordAssessmentActivity})
	if a.d.Classify != nil {
		r.RegisterActivityWithOptions(a.ClassifyUpdate, activity.RegisterOptions{Name: workflows.ClassifyUpdateActivity})
	}
	if a.d.Scores != nil {
		r.RegisterActivityWithOptions(a.PushScores, activity.RegisterOptions{Name: workflows.PushScoresActivity})
	}
}

// ComputeSignals computes one page of pull requests' signals and
// outcomes (DESIGN-0011 § Signals, § Measuring it) and returns the ones
// that differ from what is recorded. An open pull request, and any with
// no signals yet, gets signals; one that is closed, merged or open past
// assess.AbandonAfter gets an outcome. It reads the store and nothing
// else.
func (a *Activities) ComputeSignals(ctx context.Context, in *workflows.ComputeSignalsInput) (*workflows.ComputeSignalsResult, error) {
	limit := in.Limit
	if limit <= 0 {
		limit = workflows.AssessPage
	}
	var ids []int64
	if !in.All {
		ids = in.RepoIDs
	}
	cands, err := a.d.Store.AssessCandidates(ctx, ids, in.AfterRepo, in.AfterNumber, limit)
	if err != nil {
		return nil, err
	}
	now := a.d.Now().UTC()
	res := &workflows.ComputeSignalsResult{Examined: len(cands), ComputedAt: now}
	if len(cands) == limit {
		last := cands[len(cands)-1]
		res.More, res.AfterRepo, res.AfterNumber = true, last.RepoID, last.Number
	}
	p := &page{a: a, now: now, fleets: map[assess.UpdateKey][]assess.FleetPR{}}
	if err := p.load(ctx, cands); err != nil {
		return nil, err
	}
	xs := make([]*assessed, 0, len(cands))
	for i := range cands {
		x, err := p.assess(ctx, &cands[i])
		if err != nil {
			return nil, err
		}
		xs = append(xs, x)
	}
	if a.d.Classify != nil {
		reqs, err := p.classify(ctx, xs)
		if err != nil {
			return nil, err
		}
		res.Classify = reqs
	}
	for _, x := range xs {
		if pa := x.changed(); pa != nil {
			res.Assessed = append(res.Assessed, *pa)
		}
	}
	return res, nil
}

// assessed is what a pass computed for one pull request, before it is
// compared with what is recorded.
type assessed struct {
	c *store.AssessCandidate
	// sig and digest are its signals, nil when the pass computed none.
	sig    *assess.Signals
	digest string
	// ref is its classification pointer: the stored one, unless the
	// classifiers decided another.
	ref     *assess.ClassificationRef
	outcome *assess.Outcome
}

// changed is the assessment to record: signals, with their pointer, when
// either differs from the recorded ones, and an outcome that differs.
// Nil when nothing does.
func (x *assessed) changed() *workflows.PRAssessment {
	c := x.c
	pa := &workflows.PRAssessment{RepoID: c.RepoID, Number: c.Number, Branch: c.Branch}
	if x.sig != nil && (x.digest != c.SignalsDigest || !x.ref.Equal(c.Classification)) {
		pa.Signals, pa.Digest, pa.Classification = x.sig, x.digest, x.ref
	}
	if x.outcome != nil && !sameOutcome(x.outcome, c.Outcome) {
		pa.Outcome = x.outcome
		pa.Decided = x.outcome.Final && (c.Outcome == nil || !c.Outcome.Final || c.Outcome.Outcome != x.outcome.Outcome)
	}
	if pa.Signals == nil && pa.Outcome == nil {
		return nil
	}
	return pa
}

// page is one ComputeSignals' reads, shared by its pull requests.
type page struct {
	a       *Activities
	now     time.Time
	updates map[store.RepoBranch][]store.AssessUpdate
	effects map[store.RepoBranch]store.BranchEffectCount
	// fleets caches each update's pull requests for the page.
	fleets map[assess.UpdateKey][]assess.FleetPR
}

// needsSignals reports a pull request whose signals a pass computes: an
// open one, whose signals move with it, and any with none yet.
func needsSignals(c *store.AssessCandidate) bool {
	return c.State == assess.StateOpen || c.SignalsDigest == ""
}

// load reads the open pull requests' branch updates and effects.
func (p *page) load(ctx context.Context, cands []store.AssessCandidate) error {
	var open []store.RepoBranch
	for i := range cands {
		if cands[i].State == assess.StateOpen {
			open = append(open, store.RepoBranch{RepoID: cands[i].RepoID, Branch: cands[i].Branch})
		}
	}
	var err error
	if p.updates, err = p.a.d.Store.AssessBranchUpdates(ctx, open); err != nil {
		return err
	}
	p.effects, err = p.a.d.Store.AssessBranchEffects(ctx, open)
	return err
}

func (p *page) assess(ctx context.Context, c *store.AssessCandidate) (*assessed, error) {
	x := &assessed{c: c, ref: c.Classification}
	updates := c.StoredUpdates
	if needsSignals(c) {
		ups, err := p.updatesOf(ctx, c)
		if err != nil {
			return nil, err
		}
		sig, err := p.signals(ctx, c, ups)
		if err != nil {
			return nil, err
		}
		updates = sig.Updates
		x.sig, x.digest = sig, sig.Digest()
	}
	o, err := p.outcome(ctx, c, updates)
	if err != nil {
		return nil, err
	}
	x.outcome = o
	return x, nil
}

// updatesOf are the updates a pull request carries: an open one's from
// its branch's proposed updates; a closed or merged one's, whose branch
// may since carry another update, from the last run before it closed.
func (p *page) updatesOf(ctx context.Context, c *store.AssessCandidate) ([]store.AssessUpdate, error) {
	k := store.RepoBranch{RepoID: c.RepoID, Branch: c.Branch}
	if c.State == assess.StateOpen {
		if ups := p.updates[k]; len(ups) > 0 {
			return ups, nil
		}
		return p.a.d.Store.RunUpdates(ctx, c.RepoID, c.Branch, p.now)
	}
	before := p.now
	for _, t := range []*time.Time{c.MergedAt, c.ClosedAt} {
		if t != nil {
			before = *t
			break
		}
	}
	ups, err := p.a.d.Store.RunUpdates(ctx, c.RepoID, c.Branch, before)
	if err != nil || len(ups) > 0 {
		return ups, err
	}
	// No run recorded one: what an earlier pass stored, if anything.
	out := make([]store.AssessUpdate, 0, len(c.StoredUpdates))
	for i := range c.StoredUpdates {
		u := c.StoredUpdates[i]
		u.Distance, u.Fleet = nil, assess.Fleet{}
		out = append(out, store.AssessUpdate{Update: u})
	}
	return out, nil
}

// signals computes a pull request's signals from its updates.
func (p *page) signals(ctx context.Context, c *store.AssessCandidate, ups []store.AssessUpdate) (*assess.Signals, error) {
	sig := &assess.Signals{
		Additions: c.Additions, Deletions: c.Deletions, ChangedFiles: c.ChangedFiles,
		CI: c.Checks, Updates: make([]assess.Update, 0, len(ups)),
	}
	if sig.CI == "" {
		sig.CI = assess.CIUnknown
	}
	shape := make([]assess.ShapeUpdate, 0, len(ups))
	for i := range ups {
		u := ups[i].Update
		if d, ok := assess.VersionDistance(u.Datasource, u.From, u.To); ok {
			u.Distance = &d
		}
		fleet, err := p.fleet(ctx, u.Key())
		if err != nil {
			return nil, err
		}
		u.Fleet = assess.FleetOf(fleet, c.RepoID, c.Number)
		sig.Updates = append(sig.Updates, u)
		shape = append(shape, assess.ShapeUpdate{
			Manager: u.Manager, PackageFile: u.PackageFile, UpdateType: u.UpdateType,
			CurrentValue: ups[i].CurrentValue, NewValue: ups[i].NewValue,
		})
	}
	assess.SortUpdates(sig.Updates)
	sig.DiffShape = assess.DiffShape(shape, c.ChangedFiles)
	if lead := assess.Lead(sig.Updates); lead >= 0 {
		l := &sig.Updates[lead]
		sig.UpdateType, sig.Distance, sig.Fleet = l.UpdateType, l.Distance, l.Fleet
	}
	if c.State == assess.StateOpen {
		if e, ok := p.effects[store.RepoBranch{RepoID: c.RepoID, Branch: c.Branch}]; ok {
			sig.Fixes, sig.Introduces = &e.Fixes, &e.Introduces
		}
	}
	return sig, nil
}

func (p *page) fleet(ctx context.Context, k assess.UpdateKey) ([]assess.FleetPR, error) {
	if f, ok := p.fleets[k]; ok {
		return f, nil
	}
	f, err := p.a.d.Store.FleetPullRequests(ctx, k)
	if err != nil {
		return nil, err
	}
	p.fleets[k] = f
	return f, nil
}

// outcome decides a pull request's outcome from its events; nil while
// it has none.
func (p *page) outcome(ctx context.Context, c *store.AssessCandidate, updates []assess.Update) (*assess.Outcome, error) {
	if c.State == assess.StateOpen && (c.OpenedAt == nil || p.now.Sub(*c.OpenedAt) < assess.AbandonAfter) {
		return nil, nil //nolint:nilnil // nil is "no outcome yet"
	}
	stateKey, pushes, runs, err := p.a.d.Store.OutcomeEvidence(ctx, c)
	if err != nil {
		return nil, err
	}
	o, ok := assess.DecideOutcome(&assess.OutcomeInput{
		State: c.State, OpenedAt: c.OpenedAt, MergedAt: c.MergedAt, ClosedAt: c.ClosedAt, StateKey: stateKey,
		Pushes: pushes, Updates: updates, Runs: runs, Now: p.now,
	})
	if !ok {
		return nil, nil //nolint:nilnil // nil is "no outcome yet"
	}
	return &o, nil
}

func sameOutcome(a, b *assess.Outcome) bool {
	if b == nil {
		return false
	}
	return a.Outcome == b.Outcome && a.DecidedAt.Equal(b.DecidedAt) && a.Final == b.Final &&
		a.HumanCommits == b.HumanCommits && slices.Equal(a.Evidence, b.Evidence)
}

// RecordAssessment appends each changed assessment: update.assessed for
// new signals, update.outcome for a new outcome, in one append. The
// keys carry the page's time, so a retry appends nothing twice.
func (a *Activities) RecordAssessment(ctx context.Context, in *workflows.RecordAssessmentInput) (*workflows.RecordAssessmentResult, error) {
	res := &workflows.RecordAssessmentResult{}
	at := in.ComputedAt.UTC()
	stamp := at.Format(time.RFC3339Nano)
	var events []store.Event
	for i := range in.Assessed {
		pa := &in.Assessed[i]
		if pa.Signals != nil {
			events = append(events, store.Event{
				Key:        fmt.Sprintf("assess:%d:%d:%s", pa.RepoID, pa.Number, stamp),
				OccurredAt: at,
				Kind:       store.KindUpdateAssessed,
				Source:     store.SourceWorker,
				RepoID:     pa.RepoID,
				PRNumber:   pa.Number,
				Summary: fmt.Sprintf(
					"#%d assessed: %s, %s, checks %s",
					pa.Number,
					orNone(pa.Signals.UpdateType),
					pa.Signals.DiffShape,
					pa.Signals.CI,
				),
				Data: &store.UpdateAssessed{
					V: 1, Number: pa.Number, Branch: pa.Branch, ComputedAt: at, Digest: pa.Digest, Signals: *pa.Signals,
					Classification: pa.Classification,
				},
			})
			res.Assessed++
		}
		if pa.Outcome != nil {
			final := "provisional"
			if pa.Outcome.Final {
				final = "final"
			}
			events = append(events, store.Event{
				Key: fmt.Sprintf("outcome:%d:%d:%s", pa.RepoID, pa.Number, stamp), OccurredAt: at,
				Kind: store.KindUpdateOutcome, Source: store.SourceWorker, RepoID: pa.RepoID, PRNumber: pa.Number,
				Summary: fmt.Sprintf("#%d %s (%s)", pa.Number, pa.Outcome.Outcome, final),
				Data:    &store.UpdateOutcome{V: 1, Number: pa.Number, Outcome: *pa.Outcome, RecordedAt: at},
			})
			res.Outcomes++
			if pa.Decided && a.d.Scores != nil {
				// Only a newly final outcome, or a final one that names
				// another outcome: new evidence on a final outcome is
				// not pushed again.
				res.Decided = append(res.Decided, workflows.DecidedPR{RepoID: pa.RepoID, Number: pa.Number, Outcome: pa.Outcome.Outcome})
			}
		}
	}
	if err := a.d.Store.Append(ctx, events...); err != nil {
		return nil, fmt.Errorf("record %d assessments: %w", len(events), err)
	}
	return res, nil
}

func orNone(s string) string {
	if s == "" {
		return "no update"
	}
	return s
}
