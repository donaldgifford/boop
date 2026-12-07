-- Update effects (DESIGN-0009, IMPL-0007 Phase 12): the cache the
-- effect pass fills, the inputs it reads, the apply of effects.computed
-- and the API's reads.

-- name: UnmatchedPurls :many
-- The distinct purls on both sides of the proposed updates of
-- @repo_ids, or of every repository with @all, that have no cached
-- match at @db_version (DESIGN-0009 § Computing V, step 1).
SELECT DISTINCT p.purl::text AS purl
FROM (
    SELECT b.purl_from AS purl FROM branch_updates b
    WHERE @every_repo::boolean OR b.repo_id = ANY(@repo_ids::bigint[])
    UNION
    SELECT b.purl_to FROM branch_updates b
    WHERE @every_repo::boolean OR b.repo_id = ANY(@repo_ids::bigint[])
) p
WHERE p.purl IS NOT NULL
  AND NOT EXISTS (SELECT 1 FROM purl_matches m WHERE m.purl = p.purl AND m.db_version = @db_version)
ORDER BY 1;

-- name: UpsertPurlMatch :batchexec
-- One purl's advisories at one database build; a second match of the
-- same key replaces the first.
INSERT INTO purl_matches (purl, db_version, advisory_ids, matched_at)
VALUES (@purl, @db_version, @advisory_ids, @matched_at)
ON CONFLICT (purl, db_version) DO UPDATE SET
    advisory_ids = EXCLUDED.advisory_ids,
    matched_at   = EXCLUDED.matched_at;

-- name: ListPurlMatches :many
-- The cached matches of @purls at @db_version.
SELECT purl, advisory_ids
FROM purl_matches
WHERE db_version = @db_version AND purl = ANY(@purls::text[]);

-- name: CountPurlMatches :one
-- How many purls are cached at @db_version, for tests and the log.
SELECT count(*)::int FROM purl_matches WHERE db_version = @db_version;

-- name: EffectRepositories :many
-- The repositories an effect pass over every repository covers: those
-- with a proposed update, an open package finding or effects already
-- recorded.
SELECT repo_id FROM branch_updates
UNION
SELECT repo_id FROM findings WHERE repo_id IS NOT NULL AND state = 'open' AND purl IS NOT NULL
UNION
SELECT repo_id FROM effect_updates
ORDER BY 1;

-- name: EffectBranchUpdates :many
-- A repository's proposed updates with the state of their pull request:
-- '' when the update has none, or the store has not seen it.
SELECT b.branch, b.package_file, b.package_name, b.pr_number, b.purl_from, b.purl_to,
       b.current_value, b.new_value, b.current_digest, b.new_digest,
       coalesce(p.state, '')::text AS pr_state
FROM branch_updates b
LEFT JOIN pull_requests p ON p.repo_id = b.repo_id AND p.number = b.pr_number
WHERE b.repo_id = @repo_id
ORDER BY b.branch, b.package_file, b.package_name;

-- name: EffectFindings :many
-- A repository's open vulnerability findings with a package, every
-- source's report.
SELECT fingerprint, source, coalesce(advisory_id, '')::text AS advisory_id,
       coalesce(purl_base, '')::text AS purl_base, coalesce(version, '')::text AS version,
       fixed_versions, fix_state, severity
FROM findings
WHERE repo_id = @repo_id AND state = 'open' AND kind = 'vulnerability' AND purl IS NOT NULL
ORDER BY fingerprint, source;

-- name: LatestEffectSet :one
-- The newest effects.computed applied for a repository.
SELECT computed_at, db_version, digest, counts
FROM effect_sets
WHERE repo_id = @repo_id
ORDER BY computed_at DESC
LIMIT 1;

-- name: InsertEffectSet :exec
INSERT INTO effect_sets (repo_id, computed_at, db_version, digest, counts)
VALUES (@repo_id, @computed_at, @db_version, @digest, @counts)
ON CONFLICT (repo_id, computed_at) DO UPDATE SET
    db_version = EXCLUDED.db_version,
    digest     = EXCLUDED.digest,
    counts     = EXCLUDED.counts;

-- name: DeleteUpdateEffects :exec
DELETE FROM update_effects WHERE repo_id = @repo_id;

-- name: InsertUpdateEffect :batchexec
-- A package effect is one row per advisory (count 1); an image effect
-- one row per effect and severity with no advisory (DESIGN-0012 § The
-- effect).
INSERT INTO update_effects
    (repo_id, branch, package_file, package_name, advisory_id, effect, severity, db_version, computed_at,
     subject, count, base_count, remains)
VALUES
    (@repo_id, @branch, @package_file, @package_name, @advisory_id, @effect, @severity, @db_version, @computed_at,
     @subject, @count, @base_count, @remains)
ON CONFLICT (repo_id, branch, package_file, package_name, subject, effect, severity, advisory_id) DO UPDATE SET
    db_version  = EXCLUDED.db_version,
    computed_at = EXCLUDED.computed_at,
    count       = EXCLUDED.count,
    base_count  = EXCLUDED.base_count,
    remains     = EXCLUDED.remains;

-- name: DeleteEffectUpdates :exec
DELETE FROM effect_updates WHERE repo_id = @repo_id;

-- name: InsertEffectUpdate :batchexec
INSERT INTO effect_updates
    (repo_id, branch, package_file, package_name, state, db_version, computed_at,
     subject, unknown_reason, digest_from, digest_to)
VALUES
    (@repo_id, @branch, @package_file, @package_name, @state, @db_version, @computed_at,
     @subject, @unknown_reason, @digest_from, @digest_to)
ON CONFLICT (repo_id, branch, package_file, package_name) DO UPDATE SET
    state          = EXCLUDED.state,
    db_version     = EXCLUDED.db_version,
    computed_at    = EXCLUDED.computed_at,
    subject        = EXCLUDED.subject,
    unknown_reason = EXCLUDED.unknown_reason,
    digest_from    = EXCLUDED.digest_from,
    digest_to      = EXCLUDED.digest_to;

-- name: PruneEffectsOfGoneUpdates :exec
-- Drops the effects of updates a newer run.finished already replaced:
-- the effect pass read the older set, and the run asked for a new pass.
DELETE FROM update_effects e
WHERE e.repo_id = @repo_id
  AND NOT EXISTS (
    SELECT 1 FROM branch_updates b
    WHERE b.repo_id = e.repo_id AND b.branch = e.branch
      AND b.package_file = e.package_file AND b.package_name = e.package_name);

-- name: PruneEffectStatesOfGoneUpdates :exec
DELETE FROM effect_updates e
WHERE e.repo_id = @repo_id
  AND NOT EXISTS (
    SELECT 1 FROM branch_updates b
    WHERE b.repo_id = e.repo_id AND b.branch = e.branch
      AND b.package_file = e.package_file AND b.package_name = e.package_name);

-- name: ClearFindingBuckets :exec
-- Every finding of a repository loses its bucket; the apply then sets
-- the open ones the event places.
UPDATE findings SET bucket = NULL, fixed_by_branch = NULL
WHERE repo_id = @repo_id AND (bucket IS NOT NULL OR fixed_by_branch IS NOT NULL);

-- name: SetFindingBucket :batchexec
-- Every source's report of one issue gets its bucket; resolved reports
-- keep none.
UPDATE findings SET bucket = @bucket, fixed_by_branch = sqlc.narg(fixed_by_branch)
WHERE repo_id = @repo_id AND fingerprint = @fingerprint AND state = 'open';

-- name: BranchEffects :many
-- The effects of the updates on the given (repository, branch) pairs,
-- with each advisory's KEV flag and EPSS score where it is known.
SELECT e.repo_id, e.branch, e.package_file, e.package_name, e.advisory_id, e.effect, e.severity,
       e.db_version, e.computed_at, e.subject, e.count, e.base_count, e.remains,
       coalesce(a.kev, false)::boolean AS kev, a.epss
FROM update_effects e
JOIN (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@branches::text[]) AS branch) k
  ON k.repo_id = e.repo_id AND k.branch = e.branch
LEFT JOIN advisories a ON a.id = e.advisory_id
ORDER BY e.repo_id, e.branch, e.package_file, e.package_name, e.subject, e.effect, e.severity, e.advisory_id;

-- name: BranchEffectStates :many
-- Whether the effects of the updates on the given (repository, branch)
-- pairs are known.
SELECT s.repo_id, s.branch, s.package_file, s.package_name, s.state, s.db_version, s.computed_at,
       s.subject, s.unknown_reason, s.digest_from, s.digest_to
FROM effect_updates s
JOIN (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@branches::text[]) AS branch) k
  ON k.repo_id = s.repo_id AND k.branch = s.branch
ORDER BY s.repo_id, s.branch, s.package_file, s.package_name;

-- name: BucketCounts :many
-- Open vulnerability findings with a bucket by bucket and severity rank,
-- one per repository and issue, within scope; of one repository when
-- @repo_id is set.
WITH items AS (
    SELECT f.repo_id, f.fingerprint,
           max(f.bucket)::text AS bucket,
           max(CASE f.severity WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END)::int AS rank
    FROM findings f
    JOIN repositories r ON r.id = f.repo_id
    WHERE f.state = 'open' AND f.bucket IS NOT NULL
      AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))
      AND (sqlc.narg(repo_id)::bigint IS NULL OR f.repo_id = sqlc.narg(repo_id)::bigint)
    GROUP BY f.repo_id, f.fingerprint
)
SELECT bucket, rank, count(*)::int AS count
FROM items
GROUP BY bucket, rank
ORDER BY bucket, rank DESC;

-- name: SeriesBuckets :many
-- Open findings per bucket at each bucket's end: per repository the
-- counts of its newest effects.computed by then.
SELECT g.at::timestamptz AS at, c.key::text AS bucket, sum(c.value::int)::int AS count
FROM generate_series(@origin::timestamptz, @last::timestamptz, @step::interval) AS g(at)
CROSS JOIN repositories r
CROSS JOIN LATERAL (
    SELECT es.counts FROM effect_sets es
    WHERE es.repo_id = r.id AND es.computed_at < g.at + @step::interval
    ORDER BY es.computed_at DESC
    LIMIT 1
) s
CROSS JOIN LATERAL jsonb_each_text(s.counts) c
WHERE (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: DeleteStalePurlMatches :execrows
-- Retention of the cache: rows of an older database build than the
-- newest, matched before @before.
DELETE FROM purl_matches
WHERE matched_at < @before::timestamptz
  AND db_version < (SELECT max(db_version) FROM purl_matches);

-- name: DeleteEffectSetsBefore :execrows
-- Retention of the series: effect sets computed before @before, but
-- each repository's newest, which is the order guard.
DELETE FROM effect_sets es
WHERE es.computed_at < @before::timestamptz
  AND es.computed_at < (SELECT max(x.computed_at) FROM effect_sets x WHERE x.repo_id = es.repo_id);

-- name: AnnotationUpdates :many
-- A repository's proposed updates with the Renovate fields a generated
-- package rule matches by, one row per update and advisory it fixes, or
-- one row with no advisory for an update that fixes nothing
-- (IMPL-0007 13.3). The boopd worker reads it as boopd_worker.
-- An image update's fixes come as one row per severity, subject image,
-- with no advisory: its count, how many are in OS packages, and what
-- remains at that severity (DESIGN-0012 § Surfaces).
SELECT b.branch, b.package_file, b.package_name, b.update_type, b.from_version,
       b.current_value, b.new_value,
       coalesce(e.subject, 'package')::text AS subject,
       coalesce(e.advisory_id, '')::text AS advisory_id,
       coalesce(e.severity, '')::text AS severity,
       coalesce(e.count, 0)::int AS count,
       coalesce(e.base_count, 0)::int AS base_count,
       coalesce(e.remains, 0)::int AS remains,
       coalesce(a.kev, false)::boolean AS kev
FROM branch_updates b
LEFT JOIN update_effects e
       ON e.repo_id = b.repo_id AND e.branch = b.branch AND e.package_file = b.package_file
      AND e.package_name = b.package_name AND e.effect = 'fixes'
LEFT JOIN advisories a ON a.id = e.advisory_id AND e.subject = 'package'
WHERE b.repo_id = @repo_id
ORDER BY b.branch, b.package_file, b.package_name, e.subject, e.severity, e.advisory_id;

-- name: RecordedFixes :many
-- A repository's recorded fixes with their advisories' known-exploited
-- flag, read before an effect pass appends, to tell a new urgent fix
-- (IMPL-0007 13.5).
SELECT e.branch, e.package_file, e.package_name, e.advisory_id, e.severity,
       coalesce(a.kev, false)::boolean AS kev
FROM update_effects e
LEFT JOIN advisories a ON a.id = e.advisory_id
WHERE e.repo_id = @repo_id AND e.effect = 'fixes' AND e.subject = 'package'
ORDER BY e.branch, e.package_file, e.package_name, e.advisory_id;
