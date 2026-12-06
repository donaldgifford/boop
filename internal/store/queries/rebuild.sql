-- name: TruncateProjections :exec
-- TruncateProjections empties every projection. Finding IDs restart, so
-- a rebuild numbers findings in log order.
TRUNCATE installations, repositories, runs, branch_updates, dependencies,
    pull_requests, dashboard_items, webhook_deliveries, discovery_passes, dashboards,
    scans, sboms, components, advisories, findings, finding_sets, imports, sources,
    update_effects, effect_updates, effect_sets, image_refs, images, image_matches, policy_plans,
    pr_signals, update_outcomes
RESTART IDENTITY;

-- name: ListEventsAfter :many
-- ListEventsAfter pages the log in (occurred_at, id) order, after the
-- given position.
SELECT id, key, occurred_at, kind, source, installation_id, repo_id, pr_number,
       actor_login, actor_type, cause_key, summary, data
FROM events
WHERE (occurred_at, id) > (@after_occurred_at::timestamptz, @after_id::bigint)
ORDER BY occurred_at, id
LIMIT @batch;

-- name: ListSBOMs :many
-- ListSBOMs is every current SBOM, read before a rebuild truncates them.
SELECT repo_id, source, commit_sha, format, object_key, sha256, component_count, generated_at
FROM sboms
ORDER BY repo_id, source;
