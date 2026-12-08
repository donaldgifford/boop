-- Image update effects (DESIGN-0012, IMPL-0007 Phase 14): the applies of
-- image.resolved, image.scanned and image.matched, the effect pass's
-- reads as boopd_scan, and the API's.

-- name: UpsertImageRef :batchexec
-- A newer resolution of a reference replaces an older one.
INSERT INTO image_refs
    (repository, reference, platform, index_digest, digest, size_bytes, unknown_reason, retry_at, resolved_at)
VALUES
    (@repository, @reference, @platform, @index_digest, @digest, @size_bytes, @unknown_reason,
     sqlc.narg(retry_at), @resolved_at)
ON CONFLICT (repository, reference, platform) DO UPDATE SET
    index_digest   = EXCLUDED.index_digest,
    digest         = EXCLUDED.digest,
    size_bytes     = EXCLUDED.size_bytes,
    unknown_reason = EXCLUDED.unknown_reason,
    retry_at       = EXCLUDED.retry_at,
    resolved_at    = EXCLUDED.resolved_at
WHERE image_refs.resolved_at <= EXCLUDED.resolved_at;

-- name: UpsertImage :exec
-- An image's scan; an older one than recorded is ignored. The first
-- repository it was seen under stays.
INSERT INTO images
    (digest, repository, platform, size_bytes, state, sbom_key, sha256, component_count, distro,
     attempts, retry_at, scanned_at, last_referred_at)
VALUES
    (@digest, @repository, @platform, @size_bytes, @state, sqlc.narg(sbom_key), sqlc.narg(sha256),
     @component_count, @distro, @attempts, sqlc.narg(retry_at), @scanned_at, @scanned_at)
ON CONFLICT (digest) DO UPDATE SET
    size_bytes       = EXCLUDED.size_bytes,
    state            = EXCLUDED.state,
    sbom_key         = EXCLUDED.sbom_key,
    sha256           = EXCLUDED.sha256,
    component_count  = EXCLUDED.component_count,
    distro           = EXCLUDED.distro,
    attempts         = EXCLUDED.attempts,
    retry_at         = EXCLUDED.retry_at,
    scanned_at       = EXCLUDED.scanned_at,
    last_referred_at = greatest(images.last_referred_at, EXCLUDED.scanned_at)
WHERE images.scanned_at <= EXCLUDED.scanned_at;

-- name: UpsertImageMatch :exec
INSERT INTO image_matches (digest, db_version, matches, counts, matched_at)
VALUES (@digest, @db_version, @matches, @counts, @matched_at)
ON CONFLICT (digest, db_version) DO UPDATE SET
    matches    = EXCLUDED.matches,
    counts     = EXCLUDED.counts,
    matched_at = EXCLUDED.matched_at
WHERE image_matches.matched_at <= EXCLUDED.matched_at;

-- name: ImageUpdateRows :many
-- The image updates of @repo_ids, or of every repository with
-- @every_repo: the docker datasource's rows of branch_updates with the
-- dependency's depType where the report gave one (DESIGN-0012 § From an
-- update to two digests). Waiting updates are included; dashboard_items
-- is not read.
SELECT b.repo_id, b.branch, b.package_file, b.package_name, b.current_value, b.new_value,
       b.current_digest, b.new_digest,
       coalesce((SELECT d.dep_type FROM dependencies d
                 WHERE d.repo_id = b.repo_id AND d.package_file = b.package_file
                   AND (d.dep_name = b.dep_name OR d.package_name = b.package_name)
                   AND d.dep_type <> ''
                 ORDER BY d.dep_type LIMIT 1), '')::text AS dep_type
FROM branch_updates b
WHERE b.datasource = 'docker'
  AND (@every_repo::boolean OR b.repo_id = ANY(@repo_ids::bigint[]))
ORDER BY b.repo_id, b.branch, b.package_file, b.package_name;

-- name: ListImageRefs :many
-- The resolved references among the given (repository, reference)
-- pairs at @platform.
SELECT r.repository, r.reference, r.platform, r.index_digest, r.digest, r.size_bytes, r.unknown_reason,
       r.retry_at, r.resolved_at
FROM image_refs r
JOIN (SELECT unnest(@repositories::text[]) AS repository, unnest(@refs::text[]) AS reference) k
  ON k.repository = r.repository AND k.reference = r.reference
WHERE r.platform = @platform;

-- name: ListImages :many
SELECT digest, repository, platform, size_bytes, state, sbom_key, sha256, component_count, distro,
       attempts, retry_at, scanned_at, last_referred_at
FROM images
WHERE digest = ANY(@digests::text[])
ORDER BY digest;

-- name: ListImageMatches :many
-- The matches of @digests at @db_version.
SELECT digest, db_version, matches, counts, matched_at
FROM image_matches
WHERE db_version = @db_version AND digest = ANY(@digests::text[])
ORDER BY digest;

-- name: TouchImages :exec
-- The digests an effect pass found still referred to; retention counts
-- from the last time.
UPDATE images SET last_referred_at = greatest(last_referred_at, @at::timestamptz)
WHERE digest = ANY(@digests::text[]);

-- name: GetImage :one
SELECT digest, repository, platform, size_bytes, state, sbom_key, sha256, component_count, distro,
       attempts, retry_at, scanned_at, last_referred_at
FROM images
WHERE digest = @digest;

-- name: LatestImageMatch :one
-- An image's newest match.
SELECT digest, db_version, matches, counts, matched_at
FROM image_matches
WHERE digest = @digest
ORDER BY db_version DESC
LIMIT 1;

-- name: ImageReferences :many
-- The references that resolve to a digest.
SELECT repository, reference, platform
FROM image_refs
WHERE digest = @digest
ORDER BY repository, reference, platform;

-- name: ImagesOfRepository :many
-- The known images of an image repository (GET /images?purl=), newest
-- referred to first: digests a resolved reference of @repository names,
-- with an images row. With @reference (a digest) only those it names,
-- as the index or platform digest. Visible like ImageVisible: some
-- repository in scope has an update whose image effect names the digest.
SELECT i.digest, i.repository, i.platform, i.state, i.scanned_at, i.last_referred_at,
       array_agg(DISTINCT r.reference ORDER BY r.reference)::text[] AS refs
FROM image_refs r
JOIN images i ON i.digest = r.digest
WHERE r.repository = @repository AND r.digest <> ''
  AND (sqlc.narg(reference)::text IS NULL OR r.reference = sqlc.narg(reference)::text
       OR r.index_digest = sqlc.narg(reference)::text OR r.digest = sqlc.narg(reference)::text)
  AND (@all_owners::boolean OR EXISTS (
      SELECT 1 FROM effect_updates e
      JOIN repositories o ON o.id = e.repo_id
      WHERE (e.digest_from = i.digest OR e.digest_to = i.digest)
        AND lower(o.owner) = ANY(@owners::text[])
  ))
GROUP BY i.digest
ORDER BY i.last_referred_at DESC, i.digest
LIMIT @lim;

-- name: ImageVisible :one
-- Whether a caller who can see @owners (or every owner) can see an
-- image: some repository in scope has an update whose image effect was
-- computed from it (DESIGN-0012 § Data Model).
SELECT EXISTS (
    SELECT 1 FROM effect_updates e
    JOIN repositories r ON r.id = e.repo_id
    WHERE (e.digest_from = @digest OR e.digest_to = @digest)
      AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))
)::boolean AS visible;

-- name: ListUnreferredImages :many
-- Retention (DESIGN-0012 § Retention): images no effect refers to, last
-- referred to before @before.
SELECT i.digest
FROM images i
WHERE i.last_referred_at < @before::timestamptz
  AND NOT EXISTS (SELECT 1 FROM effect_updates e WHERE e.digest_from = i.digest OR e.digest_to = i.digest)
ORDER BY i.digest;

-- name: DeleteImages :execrows
-- Deletes images with their matches and the references that resolve to
-- them; the rows counted are the images.
WITH m AS (
    DELETE FROM image_matches WHERE digest = ANY(@digests::text[])
), r AS (
    DELETE FROM image_refs WHERE digest = ANY(@digests::text[])
)
DELETE FROM images WHERE digest = ANY(@digests::text[]);

-- name: DeleteStaleImageMatches :execrows
-- An image's matches at an older build than its newest, matched before
-- @before.
DELETE FROM image_matches im
WHERE im.matched_at < @before::timestamptz
  AND im.db_version < (SELECT max(x.db_version) FROM image_matches x WHERE x.digest = im.digest);
