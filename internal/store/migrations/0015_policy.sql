-- Security policy (DESIGN-0010 § Data Model, IMPL-0007 Phase 15).
--
-- policy_plans is one row per policy.planned: what the boopd worker's
-- PlanRun decided for one run of one repository. The newest row per
-- repository answers /repositories/{id}/policy. released and held are
-- policy.Entry lists (held capped); unplanned is the branches the
-- previous run opened that its plan did not release. A plan older than
-- 30 days before a newer one for the same repository is deleted by the
-- apply, so the table stays bounded and a rebuild ends the same.
--
-- pull_requests gains tier and released_by, set by the pull request's
-- apply from the plan in force when it opened: released_by is policy
-- (the plan released it), tick (the plan held it and a person ticked
-- it), renovate-alert (one of Renovate's vulnerability-alert branches),
-- or none. Both are null for a pull request no plan covers.
--
-- The worker writes policy_plans; ingest applies pull requests too, so
-- both read it.

-- +goose Up
UPDATE store_meta SET schema_version = 15;

CREATE TABLE policy_plans (
    repo_id         bigint      NOT NULL,
    planned_at      timestamptz NOT NULL,
    -- The RepoWorkflow run that asked for the plan.
    run_id          text        NOT NULL DEFAULT '',
    policy          text        NOT NULL DEFAULT '',
    -- The policy's mode, and the mode the run ran under after a
    -- fallback or a repository that sets approval itself.
    mode            text        NOT NULL,
    effective_mode  text        NOT NULL,
    fallback_reason text        NOT NULL DEFAULT '',
    -- Why the gate is not enforced: the repository's own config sets
    -- dependencyDashboardApproval (top-level or package-rule).
    not_enforced    text        NOT NULL DEFAULT '',
    slots           integer     NOT NULL DEFAULT 0,
    reserved        integer     NOT NULL DEFAULT 0,
    overflow        integer     NOT NULL DEFAULT 0,
    open            integer     NOT NULL DEFAULT 0,
    open_security   integer     NOT NULL DEFAULT 0,
    free            integer     NOT NULL DEFAULT 0,
    released        jsonb       NOT NULL DEFAULT '[]'::jsonb,
    held            jsonb       NOT NULL DEFAULT '[]'::jsonb,
    held_total      integer     NOT NULL DEFAULT 0,
    unplanned       jsonb       NOT NULL DEFAULT '[]'::jsonb,
    PRIMARY KEY (repo_id, planned_at)
);

CREATE INDEX policy_plans_planned_idx ON policy_plans (planned_at);

ALTER TABLE pull_requests
    ADD COLUMN tier        text,
    ADD COLUMN released_by text;

CREATE INDEX pull_requests_tier_idx ON pull_requests (tier) WHERE tier IS NOT NULL;

GRANT SELECT ON policy_plans TO boopd_worker, boopd_ingest, boopd_ro;
GRANT INSERT, UPDATE, DELETE ON policy_plans TO boopd_worker;

-- +goose Down
UPDATE store_meta SET schema_version = 14;
DROP INDEX pull_requests_tier_idx;
ALTER TABLE pull_requests
    DROP COLUMN released_by,
    DROP COLUMN tier;
DROP TABLE policy_plans;
