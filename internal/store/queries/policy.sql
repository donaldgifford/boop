-- Security policy (DESIGN-0010, IMPL-0007 Phase 15). The boopd worker's
-- PlanRun reads a repository's facts as boopd_worker; the applies keep
-- policy_plans and the pull requests' tier and released_by.

-- name: PolicyEffects :many
-- A repository's package fixes and introductions with what the tier
-- reads of each advisory: severity, the known-exploited flag, the EPSS
-- score, and when the repository's oldest open finding of it was first
-- seen. Image effects set no tier (DESIGN-0012), so they are left out.
SELECT e.branch, e.package_file, e.package_name, e.effect, e.advisory_id, e.severity,
       coalesce(a.kev, false)::boolean AS kev,
       coalesce(a.epss, 0)::float8 AS epss,
       coalesce((
           SELECT min(f.first_seen_at) FROM findings f
           WHERE f.repo_id = e.repo_id AND f.state = 'open'
             AND (f.advisory_id = e.advisory_id OR f.advisory_id = ANY(coalesce(a.aliases, '{}'::text[])))
       ), 'epoch'::timestamptz)::timestamptz AS first_seen_at
FROM update_effects e
LEFT JOIN advisories a ON a.id = e.advisory_id
WHERE e.repo_id = @repo_id AND e.subject = 'package' AND e.effect IN ('fixes', 'introduces')
ORDER BY e.branch, e.package_file, e.package_name, e.effect, e.advisory_id;

-- name: PolicyPullRequests :many
-- The newest pull request of each branch of a repository, with its
-- release.
SELECT DISTINCT ON (branch) branch, number, state,
       coalesce(opened_at, gh_updated_at)::timestamptz AS opened_at, merged_at,
       coalesce(tier, '')::text AS tier, coalesce(released_by, '')::text AS released_by
FROM pull_requests
WHERE repo_id = @repo_id AND branch <> ''
ORDER BY branch, number DESC;

-- name: PolicyDashboardSeen :many
-- When the Dependency Dashboard first listed each branch.
SELECT branch, min(first_seen_at)::timestamptz AS first_seen_at
FROM dashboard_items
WHERE repo_id = @repo_id
GROUP BY branch
ORDER BY branch;

-- name: PolicyFreshness :one
-- The newest finding set applied for a repository (a successful scan or
-- import), epoch for none, and the database build its newest effects
-- were computed against, empty for none.
SELECT coalesce((SELECT max(s.observed_at) FROM finding_sets s WHERE s.repo_id = @repo_id),
                'epoch'::timestamptz)::timestamptz AS findings_at,
       coalesce((SELECT es.db_version FROM effect_sets es WHERE es.repo_id = @repo_id
                 ORDER BY es.computed_at DESC LIMIT 1), '')::text AS db_version;

-- name: UpsertPolicyPlan :exec
INSERT INTO policy_plans
    (repo_id, planned_at, run_id, policy, mode, effective_mode, fallback_reason, not_enforced,
     slots, reserved, overflow, open, open_security, free, released, held, held_total, unplanned)
VALUES
    (@repo_id, @planned_at, @run_id, @policy, @mode, @effective_mode, @fallback_reason, @not_enforced,
     @slots, @reserved, @overflow, @open, @open_security, @free, @released, @held, @held_total, @unplanned)
ON CONFLICT (repo_id, planned_at) DO UPDATE SET
    run_id = excluded.run_id,
    policy = excluded.policy,
    mode = excluded.mode,
    effective_mode = excluded.effective_mode,
    fallback_reason = excluded.fallback_reason,
    not_enforced = excluded.not_enforced,
    slots = excluded.slots,
    reserved = excluded.reserved,
    overflow = excluded.overflow,
    open = excluded.open,
    open_security = excluded.open_security,
    free = excluded.free,
    released = excluded.released,
    held = excluded.held,
    held_total = excluded.held_total,
    unplanned = excluded.unplanned;

-- name: DeleteOldPolicyPlans :exec
-- A repository's plans older than @before, which is 30 days before the
-- newest one applied.
DELETE FROM policy_plans WHERE repo_id = @repo_id AND planned_at < @before;

-- name: LatestPolicyPlan :one
-- The newest plan of a repository.
SELECT repo_id, planned_at, run_id, policy, mode, effective_mode, fallback_reason, not_enforced,
       slots, reserved, overflow, open, open_security, free, released, held, held_total, unplanned
FROM policy_plans
WHERE repo_id = @repo_id
ORDER BY planned_at DESC
LIMIT 1;

-- name: PolicyPlanAt :one
-- The plan in force at @at: the newest planned at or before it.
SELECT effective_mode, released, held
FROM policy_plans
WHERE repo_id = @repo_id AND planned_at <= @at
ORDER BY planned_at DESC
LIMIT 1;

-- name: BranchTicked :one
-- Whether a person ticked the branch in the Dependency Dashboard.
SELECT EXISTS (
    SELECT 1 FROM dashboard_items
    WHERE repo_id = @repo_id AND branch = @branch AND ticked_at IS NOT NULL
)::boolean AS ticked;

-- name: SetPullRequestRelease :exec
-- A pull request's tier and released_by, from the plan in force when it
-- opened.
UPDATE pull_requests SET tier = sqlc.narg(tier), released_by = sqlc.narg(released_by)
WHERE repo_id = @repo_id AND number = @number;

-- name: PolicyRepositories :many
-- Onboarded repositories in scope by lower(slug), id, each with its
-- newest plan, for /policies; planned is false for one never planned.
SELECT r.id, r.owner, r.slug, r.state, lower(r.slug)::text AS sort_slug,
       (pp.repo_id IS NOT NULL)::boolean AS planned,
       coalesce(pp.planned_at, 'epoch'::timestamptz)::timestamptz AS planned_at,
       coalesce(pp.policy, '')::text AS policy, coalesce(pp.mode, '')::text AS mode,
       coalesce(pp.effective_mode, '')::text AS effective_mode,
       coalesce(pp.fallback_reason, '')::text AS fallback_reason,
       coalesce(pp.not_enforced, '')::text AS not_enforced,
       coalesce(pp.slots, 0)::int AS slots, coalesce(pp.free, 0)::int AS free,
       coalesce(pp.held_total, 0)::int AS held_total,
       coalesce(jsonb_array_length(pp.released), 0)::int AS released
FROM repositories r
LEFT JOIN LATERAL (
    SELECT x.* FROM policy_plans x WHERE x.repo_id = r.id ORDER BY x.planned_at DESC LIMIT 1
) pp ON true
WHERE (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[])) AND r.offboarded_at IS NULL
  AND (sqlc.narg(after_slug)::text IS NULL OR
       (lower(r.slug), r.id) > (sqlc.narg(after_slug)::text, sqlc.narg(after_id)::bigint))
ORDER BY lower(r.slug), r.id
LIMIT @lim;

-- name: RepositorySlugs :many
-- The slugs of the onboarded repositories in scope, for counting what
-- each policy covers.
SELECT r.slug
FROM repositories r
WHERE (@all_owners::boolean OR lower(r.owner) = ANY(@owners::text[])) AND r.offboarded_at IS NULL
ORDER BY r.id;

-- name: PullRequestsOpenedSince :many
-- A repository's pull requests opened at or after @at, whose release a
-- plan recorded late may decide.
SELECT number, branch, coalesce(opened_at, gh_updated_at)::timestamptz AS opened_at
FROM pull_requests
WHERE repo_id = @repo_id AND coalesce(opened_at, gh_updated_at) >= @at::timestamptz
ORDER BY number;

-- name: LatestGatePlans :many
-- The newest plan of each of @repo_ids that ran under gate, with its
-- held queue, for the held positions on /dashboard-items. A repository
-- whose newest plan ran under another mode has no row.
SELECT p.repo_id, p.planned_at, p.free, p.held
FROM (
    SELECT DISTINCT ON (x.repo_id) x.repo_id, x.planned_at, x.effective_mode, x.free, x.held
    FROM policy_plans x
    WHERE x.repo_id = ANY(@repo_ids::bigint[])
    ORDER BY x.repo_id, x.planned_at DESC
) p
WHERE p.effective_mode = 'gate'
ORDER BY p.repo_id;
