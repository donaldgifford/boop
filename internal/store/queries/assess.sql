-- Update assessment (DESIGN-0011, IMPL-0007 Phase 16): the applies of
-- update.assessed and update.outcome, what boopd-scan's ComputeSignals
-- reads, and the API's reads.

-- name: UpsertPRSignals :exec
-- UpsertPRSignals keeps the newest signals of a pull request.
INSERT INTO pr_signals (
    repo_id, number, branch, update_type, majors, minors, patches, additions, deletions, changed_files,
    diff_shape, ci, fleet_merged, fleet_reverted, fleet_closed, fleet_open, fleet_open_since,
    fixes, introduces, updates, digest, classification, computed_at
) VALUES (
    @repo_id, @number, @branch, @update_type, sqlc.narg(majors), sqlc.narg(minors), sqlc.narg(patches),
    sqlc.narg(additions), sqlc.narg(deletions), sqlc.narg(changed_files),
    @diff_shape, @ci, @fleet_merged, @fleet_reverted, @fleet_closed, @fleet_open, sqlc.narg(fleet_open_since),
    sqlc.narg(fixes), sqlc.narg(introduces), @updates, @digest, sqlc.narg(classification), @computed_at
)
ON CONFLICT (repo_id, number) DO UPDATE SET
    branch = excluded.branch,
    update_type = excluded.update_type,
    majors = excluded.majors,
    minors = excluded.minors,
    patches = excluded.patches,
    additions = excluded.additions,
    deletions = excluded.deletions,
    changed_files = excluded.changed_files,
    diff_shape = excluded.diff_shape,
    ci = excluded.ci,
    fleet_merged = excluded.fleet_merged,
    fleet_reverted = excluded.fleet_reverted,
    fleet_closed = excluded.fleet_closed,
    fleet_open = excluded.fleet_open,
    fleet_open_since = excluded.fleet_open_since,
    fixes = excluded.fixes,
    introduces = excluded.introduces,
    updates = excluded.updates,
    digest = excluded.digest,
    classification = excluded.classification,
    computed_at = excluded.computed_at
WHERE pr_signals.computed_at <= excluded.computed_at;

-- name: UpsertUpdateOutcome :exec
-- UpsertUpdateOutcome keeps the newest outcome of a pull request.
INSERT INTO update_outcomes (repo_id, number, outcome, decided_at, final, human_commits, evidence, recorded_at)
VALUES (@repo_id, @number, @outcome, @decided_at, @final, @human_commits, @evidence::text[], @recorded_at)
ON CONFLICT (repo_id, number) DO UPDATE SET
    outcome = excluded.outcome,
    decided_at = excluded.decided_at,
    final = excluded.final,
    human_commits = excluded.human_commits,
    evidence = excluded.evidence,
    recorded_at = excluded.recorded_at
WHERE update_outcomes.recorded_at <= excluded.recorded_at;

-- name: AssessCandidates :many
-- AssessCandidates pages the pull requests a pass looks at, in
-- (repo_id, number) order after the given one: every open one, every
-- one with no signals yet, and every one whose outcome is not final.
-- repo_ids limits them to some repositories; null is every one.
SELECT pr.repo_id, pr.number, pr.branch, pr.state, pr.opened_at, pr.merged_at, pr.closed_at,
       pr.additions, pr.deletions, pr.changed_files, pr.checks,
       s.digest AS signals_digest, s.updates AS signals_updates, s.classification AS signals_classification,
       o.outcome, o.decided_at AS outcome_decided_at, o.final AS outcome_final,
       o.human_commits AS outcome_human_commits, o.evidence AS outcome_evidence
FROM pull_requests pr
LEFT JOIN pr_signals s ON s.repo_id = pr.repo_id AND s.number = pr.number
LEFT JOIN update_outcomes o ON o.repo_id = pr.repo_id AND o.number = pr.number
WHERE (sqlc.narg(repo_ids)::bigint[] IS NULL OR pr.repo_id = ANY(sqlc.narg(repo_ids)::bigint[]))
  AND (pr.state = 'open' OR s.repo_id IS NULL OR o.final IS NOT TRUE)
  AND (pr.repo_id, pr.number) > (@after_repo::bigint, @after_number::integer)
ORDER BY pr.repo_id, pr.number
LIMIT @lim;

-- name: RunUpdatesForBranch :many
-- RunUpdatesForBranch is the newest run.finished up to before that
-- proposed an update on branch: where a pull request's updates are
-- read once its branch has left branch_updates.
SELECT data FROM events
WHERE kind = 'run.finished' AND repo_id = @repo_id AND occurred_at <= @before
  AND data->'updates' @> jsonb_build_array(jsonb_build_object('branch', @branch::text))
ORDER BY occurred_at DESC, id DESC
LIMIT 1;

-- name: AssessBranchEffects :many
-- AssessBranchEffects counts the advisories each branch's updates fix
-- and introduce, for branches with an effect.
SELECT u.repo_id, u.branch,
       count(DISTINCT e.advisory_id) FILTER (WHERE e.effect = 'fixes')::integer AS fixes,
       count(DISTINCT e.advisory_id) FILTER (WHERE e.effect = 'introduces')::integer AS introduces
FROM effect_updates u
JOIN (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@branches::text[]) AS branch) b
  ON b.repo_id = u.repo_id AND b.branch = u.branch
LEFT JOIN update_effects e
  ON e.repo_id = u.repo_id AND e.branch = u.branch AND e.package_file = u.package_file AND e.package_name = u.package_name
GROUP BY u.repo_id, u.branch;

-- name: FleetPullRequests :many
-- FleetPullRequests is every assessed pull request that carried an
-- update: needle is a one-element array of its identity.
SELECT s.repo_id, s.number, pr.state, pr.opened_at, o.outcome
FROM pr_signals s
JOIN pull_requests pr ON pr.repo_id = s.repo_id AND pr.number = s.number
LEFT JOIN update_outcomes o ON o.repo_id = s.repo_id AND o.number = s.number
WHERE s.updates @> @needle::jsonb;

-- name: PullRequestPushes :many
-- PullRequestPushes are the pushes to a pull request's branch, with who
-- pushed and the author the event recorded.
SELECT key, coalesce(actor_login, '')::text AS actor_login, coalesce(actor_type, '')::text AS actor_type,
       coalesce(data->>'author', '')::text AS author
FROM events
WHERE kind = 'pr.synchronized' AND repo_id = @repo_id AND pr_number = @number
ORDER BY occurred_at, id;

-- name: PullRequestStateEvent :many
-- PullRequestStateEvent is the first event that recorded a pull
-- request in state.
SELECT key FROM events
WHERE repo_id = @repo_id AND pr_number = @number
  AND kind IN ('pr.merged', 'pr.closed', 'pr.synced') AND data->>'state' = @state::text
ORDER BY occurred_at, id
LIMIT 1;

-- name: RunsFinishedBetween :many
-- RunsFinishedBetween is a repository's run.finished events in a time
-- window, oldest first.
SELECT key, data FROM events
WHERE kind = 'run.finished' AND repo_id = @repo_id AND occurred_at >= @since AND occurred_at <= @until
ORDER BY occurred_at, id;

-- name: LatestReleaseNotes :many
-- LatestReleaseNotes is the release-notes section of the newest
-- pull_request delivery for a pull request that carried one: the text a
-- classifier reads (DESIGN-0011 § What the model is given), kept for the
-- payload subset's retention.
SELECT (payload->>'release_notes')::text AS release_notes
FROM webhook_deliveries
WHERE repo_id = @repo_id AND event = 'pull_request'
  AND payload->>'number' = @number::text AND payload->>'release_notes' IS NOT NULL
ORDER BY received_at DESC NULLS LAST
LIMIT 1;

-- name: PullRequestAssessments :many
-- PullRequestAssessments are the signals and outcomes of some pull
-- requests, for the API; a pull request with neither has no row.
SELECT k.repo_id::bigint AS repo_id, k.number::integer AS number,
       s.computed_at, s.update_type, s.majors, s.minors, s.patches, s.additions, s.deletions, s.changed_files,
       s.diff_shape, s.ci, s.fleet_merged, s.fleet_reverted, s.fleet_closed, s.fleet_open, s.fleet_open_since,
       s.fixes, s.introduces, s.updates, s.classification,
       o.outcome, o.decided_at, o.final, o.human_commits, o.evidence,
       c.status AS class_status, c.error AS class_error, c.breaking_risk, c.confidence, c.breaking_changes,
       c.requires_action, c.notes_quality, c.endpoint AS class_endpoint, c.created_at AS class_created_at,
       coalesce(c.usage->>'model', '')::text AS class_model
FROM (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@numbers::integer[]) AS number) k
LEFT JOIN pr_signals s ON s.repo_id = k.repo_id AND s.number = k.number
LEFT JOIN update_outcomes o ON o.repo_id = k.repo_id AND o.number = k.number
LEFT JOIN update_classifications c
  ON c.purl_from = s.classification->>'purl_from' AND c.purl_to = s.classification->>'purl_to'
 AND c.classifier = s.classification->>'classifier' AND c.prompt_version = s.classification->>'prompt_version'
WHERE s.repo_id IS NOT NULL OR o.repo_id IS NOT NULL;

-- name: AssessBranchUpdates :many
-- AssessBranchUpdates are the proposed updates on some branches, with
-- the values the diff shape reads.
SELECT u.repo_id, u.branch, u.package_file, u.package_name, u.dep_name, u.manager, u.datasource, u.update_type,
       u.from_version, u.to_version, u.current_value, u.new_value, u.purl_from, u.purl_to
FROM branch_updates u
JOIN (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@branches::text[]) AS branch) k
  ON k.repo_id = u.repo_id AND k.branch = u.branch
ORDER BY u.repo_id, u.branch, u.package_file, u.package_name;
