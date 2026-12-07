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

// The API's effect reads (DESIGN-0009 § Endpoints).

// BranchEffects is the effects and effect states of the updates on some
// branches.
type BranchEffects struct {
	Effects []db.BranchEffectsRow
	States  []db.EffectUpdate
}

// BranchEffects reads the effects of the updates on the given
// (repository, branch) pairs, for a page of pull requests, updates or
// dashboard items. The caller has scoped the pairs.
func (s *Store) BranchEffects(ctx context.Context, repoIDs []int64, branches []string) (*BranchEffects, error) {
	q := db.New(s.pool)
	es, err := q.BranchEffects(ctx, db.BranchEffectsParams{RepoIds: repoIDs, Branches: branches})
	if err != nil {
		return nil, fmt.Errorf("read branch effects: %w", err)
	}
	st, err := q.BranchEffectStates(ctx, db.BranchEffectStatesParams{RepoIds: repoIDs, Branches: branches})
	if err != nil {
		return nil, fmt.Errorf("read branch effect states: %w", err)
	}
	return &BranchEffects{Effects: es, States: st}, nil
}

// BucketCounts counts open issues by bucket and severity rank within
// scope, of one repository when repoID is set.
func (s *Store) BucketCounts(ctx context.Context, scope Scope, repoID *int64) ([]db.BucketCountsRow, error) {
	rows, err := db.New(s.pool).BucketCounts(ctx, db.BucketCountsParams{
		AllOwners: scope.All, Owners: scope.owners(), RepoID: repoID,
	})
	if err != nil {
		return nil, fmt.Errorf("bucket counts: %w", err)
	}
	return rows, nil
}

// EffectSet is a repository's newest applied effects.computed: when and
// against which database; ErrNotFound for none. The caller has checked
// the repository is in scope.
func (s *Store) EffectSet(ctx context.Context, repoID int64) (*db.LatestEffectSetRow, error) {
	row, err := db.New(s.pool).LatestEffectSet(ctx, repoID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("read effects of %d: %w", repoID, err)
	}
	return &row, nil
}
