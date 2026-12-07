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

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/store/db"
)

// MaxAdvisoryRepositories bounds the repositories an advisory read
// lists.
const MaxAdvisoryRepositories = 1000

// AdvisoryDetail is an advisory with the repositories in scope it
// affects.
type AdvisoryDetail struct {
	db.GetAdvisoryRow

	Repositories []db.ListAdvisoryRepositoriesRow
}

// Findings runs ListFindings within scope, which replaces p's own. A
// finding with no repository is read only for an operator.
func (s *Store) Findings(ctx context.Context, scope Scope, operator bool, p *db.ListFindingsParams) ([]db.ListFindingsRow, error) {
	q := *p
	q.AllOwners, q.Owners, q.Operator = scope.All, scope.owners(), operator
	rows, err := db.New(s.pool).ListFindings(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("list findings: %w", err)
	}
	return rows, nil
}

// FindingReports is every source's report of the issue finding id is
// one of, by source. Unknown, out of scope, and a finding with no
// repository read by anyone but an operator are all ErrNotFound.
func (s *Store) FindingReports(ctx context.Context, scope Scope, operator bool, id int64) ([]db.ListFindingReportsRow, error) {
	rows, err := db.New(s.pool).ListFindingReports(ctx, db.ListFindingReportsParams{
		ID: id, Operator: operator, AllOwners: scope.All, Owners: scope.owners(),
	})
	if err != nil {
		return nil, fmt.Errorf("read finding %d: %w", id, err)
	}
	if len(rows) == 0 {
		return nil, ErrNotFound
	}
	return rows, nil
}

// Advisory reads the advisory name identifies or aliases, with the
// repositories in scope it affects. The advisory is public data; an
// unknown one is ErrNotFound.
func (s *Store) Advisory(ctx context.Context, scope Scope, name string) (*AdvisoryDetail, error) {
	q := db.New(s.pool)
	a, err := q.GetAdvisory(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read advisory %s: %w", name, err)
	}
	repos, err := q.ListAdvisoryRepositories(ctx, db.ListAdvisoryRepositoriesParams{
		AdvisoryID: &a.ID, AllOwners: scope.All, Owners: scope.owners(), Lim: MaxAdvisoryRepositories,
	})
	if err != nil {
		return nil, fmt.Errorf("list advisory %s repositories: %w", a.ID, err)
	}
	return &AdvisoryDetail{GetAdvisoryRow: a, Repositories: repos}, nil
}

// Components runs ListComponents. The caller has checked the
// repository is in scope.
func (s *Store) Components(ctx context.Context, p *db.ListComponentsParams) ([]db.Component, error) {
	rows, err := db.New(s.pool).ListComponents(ctx, *p)
	if err != nil {
		return nil, fmt.Errorf("list components: %w", err)
	}
	return rows, nil
}

// Scans runs ListScans. The caller has checked the repository is in
// scope.
func (s *Store) Scans(ctx context.Context, p *db.ListScansParams) ([]db.ListScansRow, error) {
	rows, err := db.New(s.pool).ListScans(ctx, *p)
	if err != nil {
		return nil, fmt.Errorf("list scans: %w", err)
	}
	return rows, nil
}

// SBOM reads a repository's current SBOM record, ErrNotFound when it
// has none matching p. The caller has checked the repository is in
// scope.
func (s *Store) SBOM(ctx context.Context, p *db.GetSBOMParams) (*db.Sbom, error) {
	row, err := db.New(s.pool).GetSBOM(ctx, *p)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read sbom of %d: %w", p.RepoID, err)
	}
	return &row, nil
}

// ScannerRuns reads each scan source's last successful run and the
// newest database it matched against, for GET /scanners.
func (s *Store) ScannerRuns(ctx context.Context) ([]db.ScannerRunsRow, error) {
	rows, err := db.New(s.pool).ScannerRuns(ctx)
	if err != nil {
		return nil, fmt.Errorf("read scanner runs: %w", err)
	}
	return rows, nil
}
