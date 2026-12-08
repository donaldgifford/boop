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
	"math"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/store/db"
)

// The importer's reads (DESIGN-0008), as boopd_scan.

// ImportRepoByID reports the repository boopd knows by GitHub ID, with
// its owner/name when it has a row, and false for one it does not know.
func (s *Store) ImportRepoByID(ctx context.Context, id int64) (slug string, ok bool, err error) {
	r, err := db.New(s.pool).ImportRepoByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("find repository %d: %w", id, err)
	}
	return r.Slug, true, nil
}

// ImportRepoBySlug reports the repository with the current owner/name,
// case-insensitively, and false for none.
func (s *Store) ImportRepoBySlug(ctx context.Context, slug string) (id int64, ok bool, err error) {
	r, err := db.New(s.pool).ImportRepoBySlug(ctx, slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("find repository %s: %w", slug, err)
	}
	return r.ID, true, nil
}

// ComponentPURLs is every versioned purl the store's components hold,
// with the repositories that have it.
func (s *Store) ComponentPURLs(ctx context.Context) ([]db.ComponentPURLsRow, error) {
	rows, err := db.New(s.pool).ComponentPURLs(ctx)
	if err != nil {
		return nil, fmt.Errorf("list component purls: %w", err)
	}
	return rows, nil
}

// SourceCursor is a source's pull cursor; empty before its first import.
func (s *Store) SourceCursor(ctx context.Context, name string) (string, error) {
	c, err := db.New(s.pool).GetSourceCursor(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the cursor of %s: %w", name, err)
	}
	return c, nil
}

// StaleCheck is what a source.stale check at at would find.
type StaleCheck struct {
	// Due is the source's open findings not seen within staleAfter.
	Due int
	// Stale is the source's flag now; Past whether the check would set
	// it.
	Stale, Past bool
}

// Changes reports whether a source.stale event would change anything.
func (c StaleCheck) Changes() bool { return c.Due > 0 || c.Stale != c.Past }

// SourceStaleCheck reads what a stale check of source at at would
// change, so the check records an event only when it changes something.
func (s *Store) SourceStaleCheck(ctx context.Context, source string, at time.Time, staleAfter time.Duration) (StaleCheck, error) {
	cutoff := at.Add(-staleAfter)
	r, err := db.New(s.pool).SourceStaleCheck(ctx, db.SourceStaleCheckParams{Source: source, Cutoff: cutoff})
	if err != nil {
		return StaleCheck{}, fmt.Errorf("check %s for stale findings: %w", source, err)
	}
	return StaleCheck{Due: int(r.Due), Stale: r.Stale, Past: r.Past}, nil
}

// Imports runs ListImports within scope, which replaces p's own. An
// import tied to no repository is read only for an operator.
func (s *Store) Imports(ctx context.Context, scope Scope, operator bool, p *db.ListImportsParams) ([]db.ListImportsRow, error) {
	q := *p
	q.AllOwners, q.Owners, q.Operator = scope.All, scope.owners(), operator
	rows, err := db.New(s.pool).ListImports(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list imports: %w", err)
	}
	return rows, nil
}

// Sources reads every source's status row, its counts since since,
// counted over the repositories scope sees unless scope is all or the
// caller is an operator (DESIGN-0013 OQ12).
func (s *Store) Sources(ctx context.Context, scope Scope, operator bool, since time.Time) ([]db.ListSourcesRow, error) {
	rows, err := db.New(s.pool).ListSources(ctx, db.ListSourcesParams{
		AllOwners: scope.All, Owners: scope.owners(), Operator: operator, Since: since,
	})
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	return rows, nil
}

// The push API's reads and the apply of a pushed document (IMPL-0007
// Phase 11).

// RecentImports is how many documents source received after since; the
// push API reads it as boopd_import for the source's per_hour cap.
func (s *Store) RecentImports(ctx context.Context, source string, since time.Time) (int, error) {
	n, err := db.New(s.pool).CountRecentImports(ctx, db.CountRecentImportsParams{Source: source, Since: since})
	if err != nil {
		return 0, fmt.Errorf("count the imports of %s: %w", source, err)
	}
	return int(n), nil
}

// ErrImportNotFound is an import the store has no row for.
var ErrImportNotFound = errors.New("import not found")

// ReceivedImport is an import's import.received payload and its outcome
// now; ErrImportNotFound when there is no such import.
func (s *Store) ReceivedImport(ctx context.Context, id string) (*ImportReceived, string, error) {
	q := db.New(s.pool)
	row, err := q.GetImportState(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("import %s: %w", id, ErrImportNotFound)
	}
	if err != nil {
		return nil, "", fmt.Errorf("read import %s: %w", id, err)
	}
	raw, err := q.GetImportReceivedData(ctx, db.GetImportReceivedDataParams{OccurredAt: row.ReceivedAt, Key: ImportReceivedKey(id)})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("import %s: no import.received at %s: %w", id, row.ReceivedAt, ErrImportNotFound)
	}
	if err != nil {
		return nil, "", fmt.Errorf("read the import.received of %s: %w", id, err)
	}
	d, err := DecodeData(KindImportReceived, raw)
	if err != nil {
		return nil, "", fmt.Errorf("decode the import.received of %s: %w", id, err)
	}
	rec, ok := d.(*ImportReceived)
	if !ok {
		return nil, "", fmt.Errorf("import %s: import.received decodes to %T", id, d)
	}
	return rec, row.Outcome, nil
}

// PendingImports is up to limit of source's imports still only received
// before before, oldest first.
func (s *Store) PendingImports(ctx context.Context, source string, before time.Time, limit int) ([]string, error) {
	ids, err := db.New(s.pool).ListPendingImports(ctx, db.ListPendingImportsParams{
		Source: source, Before: before, MaxRows: int32(min(max(limit, 0), math.MaxInt32)),
	})
	if err != nil {
		return nil, fmt.Errorf("list the pending imports of %s: %w", source, err)
	}
	return ids, nil
}
