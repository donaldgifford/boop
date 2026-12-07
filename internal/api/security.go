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
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
)

// The security reads (DESIGN-0006 § API / Interface Changes). Findings
// are scoped like every other read, and a finding with no repository is
// an operator's only (DESIGN-0006 § Authorisation). The per-repository
// reads check the repository is visible first, as the others do.

// Sort keys of the security lists, as the cursor carries them.
type (
	findingKey struct {
		Rank int32
		ID   int64
	}
	componentKey struct{ Source, Purl string }
	scanKey      struct {
		At time.Time
		ID string
	}
)

// ListFindings lists findings, one item per repository and issue.
//
//nolint:gocritic // hugeParam: the generated strict interface passes requests by value
func (s *server) ListFindings(ctx context.Context, req gen.ListFindingsRequestObject) (gen.ListFindingsResponseObject, error) {
	p := req.Params
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	sc, err := pr.Visible.Narrow(p.Owner)
	if err != nil {
		return nil, err
	}
	limit, err := limitOf(p.Limit)
	if err != nil {
		return nil, err
	}

	q := &db.ListFindingsParams{
		RepoID: p.Repo, Kind: nonEmpty(p.Kind), State: nonEmpty(p.State), Source: nonEmpty(p.Source),
		Advisory: nonEmpty(p.Advisory), Kev: p.Kev, FixState: nonEmpty(p.FixState), Bucket: nonEmpty(p.Bucket),
		Unattached: p.Unattached != nil && *p.Unattached, Lim: limit + 1,
	}
	if p.Severity != nil && *p.Severity != "" {
		rank := int32(findings.ParseSeverity(*p.Severity).Rank()) //nolint:gosec // G115: Rank is 0 to 4
		q.Rank = &rank
	}
	q.Purl, q.PurlBase = canonicalPurl(p.Purl)

	filters := withoutPage(p, func(q *gen.ListFindingsParams) { q.Cursor, q.Limit = nil, nil })
	var after findingKey
	if ok, err := afterKey(p.Cursor, &after, filters); err != nil {
		return nil, err
	} else if ok {
		q.AfterRank, q.AfterID = &after.Rank, &after.ID
	}

	rows, err := s.opts.Reader.Findings(ctx, sc.Store(), pr.Operator, q)
	if err != nil {
		return nil, err
	}
	rows, next, err := paged(rows, limit, func(r *db.ListFindingsRow) findingKey { return findingKey{r.Rank, r.ID} }, filters)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Finding, 0, len(rows))
	for i := range rows {
		items = append(items, finding(&rows[i]))
	}
	return gen.ListFindings200JSONResponse{Items: items, NextCursor: next}, nil
}

// GetFinding reads one finding with each source's report and its
// advisory.
func (s *server) GetFinding(ctx context.Context, req gen.GetFindingRequestObject) (gen.GetFindingResponseObject, error) {
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	reports, err := s.opts.Reader.FindingReports(ctx, pr.Visible.Store(), pr.Operator, req.Id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}

	out, err := findingDetail(reports)
	if err != nil {
		return nil, err
	}
	if out.AdvisoryId != nil {
		// The zero scope reads the advisory without its repositories.
		a, err := s.opts.Reader.Advisory(ctx, store.Scope{}, *out.AdvisoryId)
		switch {
		case err == nil:
			adv := advisory(&a.GetAdvisoryRow)
			out.Advisory, out.Kev = &adv, a.Kev
		case !errors.Is(err, store.ErrNotFound):
			return nil, err
		}
	}
	return gen.GetFinding200JSONResponse(*out), nil
}

// GetAdvisory reads one advisory with the visible repositories it
// affects.
func (s *server) GetAdvisory(ctx context.Context, req gen.GetAdvisoryRequestObject) (gen.GetAdvisoryResponseObject, error) {
	sc, err := scope(ctx, nil)
	if err != nil {
		return nil, err
	}
	a, err := s.opts.Reader.Advisory(ctx, sc.Store(), req.Id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}

	base := advisory(&a.GetAdvisoryRow)
	repos := make([]gen.AffectedRepository, 0, len(a.Repositories))
	for i := range a.Repositories {
		r := &a.Repositories[i]
		repos = append(repos, gen.AffectedRepository{
			RepoId: r.RepoID, Owner: r.Owner, Slug: r.Slug, FindingId: r.FindingID, Purls: r.Purls,
			Severity: severityOfRank(r.Rank), State: r.State,
		})
	}
	return gen.GetAdvisory200JSONResponse{
		Id: base.Id, Aliases: base.Aliases, Summary: base.Summary, Severity: base.Severity, Cvss: base.Cvss,
		CvssVector: base.CvssVector, Epss: base.Epss, Kev: base.Kev, PublishedAt: base.PublishedAt,
		ModifiedAt: base.ModifiedAt, Urls: base.Urls, RangeText: base.RangeText, Repositories: repos,
	}, nil
}

// ListRepositoryComponents lists a repository's components.
func (s *server) ListRepositoryComponents(
	ctx context.Context, req gen.ListRepositoryComponentsRequestObject,
) (gen.ListRepositoryComponentsResponseObject, error) {
	if _, err := s.visibleRepo(ctx, req.Id); err != nil {
		return nil, err
	}
	p := req.Params
	limit, err := limitOf(p.Limit)
	if err != nil {
		return nil, err
	}

	q := &db.ListComponentsParams{RepoID: req.Id, Scope: nonEmpty(p.Scope), Source: nonEmpty(p.Source), Lim: limit + 1}
	q.Purl, q.PurlBase = canonicalPurl(p.Purl)
	if p.Q != nil && *p.Q != "" {
		like := "%" + likeEscape(strings.ToLower(*p.Q)) + "%"
		q.Q = &like
	}
	filters := repoFilters[gen.ListRepositoryComponentsParams]{ID: req.Id, Params: withoutPage(p,
		func(q *gen.ListRepositoryComponentsParams) { q.Cursor, q.Limit = nil, nil })}
	var after componentKey
	if ok, err := afterKey(p.Cursor, &after, filters); err != nil {
		return nil, err
	} else if ok {
		q.AfterSource, q.AfterPurl = &after.Source, &after.Purl
	}

	rows, err := s.opts.Reader.Components(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, next, err := paged(rows, limit, func(r *db.Component) componentKey { return componentKey{r.Source, r.Purl} }, filters)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Component, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		items = append(items, gen.Component{
			RepoId: r.RepoID, Source: r.Source, Purl: r.Purl, PurlBase: r.PurlBase, Version: r.Version,
			Distro: r.Distro, Scope: r.Scope, Locations: orEmpty(r.Locations),
		})
	}
	return gen.ListRepositoryComponents200JSONResponse{Items: items, NextCursor: next}, nil
}

// GetRepositorySBOM streams a repository's current SBOM from the object
// store, checked against its recorded SHA-256 (DESIGN-0013 OQ7).
func (s *server) GetRepositorySBOM(
	ctx context.Context, req gen.GetRepositorySBOMRequestObject,
) (gen.GetRepositorySBOMResponseObject, error) {
	repo, err := s.visibleRepo(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	sb, err := s.opts.Reader.SBOM(ctx, &db.GetSBOMParams{
		RepoID: req.Id, Source: nonEmpty(req.Params.Source), Format: nonEmpty(req.Params.Format),
	})
	if errors.Is(err, store.ErrNotFound) || (err == nil && s.opts.Objects == nil) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}

	data, err := s.opts.Objects.Get(ctx, sb.ObjectKey, sb.Sha256)
	if errors.Is(err, artifacts.ErrNotFound) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read sbom %s: %w", sb.ObjectKey, err)
	}
	disposition := fmt.Sprintf("attachment; filename=%q", sbomFilename(repo.Slug, sb.Source, sb.Format))
	return gen.GetRepositorySBOM200ApplicationoctetStreamResponse{
		Body: bytes.NewReader(data), ContentLength: int64(len(data)),
		Headers: gen.GetRepositorySBOM200ResponseHeaders{ContentDisposition: &disposition},
	}, nil
}

// ListRepositoryScans lists a repository's scans, newest first.
func (s *server) ListRepositoryScans(
	ctx context.Context, req gen.ListRepositoryScansRequestObject,
) (gen.ListRepositoryScansResponseObject, error) {
	if _, err := s.visibleRepo(ctx, req.Id); err != nil {
		return nil, err
	}
	p := req.Params
	limit, err := limitOf(p.Limit)
	if err != nil {
		return nil, err
	}

	q := &db.ListScansParams{RepoID: req.Id, Lim: limit + 1}
	filters := repoFilters[gen.ListRepositoryScansParams]{ID: req.Id}
	var after scanKey
	if ok, err := afterKey(p.Cursor, &after, filters); err != nil {
		return nil, err
	} else if ok {
		q.AfterStarted, q.AfterID = &after.At, &after.ID
	}

	rows, err := s.opts.Reader.Scans(ctx, q)
	if err != nil {
		return nil, err
	}
	rows, next, err := paged(rows, limit, func(r *db.ListScansRow) scanKey { return scanKey{r.StartedAt, r.ID} }, filters)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Scan, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		items = append(items, gen.Scan{
			Id: r.ID, RepoId: req.Id, Source: r.Source, SourceVersion: r.SourceVersion, CommitSha: r.CommitSha,
			DbVersion: r.DbVersion, Outcome: r.Outcome, StartedAt: r.StartedAt, FinishedAt: r.FinishedAt,
		})
	}
	return gen.ListRepositoryScans200JSONResponse{Items: items, NextCursor: next}, nil
}

// canonicalPurl is a purl filter in the store's canonical form: with a
// version it matches exactly, without one every version of the package.
// A purl that does not parse is matched as given.
func canonicalPurl(p *string) (exact, base *string) {
	if p == nil || *p == "" {
		return nil, nil
	}
	c, err := purl.Canonical(*p)
	if err != nil {
		c = *p
	}
	if strings.Contains(c, "@") {
		return &c, nil
	}
	return nil, &c
}

// sbomFilename names a download: the slug's owner and name, the source
// and the format, with nothing a header could not carry.
func sbomFilename(slug, source, format string) string {
	name := strings.ReplaceAll(slug, "/", "-") + "." + source + "." + strings.TrimSuffix(format, "-json") + ".json"
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '.' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, name)
}

// GetCapabilities reports the optional features, computed from the
// configuration at start.
func (s *server) GetCapabilities(context.Context, gen.GetCapabilitiesRequestObject) (gen.GetCapabilitiesResponseObject, error) {
	return gen.GetCapabilities200JSONResponse(s.opts.Capabilities), nil
}

// ListScanners lists the configured scan runners with their last
// successful run and, for a match runner, its database's version and
// age (DESIGN-0007 § API). The database version is its build time.
func (s *server) ListScanners(ctx context.Context, _ gen.ListScannersRequestObject) (gen.ListScannersResponseObject, error) {
	items := make([]gen.Scanner, 0, len(s.opts.Scanners))
	if len(s.opts.Scanners) == 0 {
		return gen.ListScanners200JSONResponse{Items: items}, nil
	}
	rows, err := s.opts.Reader.ScannerRuns(ctx)
	if err != nil {
		return nil, err
	}
	runs := make(map[string]*db.ScannerRunsRow, len(rows))
	for i := range rows {
		runs[rows[i].Source] = &rows[i]
	}
	now := s.opts.Now()
	for _, sc := range s.opts.Scanners {
		item := gen.Scanner{Name: sc.Name, Image: sc.Image, Phase: sc.Phase}
		if r := runs[sc.Name]; r != nil {
			item.LastSuccessAt = &r.LastSuccess
			if r.DbVersion != "" {
				item.DbVersion = &r.DbVersion
				if built, err := time.Parse(time.RFC3339, r.DbVersion); err == nil {
					age := max(now.Sub(built), 0)
					secs := int64(age / time.Second)
					stale := sc.MaxAge > 0 && age > sc.MaxAge
					item.DbAgeSeconds, item.DbStale = &secs, &stale
				}
			}
		}
		items = append(items, item)
	}
	return gen.ListScanners200JSONResponse{Items: items}, nil
}
