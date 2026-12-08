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
	"time"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/store/db"
)

// Source is one configured import source, as /sources reports it.
type Source struct {
	Name, Adapter, Mode string
	Every, StaleAfter   time.Duration
}

// sourcesWindow is the span /sources counts over.
const sourcesWindow = 24 * time.Hour

// importKey is the imports list's sort key, as the cursor carries it.
type importKey struct {
	At time.Time
	ID string
}

// ListImports lists imported documents, newest first (DESIGN-0008 §
// Endpoints).
func (s *server) ListImports(ctx context.Context, req gen.ListImportsRequestObject) (gen.ListImportsResponseObject, error) {
	p := req.Params
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	limit, err := limitOf(p.Limit)
	if err != nil {
		return nil, err
	}
	q := &db.ListImportsParams{
		Source: nonEmpty(p.Source), Outcome: nonEmpty(p.Outcome), Since: p.Since, Until: p.Until, Lim: limit + 1,
	}
	filters := withoutPage(p, func(q *gen.ListImportsParams) { q.Cursor, q.Limit = nil, nil })
	var after importKey
	if ok, err := afterKey(p.Cursor, &after, filters); err != nil {
		return nil, err
	} else if ok {
		q.AfterReceived, q.AfterID = &after.At, &after.ID
	}
	rows, err := s.opts.Reader.Imports(ctx, pr.Visible.Store(), pr.Operator, q)
	if err != nil {
		return nil, err
	}
	rows, next, err := paged(rows, limit, func(r *db.ListImportsRow) importKey { return importKey{r.ReceivedAt, r.ID} }, filters)
	if err != nil {
		return nil, err
	}
	items := make([]gen.Import, 0, len(rows))
	for i := range rows {
		items = append(items, importItem(&rows[i]))
	}
	return gen.ListImports200JSONResponse{Items: items, NextCursor: next}, nil
}

// GetImport reads one import; one tied to no repository is an
// operator's only, else 404.
func (s *server) GetImport(ctx context.Context, req gen.GetImportRequestObject) (gen.GetImportResponseObject, error) {
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	id := req.Id
	rows, err := s.opts.Reader.Imports(ctx, pr.Visible.Store(), pr.Operator, &db.ListImportsParams{ID: &id, Lim: 1})
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, errNotFound
	}
	return gen.GetImport200JSONResponse(importItem(&rows[0])), nil
}

// ListSources lists the configured sources with their status rows; a
// source that has received nothing yet has zero counts. An operator or
// an every-owner view sees every count; an owner sees each source with
// its counts over their own repositories and, as its last error, the
// newest reject of one of their imports (DESIGN-0013 OQ12).
func (s *server) ListSources(ctx context.Context, _ gen.ListSourcesRequestObject) (gen.ListSourcesResponseObject, error) {
	pr, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	all := pr.Visible.All() || pr.Operator
	items := make([]gen.Source, 0, len(s.opts.Sources))
	if len(s.opts.Sources) == 0 {
		return gen.ListSources200JSONResponse{Items: items}, nil
	}
	rows, err := s.opts.Reader.Sources(ctx, pr.Visible.Store(), pr.Operator, s.opts.Now().Add(-sourcesWindow))
	if err != nil {
		return nil, err
	}
	byName := make(map[string]*db.ListSourcesRow, len(rows))
	for i := range rows {
		byName[rows[i].Name] = &rows[i]
	}
	for _, src := range s.opts.Sources {
		item := gen.Source{
			Name: src.Name, Adapter: src.Adapter, Mode: src.Mode,
			EverySeconds: int64(src.Every / time.Second), StaleAfterSeconds: int64(src.StaleAfter / time.Second),
		}
		if r := byName[src.Name]; r != nil {
			item.LastOkAt, item.LastError, item.LastErrorAt = r.LastOkAt, ptrString(r.LastError), r.LastErrorAt
			if !all {
				item.LastError, item.LastErrorAt = ptrString(r.OwnError), r.OwnErrorAt
			}
			item.Stale, item.StaleCheckedAt = r.Stale, r.StaleCheckedAt
			item.Documents, item.Findings, item.Rejects = r.Documents, r.Findings, r.Rejects
			item.OpenFindings, item.StaleFindings = r.OpenFindings, r.StaleFindings
		}
		items = append(items, item)
	}
	return gen.ListSources200JSONResponse{Items: items}, nil
}

func importItem(r *db.ListImportsRow) gen.Import {
	return gen.Import{
		Id: r.ID, Source: r.Source, Mode: r.Mode, Format: r.Format, RepoId: r.RepoID,
		Owner: ptrString(r.Owner), Slug: ptrString(r.Slug), Subject: ptrString(r.Subject), Unmatched: r.Unmatched,
		Outcome: r.Outcome, RejectReason: ptrString(r.RejectReason),
		Components: r.Components, Findings: r.Findings, Advisories: r.Advisories, Full: r.FullSet,
		Sha256: r.Sha256, Size: r.Size, ReceivedAt: r.ReceivedAt, AppliedAt: r.AppliedAt,
	}
}
