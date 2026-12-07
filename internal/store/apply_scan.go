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
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/store/db"
)

// applyScan applies scan.started and scan.finished, in either order.
func applyScan(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*Scan](e)
	if err != nil {
		return err
	}
	repoID := e.RepoID
	if repoID == 0 {
		repoID = d.RepoID
	}
	finished := d.FinishedAt
	if e.Kind == KindScanFinished && finished == nil {
		finished = &e.OccurredAt
	}
	causeKey := d.CauseKey
	if causeKey == "" {
		causeKey = e.CauseKey
	}

	err = q.UpsertScan(ctx, db.UpsertScanParams{
		ID:            d.ID,
		RepoID:        nullInt64(repoID),
		Source:        d.Source,
		SourceVersion: d.SourceVersion,
		CommitSha:     d.CommitSHA,
		DbVersion:     d.DBVersion,
		Outcome:       d.Outcome,
		StartedAt:     orTime(d.StartedAt, e.OccurredAt),
		FinishedAt:    finished,
		CauseKey:      nullText(causeKey),
		UpdatedAt:     e.OccurredAt,
	})
	if err != nil || repoID == 0 {
		return err
	}
	return setRepoScanState(ctx, q, e, d, repoID)
}

// ScanStateRunning is repositories.scan_state while a scan runs; a
// finished scan sets its outcome.
const ScanStateRunning = "Running"

// setRepoScanState records the scan on the repository's row: running at
// its start, its outcome at its end (DESIGN-0007 § Data Model).
func setRepoScanState(ctx context.Context, q *db.Queries, e *Event, d *Scan, repoID int64) error {
	state, at := ScanStateRunning, orTime(d.StartedAt, e.OccurredAt)
	if e.Kind == KindScanFinished {
		state, at = d.Outcome, e.OccurredAt
		if d.FinishedAt != nil {
			at = *d.FinishedAt
		}
	}
	return q.SetRepoScanState(ctx, db.SetRepoScanStateParams{
		RepoID: repoID, ScanState: &state, LastScanID: &d.ID, LastScanAt: &at,
	})
}

// applySBOMStored records the newest SBOM of a repository and source
// and replaces the source's components with its set. An older SBOM
// than the one recorded changes nothing.
func applySBOMStored(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*SBOMStored](e)
	if err != nil {
		return err
	}
	s := &d.SBOM
	repoID := e.RepoID
	if repoID == 0 {
		repoID = s.RepoID
	}

	n, err := q.UpsertSBOM(ctx, db.UpsertSBOMParams{
		RepoID:         repoID,
		Source:         s.Source,
		CommitSha:      s.CommitSHA,
		Format:         s.Format,
		ObjectKey:      s.ObjectKey,
		Sha256:         s.SHA256,
		ComponentCount: i32(len(d.Components)),
		GeneratedAt:    orTime(s.GeneratedAt, e.OccurredAt),
	})
	if err != nil || n == 0 {
		return err
	}

	return replaceComponents(ctx, q, repoID, s.Source, d.Components)
}

// replaceComponents swaps a repository's components from source for cs.
func replaceComponents(ctx context.Context, q *db.Queries, repoID int64, source string, cs []findings.Component) error {
	if err := q.DeleteComponents(ctx, db.DeleteComponentsParams{RepoID: repoID, Source: source}); err != nil {
		return err
	}
	if len(cs) == 0 {
		return nil
	}

	args := make([]db.InsertComponentParams, 0, len(cs))
	for i := range cs {
		c := &cs[i]
		p, base, version, distro := identity(c.PURL)
		if base == "" {
			base, version, distro = c.PURLBase, c.Version, c.Distro
		}
		args = append(args, db.InsertComponentParams{
			RepoID:    repoID,
			Source:    source,
			Purl:      p,
			PurlBase:  base,
			Version:   version,
			Distro:    distro,
			Scope:     string(orScope(c.Scope)),
			Locations: orEmpty(c.Locations),
		})
	}

	return batchErr(q.InsertComponent(ctx, args))
}

// applyFindingsSynced applies one source's findings for a repository.
// Every finding in the set is upserted as seen. A full set also
// resolves the source's open findings it omits, and is ignored when a
// newer full set has been applied. A partial set resolves nothing.
func applyFindingsSynced(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*FindingsSynced](e)
	if err != nil {
		return err
	}
	observed := orTime(d.ObservedAt, e.OccurredAt)

	if d.Full {
		last, err := q.GetFindingSet(ctx, db.GetFindingSetParams{RepoID: e.RepoID, Source: d.Source})
		switch {
		case err == nil && last.After(observed):
			return nil
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return err
		default:
		}
	}

	set := d.set()
	canonical, err := advisoryNames(ctx, q, set)
	if err != nil {
		return err
	}

	repoID := nullInt64(e.RepoID)
	fingerprints := make([]string, 0, len(set))
	args := make([]db.UpsertFindingParams, 0, len(set))
	for i := range set {
		arg, err := findingRow(&set[i], canonical)
		if err != nil {
			return err
		}
		arg.RepoID, arg.Source, arg.SeenAt, arg.ScanID = repoID, d.Source, observed, d.ScanID
		fingerprints = append(fingerprints, arg.Fingerprint)
		args = append(args, arg)
	}
	if len(args) > 0 {
		if err := batchErr(q.UpsertFinding(ctx, args)); err != nil {
			return err
		}
	}
	if !d.Full {
		return nil
	}

	if err := q.ResolveOmittedFindings(ctx, db.ResolveOmittedFindingsParams{
		ObservedAt:   observed,
		RepoID:       repoID,
		Source:       d.Source,
		Fingerprints: fingerprints,
	}); err != nil {
		return err
	}

	return q.UpsertFindingSet(ctx, db.UpsertFindingSetParams{
		RepoID: e.RepoID, Source: d.Source, ObservedAt: observed, ScanID: d.ScanID,
	})
}

// findingRow is a finding's row, but for the fields the set supplies:
// its purl canonical, its advisory the canonical one when a name is
// known, its fingerprint computed when the producer left it empty.
func findingRow(f *findings.Finding, canonical map[string]string) (db.UpsertFindingParams, error) {
	location, err := json.Marshal(f.Location)
	if err != nil {
		return db.UpsertFindingParams{}, fmt.Errorf("encode finding location: %w", err)
	}

	var p, base, version, distro string
	if f.PURL != "" {
		p, base, version, distro = identity(f.PURL)
	}
	if base == "" {
		base, version, distro = f.PURLBase, f.Version, f.Distro
	}

	var advisory string
	if f.AdvisoryID != "" {
		advisory, _ = findings.CanonicalID(f.AdvisoryID)
		if id, ok := canonical[advisory]; ok {
			advisory = id
		}
	}

	fingerprint := f.Fingerprint
	if fingerprint == "" {
		fingerprint = findings.Fingerprint(f, "")
	}
	fixState := f.FixState
	if fixState == "" {
		fixState = findings.FixUnknown
	}

	return db.UpsertFindingParams{
		Fingerprint:   fingerprint,
		Kind:          string(f.Kind),
		AdvisoryID:    nullText(advisory),
		RuleID:        nullText(f.RuleID),
		Purl:          nullText(p),
		PurlBase:      nullText(base),
		Version:       nullText(version),
		Distro:        nullText(distro),
		FixedVersions: orEmpty(f.FixedVersions),
		FixState:      string(fixState),
		Severity:      string(findings.Max(f.Severity, findings.SeverityUnknown)),
		Location:      location,
		Title:         f.Title,
	}, nil
}

// advisoryNames maps every advisory name the findings use, and every
// alias of a known advisory with one of those names, to the known
// advisory's identifier.
func advisoryNames(ctx context.Context, q *db.Queries, fs []findings.Finding) (map[string]string, error) {
	var names []string
	for i := range fs {
		if fs[i].AdvisoryID != "" {
			id, _ := findings.CanonicalID(fs[i].AdvisoryID)
			names = append(names, id)
		}
	}
	if len(names) == 0 {
		return map[string]string{}, nil
	}
	slices.Sort(names)

	rows, err := q.ListAdvisoriesByName(ctx, slices.Compact(names))
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for i := range rows {
		out[rows[i].ID] = rows[i].ID
		for _, a := range rows[i].Aliases {
			out[a] = rows[i].ID
		}
	}

	return out, nil
}

// applyAdvisoryUpdated merges each advisory into what is known of it.
// An advisory known by several rows, because an alias arrived that ties
// them, becomes one row under the canonical identifier, and its findings
// follow (DESIGN-0006 § Advisory identity). Aliases, URLs and the
// highest severity and CVSS accumulate in any order; summary, EPSS, KEV
// and the dates come from the newest report.
func applyAdvisoryUpdated(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*AdvisoryUpdated](e)
	if err != nil {
		return err
	}
	observed := orTime(d.ObservedAt, e.OccurredAt)
	if d.FillOnly {
		// Older than every report: known fields win, empty ones are
		// filled, and severity, CVSS, aliases and URLs still accumulate.
		observed = time.Time{}
	}

	for i := range d.Advisories {
		if err := mergeAdvisory(ctx, q, &d.Advisories[i], observed); err != nil {
			return err
		}
	}

	return nil
}

func mergeAdvisory(ctx context.Context, q *db.Queries, a *findings.Advisory, observed time.Time) error {
	reported := append([]string{a.ID}, a.Aliases...)
	id, _ := findings.CanonicalID(reported...)
	if id == "" {
		return nil
	}

	lookup := make([]string, 0, len(reported))
	for _, n := range reported {
		if c, _ := findings.CanonicalID(n); c != "" {
			lookup = append(lookup, c)
		}
	}
	known, err := q.ListAdvisoriesByName(ctx, lookup)
	if err != nil {
		return err
	}

	all := slices.Clone(reported)
	for i := range known {
		all = append(all, known[i].ID)
		all = append(all, known[i].Aliases...)
	}
	id, aliases := findings.CanonicalID(all...)

	m := mergedAdvisory(a, known, observed)
	m.ID, m.Aliases = id, orEmpty(aliases)

	var stale []string
	for i := range known {
		if known[i].ID != id {
			stale = append(stale, known[i].ID)
		}
	}
	if len(stale) > 0 {
		if err := q.DeleteAdvisories(ctx, stale); err != nil {
			return err
		}
	}
	if err := q.UpsertAdvisory(ctx, m); err != nil {
		return err
	}

	return q.ReattachFindings(ctx, db.ReattachFindingsParams{ID: id, Names: m.Aliases})
}

// mergedAdvisory folds the report a, seen at observed, into the rows
// already known of it.
func mergedAdvisory(a *findings.Advisory, known []db.Advisory, observed time.Time) db.UpsertAdvisoryParams {
	m := db.UpsertAdvisoryParams{
		Summary:     a.Summary,
		Severity:    string(findings.Max(a.Severity, findings.SeverityUnknown)),
		Cvss:        a.CVSS,
		CvssVector:  a.CVSSVector,
		Epss:        a.EPSS,
		Kev:         a.KEV,
		PublishedAt: a.PublishedAt,
		ModifiedAt:  a.ModifiedAt,
		Urls:        slices.Clone(a.URLs),
		RangeText:   a.RangeText,
		UpdatedAt:   observed,
	}

	for i := range known {
		k := &known[i]
		m.Severity = string(findings.Max(findings.Severity(m.Severity), findings.Severity(k.Severity)))
		if k.Cvss != nil && (m.Cvss == nil || *k.Cvss > *m.Cvss) {
			m.Cvss, m.CvssVector = k.Cvss, k.CvssVector
		}
		m.Urls = append(m.Urls, k.Urls...)

		// A newer row keeps its report's fields; an older one only fills
		// what this report left empty.
		newer := k.UpdatedAt.After(m.UpdatedAt)
		if newer {
			m.UpdatedAt = k.UpdatedAt
		}
		m.Summary = pick(newer, k.Summary, m.Summary, "")
		m.RangeText = pick(newer, k.RangeText, m.RangeText, "")
		m.Epss = pick(newer, k.Epss, m.Epss, nil)
		m.PublishedAt = pick(newer, k.PublishedAt, m.PublishedAt, nil)
		m.ModifiedAt = pick(newer, k.ModifiedAt, m.ModifiedAt, nil)
		if newer {
			m.Kev = k.Kev
		}
	}

	slices.Sort(m.Urls)
	m.Urls = orEmpty(slices.Compact(m.Urls))

	return m
}

// pick returns the known value k when it is newer and set, else the
// current value c, else k when c is unset.
func pick[T comparable](newer bool, k, c, unset T) T {
	switch {
	case newer && k != unset:
		return k
	case c != unset:
		return c
	default:
		return k
	}
}

// identity is a purl's canonical form and its join key. A purl that does
// not parse is kept as given, with no join key.
func identity(p string) (canonical, base, version, distro string) {
	c, err := purl.Canonical(p)
	if err != nil {
		return p, "", "", ""
	}
	base, version, distro = purl.Base(c)

	return c, base, version, distro
}

func orScope(s findings.Scope) findings.Scope {
	if s == "" {
		return findings.ScopeUnknown
	}

	return s
}

// orEmpty is s, or an empty slice for nil: the text[] columns are NOT
// NULL.
func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}

	return s
}
