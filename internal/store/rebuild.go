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
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store/db"
)

// CycloneDXJSON is the SBOM format restoreSBOMs reads back.
const CycloneDXJSON = "cyclonedx-json"

// DefaultRebuildBatch is how many events Rebuild reads at a time.
const DefaultRebuildBatch = 1000

// RebuildResult is what Rebuild replayed.
type RebuildResult struct {
	// Events is how many events went through an apply or were
	// timeline-only.
	Events int
	// Unknown is how many were of a kind this boopd does not know, and
	// were skipped.
	Unknown int
	// MissingObjects is how many kept their data in an object that is
	// gone, deleted by retention, and were skipped.
	MissingObjects int
	// RestoredSBOMs is how many current SBOMs whose sbom.stored event
	// had aged out were restored, with their components, from the SBOM
	// object.
	RestoredSBOMs int
}

// Rebuild truncates the projections and replays the log through the same
// applies Append uses, in (occurred_at, id) order, batch events at a
// time. It runs in one transaction as the owner: writers block on the
// truncated tables until it commits, then apply on top, so nothing is
// lost or applied twice. objects reads the events whose data is in the
// object store; it may be nil when there are none.
func Rebuild(
	ctx context.Context, pool *pgxpool.Pool, objects Objects, batch int, logger *slog.Logger,
) (res RebuildResult, err error) {
	if batch <= 0 {
		batch = DefaultRebuildBatch
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, fmt.Errorf("begin rebuild: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx) //nolint:errcheck // the rebuild error is the one to report
		}
	}()
	q := db.New(tx)
	sboms, err := q.ListSBOMs(ctx)
	if err != nil {
		return res, fmt.Errorf("read sboms: %w", err)
	}
	if err := q.TruncateProjections(ctx); err != nil {
		return res, fmt.Errorf("truncate projections: %w", err)
	}

	if err := replay(ctx, q, objects, batch, logger, &res); err != nil {
		return res, err
	}
	if res.RestoredSBOMs, err = restoreSBOMs(ctx, q, objects, sboms, logger); err != nil {
		return res, err
	}

	if err := tx.Commit(ctx); err != nil {
		return res, fmt.Errorf("commit rebuild: %w", err)
	}
	return res, nil
}

// replay applies the whole log in (occurred_at, id) order, batch events
// at a time, counting into res.
func replay(ctx context.Context, q *db.Queries, objects Objects, batch int, logger *slog.Logger, res *RebuildResult) error {
	after := db.ListEventsAfterParams{Batch: i32(batch)}
	for {
		rows, err := q.ListEventsAfter(ctx, after)
		if err != nil {
			return fmt.Errorf("read events: %w", err)
		}
		for i := range rows {
			e, ok, err := eventOf(&rows[i])
			if err != nil {
				return err
			}
			if !ok {
				res.Unknown++
				continue
			}
			if err := load(ctx, objects, &e); errors.Is(err, artifacts.ErrNotFound) {
				logger.WarnContext(ctx, "rebuild skipped an event whose object is gone", "key", e.Key, "error", err)
				res.MissingObjects++
				continue
			} else if err != nil {
				return err
			}
			if err := apply(ctx, q, &e); err != nil {
				return err
			}
			res.Events++
		}
		if len(rows) < batch {
			return nil
		}
		last := rows[len(rows)-1]
		after.AfterOccurredAt, after.AfterID = last.OccurredAt, last.ID
		logger.DebugContext(ctx, "rebuild progress", "events", res.Events, "at", last.OccurredAt)
	}
}

// restoreSBOMs puts back each SBOM the log no longer reproduces, its
// sbom.stored event having aged out, with its components read from the
// SBOM object (DESIGN-0006 § Object storage). An SBOM the log does
// reproduce, or a newer one, is left as the replay made it. Without an
// object store, or with the object gone, the SBOM stays dropped.
func restoreSBOMs(ctx context.Context, q *db.Queries, objects Objects, before []db.Sbom, logger *slog.Logger) (int, error) {
	if objects == nil {
		return 0, nil
	}

	restored := 0
	for i := range before {
		s := &before[i]
		n, err := q.UpsertSBOM(ctx, db.UpsertSBOMParams{
			RepoID: s.RepoID, Source: s.Source, CommitSha: s.CommitSha, Format: s.Format,
			ObjectKey: s.ObjectKey, Sha256: s.Sha256, ComponentCount: s.ComponentCount,
			GeneratedAt: s.GeneratedAt,
		})
		if err != nil {
			return restored, fmt.Errorf("restore sbom %d/%s: %w", s.RepoID, s.Source, err)
		}
		if n == 0 {
			continue // the replay holds a newer SBOM
		}
		if done, err := alreadyReplayed(ctx, q, s); err != nil || done {
			if err != nil {
				return restored, err
			}
			continue
		}

		if s.Format != CycloneDXJSON {
			// Only CycloneDX is read back; an imported SPDX SBOM whose
			// event aged out is dropped, as one whose object is gone.
			if derr := q.DeleteSBOM(ctx, db.DeleteSBOMParams{RepoID: s.RepoID, Source: s.Source}); derr != nil {
				return restored, derr
			}
			continue
		}
		data, err := objects.Get(ctx, s.ObjectKey, s.Sha256)
		if err != nil {
			logger.WarnContext(ctx, "rebuild could not restore an SBOM", "key", s.ObjectKey, "error", err)
			if derr := q.DeleteSBOM(ctx, db.DeleteSBOMParams{RepoID: s.RepoID, Source: s.Source}); derr != nil {
				return restored, derr
			}
			continue
		}
		cs, err := findings.ComponentsFromCycloneDX(data)
		if err != nil {
			return restored, fmt.Errorf("restore sbom %s: %w", s.ObjectKey, err)
		}
		if err := replaceComponents(ctx, q, s.RepoID, s.Source, cs); err != nil {
			return restored, err
		}
		restored++
	}

	return restored, nil
}

// alreadyReplayed reports whether the replay applied s itself: then its
// components are already the event's, and nothing is restored.
func alreadyReplayed(ctx context.Context, q *db.Queries, s *db.Sbom) (bool, error) {
	n, err := q.CountComponents(ctx, db.CountComponentsParams{RepoID: s.RepoID, Source: s.Source})
	if err != nil {
		return false, fmt.Errorf("count components %d/%s: %w", s.RepoID, s.Source, err)
	}
	return n > 0 || s.ComponentCount == 0, nil
}

// eventOf decodes a stored row. It reports false for a kind this boopd
// does not know.
func eventOf(r *db.ListEventsAfterRow) (Event, bool, error) {
	kind := Kind(r.Kind)
	if _, ok := kinds[kind]; !ok {
		return Event{}, false, nil
	}
	data, err := DecodeData(kind, r.Data)
	if err != nil {
		return Event{}, false, fmt.Errorf("event %d (%s): %w", r.ID, r.Key, err)
	}
	return Event{
		Key:            r.Key,
		OccurredAt:     r.OccurredAt.In(time.UTC),
		Kind:           kind,
		Source:         Source(r.Source),
		InstallationID: deref(r.InstallationID),
		RepoID:         deref(r.RepoID),
		PRNumber:       int(deref(r.PrNumber)),
		Actor:          Actor{Login: deref(r.ActorLogin), Type: deref(r.ActorType)},
		CauseKey:       deref(r.CauseKey),
		Summary:        r.Summary,
		Data:           data,
	}, true, nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
