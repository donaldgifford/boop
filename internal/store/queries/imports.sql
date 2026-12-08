-- The imports applies and reads (DESIGN-0008, IMPL-0007 Phase 10).

-- name: InsertImport :exec
-- InsertImport records a document as received; a second delivery of
-- the same import changes nothing.
INSERT INTO imports (id, source, mode, format, object_key, sha256, size, received_at)
VALUES (@id, @source, @mode, @format, @object_key, @sha256, @size, @received_at)
ON CONFLICT (id) DO NOTHING;

-- name: ApplyImport :exec
UPDATE imports SET
    outcome    = 'applied',
    repo_id    = sqlc.narg(repo_id),
    subject    = @subject,
    unmatched  = @unmatched,
    components = @components,
    findings   = @findings,
    advisories = @advisories,
    full_set   = @full_set,
    applied_at = @applied_at
WHERE id = @id AND (imports.applied_at IS NULL OR imports.applied_at <= @applied_at);

-- name: RejectImport :exec
UPDATE imports SET
    outcome       = 'rejected',
    reject_reason = @reject_reason,
    applied_at    = @applied_at
WHERE id = @id AND (imports.applied_at IS NULL OR imports.applied_at <= @applied_at);

-- name: SourceApplied :exec
-- SourceApplied records a source's applied import: its newest success,
-- the cursor after it, and the end of a stale spell that ended before.
INSERT INTO sources (name, adapter, mode, cursor, last_ok_at)
VALUES (@name, @adapter, @mode, @cursor, @at)
ON CONFLICT (name) DO UPDATE SET
    adapter    = EXCLUDED.adapter,
    mode       = EXCLUDED.mode,
    cursor     = CASE WHEN EXCLUDED.cursor <> '' AND (sources.last_ok_at IS NULL OR sources.last_ok_at <= EXCLUDED.last_ok_at)
                      THEN EXCLUDED.cursor ELSE sources.cursor END,
    last_ok_at = GREATEST(sources.last_ok_at, EXCLUDED.last_ok_at),
    stale      = CASE WHEN sources.stale_checked_at IS NULL OR sources.stale_checked_at <= EXCLUDED.last_ok_at
                      THEN false ELSE sources.stale END;

-- name: SourceRejected :exec
-- SourceRejected records a source's newest refusal.
INSERT INTO sources (name, adapter, mode, last_error, last_error_at)
VALUES (@name, @adapter, @mode, @last_error, @at)
ON CONFLICT (name) DO UPDATE SET
    adapter       = EXCLUDED.adapter,
    mode          = EXCLUDED.mode,
    last_error    = CASE WHEN sources.last_error_at IS NULL OR sources.last_error_at <= EXCLUDED.last_error_at
                         THEN EXCLUDED.last_error ELSE sources.last_error END,
    last_error_at = GREATEST(sources.last_error_at, EXCLUDED.last_error_at);

-- name: ResolveStaleFindings :execrows
-- ResolveStaleFindings resolves, with reason stale, a source's open
-- findings an earlier check labelled stale and nothing has seen since
-- the cutoff.
UPDATE findings SET
    state           = 'resolved',
    resolved_at     = @at::timestamptz,
    resolved_reason = 'stale',
    stale           = false,
    bucket          = NULL,
    fixed_by_branch = NULL
WHERE source = @source
  AND state = 'open'
  AND stale
  AND last_seen_at < @cutoff::timestamptz;

-- name: LabelStaleFindings :execrows
-- LabelStaleFindings labels stale a source's open findings not seen
-- since the cutoff; the next check resolves them unless seen again.
UPDATE findings SET stale = true
WHERE source = @source
  AND state = 'open'
  AND NOT stale
  AND last_seen_at < @cutoff::timestamptz;

-- name: SourceChecked :exec
-- SourceChecked records a stale check: the source is stale when its
-- newest applied import is older than the cutoff. A source that never
-- applied one is not.
INSERT INTO sources (name, stale, stale_checked_at)
VALUES (@name, false, @at::timestamptz)
ON CONFLICT (name) DO UPDATE SET
    stale            = sources.last_ok_at IS NOT NULL AND sources.last_ok_at < @cutoff::timestamptz,
    stale_checked_at = GREATEST(sources.stale_checked_at, EXCLUDED.stale_checked_at);

-- name: SourceStaleCheck :one
-- SourceStaleCheck is what a stale check would change: the open findings
-- of the source not seen since the cutoff, the source's flag now, and
-- whether its newest applied import is older than the cutoff.
SELECT
    (SELECT count(*) FROM findings f
     WHERE f.source = @source AND f.state = 'open' AND f.last_seen_at < @cutoff::timestamptz)::int AS due,
    coalesce((SELECT s.stale FROM sources s WHERE s.name = @source), false)::boolean AS stale,
    coalesce((SELECT s.last_ok_at < @cutoff::timestamptz FROM sources s WHERE s.name = @source), false)::boolean AS past;

-- name: GetSourceCheckedAt :one
SELECT stale_checked_at FROM sources WHERE name = @name;

-- name: GetSourceCursor :one
SELECT cursor FROM sources WHERE name = @name;

-- name: ImportRepoByID :one
-- ImportRepoByID is a repository boopd knows by its GitHub ID: one with
-- a row, or one it has scanned.
SELECT r.id, r.slug FROM repositories r WHERE r.id = @id
UNION ALL
SELECT s.repo_id::bigint, ''::text FROM scans s
WHERE s.repo_id = @id AND NOT EXISTS (SELECT 1 FROM repositories r2 WHERE r2.id = @id)
LIMIT 1;

-- name: ImportRepoBySlug :one
-- ImportRepoBySlug is the repository with the current owner/name,
-- case-insensitively; one still onboarded wins over an old row.
SELECT id, slug FROM repositories
WHERE lower(slug) = lower(@slug)
ORDER BY offboarded_at IS NULL DESC, updated_at DESC
LIMIT 1;

-- name: ComponentPURLs :many
-- ComponentPURLs is every versioned purl in a repository's components,
-- with the repositories that have it, for the osv source.
SELECT purl, array_agg(DISTINCT repo_id ORDER BY repo_id)::bigint[] AS repo_ids
FROM components
WHERE version <> ''
GROUP BY purl
ORDER BY purl;

-- name: ListImports :many
-- The API's imports read, scoped like the findings reads: an import tied
-- to no repository is an operator's only. Newest first.
SELECT i.id, i.source, i.mode, i.format, i.repo_id, coalesce(r.owner, '')::text AS owner,
       coalesce(r.slug, '')::text AS slug, i.subject, i.unmatched, i.outcome, i.reject_reason,
       i.components, i.findings, i.advisories, i.full_set, i.sha256, i.size, i.received_at, i.applied_at
FROM imports i
LEFT JOIN repositories r ON r.id = i.repo_id
WHERE ((i.repo_id IS NULL AND @operator::boolean) OR
       (i.repo_id IS NOT NULL AND (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[]))))
  AND (sqlc.narg(id)::text IS NULL OR i.id = sqlc.narg(id)::text)
  AND (sqlc.narg(source)::text IS NULL OR i.source = sqlc.narg(source)::text)
  AND (sqlc.narg(outcome)::text IS NULL OR i.outcome = sqlc.narg(outcome)::text)
  AND (sqlc.narg(since)::timestamptz IS NULL OR i.received_at >= sqlc.narg(since)::timestamptz)
  AND (sqlc.narg(until)::timestamptz IS NULL OR i.received_at < sqlc.narg(until)::timestamptz)
  AND (sqlc.narg(after_received)::timestamptz IS NULL OR
       (i.received_at, i.id) < (sqlc.narg(after_received)::timestamptz, sqlc.narg(after_id)::text))
ORDER BY i.received_at DESC, i.id DESC
LIMIT @lim;

-- name: ListSources :many
-- Each source's status row with its counts since @since (a day ago),
-- scoped like ListImports (DESIGN-0013 OQ12): with @all_owners or
-- @operator every import and finding counts; otherwise only those of a
-- repository of @owners. own_error is the newest reject among an owner's
-- imports, which the API shows an owner in place of last_error, so an
-- owner sees no other owner's reason.
SELECT s.name, s.adapter, s.mode, s.last_ok_at, s.stale, s.stale_checked_at,
       s.last_error, s.last_error_at, coalesce(own.reject_reason, '')::text AS own_error, own.applied_at AS own_error_at,
       (SELECT count(*) FROM imports i LEFT JOIN repositories r ON r.id = i.repo_id
        WHERE i.source = s.name AND i.received_at >= @since::timestamptz
          AND (@all_owners::boolean OR @operator::boolean OR lower(r.owner) = ANY(@owners::text[])))::int AS documents,
       (SELECT coalesce(sum(i.findings), 0) FROM imports i LEFT JOIN repositories r ON r.id = i.repo_id
        WHERE i.source = s.name AND i.outcome = 'applied' AND i.received_at >= @since::timestamptz
          AND (@all_owners::boolean OR @operator::boolean OR lower(r.owner) = ANY(@owners::text[])))::int AS findings,
       (SELECT count(*) FROM imports i LEFT JOIN repositories r ON r.id = i.repo_id
        WHERE i.source = s.name AND i.outcome = 'rejected' AND i.received_at >= @since::timestamptz
          AND (@all_owners::boolean OR @operator::boolean OR lower(r.owner) = ANY(@owners::text[])))::int AS rejects,
       (SELECT count(*) FROM findings f LEFT JOIN repositories r ON r.id = f.repo_id
        WHERE f.source = s.name AND f.state = 'open'
          AND (@all_owners::boolean OR @operator::boolean OR lower(r.owner) = ANY(@owners::text[])))::int AS open_findings,
       (SELECT count(*) FROM findings f LEFT JOIN repositories r ON r.id = f.repo_id
        WHERE f.source = s.name AND f.state = 'open' AND f.stale
          AND (@all_owners::boolean OR @operator::boolean OR lower(r.owner) = ANY(@owners::text[])))::int AS stale_findings
FROM sources s
LEFT JOIN LATERAL (
    SELECT i.reject_reason, i.applied_at
    FROM imports i JOIN repositories r ON r.id = i.repo_id
    WHERE i.source = s.name AND i.outcome = 'rejected' AND lower(r.owner) = ANY(@owners::text[])
    ORDER BY i.applied_at DESC NULLS LAST, i.received_at DESC
    LIMIT 1
) own ON true
ORDER BY s.name;

-- name: CountRecentImports :one
-- CountRecentImports is how many documents a source received after
-- since: the push API's per_hour cap, read as boopd_import.
SELECT count(*) FROM imports WHERE source = @source AND received_at > @since;

-- name: GetImportState :one
-- GetImportState is an import's source, outcome and arrival.
SELECT id, source, outcome, received_at FROM imports WHERE id = @id;

-- name: GetImportReceivedData :one
-- GetImportReceivedData is the payload of an import's import.received,
-- found by its kind and time through events_kind_occurred_idx.
SELECT data FROM events
WHERE kind = 'import.received' AND occurred_at = @occurred_at AND key = @key
LIMIT 1;

-- name: ListPendingImports :many
-- ListPendingImports is a source's documents still only received before
-- before, oldest first: pushed documents whose apply has not run.
SELECT id FROM imports
WHERE source = @source AND outcome = 'received' AND received_at < @before
ORDER BY received_at, id
LIMIT @max_rows;
