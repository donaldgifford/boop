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

// Sources reads every source's status row, its counts since since.
func (s *Store) Sources(ctx context.Context, since time.Time) ([]db.ListSourcesRow, error) {
	rows, err := db.New(s.pool).ListSources(ctx, since)
	if err != nil {
		return nil, fmt.Errorf("list sources: %w", err)
	}
	return rows, nil
}
