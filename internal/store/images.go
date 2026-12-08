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
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/store/db"
)

// The image effect pass's reads (DESIGN-0012). boopd-scan runs them as
// boopd_scan; the image rows they read are written through the image
// events.

// ImageUpdate is one image update of a repository with the fields that
// name its two images.
type ImageUpdate struct {
	RepoID int64
	effects.UpdateKey
	Image images.Update
}

// Sides names the update's two images.
func (u *ImageUpdate) Sides() (from, to images.Side) { return images.Sides(&u.Image) }

// ImageUpdates is the image updates of repoIDs, or of every repository
// when repoIDs is nil.
func (s *Store) ImageUpdates(ctx context.Context, repoIDs []int64) ([]ImageUpdate, error) {
	return imageUpdates(ctx, db.New(s.pool), repoIDs)
}

func imageUpdates(ctx context.Context, q *db.Queries, repoIDs []int64) ([]ImageUpdate, error) {
	rows, err := q.ImageUpdateRows(ctx, db.ImageUpdateRowsParams{EveryRepo: repoIDs == nil, RepoIds: orEmptyIDs(repoIDs)})
	if err != nil {
		return nil, fmt.Errorf("image updates: %w", err)
	}
	out := make([]ImageUpdate, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, ImageUpdate{
			RepoID:    r.RepoID,
			UpdateKey: effects.UpdateKey{Branch: r.Branch, PackageFile: r.PackageFile, PackageName: r.PackageName},
			Image: images.Update{
				PackageName: r.PackageName, DepType: r.DepType, CurrentValue: r.CurrentValue, NewValue: r.NewValue,
				CurrentDigest: r.CurrentDigest, NewDigest: r.NewDigest,
			},
		})
	}
	return out, nil
}

// RefKey names one image reference.
type RefKey struct{ Repository, Reference string }

// ImageRefs is the recorded resolution of each key at platform.
func (s *Store) ImageRefs(ctx context.Context, platform string, keys []RefKey) (map[RefKey]db.ImageRef, error) {
	return imageRefs(ctx, db.New(s.pool), platform, keys)
}

func imageRefs(ctx context.Context, q *db.Queries, platform string, keys []RefKey) (map[RefKey]db.ImageRef, error) {
	out := make(map[RefKey]db.ImageRef, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	repos, refs := make([]string, 0, len(keys)), make([]string, 0, len(keys))
	for _, k := range keys {
		repos, refs = append(repos, k.Repository), append(refs, k.Reference)
	}
	rows, err := q.ListImageRefs(ctx, db.ListImageRefsParams{Repositories: repos, Refs: refs, Platform: platform})
	if err != nil {
		return nil, fmt.Errorf("image refs: %w", err)
	}
	for i := range rows {
		out[RefKey{rows[i].Repository, rows[i].Reference}] = rows[i]
	}
	return out, nil
}

// Images is the recorded images among digests.
func (s *Store) Images(ctx context.Context, digests []string) (map[string]db.Image, error) {
	return imagesOf(ctx, db.New(s.pool), digests)
}

func imagesOf(ctx context.Context, q *db.Queries, digests []string) (map[string]db.Image, error) {
	out := make(map[string]db.Image, len(digests))
	if len(digests) == 0 {
		return out, nil
	}
	rows, err := q.ListImages(ctx, digests)
	if err != nil {
		return nil, fmt.Errorf("images: %w", err)
	}
	for i := range rows {
		out[rows[i].Digest] = rows[i]
	}
	return out, nil
}

// ImageMatchesAt is the matches of digests at dbVersion; a digest with
// none recorded at that build is missing.
func (s *Store) ImageMatchesAt(ctx context.Context, dbVersion string, digests []string) (map[string][]effects.ImageMatch, error) {
	return imageMatchesAt(ctx, db.New(s.pool), dbVersion, digests)
}

func imageMatchesAt(ctx context.Context, q *db.Queries, dbVersion string, digests []string) (map[string][]effects.ImageMatch, error) {
	out := make(map[string][]effects.ImageMatch, len(digests))
	if len(digests) == 0 {
		return out, nil
	}
	rows, err := q.ListImageMatches(ctx, db.ListImageMatchesParams{DbVersion: dbVersion, Digests: digests})
	if err != nil {
		return nil, fmt.Errorf("image matches: %w", err)
	}
	for i := range rows {
		var ms []effects.ImageMatch
		if err := json.Unmarshal(rows[i].Matches, &ms); err != nil {
			return nil, fmt.Errorf("image matches of %s: %w", rows[i].Digest, err)
		}
		out[rows[i].Digest] = ms
	}
	return out, nil
}

// TouchImages marks digests as referred to at at, for retention.
func (s *Store) TouchImages(ctx context.Context, digests []string, at time.Time) error {
	if len(digests) == 0 {
		return nil
	}
	if err := db.New(s.pool).TouchImages(ctx, db.TouchImagesParams{Digests: digests, At: at}); err != nil {
		return fmt.Errorf("touch images: %w", err)
	}
	return nil
}

// imageStateReasons maps an image's state to the reason its updates are
// unknown; scanned has none.
var imageStateReasons = map[string]effects.Reason{
	ImageStateEmpty:       effects.ReasonEmpty,
	ImageStateTooLarge:    effects.ReasonTooLarge,
	ImageStateFailed:      effects.ReasonFailed,
	ImageStateRateLimited: effects.ReasonRateLimited,
}

// ImageInputs is what one repository's effect pass knows of its image
// updates at dbVersion and platform (DESIGN-0012 § The effect, § When
// the effect is unknown): both digests and their matches, or the first
// reason a side cannot be had. Equal digests need no scan.
func (s *Store) ImageInputs(ctx context.Context, repoID int64, dbVersion, platform string) (map[effects.UpdateKey]*effects.ImageUpdate, error) {
	q := db.New(s.pool)
	ups, err := imageUpdates(ctx, q, []int64{repoID})
	if err != nil {
		return nil, err
	}
	out := make(map[effects.UpdateKey]*effects.ImageUpdate, len(ups))
	if len(ups) == 0 {
		return out, nil
	}
	refs, err := imageRefs(ctx, q, platform, refKeys(ups))
	if err != nil {
		return nil, err
	}
	var digests []string
	for i := range ups {
		iu := resolvedSides(&ups[i], refs)
		out[ups[i].UpdateKey] = iu
		if iu.Reason == "" && iu.DigestFrom != iu.DigestTo {
			digests = append(digests, iu.DigestFrom, iu.DigestTo)
		}
	}
	slices.Sort(digests)
	digests = slices.Compact(digests)
	imgs, err := imagesOf(ctx, q, digests)
	if err != nil {
		return nil, err
	}
	matches, err := imageMatchesAt(ctx, q, dbVersion, digests)
	if err != nil {
		return nil, err
	}
	for _, iu := range out {
		withMatches(iu, imgs, matches)
	}
	return out, nil
}

// refKeys is the references the updates' sides name.
func refKeys(ups []ImageUpdate) []RefKey {
	var keys []RefKey
	for i := range ups {
		from, to := ups[i].Sides()
		for _, sd := range []images.Side{from, to} {
			if sd.Reason == "" {
				keys = append(keys, RefKey{sd.Repository, sd.Reference})
			}
		}
	}
	return keys
}

// withMatches gives a resolved update with two digests its matches, or
// the first side's reason it has none.
func withMatches(iu *effects.ImageUpdate, imgs map[string]db.Image, matches map[string][]effects.ImageMatch) {
	if iu.Reason != "" || iu.DigestFrom == iu.DigestTo {
		return
	}
	iu.Reason = imageReason(iu.DigestFrom, imgs, matches)
	if iu.Reason == "" {
		iu.Reason = imageReason(iu.DigestTo, imgs, matches)
	}
	if iu.Reason == "" {
		iu.From, iu.To = matches[iu.DigestFrom], matches[iu.DigestTo]
	}
}

// resolvedSides is an update's two digests from the recorded
// references, or the first side's reason: its own, pending for a
// reference not resolved yet, or the one recorded.
func resolvedSides(u *ImageUpdate, refs map[RefKey]db.ImageRef) *effects.ImageUpdate {
	from, to := u.Sides()
	iu := &effects.ImageUpdate{}
	var reasons [2]effects.Reason
	for i, sd := range []images.Side{from, to} {
		digest, reason := sideDigest(sd, refs)
		reasons[i] = reason
		if i == 0 {
			iu.DigestFrom = digest
		} else {
			iu.DigestTo = digest
		}
	}
	switch {
	case iu.DigestFrom != "" && iu.DigestFrom == iu.DigestTo:
	case reasons[0] != "":
		iu.Reason = reasons[0]
	default:
		iu.Reason = reasons[1]
	}
	return iu
}

func sideDigest(sd images.Side, refs map[RefKey]db.ImageRef) (string, effects.Reason) {
	if sd.Reason != "" {
		return "", sd.Reason
	}
	ref, ok := refs[RefKey{sd.Repository, sd.Reference}]
	switch {
	case !ok:
		return "", effects.ReasonPending
	case ref.UnknownReason != "":
		return "", effects.Reason(ref.UnknownReason)
	case ref.Digest == "":
		return "", effects.ReasonPending
	default:
		return ref.Digest, ""
	}
}

// imageReason is why a digest's matches are not usable: pending with no
// scan or no match at the build yet, or the scan's own state.
func imageReason(digest string, imgs map[string]db.Image, matches map[string][]effects.ImageMatch) effects.Reason {
	img, ok := imgs[digest]
	if !ok {
		return effects.ReasonPending
	}
	if r, bad := imageStateReasons[img.State]; bad {
		return r
	}
	if _, ok := matches[digest]; !ok {
		return effects.ReasonPending
	}
	return ""
}

// ImageDetail is one image as the API shows it.
type ImageDetail struct {
	Image db.Image
	// Match is its newest match; nil for none yet.
	Match *db.ImageMatch
	// References are the references that resolve to it.
	References []db.ImageReferencesRow
}

// ImageDetail reads an image, if a caller in scope can see it: some
// repository in scope has an update whose image effect was computed
// from it. ErrNotFound otherwise.
func (s *Store) ImageDetail(ctx context.Context, scope Scope, digest string) (*ImageDetail, error) {
	q := db.New(s.pool)
	ok, err := q.ImageVisible(ctx, db.ImageVisibleParams{Digest: digest, AllOwners: scope.All, Owners: scope.owners()})
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", digest, err)
	}
	if !ok {
		return nil, ErrNotFound
	}
	img, err := q.GetImage(ctx, digest)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("image %s: %w", digest, err)
	}
	out := &ImageDetail{Image: img}
	m, err := q.LatestImageMatch(ctx, digest)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("image %s matches: %w", digest, err)
	default:
		out.Match = &m
	}
	if out.References, err = q.ImageReferences(ctx, digest); err != nil {
		return nil, fmt.Errorf("image %s references: %w", digest, err)
	}
	return out, nil
}

// MaxImagesOfRepository caps ImagesOfRepository.
const MaxImagesOfRepository = 50

// ImagesOfRepository is the known images of an image repository that
// scope may see, newest referred to first and at most
// MaxImagesOfRepository; with a digest, only those it names (as the
// reference, or the index or platform digest it resolved to).
func (s *Store) ImagesOfRepository(ctx context.Context, scope Scope, repository, reference string) ([]db.ImagesOfRepositoryRow, error) {
	var ref *string
	if reference != "" {
		ref = &reference
	}
	rows, err := db.New(s.pool).ImagesOfRepository(ctx, db.ImagesOfRepositoryParams{
		Repository: repository, Reference: ref, AllOwners: scope.All, Owners: scope.owners(), Lim: MaxImagesOfRepository,
	})
	if err != nil {
		return nil, fmt.Errorf("images of %s: %w", repository, err)
	}
	return rows, nil
}

// ImageMatchesFor is the matches of the two digests of an update at
// dbVersion, for a pull request's effect detail; a digest with none is
// missing.
func (s *Store) ImageMatchesFor(ctx context.Context, dbVersion string, digests []string) (map[string][]effects.ImageMatch, error) {
	return imageMatchesAt(ctx, db.New(s.pool), dbVersion, digests)
}

// ImageMatchGrace is how long an image's matches at an older build than
// its newest are kept.
const ImageMatchGrace = 24 * time.Hour

// DeleteUnreferredImages is the retention of DESIGN-0012: an image no
// effect refers to and last referred to before before goes, with its
// matches and the references that resolve to it; and an image's
// matches at an older build than its newest go after ImageMatchGrace.
// boopd-scan runs it as boopd_scan after each resolution pass. It
// returns the images deleted.
func (s *Store) DeleteUnreferredImages(ctx context.Context, before time.Time) (int64, error) {
	q := db.New(s.pool)
	var gone int64
	rows, err := q.ListUnreferredImages(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("unreferred images: %w", err)
	}
	if len(rows) > 0 {
		if gone, err = q.DeleteImages(ctx, rows); err != nil {
			return 0, fmt.Errorf("delete images: %w", err)
		}
	}
	if _, err := q.DeleteStaleImageMatches(ctx, before.Add(-ImageMatchGrace)); err != nil {
		return gone, fmt.Errorf("stale image matches: %w", err)
	}
	return gone, nil
}
