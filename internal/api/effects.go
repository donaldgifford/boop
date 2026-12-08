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
	"errors"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
)

// The effect reads (DESIGN-0009 § API / Interface Changes): what each
// proposed update fixes and introduces, attached to the updates, pull
// requests and dashboard items of a page, and the finding buckets. With
// effects off nothing is attached and /repositories/{id}/security is
// 404, so the responses are as before.

// topPerBucket is how many findings /repositories/{id}/security lists
// per bucket.
const topPerBucket = 5

type (
	branchRef struct {
		repo   int64
		branch string
	}
	updateRef struct {
		branchRef
		file, name string
	}
	// branchEffects indexes a page's effects by update and by branch.
	branchEffects struct {
		updates  map[updateRef]*effectTally
		branches map[branchRef]*effectTally
		// detail is each branch's advisories, in the store's order.
		detail map[branchRef][]gen.AdvisoryEffect
		// images is each branch's image updates, for a pull request's
		// detail.
		images map[branchRef][]*imageUpdate
	}
	// imageUpdate is one image update's state and tally.
	imageUpdate struct {
		state db.EffectUpdate
		tally *effectTally
	}
	// effectTally gathers one update's or branch's effects; known is
	// false when one of its updates is unknown or was never computed.
	effectTally struct {
		fixes, introduces map[string]findings.Severity
		known             bool
		// image is set when an image update is counted (DESIGN-0012):
		// its rows are counts, kept apart from the advisories.
		image  bool
		reason string
		img    effects.ImageTally
	}
)

func newTally() *effectTally {
	return &effectTally{fixes: map[string]findings.Severity{}, introduces: map[string]findings.Severity{}, known: true}
}

func (t *effectTally) add(e *db.BranchEffectsRow) {
	if effects.Subject(e.Subject) == effects.SubjectImage {
		t.image = true
		sev := findings.ParseSeverity(e.Severity)
		switch effects.Kind(e.Effect) {
		case effects.Fixes:
			t.img.Fixes.AddN(sev, int(e.Count))
			t.img.Remains.AddN(sev, int(e.Remains))
			t.img.FixesBase += int(e.BaseCount)
		case effects.Introduces:
			t.img.Introduces.AddN(sev, int(e.Count))
		case effects.FixesUnreported, effects.Remains:
		}
		return
	}
	switch effects.Kind(e.Effect) {
	case effects.Fixes:
		t.fixes[e.AdvisoryID] = findings.ParseSeverity(e.Severity)
	case effects.Introduces:
		t.introduces[e.AdvisoryID] = findings.ParseSeverity(e.Severity)
	case effects.FixesUnreported, effects.Remains:
	}
}

func counts(m map[string]findings.Severity) gen.EffectCounts {
	c := countsOf(m)
	return effectCounts(&c)
}

func effectCounts(c *effects.SeverityCounts) gen.EffectCounts {
	return gen.EffectCounts{
		Critical: c.Critical, High: c.High, Medium: c.Medium, Low: c.Low, Unknown: c.Unknown, Total: c.Total(),
	}
}

// effect is t as the API's UpdateEffect; nil t is an update never
// computed, unknown.
func (t *effectTally) effect() *gen.UpdateEffect {
	if t == nil {
		t = newTally()
		t.known = false
	}
	state := string(effects.Known)
	if !t.known {
		state = string(effects.Unknown)
	}
	out := &gen.UpdateEffect{State: state, Fixes: counts(t.fixes), Introduces: counts(t.introduces)}
	if !t.image {
		return out
	}
	// An image update's counts add to the branch's advisories.
	fixes, intro := countsOf(t.fixes), countsOf(t.introduces)
	fixes = addCounts(fixes, &t.img.Fixes)
	intro = addCounts(intro, &t.img.Introduces)
	subject, base := string(effects.SubjectImage), t.img.FixesBase
	summary := effects.ImageSummary(t.img.Fixes.Total(), base)
	out.Fixes, out.Introduces = effectCounts(&fixes), effectCounts(&intro)
	out.Subject, out.FixesBase, out.Summary = &subject, &base, &summary
	remains := effectCounts(&t.img.Remains)
	out.Remains = &remains
	if t.reason != "" {
		out.UnknownReason = &t.reason
	}
	return out
}

func countsOf(m map[string]findings.Severity) effects.SeverityCounts {
	var c effects.SeverityCounts
	for _, s := range m {
		c.Add(s)
	}
	return c
}

func addCounts(c effects.SeverityCounts, o *effects.SeverityCounts) effects.SeverityCounts {
	c.Critical += o.Critical
	c.High += o.High
	c.Medium += o.Medium
	c.Low += o.Low
	c.Unknown += o.Unknown
	return c
}

// effectsOf reads the effects of the updates on refs' branches; nil with
// effects off or no refs.
func (s *server) effectsOf(ctx context.Context, refs []branchRef) (*branchEffects, error) {
	if !s.opts.Capabilities.Effects || len(refs) == 0 {
		return nil, nil //nolint:nilnil // nil is "attach nothing", not an error
	}
	ids, branches := make([]int64, 0, len(refs)), make([]string, 0, len(refs))
	for _, r := range refs {
		ids, branches = append(ids, r.repo), append(branches, r.branch)
	}
	be, err := s.opts.Reader.BranchEffects(ctx, ids, branches)
	if err != nil {
		return nil, err
	}
	out := &branchEffects{
		updates: map[updateRef]*effectTally{}, branches: map[branchRef]*effectTally{}, detail: map[branchRef][]gen.AdvisoryEffect{},
		images: map[branchRef][]*imageUpdate{},
	}
	tally := func(u updateRef) (*effectTally, *effectTally) {
		ut, ok := out.updates[u]
		if !ok {
			ut = newTally()
			out.updates[u] = ut
		}
		bt, ok := out.branches[u.branchRef]
		if !ok {
			bt = newTally()
			out.branches[u.branchRef] = bt
		}
		return ut, bt
	}
	for i := range be.States {
		st := &be.States[i]
		ut, bt := tally(updateRef{branchRef{st.RepoID, st.Branch}, st.PackageFile, st.PackageName})
		if st.State != string(effects.Known) {
			ut.known, bt.known = false, false
		}
		if effects.Subject(st.Subject) == effects.SubjectImage {
			ut.image, bt.image = true, true
			if st.UnknownReason != "" {
				ut.reason = st.UnknownReason
				if bt.reason == "" {
					bt.reason = st.UnknownReason
				}
			}
			b := branchRef{st.RepoID, st.Branch}
			out.images[b] = append(out.images[b], &imageUpdate{state: *st, tally: ut})
		}
	}
	for i := range be.Effects {
		e := &be.Effects[i]
		b := branchRef{e.RepoID, e.Branch}
		ut, bt := tally(updateRef{b, e.PackageFile, e.PackageName})
		ut.add(e)
		bt.add(e)
		if effects.Subject(e.Subject) == effects.SubjectImage {
			continue
		}
		out.detail[b] = append(out.detail[b], gen.AdvisoryEffect{
			PackageFile: e.PackageFile, PackageName: e.PackageName, AdvisoryId: e.AdvisoryID, Effect: e.Effect,
			Severity: string(findings.ParseSeverity(e.Severity)), Kev: e.Kev, Epss: e.Epss,
		})
	}
	return out, nil
}

// update is the effect of one update; nil when effects are off.
func (b *branchEffects) update(u *gen.Update) *gen.UpdateEffect {
	if b == nil {
		return nil
	}
	return b.updates[updateRef{branchRef{u.RepoId, u.Branch}, u.PackageFile, u.PackageName}].effect()
}

// soleFix is the one advisory a branch's updates fix, when they fix
// exactly one and no image update adds fixes; nil otherwise or with
// effects off.
func (b *branchEffects) soleFix(repo int64, branch string) *string {
	if b == nil {
		return nil
	}
	t := b.branches[branchRef{repo, branch}]
	if t == nil || len(t.fixes) != 1 || t.img.Fixes.Total() != 0 {
		return nil
	}
	for id := range t.fixes {
		return &id
	}
	return nil
}

// branch is the effect of every update on a branch; nil when effects
// are off.
func (b *branchEffects) branch(repo int64, branch string) *gen.UpdateEffect {
	if b == nil {
		return nil
	}
	return b.branches[branchRef{repo, branch}].effect()
}

// GetRepositorySecurity is a repository's four buckets with their counts
// and most severe open findings.
func (s *server) GetRepositorySecurity(
	ctx context.Context, req gen.GetRepositorySecurityRequestObject,
) (gen.GetRepositorySecurityResponseObject, error) {
	if !s.opts.Capabilities.Effects {
		return nil, errNotFound
	}
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := s.visibleRepo(ctx, req.Id); err != nil {
		return nil, err
	}
	vis, err := scope(ctx, nil)
	if err != nil {
		return nil, err
	}
	sc := vis.Store()
	out := gen.RepositorySecurity{RepoId: req.Id, Buckets: make([]gen.SecurityBucket, 0, len(effects.Buckets))}
	set, err := s.opts.Reader.EffectSet(ctx, req.Id)
	switch {
	case errors.Is(err, store.ErrNotFound):
	case err != nil:
		return nil, err
	default:
		out.ComputedAt, out.DbVersion = &set.ComputedAt, &set.DbVersion
	}
	rows, err := s.opts.Reader.BucketCounts(ctx, sc, &req.Id)
	if err != nil {
		return nil, err
	}
	byBucket := bucketCounts(rows)
	open := string(findings.StateOpen)
	for _, b := range effects.Buckets {
		name := string(b)
		top, err := s.opts.Reader.Findings(ctx, sc, pr.Operator, &db.ListFindingsParams{
			RepoID: &req.Id, State: &open, Bucket: &name, Lim: topPerBucket,
		})
		if err != nil {
			return nil, err
		}
		items := make([]gen.Finding, 0, len(top))
		for i := range top {
			items = append(items, finding(&top[i]))
		}
		c := byBucket[b]
		out.Buckets = append(out.Buckets, gen.SecurityBucket{Bucket: name, Counts: effectCounts(&c), Top: items})
	}
	return gen.GetRepositorySecurity200JSONResponse(out), nil
}

// bucketCounts folds the store's (bucket, rank, count) rows.
func bucketCounts(rows []db.BucketCountsRow) map[effects.BucketName]effects.SeverityCounts {
	out := map[effects.BucketName]effects.SeverityCounts{}
	for _, r := range rows {
		c := out[effects.BucketName(r.Bucket)]
		n := int(r.Count)
		switch r.Rank {
		case 4:
			c.Critical += n
		case 3:
			c.High += n
		case 2:
			c.Medium += n
		case 1:
			c.Low += n
		default:
			c.Unknown += n
		}
		out[effects.BucketName(r.Bucket)] = c
	}
	return out
}

// estateBuckets is the estate's open findings by bucket, in bucket
// order; nil with effects off.
func estateBuckets(on bool, rows []db.BucketCountsRow) *[]gen.BucketCounts {
	if !on {
		return nil
	}
	byBucket := bucketCounts(rows)
	out := make([]gen.BucketCounts, 0, len(effects.Buckets))
	for _, b := range effects.Buckets {
		c := byBucket[b]
		out = append(out, gen.BucketCounts{Bucket: string(b), Counts: effectCounts(&c)})
	}
	return &out
}
