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
	"net/http"
	"slices"
	"time"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store"
)

// assessments are some pull requests' assessments (DESIGN-0011), by
// pull request; nil with the assessment capability off.
type assessments struct {
	byPR map[store.PRRef]*store.Assessment
	now  time.Time
}

// assessmentsOf reads the assessments of refs; nil with the assessment
// capability off or no refs.
func (s *server) assessmentsOf(ctx context.Context, refs []store.PRRef) (*assessments, error) {
	if !s.opts.Capabilities.Assessment || len(refs) == 0 {
		return nil, nil //nolint:nilnil // nil is "attach nothing", not an error
	}
	m, err := s.opts.Reader.PullRequestAssessments(ctx, refs)
	if err != nil {
		return nil, err
	}
	return &assessments{byPR: m, now: s.opts.Now()}, nil
}

// pullRequest is a pull request's compact assessment; nil when there is
// none.
func (a *assessments) pullRequest(repoID int64, number int) *gen.AssessmentCompact {
	if a == nil {
		return nil
	}
	as := a.byPR[store.PRRef{RepoID: repoID, Number: number}]
	if as == nil {
		return nil
	}
	out := a.compact(as)
	if as.Signals != nil {
		out.UpdateType, out.Distance = nonEmptyPtr(as.Signals.UpdateType), distance(as.Signals.Distance)
		out.Fleet = a.fleet(&as.Signals.Fleet)
	}
	out.Classification = compactClassification(as)
	return out
}

// update is one update's compact assessment: its own type, distance and
// fleet history, with its pull request's size, shape, CI and outcome;
// nil without a pull request or an assessment.
func (a *assessments) update(u *gen.Update) *gen.AssessmentCompact {
	if a == nil || u.PrNumber == nil {
		return nil
	}
	as := a.byPR[store.PRRef{RepoID: u.RepoId, Number: *u.PrNumber}]
	if as == nil {
		return nil
	}
	out := a.compact(as)
	out.UpdateType = nonEmptyPtr(u.UpdateType)
	if as.Signals == nil {
		return out
	}
	for i := range as.Signals.Updates {
		su := &as.Signals.Updates[i]
		if su.PackageFile == u.PackageFile && su.PackageName == u.PackageName {
			out.Distance, out.Fleet = distance(su.Distance), a.fleet(&su.Fleet)
			if r := as.ClassRef; r != nil && su.PurlFrom == r.PurlFrom && su.PurlTo == r.PurlTo {
				out.Classification = compactClassification(as)
			}
			break
		}
	}
	return out
}

// detail is a pull request's full assessment; nil when there is none.
func (a *assessments) detail(repoID int64, number int) *gen.AssessmentDetail {
	c := a.pullRequest(repoID, number)
	if c == nil {
		return nil
	}
	as := a.byPR[store.PRRef{RepoID: repoID, Number: number}]
	out := &gen.AssessmentDetail{
		UpdateType: c.UpdateType, Distance: c.Distance, Additions: c.Additions, Deletions: c.Deletions,
		ChangedFiles: c.ChangedFiles, DiffShape: c.DiffShape, Ci: c.Ci, Fleet: c.Fleet, Fixes: c.Fixes,
		Introduces: c.Introduces, Outcome: c.Outcome, ComputedAt: c.ComputedAt, Updates: []gen.AssessedUpdate{},
		Classification: detailClassification(as),
	}
	if as.Outcome != nil && out.Outcome != nil {
		ev := append([]string{}, as.Outcome.Evidence...)
		out.Outcome.Evidence = &ev
	}
	if as.Signals == nil {
		return out
	}
	for i := range as.Signals.Updates {
		su := &as.Signals.Updates[i]
		out.Updates = append(out.Updates, gen.AssessedUpdate{
			PackageFile: su.PackageFile, PackageName: su.PackageName, DepName: nonEmptyPtr(su.DepName),
			Manager: su.Manager, Datasource: su.Datasource, UpdateType: nonEmptyPtr(su.UpdateType),
			FromVersion: su.From, ToVersion: su.To, PurlFrom: nonEmptyPtr(su.PurlFrom), PurlTo: nonEmptyPtr(su.PurlTo),
			Distance: distance(su.Distance), Fleet: a.fleet(&su.Fleet),
		})
	}
	return out
}

// compact is what a pull request and each of its updates share: the
// size, shape, CI, effect counts and outcome.
func (*assessments) compact(as *store.Assessment) *gen.AssessmentCompact {
	out := &gen.AssessmentCompact{DiffShape: assess.ShapeUnknown, Ci: assess.CIUnknown, ComputedAt: as.ComputedAt}
	if sig := as.Signals; sig != nil {
		out.Additions, out.Deletions, out.ChangedFiles = sig.Additions, sig.Deletions, sig.ChangedFiles
		out.DiffShape, out.Ci = sig.DiffShape, sig.CI
		out.Fixes, out.Introduces = sig.Fixes, sig.Introduces
	}
	if o := as.Outcome; o != nil {
		out.Outcome = &gen.AssessmentOutcome{Outcome: o.Outcome, DecidedAt: o.DecidedAt, Final: o.Final}
		if o.HumanCommits > 0 {
			n := o.HumanCommits
			out.Outcome.HumanCommits = &n
		}
	}
	return out
}

// compactClassification is the pull request's classification as a list
// row shows it: its state, and with an answer the risk, confidence and
// any conflict with the signals; nil before the classifier first
// decides. Only the shown classifier's row is ever joined, so a shadow
// classifier's answer never reaches it. The error text of a failed
// answer is not shown: it can quote the model.
func compactClassification(as *store.Assessment) *gen.Classification {
	r := as.ClassRef
	if r == nil {
		return nil
	}
	out := &gen.Classification{Status: r.Status, Reason: nonEmptyPtr(r.Reason)}
	c := as.Classification
	if c == nil {
		return out
	}
	out.Status, out.Reason = c.Status, nil
	if c.Status == assess.ClassClassified {
		risk, conf := c.BreakingRisk, c.Confidence
		out.BreakingRisk, out.Confidence = &risk, &conf
		out.Conflict = nonEmptyPtr(assess.Conflict(risk, as.Signals))
	}
	return out
}

// detailClassification is the compact one with who answered, when, and
// the model's statements.
func detailClassification(as *store.Assessment) *gen.Classification {
	out := compactClassification(as)
	if out == nil {
		return nil
	}
	r := as.ClassRef
	out.Classifier, out.PromptVersion = nonEmptyPtr(r.Classifier), nonEmptyPtr(r.PromptVersion)
	c := as.Classification
	if c == nil {
		return out
	}
	at := c.CreatedAt
	out.Endpoint, out.Model, out.CreatedAt = nonEmptyPtr(c.Endpoint), nonEmptyPtr(c.Model), &at
	if c.Status == assess.ClassClassified {
		changes, actions := append([]string{}, c.BreakingChanges...), append([]string{}, c.RequiresAction...)
		out.BreakingChanges, out.RequiresAction, out.NotesQuality = &changes, &actions, nonEmptyPtr(c.NotesQuality)
	}
	return out
}

// GetAssessmentEval is the classifier eval (DESIGN-0011 § Measuring it):
// fleet-wide, so an operator's only, and 404 with assessment off.
func (s *server) GetAssessmentEval(ctx context.Context, _ gen.GetAssessmentEvalRequestObject) (gen.GetAssessmentEvalResponseObject, error) {
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if !s.opts.Capabilities.Assessment {
		return nil, errNotFound
	}
	if !pr.Operator {
		return nil, statusError(http.StatusForbidden, "the eval is an operator's")
	}
	samples, err := s.opts.Reader.EvalSamples(ctx)
	if err != nil {
		return nil, err
	}
	rows := assess.Eval(samples)
	items := make([]gen.EvalRow, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		calib := make([]gen.EvalBucket, 0, len(r.Calibration))
		for _, b := range r.Calibration {
			calib = append(calib, gen.EvalBucket{Lower: b.Lower, Upper: b.Upper, Count: b.Count, Stated: b.Stated, Observed: b.Observed})
		}
		items = append(items, gen.EvalRow{
			Classifier: r.Classifier, Endpoint: r.Endpoint, PromptVersion: r.PromptVersion,
			Shown: slices.Contains(s.opts.Classifiers.Shown, r.Classifier), Shadow: slices.Contains(s.opts.Classifiers.Shadow, r.Classifier),
			Outcomes: r.Outcomes, NotClean: r.NotClean, Unknown: r.Unknown, Failed: r.Failed, UnknownRate: r.UnknownRate,
			High: evalScore(&r.High), Baseline: evalScore(&r.Baseline), BeatsBaseline: r.BeatsBaseline, Calibration: calib,
		})
	}
	return gen.GetAssessmentEval200JSONResponse{Items: items}, nil
}

func evalScore(sc *assess.Score) gen.EvalScore {
	return gen.EvalScore{Predicted: sc.Predicted, TruePositives: sc.TruePositives, Precision: sc.Precision, Recall: sc.Recall}
}

// fleet is f with its open days as of the read.
func (a *assessments) fleet(f *assess.Fleet) gen.Fleet {
	return gen.Fleet{Merged: f.Merged, Reverted: f.Reverted, Closed: f.Closed, Open: f.Open, OpenDays: f.OpenDays(a.now)}
}

func distance(d *assess.Distance) *gen.Distance {
	if d == nil {
		return nil
	}
	out := &gen.Distance{Majors: d.Majors, Minors: d.Minors, Patches: d.Patches}
	if d.Other {
		out.Other = &d.Other
	}
	return out
}

func nonEmptyPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
