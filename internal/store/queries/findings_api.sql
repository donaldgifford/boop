-- name: ListFindings :many
-- The API's findings reads, like api.sql's, are scoped in SQL:
-- @all_owners or the repository's owner in @owners, and a finding with
-- no repository only for an @operator (DESIGN-0006 § Authorisation).
-- One item per repository and fingerprint: the fingerprint does not
-- depend on the source, so the item is every source's report of one
-- issue; its nullable columns are '' when unset. Its rank is the
-- highest severity a source gave (critical 4 to unknown 0), its state
-- open while any report is. Report filters narrow
-- the reports; severity, state and bucket filter the items. An item's
-- bucket and fixing branch are its reports' (DESIGN-0009 § Buckets for
-- a finding), with the branch's pull request. Most severe first, then
-- by the item's id, its lowest report id.
WITH items AS (
    SELECT f.repo_id, f.fingerprint,
           min(f.id)::bigint AS id,
           min(f.kind)::text AS kind,
           coalesce(min(f.advisory_id), '')::text AS advisory_id,
           coalesce(min(f.rule_id), '')::text AS rule_id,
           coalesce(min(f.purl), '')::text AS purl,
           coalesce(min(f.purl_base), '')::text AS purl_base,
           coalesce(min(f.version), '')::text AS version,
           coalesce(min(f.distro), '')::text AS distro,
           max(f.title)::text AS title,
           max(CASE f.severity WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END)::int AS rank,
           (CASE WHEN bool_or(f.state = 'open') THEN 'open'
                 WHEN bool_or(f.state = 'suppressed') THEN 'suppressed'
                 ELSE 'resolved' END)::text AS state,
           (CASE WHEN bool_or(f.fix_state = 'fixed') THEN 'fixed'
                 WHEN bool_or(f.fix_state = 'not-fixed') THEN 'not-fixed'
                 WHEN bool_or(f.fix_state = 'wont-fix') THEN 'wont-fix'
                 ELSE 'unknown' END)::text AS fix_state,
           array_agg(DISTINCT f.source ORDER BY f.source)::text[] AS sources,
           min(f.first_seen_at)::timestamptz AS first_seen_at,
           max(f.last_seen_at)::timestamptz AS last_seen_at,
           coalesce(max(f.bucket), '')::text AS bucket,
           coalesce(max(f.fixed_by_branch), '')::text AS fixed_by_branch
    FROM findings f
    LEFT JOIN repositories r ON r.id = f.repo_id
    WHERE ((f.repo_id IS NULL AND @operator::boolean) OR
           (f.repo_id IS NOT NULL AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))))
      AND (NOT @unattached::boolean OR f.repo_id IS NULL)
      AND (sqlc.narg(repo_id)::bigint IS NULL OR f.repo_id = sqlc.narg(repo_id)::bigint)
      AND (sqlc.narg(kind)::text IS NULL OR f.kind = sqlc.narg(kind)::text)
      AND (sqlc.narg(source)::text IS NULL OR f.source = sqlc.narg(source)::text)
      AND (sqlc.narg(advisory)::text IS NULL OR f.advisory_id = sqlc.narg(advisory)::text OR
           f.advisory_id IN (SELECT a.id FROM advisories a WHERE sqlc.narg(advisory)::text = ANY(a.aliases)))
      AND (sqlc.narg(purl)::text IS NULL OR f.purl = sqlc.narg(purl)::text)
      AND (sqlc.narg(purl_base)::text IS NULL OR f.purl_base = sqlc.narg(purl_base)::text)
      AND (sqlc.narg(fix_state)::text IS NULL OR f.fix_state = sqlc.narg(fix_state)::text)
    GROUP BY f.repo_id, f.fingerprint
)
SELECT i.id, i.repo_id, r.owner, r.slug, i.kind, i.advisory_id, i.rule_id, i.purl, i.purl_base, i.version,
       i.distro, i.title, i.rank, i.state, i.fix_state, coalesce(a.kev, false)::boolean AS kev, i.sources,
       i.first_seen_at, i.last_seen_at, i.bucket, i.fixed_by_branch,
       coalesce((SELECT max(b.pr_number) FROM branch_updates b
                 WHERE b.repo_id = i.repo_id AND b.branch = i.fixed_by_branch), 0)::int AS fixed_by_pr
FROM items i
LEFT JOIN repositories r ON r.id = i.repo_id
LEFT JOIN advisories a ON a.id = nullif(i.advisory_id, '')
WHERE (sqlc.narg(rank)::int IS NULL OR i.rank = sqlc.narg(rank)::int)
  AND (sqlc.narg(state)::text IS NULL OR i.state = sqlc.narg(state)::text)
  AND (sqlc.narg(kev)::boolean IS NULL OR coalesce(a.kev, false) = sqlc.narg(kev)::boolean)
  AND (sqlc.narg(bucket)::text IS NULL OR i.bucket = sqlc.narg(bucket)::text)
  AND (sqlc.narg(after_rank)::int IS NULL OR i.rank < sqlc.narg(after_rank)::int OR
       (i.rank = sqlc.narg(after_rank)::int AND i.id > sqlc.narg(after_id)::bigint))
ORDER BY i.rank DESC, i.id
LIMIT @lim;

-- name: ListFindingReports :many
-- Every source's report of the issue finding @id is one of, within
-- scope, by source; empty when @id is unknown or out of scope.
SELECT f.id, f.repo_id, r.owner, r.slug, f.source, f.kind, f.advisory_id, f.rule_id, f.purl, f.purl_base,
       f.version, f.distro, f.fixed_versions, f.fix_state, f.severity, f.location, f.title, f.state,
       f.first_seen_at, f.last_seen_at, f.resolved_at, f.scan_id
FROM findings f0
JOIN findings f ON f.fingerprint = f0.fingerprint AND f.repo_id IS NOT DISTINCT FROM f0.repo_id
LEFT JOIN repositories r ON r.id = f.repo_id
WHERE f0.id = @id
  AND ((f.repo_id IS NULL AND @operator::boolean) OR
       (f.repo_id IS NOT NULL AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))))
ORDER BY f.source, f.id;

-- name: GetAdvisory :one
-- The advisory named @name, by its identifier or an alias; the
-- identifier wins over an alias of another row.
SELECT id, aliases, summary, severity, cvss, cvss_vector, epss, kev, published_at, modified_at, urls, range_text
FROM advisories
WHERE id = @name OR @name = ANY(aliases)
ORDER BY (id = @name) DESC, id
LIMIT 1;

-- name: ListAdvisoryRepositories :many
-- The visible repositories with a finding of @advisory_id, by slug.
SELECT f.repo_id::bigint AS repo_id, r.owner, r.slug,
       min(f.id)::bigint AS finding_id,
       coalesce(array_agg(DISTINCT f.purl ORDER BY f.purl) FILTER (WHERE f.purl IS NOT NULL), '{}')::text[] AS purls,
       max(CASE f.severity WHEN 'critical' THEN 4 WHEN 'high' THEN 3 WHEN 'medium' THEN 2 WHEN 'low' THEN 1 ELSE 0 END)::int AS rank,
       (CASE WHEN bool_or(f.state = 'open') THEN 'open'
             WHEN bool_or(f.state = 'suppressed') THEN 'suppressed'
             ELSE 'resolved' END)::text AS state
FROM findings f
JOIN repositories r ON r.id = f.repo_id
WHERE f.advisory_id = @advisory_id
  AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))
GROUP BY f.repo_id, r.owner, r.slug
ORDER BY r.slug, f.repo_id
LIMIT @lim;

-- name: ListComponents :many
-- A repository's components by source and purl. q matches a LIKE
-- pattern on lower(purl).
SELECT repo_id, source, purl, purl_base, version, distro, scope, locations
FROM components
WHERE repo_id = @repo_id
  AND (sqlc.narg(scope)::text IS NULL OR scope = sqlc.narg(scope)::text)
  AND (sqlc.narg(source)::text IS NULL OR source = sqlc.narg(source)::text)
  AND (sqlc.narg(purl)::text IS NULL OR purl = sqlc.narg(purl)::text)
  AND (sqlc.narg(purl_base)::text IS NULL OR purl_base = sqlc.narg(purl_base)::text)
  AND (sqlc.narg(q)::text IS NULL OR lower(purl) LIKE sqlc.narg(q)::text)
  AND (sqlc.narg(after_source)::text IS NULL OR
       (source, purl) > (sqlc.narg(after_source)::text, sqlc.narg(after_purl)::text))
ORDER BY source, purl
LIMIT @lim;

-- name: ListScans :many
-- A repository's scans, newest first.
SELECT id, source, source_version, commit_sha, db_version, outcome, started_at, finished_at
FROM scans
WHERE repo_id = @repo_id::bigint
  AND (sqlc.narg(after_started)::timestamptz IS NULL OR
       (started_at, id) < (sqlc.narg(after_started)::timestamptz, sqlc.narg(after_id)::text))
ORDER BY started_at DESC, id DESC
LIMIT @lim;

-- name: GetSBOM :one
-- A repository's current SBOM: of @source when set, else the first
-- source by name, in @format when set.
SELECT repo_id, source, commit_sha, format, object_key, sha256, component_count, generated_at
FROM sboms
WHERE repo_id = @repo_id
  AND (sqlc.narg(source)::text IS NULL OR source = sqlc.narg(source)::text)
  AND (sqlc.narg(format)::text IS NULL OR format = sqlc.narg(format)::text)
ORDER BY source
LIMIT 1;

-- name: ScannerRuns :many
-- Each source's last successful run and the newest database it
-- matched against; db_version is a build time in RFC 3339, so the
-- greatest is the newest.
SELECT source,
       max(finished_at)::timestamptz AS last_success,
       coalesce(max(db_version) FILTER (WHERE db_version <> ''), '')::text AS db_version
FROM scans
WHERE outcome = 'Succeeded' AND finished_at IS NOT NULL
GROUP BY source
ORDER BY source;
