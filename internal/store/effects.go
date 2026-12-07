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
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store/db"
)

// The effect pass's reads and the purl cache (DESIGN-0009 § Computing
// V). boopd-scan runs them as boopd_scan.

// UnmatchedPurls is every purl on either side of the proposed updates
// of repoIDs, or of every repository when repoIDs is nil, with no
// cached match at dbVersion.
func (s *Store) UnmatchedPurls(ctx context.Context, dbVersion string, repoIDs []int64) ([]string, error) {
	rows, err := db.New(s.pool).UnmatchedPurls(ctx, db.UnmatchedPurlsParams{
		EveryRepo: repoIDs == nil, RepoIds: orEmptyIDs(repoIDs), DbVersion: dbVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("unmatched purls: %w", err)
	}
	return rows, nil
}

// RecordPurlMatches caches each purl's advisories at dbVersion. A purl
// matched with none is cached with an empty list, so it is not matched
// again at that build.
func (s *Store) RecordPurlMatches(ctx context.Context, dbVersion string, at time.Time, matches map[string][]string) error {
	if len(matches) == 0 {
		return nil
	}
	args := make([]db.UpsertPurlMatchParams, 0, len(matches))
	for p, ids := range matches {
		ids = slices.Clone(ids)
		slices.Sort(ids)
		args = append(args, db.UpsertPurlMatchParams{
			Purl: p, DbVersion: dbVersion, AdvisoryIds: orEmptyStrings(slices.Compact(ids)), MatchedAt: at,
		})
	}
	slices.SortFunc(args, func(a, b db.UpsertPurlMatchParams) int { return strings.Compare(a.Purl, b.Purl) })
	if err := batchErr(db.New(s.pool).UpsertPurlMatch(ctx, args)); err != nil {
		return fmt.Errorf("record purl matches: %w", err)
	}
	return nil
}

// EffectRepositories is every repository a full effect pass covers.
func (s *Store) EffectRepositories(ctx context.Context) ([]int64, error) {
	ids, err := db.New(s.pool).EffectRepositories(ctx)
	if err != nil {
		return nil, fmt.Errorf("effect repositories: %w", err)
	}
	return ids, nil
}

// EffectInput reads what one repository's effects are computed from at
// dbVersion: its proposed updates with their pull requests' states, its
// open package findings, the cached matches of the updates' purls, and
// the advisories they name. LastDigest is the digest of the effects
// last applied, empty for none.
func (s *Store) EffectInput(ctx context.Context, repoID int64, dbVersion string) (in *effects.Input, lastDigest string, err error) {
	q := db.New(s.pool)
	ups, err := q.EffectBranchUpdates(ctx, repoID)
	if err != nil {
		return nil, "", fmt.Errorf("effect updates of %d: %w", repoID, err)
	}
	fs, err := q.EffectFindings(ctx, nullInt64(repoID))
	if err != nil {
		return nil, "", fmt.Errorf("effect findings of %d: %w", repoID, err)
	}
	in = &effects.Input{
		Matches: map[string][]string{}, Canonical: map[string]string{},
		Severity: map[string]findings.Severity{}, KEV: map[string]bool{},
	}
	var purls []string
	for i := range ups {
		u := &ups[i]
		eu := effects.Update{
			UpdateKey: effects.UpdateKey{Branch: u.Branch, PackageFile: u.PackageFile, PackageName: u.PackageName},
			PRState:   u.PrState, PurlFrom: deref(u.PurlFrom), PurlTo: deref(u.PurlTo),
		}
		if u.PrNumber != nil {
			eu.PRNumber = int(*u.PrNumber)
		}
		in.Updates = append(in.Updates, eu)
		purls = append(purls, eu.PurlFrom, eu.PurlTo)
	}
	names := make([]string, 0, len(fs))
	for i := range fs {
		f := &fs[i]
		in.Findings = append(in.Findings, effects.Finding{
			Fingerprint: f.Fingerprint, AdvisoryID: f.AdvisoryID, PurlBase: f.PurlBase, Version: f.Version,
			FixedVersions: f.FixedVersions, FixState: f.FixState,
		})
		names = append(names, f.AdvisoryID)
	}
	if len(purls) > 0 {
		rows, err := q.ListPurlMatches(ctx, db.ListPurlMatchesParams{DbVersion: dbVersion, Purls: purls})
		if err != nil {
			return nil, "", fmt.Errorf("purl matches of %d: %w", repoID, err)
		}
		for i := range rows {
			in.Matches[rows[i].Purl] = rows[i].AdvisoryIds
			names = append(names, rows[i].AdvisoryIds...)
		}
	}
	if err := advisoryIndex(ctx, q, names, in); err != nil {
		return nil, "", err
	}
	last, err := q.LatestEffectSet(ctx, repoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("latest effects of %d: %w", repoID, err)
	}
	return in, last.Digest, nil
}

// advisoryIndex fills in's canonical names and severities from the
// advisories known by names.
func advisoryIndex(ctx context.Context, q *db.Queries, names []string, in *effects.Input) error {
	names = slices.DeleteFunc(names, func(n string) bool { return n == "" })
	if len(names) == 0 {
		return nil
	}
	slices.Sort(names)
	rows, err := q.ListAdvisoriesByName(ctx, slices.Compact(names))
	if err != nil {
		return fmt.Errorf("advisories: %w", err)
	}
	for i := range rows {
		a := &rows[i]
		in.Canonical[a.ID] = a.ID
		for _, alias := range a.Aliases {
			in.Canonical[alias] = a.ID
		}
		in.Severity[a.ID] = findings.ParseSeverity(a.Severity)
		if a.Kev {
			in.KEV[a.ID] = true
		}
	}
	return nil
}

func orEmptyIDs(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

func orEmptyStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// BranchUpdatesChanged reports whether updates, a run.finished's, differ
// from the repository's recorded proposed updates: by key, pull request
// or versions. The boopd worker asks it before appending, so only a run
// that changes them asks for an effect pass (IMPL-0007 12.5).
func (s *Store) BranchUpdatesChanged(ctx context.Context, repoID int64, updates []BranchUpdate) (bool, error) {
	rows, err := db.New(s.pool).EffectBranchUpdates(ctx, repoID)
	if err != nil {
		return false, fmt.Errorf("branch updates of %d: %w", repoID, err)
	}
	// An image update's effect follows its values and digests, which a
	// rebuilt tag changes with the purls unchanged (DESIGN-0012).
	type row struct {
		branch, file, name, from, to string
		values, digests              [2]string
		pr                           int
	}
	have := make(map[row]bool, len(rows))
	for i := range rows {
		r := &rows[i]
		pr := 0
		if r.PrNumber != nil {
			pr = int(*r.PrNumber)
		}
		have[row{
			r.Branch, r.PackageFile, r.PackageName, deref(r.PurlFrom), deref(r.PurlTo),
			[2]string{r.CurrentValue, r.NewValue},
			[2]string{r.CurrentDigest, r.NewDigest},
			pr,
		}] = true
	}
	want := make(map[row]bool, len(updates))
	for i := range updates {
		u := &updates[i]
		want[row{
			u.Branch, u.PackageFile, u.PackageName,
			deref(purlOf(u.Datasource, u.PackageName, u.FromVersion)), deref(purlOf(u.Datasource, u.PackageName, u.ToVersion)),
			[2]string{u.CurrentValue, u.NewValue},
			[2]string{u.CurrentDigest, u.NewDigest},
			u.PRNumber,
		}] = true
	}
	return !maps.Equal(have, want), nil
}

// AnnotationUpdates is a repository's proposed updates with the fields a
// generated package rule matches by and the advisories each fixes
// (IMPL-0007 13.3). The boopd worker's PlanRun reads it.
func (s *Store) AnnotationUpdates(ctx context.Context, repoID int64) ([]effects.Proposed, error) {
	rows, err := db.New(s.pool).AnnotationUpdates(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("annotation updates of %d: %w", repoID, err)
	}
	var out []effects.Proposed
	for i := range rows {
		r := &rows[i]
		key := effects.UpdateKey{Branch: r.Branch, PackageFile: r.PackageFile, PackageName: r.PackageName}
		if n := len(out); n == 0 || out[n-1].UpdateKey != key {
			out = append(out, effects.Proposed{
				UpdateKey: key, UpdateType: r.UpdateType, CurrentVersion: r.FromVersion,
				CurrentValue: r.CurrentValue, NewValue: r.NewValue,
			})
		}
		p := &out[len(out)-1]
		switch {
		case effects.Subject(r.Subject) == effects.SubjectImage:
			// One row per severity, counted; it fixes something when a
			// count is positive (DESIGN-0012 § Surfaces).
			if p.Image == nil {
				p.Image = &effects.ImageFixes{}
			}
			p.Image.Fixes.AddN(findings.ParseSeverity(r.Severity), int(r.Count))
			p.Image.Base += int(r.BaseCount)
			p.Image.Remains += int(r.Remains)
		case r.AdvisoryID != "":
			p.Fixes = append(p.Fixes, effects.Fix{
				AdvisoryID: r.AdvisoryID, Severity: findings.ParseSeverity(r.Severity), KEV: r.Kev,
			})
		}
	}
	for i := range out {
		if im := out[i].Image; im != nil && im.Fixes.Total() == 0 {
			out[i].Image = nil
		}
	}
	return out, nil
}

// RecordedUrgentFixes is a repository's recorded fixes that are urgent:
// critical or known exploited (IMPL-0007 13.5).
func (s *Store) RecordedUrgentFixes(ctx context.Context, repoID int64) (map[effects.UrgentKey]bool, error) {
	rows, err := db.New(s.pool).RecordedFixes(ctx, repoID)
	if err != nil {
		return nil, fmt.Errorf("recorded fixes of %d: %w", repoID, err)
	}
	out := make(map[effects.UrgentKey]bool)
	for i := range rows {
		r := &rows[i]
		f := effects.Fix{AdvisoryID: r.AdvisoryID, Severity: findings.ParseSeverity(r.Severity), KEV: r.Kev}
		if f.Urgent() {
			out[effects.UrgentKey{
				UpdateKey:  effects.UpdateKey{Branch: r.Branch, PackageFile: r.PackageFile, PackageName: r.PackageName},
				AdvisoryID: r.AdvisoryID,
			}] = true
		}
	}
	return out, nil
}
