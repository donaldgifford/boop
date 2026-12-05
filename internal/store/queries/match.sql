-- name: PendingMatches :many
-- PendingMatches is every current SBOM a match runner has not matched
-- successfully against db_version (DESIGN-0007 § Matching): all of them
-- after a database update, only the new ones otherwise. A repo_id of 0
-- is every repository.
SELECT s.repo_id, s.commit_sha, s.object_key, s.sha256
FROM sboms s
WHERE (sqlc.arg(repo_id)::bigint = 0 OR s.repo_id = sqlc.arg(repo_id)::bigint)
  AND s.source <> @runner
  AND NOT EXISTS (
    SELECT 1 FROM scans sc
    WHERE sc.repo_id = s.repo_id
      AND sc.source = @runner
      AND sc.commit_sha = s.commit_sha
      AND sc.db_version = @db_version
      AND sc.outcome = 'Succeeded'
  )
ORDER BY s.repo_id, s.source;

-- name: LastDBVersion :one
-- LastDBVersion is the database version of a match runner's newest
-- recorded match, or '' when it has none.
SELECT COALESCE((
    SELECT db_version FROM scans
    WHERE source = @runner AND db_version <> ''
    ORDER BY started_at DESC
    LIMIT 1
), '')::text AS db_version;
