-- The findings applies (DESIGN-0006, IMPL-0007 2.7).

-- name: UpsertScan :exec
-- UpsertScan applies scan.started and scan.finished in either order: a
-- field one sets is never cleared by the other, and where both set it
-- the newer event's value wins.
INSERT INTO scans
    (id, repo_id, source, source_version, commit_sha, db_version, outcome,
     started_at, finished_at, cause_key, updated_at)
VALUES
    (@id, sqlc.narg(repo_id), @source, @source_version, @commit_sha, @db_version, @outcome,
     @started_at, sqlc.narg(finished_at), sqlc.narg(cause_key), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    repo_id        = COALESCE(scans.repo_id, EXCLUDED.repo_id),
    source         = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN EXCLUDED.source ELSE scans.source END,
    source_version = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN COALESCE(NULLIF(EXCLUDED.source_version, ''), scans.source_version)
                          ELSE COALESCE(NULLIF(scans.source_version, ''), EXCLUDED.source_version) END,
    commit_sha     = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN COALESCE(NULLIF(EXCLUDED.commit_sha, ''), scans.commit_sha)
                          ELSE COALESCE(NULLIF(scans.commit_sha, ''), EXCLUDED.commit_sha) END,
    db_version     = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN COALESCE(NULLIF(EXCLUDED.db_version, ''), scans.db_version)
                          ELSE COALESCE(NULLIF(scans.db_version, ''), EXCLUDED.db_version) END,
    outcome        = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN COALESCE(NULLIF(EXCLUDED.outcome, ''), scans.outcome)
                          ELSE COALESCE(NULLIF(scans.outcome, ''), EXCLUDED.outcome) END,
    started_at     = LEAST(scans.started_at, EXCLUDED.started_at),
    finished_at    = CASE WHEN EXCLUDED.updated_at >= scans.updated_at
                          THEN COALESCE(EXCLUDED.finished_at, scans.finished_at)
                          ELSE COALESCE(scans.finished_at, EXCLUDED.finished_at) END,
    cause_key      = COALESCE(scans.cause_key, EXCLUDED.cause_key),
    updated_at     = GREATEST(scans.updated_at, EXCLUDED.updated_at);

-- name: UpsertSBOM :execrows
-- UpsertSBOM keeps the newest SBOM per repository and source. It
-- affects no row for an older one, whose components are then kept.
INSERT INTO sboms
    (repo_id, source, commit_sha, format, object_key, sha256, component_count, generated_at)
VALUES
    (@repo_id, @source, @commit_sha, @format, @object_key, @sha256, @component_count, @generated_at)
ON CONFLICT (repo_id, source) DO UPDATE SET
    commit_sha      = EXCLUDED.commit_sha,
    format          = EXCLUDED.format,
    object_key      = EXCLUDED.object_key,
    sha256          = EXCLUDED.sha256,
    component_count = EXCLUDED.component_count,
    generated_at    = EXCLUDED.generated_at
WHERE sboms.generated_at <= EXCLUDED.generated_at;

-- name: DeleteComponents :exec
DELETE FROM components WHERE repo_id = @repo_id AND source = @source;

-- name: InsertComponent :batchexec
INSERT INTO components (repo_id, source, purl, purl_base, version, distro, scope, locations)
VALUES (@repo_id, @source, @purl, @purl_base, @version, @distro, @scope, @locations)
ON CONFLICT (repo_id, source, purl) DO NOTHING;

-- name: ListAdvisoriesByName :many
-- ListAdvisoriesByName returns every advisory known by one of names,
-- as its identifier or an alias.
SELECT id, aliases, summary, severity, cvss, cvss_vector, epss, kev,
       published_at, modified_at, urls, range_text, updated_at
FROM advisories
WHERE id = ANY(@names::text[]) OR aliases && @names::text[];

-- name: UpsertAdvisory :exec
-- UpsertAdvisory writes the advisory the apply merged.
INSERT INTO advisories
    (id, aliases, summary, severity, cvss, cvss_vector, epss, kev,
     published_at, modified_at, urls, range_text, updated_at)
VALUES
    (@id, @aliases, @summary, @severity, sqlc.narg(cvss), @cvss_vector, sqlc.narg(epss), @kev,
     sqlc.narg(published_at), sqlc.narg(modified_at), @urls, @range_text, @updated_at)
ON CONFLICT (id) DO UPDATE SET
    aliases      = EXCLUDED.aliases,
    summary      = EXCLUDED.summary,
    severity     = EXCLUDED.severity,
    cvss         = EXCLUDED.cvss,
    cvss_vector  = EXCLUDED.cvss_vector,
    epss         = EXCLUDED.epss,
    kev          = EXCLUDED.kev,
    published_at = EXCLUDED.published_at,
    modified_at  = EXCLUDED.modified_at,
    urls         = EXCLUDED.urls,
    range_text   = EXCLUDED.range_text,
    updated_at   = EXCLUDED.updated_at;

-- name: DeleteAdvisories :exec
DELETE FROM advisories WHERE id = ANY(@ids::text[]);

-- name: ReattachFindings :exec
-- ReattachFindings moves findings from any of an advisory's other names
-- to its identifier.
UPDATE findings SET advisory_id = @id::text
WHERE advisory_id = ANY(@names::text[]) AND advisory_id <> @id::text;

-- name: GetFindingSet :one
SELECT observed_at FROM finding_sets WHERE repo_id = @repo_id AND source = @source;

-- name: UpsertFindingSet :exec
INSERT INTO finding_sets (repo_id, source, observed_at, scan_id)
VALUES (@repo_id, @source, @observed_at, @scan_id)
ON CONFLICT (repo_id, source) DO UPDATE SET
    observed_at = EXCLUDED.observed_at,
    scan_id     = EXCLUDED.scan_id
WHERE finding_sets.observed_at <= EXCLUDED.observed_at;

-- name: UpsertFinding :batchexec
-- UpsertFinding records one finding as seen: it opens a new one, or
-- reopens a resolved one keeping first_seen_at, and clears a stale
-- label. A suppressed finding stays suppressed. An older sighting than the last changes nothing.
INSERT INTO findings
    (fingerprint, repo_id, source, kind, advisory_id, rule_id, purl, purl_base, version,
     distro, fixed_versions, fix_state, severity, location, title, state,
     first_seen_at, last_seen_at, scan_id)
VALUES
    (@fingerprint, sqlc.narg(repo_id), @source, @kind, sqlc.narg(advisory_id), sqlc.narg(rule_id),
     sqlc.narg(purl), sqlc.narg(purl_base), sqlc.narg(version), sqlc.narg(distro),
     @fixed_versions, @fix_state, @severity, @location, @title, 'open',
     @seen_at, @seen_at, @scan_id::text)
ON CONFLICT (repo_id, source, fingerprint) DO UPDATE SET
    kind           = EXCLUDED.kind,
    advisory_id    = EXCLUDED.advisory_id,
    rule_id        = EXCLUDED.rule_id,
    purl           = EXCLUDED.purl,
    purl_base      = EXCLUDED.purl_base,
    version        = EXCLUDED.version,
    distro         = EXCLUDED.distro,
    fixed_versions = EXCLUDED.fixed_versions,
    fix_state      = EXCLUDED.fix_state,
    severity       = EXCLUDED.severity,
    location       = EXCLUDED.location,
    title          = EXCLUDED.title,
    state          = CASE WHEN findings.state = 'suppressed' THEN findings.state ELSE 'open' END,
    resolved_at    = CASE WHEN findings.state = 'suppressed' THEN findings.resolved_at END,
    resolved_reason = CASE WHEN findings.state = 'suppressed' THEN findings.resolved_reason END,
    stale          = false,
    last_seen_at   = EXCLUDED.last_seen_at,
    scan_id        = EXCLUDED.scan_id
WHERE findings.last_seen_at <= EXCLUDED.last_seen_at;

-- name: ResolveOmittedFindings :exec
-- ResolveOmittedFindings resolves the open findings of a full set's
-- repository and source that the set does not contain and that were
-- last seen before it. A resolved finding has no bucket.
UPDATE findings SET state = 'resolved', resolved_at = @observed_at::timestamptz,
    bucket = NULL, fixed_by_branch = NULL
WHERE repo_id IS NOT DISTINCT FROM sqlc.narg(repo_id)
  AND source = @source
  AND state = 'open'
  AND last_seen_at <= @observed_at::timestamptz
  AND NOT (fingerprint = ANY(@fingerprints::text[]));

-- name: DeleteSBOM :exec
DELETE FROM sboms WHERE repo_id = @repo_id AND source = @source;

-- name: CountComponents :one
SELECT count(*) FROM components WHERE repo_id = @repo_id AND source = @source;

-- name: SetRepoScanState :exec
-- SetRepoScanState records a repository's newest scan: an event older
-- than the one recorded changes nothing, and a repository with no row
-- (not onboarded for Renovate) is left alone.
UPDATE repositories SET
    scan_state   = @scan_state,
    last_scan_id = @last_scan_id,
    last_scan_at = @last_scan_at
WHERE id = @repo_id
  AND (last_scan_at IS NULL OR last_scan_at <= @last_scan_at);
