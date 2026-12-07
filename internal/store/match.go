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
	"fmt"

	"github.com/donaldgifford/boop/internal/store/db"
)

// PendingMatch is one SBOM a match runner has yet to match against a
// database version.
type PendingMatch struct {
	RepoID    int64
	CommitSHA string
	ObjectKey string
	SHA256    string
}

// PendingMatches lists the current SBOMs runner has not matched
// successfully against dbVersion, of one repository or, with repoID 0,
// of all (DESIGN-0007 § Matching).
func (s *Store) PendingMatches(ctx context.Context, runner, dbVersion string, repoID int64) ([]PendingMatch, error) {
	rows, err := db.New(s.pool).PendingMatches(ctx, db.PendingMatchesParams{RepoID: repoID, Runner: runner, DbVersion: dbVersion})
	if err != nil {
		return nil, fmt.Errorf("pending matches: %w", err)
	}
	out := make([]PendingMatch, 0, len(rows))
	for _, r := range rows {
		out = append(out, PendingMatch{RepoID: r.RepoID, CommitSHA: r.CommitSha, ObjectKey: r.ObjectKey, SHA256: r.Sha256})
	}
	return out, nil
}

// LastDBVersion is the database version of runner's newest recorded
// match, or "".
func (s *Store) LastDBVersion(ctx context.Context, runner string) (string, error) {
	v, err := db.New(s.pool).LastDBVersion(ctx, runner)
	if err != nil {
		return "", fmt.Errorf("last db version: %w", err)
	}
	return v, nil
}
