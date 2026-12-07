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

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/store/db"
)

// applyImportReceived records the document as received. It is the one
// imports apply boopd_import runs, so it writes the imports row and
// nothing else.
func applyImportReceived(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImportReceived](e)
	if err != nil {
		return err
	}
	return q.InsertImport(ctx, db.InsertImportParams{
		ID: d.ID, Source: d.Source, Mode: d.Mode, Format: d.Format,
		ObjectKey: d.ObjectKey, Sha256: d.SHA256, Size: d.Size,
		ReceivedAt: orTime(d.ReceivedAt, e.OccurredAt),
	})
}

// applyImportApplied records the outcome and counts on the import and
// the success, with its cursor, on the source.
func applyImportApplied(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImportApplied](e)
	if err != nil {
		return err
	}
	at := orTime(d.AppliedAt, e.OccurredAt)
	repoID := d.RepoID
	if repoID == 0 {
		repoID = e.RepoID
	}
	if err := q.ApplyImport(ctx, db.ApplyImportParams{
		ID: d.ID, RepoID: nullInt64(repoID), Subject: d.Subject, Unmatched: d.Unmatched,
		Components: i32(d.Components), Findings: i32(d.Findings), Advisories: i32(d.Advisories),
		FullSet: d.Full, AppliedAt: &at,
	}); err != nil {
		return err
	}
	return q.SourceApplied(ctx, db.SourceAppliedParams{
		Name: d.Source, Adapter: d.Adapter, Mode: d.Mode, Cursor: d.Cursor, At: &at,
	})
}

// applyImportRejected records the refusal on the import and the source.
func applyImportRejected(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImportRejected](e)
	if err != nil {
		return err
	}
	at := orTime(d.RejectedAt, e.OccurredAt)
	if err := q.RejectImport(ctx, db.RejectImportParams{ID: d.ID, RejectReason: d.Reason, AppliedAt: &at}); err != nil {
		return err
	}
	return q.SourceRejected(ctx, db.SourceRejectedParams{
		Name: d.Source, Adapter: d.Adapter, Mode: d.Mode, LastError: d.Reason, At: &at,
	})
}

// applySourceStale runs a stale check: first it resolves what an
// earlier check labelled, then labels what is newly past stale_after,
// so a finding is labelled stale at one check and resolved at a later
// one unless a source sees it in between. A check older than the last
// one applied changes nothing.
func applySourceStale(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*SourceStale](e)
	if err != nil {
		return err
	}
	at := orTime(d.At, e.OccurredAt)
	switch checked, err := q.GetSourceCheckedAt(ctx, d.Source); {
	case err == nil && checked != nil && !checked.Before(at):
		return nil // a later check has run; this one is out of order
	case err != nil && !errors.Is(err, pgx.ErrNoRows):
		return err
	}
	cutoff := at.Add(-d.StaleAfter)
	if _, err := q.ResolveStaleFindings(ctx, db.ResolveStaleFindingsParams{At: at, Source: d.Source, Cutoff: cutoff}); err != nil {
		return err
	}
	if _, err := q.LabelStaleFindings(ctx, db.LabelStaleFindingsParams{Source: d.Source, Cutoff: cutoff}); err != nil {
		return err
	}
	return q.SourceChecked(ctx, db.SourceCheckedParams{Name: d.Source, At: at, Cutoff: cutoff})
}
