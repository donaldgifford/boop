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

	"github.com/donaldgifford/boop/internal/store/db"
)

// applyImageResolved upserts each reference; an older answer than the
// one recorded is ignored.
func applyImageResolved(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImageResolved](e)
	if err != nil {
		return err
	}
	if len(d.Refs) == 0 {
		return nil
	}
	at := orTime(d.ResolvedAt, e.OccurredAt)
	args := make([]db.UpsertImageRefParams, 0, len(d.Refs))
	for i := range d.Refs {
		r := &d.Refs[i]
		args = append(args, db.UpsertImageRefParams{
			Repository: r.Repository, Reference: r.Reference, Platform: r.Platform, IndexDigest: r.IndexDigest,
			Digest: r.Digest, SizeBytes: r.SizeBytes, UnknownReason: r.UnknownReason, RetryAt: r.RetryAt, ResolvedAt: at,
		})
	}
	return batchErr(q.UpsertImageRef(ctx, args))
}

// applyImageScanned records an image's scan; an older one is ignored.
func applyImageScanned(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImageScanned](e)
	if err != nil {
		return err
	}
	return q.UpsertImage(ctx, db.UpsertImageParams{
		Digest: d.Digest, Repository: d.Repository, Platform: d.Platform, SizeBytes: d.SizeBytes, State: d.State,
		SbomKey: nullText(d.SBOMKey), Sha256: nullText(d.SHA256), ComponentCount: i32(d.ComponentCount),
		Distro: d.Distro, Attempts: i32(d.Attempts), RetryAt: d.RetryAt, ScannedAt: orTime(d.ScannedAt, e.OccurredAt),
	})
}

// applyImageMatched records an image's match at one database build.
func applyImageMatched(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*ImageMatched](e)
	if err != nil {
		return err
	}
	matches, err := jsonValue(d.Matches, "[]")
	if err != nil {
		return err
	}
	counts, err := jsonValue(d.Counts, "{}")
	if err != nil {
		return err
	}
	return q.UpsertImageMatch(ctx, db.UpsertImageMatchParams{
		Digest: d.Digest, DbVersion: d.DBVersion, Matches: matches, Counts: counts,
		MatchedAt: orTime(d.MatchedAt, e.OccurredAt),
	})
}
