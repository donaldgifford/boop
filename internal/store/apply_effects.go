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
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/store/db"
)

// applyEffectsComputed replaces a repository's effects and the buckets
// of its open findings (DESIGN-0009 § Data Model). An older set than
// the one applied only joins the series' history. Effects of an update a newer
// run.finished already replaced are dropped: that run asked for a new
// pass, which brings them back if they still hold.
func applyEffectsComputed(ctx context.Context, q *db.Queries, e *Event) error {
	d, err := payload[*EffectsComputed](e)
	if err != nil {
		return err
	}
	at := orTime(d.ComputedAt, e.OccurredAt)
	last, err := q.LatestEffectSet(ctx, e.RepoID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	older := err == nil && last.ComputedAt.After(at)

	// The set joins the history either way, so the series is the same
	// whatever order the events landed in.
	counts, err := jsonValue(d.Counts, "{}")
	if err != nil {
		return err
	}
	if err := q.InsertEffectSet(ctx, db.InsertEffectSetParams{
		RepoID: e.RepoID, ComputedAt: at, DbVersion: d.DBVersion, Digest: d.Digest, Counts: counts,
	}); err != nil {
		return err
	}
	if older {
		return nil
	}
	if err := replaceEffects(ctx, q, e.RepoID, d, at); err != nil {
		return err
	}
	return replaceBuckets(ctx, q, e.RepoID, d)
}

func replaceEffects(ctx context.Context, q *db.Queries, repoID int64, d *EffectsComputed, at time.Time) error {
	if err := q.DeleteUpdateEffects(ctx, repoID); err != nil {
		return err
	}
	if err := q.DeleteEffectUpdates(ctx, repoID); err != nil {
		return err
	}
	if len(d.Effects) > 0 {
		args := make([]db.InsertUpdateEffectParams, 0, len(d.Effects))
		for i := range d.Effects {
			ef := &d.Effects[i]
			p := db.InsertUpdateEffectParams{
				RepoID: repoID, Branch: ef.Branch, PackageFile: ef.PackageFile, PackageName: ef.PackageName,
				AdvisoryID: ef.AdvisoryID, Effect: string(ef.Kind), Severity: string(ef.Severity),
				DbVersion: d.DBVersion, ComputedAt: at, Subject: string(effects.SubjectPackage), Count: 1,
			}
			if ef.Image() {
				p.Subject, p.Count, p.BaseCount, p.Remains = string(effects.SubjectImage), i32(ef.Count), i32(ef.Base), i32(ef.Remains)
			}
			args = append(args, p)
		}
		if err := batchErr(q.InsertUpdateEffect(ctx, args)); err != nil {
			return err
		}
	}
	if len(d.Updates) > 0 {
		args := make([]db.InsertEffectUpdateParams, 0, len(d.Updates))
		for i := range d.Updates {
			u := &d.Updates[i]
			subject := effects.SubjectPackage
			if u.Subject != "" {
				subject = u.Subject
			}
			args = append(args, db.InsertEffectUpdateParams{
				RepoID: repoID, Branch: u.Branch, PackageFile: u.PackageFile, PackageName: u.PackageName,
				State: string(u.State), DbVersion: d.DBVersion, ComputedAt: at, Subject: string(subject),
				UnknownReason: string(u.Reason), DigestFrom: u.DigestFrom, DigestTo: u.DigestTo,
			})
		}
		if err := batchErr(q.InsertEffectUpdate(ctx, args)); err != nil {
			return err
		}
	}
	if err := q.PruneEffectsOfGoneUpdates(ctx, repoID); err != nil {
		return err
	}
	return q.PruneEffectStatesOfGoneUpdates(ctx, repoID)
}

func replaceBuckets(ctx context.Context, q *db.Queries, repoID int64, d *EffectsComputed) error {
	id := nullInt64(repoID)
	if err := q.ClearFindingBuckets(ctx, id); err != nil {
		return err
	}
	if len(d.Buckets) == 0 {
		return nil
	}
	args := make([]db.SetFindingBucketParams, 0, len(d.Buckets))
	for i := range d.Buckets {
		b := &d.Buckets[i]
		bucket := string(b.Bucket)
		args = append(args, db.SetFindingBucketParams{
			Bucket: &bucket, FixedByBranch: nullText(b.FixedByBranch), RepoID: id, Fingerprint: b.Fingerprint,
		})
	}
	return batchErr(q.SetFindingBucket(ctx, args))
}
