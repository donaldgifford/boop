-- Update assessment without a model (DESIGN-0011 § Data Model, IMPL-0007
-- Phase 16). The plan named this 0015_assessment.sql; 0015 was taken by
-- Phase 15's policy.
--
-- pull_requests gains what GitHub says of a pull request's size and
-- checks: additions, deletions and changed_files from the webhook and
-- the reconcile, checks (the head commit's combined check conclusion,
-- DESIGN-0011 OQ3) from the reconcile only, and author, the bot login
-- that opened it, which tells a human push from the bot's. A newer event
-- without one of them keeps the last value.
--
-- pr_signals is one row per pull request: the signals of the newest
-- update.assessed. updates holds each update on the branch with its own
-- distance and fleet history; the fleet signal of an update is read from
-- the updates of every other pull request that carried it.
--
-- update_outcomes is one row per pull request: the newest update.outcome.
-- final is false while it can still change (a merge inside its 14-day
-- revert window, a pull request open past 60 days).
--
-- update_classifications is the classifier's fleet-wide cache, keyed by
-- update, classifier and prompt version (DESIGN-0011 § Classification).
-- Phase 17 writes it; like purl_matches it is not a projection, so a
-- rebuild keeps it, and it holds no repository reference.
--
-- boopd_scan computes and applies the assessment, so grant_scan_roles()
-- is redefined: it keeps the three tables and reads the payload subset
-- of the pull request deliveries, where the release notes are.

-- +goose Up
UPDATE store_meta SET schema_version = 16;

ALTER TABLE pull_requests
    ADD COLUMN additions     integer,
    ADD COLUMN deletions     integer,
    ADD COLUMN changed_files integer,
    ADD COLUMN checks        text,
    ADD COLUMN author        text;

CREATE TABLE pr_signals (
    repo_id          bigint      NOT NULL,
    number           integer     NOT NULL,
    branch           text        NOT NULL DEFAULT '',
    -- The lead update's: the largest move on the branch.
    update_type      text        NOT NULL DEFAULT '',
    majors           integer,
    minors           integer,
    patches          integer,
    additions        integer,
    deletions        integer,
    changed_files    integer,
    diff_shape       text        NOT NULL DEFAULT 'unknown',
    ci               text        NOT NULL DEFAULT 'unknown',
    fleet_merged     integer     NOT NULL DEFAULT 0,
    fleet_reverted   integer     NOT NULL DEFAULT 0,
    fleet_closed     integer     NOT NULL DEFAULT 0,
    fleet_open       integer     NOT NULL DEFAULT 0,
    -- The median opened_at of the update's other open pull requests; a
    -- reader turns it into fleet_open_days.
    fleet_open_since timestamptz,
    fixes            integer,
    introduces       integer,
    updates          jsonb       NOT NULL DEFAULT '[]'::jsonb,
    digest           text        NOT NULL DEFAULT '',
    computed_at      timestamptz NOT NULL,
    PRIMARY KEY (repo_id, number)
);

CREATE INDEX pr_signals_updates_idx ON pr_signals USING gin (updates jsonb_path_ops);

CREATE TABLE update_outcomes (
    repo_id       bigint      NOT NULL,
    number        integer     NOT NULL,
    -- clean, fixed-up, reverted or abandoned.
    outcome       text        NOT NULL,
    decided_at    timestamptz NOT NULL,
    final         boolean     NOT NULL DEFAULT false,
    human_commits integer     NOT NULL DEFAULT 0,
    -- The keys of the events it was decided from.
    evidence      text[]      NOT NULL DEFAULT '{}',
    -- The order guard: when the pass that decided it ran.
    recorded_at   timestamptz NOT NULL,
    PRIMARY KEY (repo_id, number)
);

CREATE INDEX update_outcomes_outcome_idx ON update_outcomes (outcome);

CREATE TABLE update_classifications (
    purl_from        text        NOT NULL,
    purl_to          text        NOT NULL,
    classifier       text        NOT NULL,
    prompt_version   text        NOT NULL,
    breaking_risk    text        NOT NULL,
    confidence       real        NOT NULL DEFAULT 0,
    breaking_changes text[]      NOT NULL DEFAULT '{}',
    requires_action  text[]      NOT NULL DEFAULT '{}',
    notes_quality    text        NOT NULL,
    input_sha256     text        NOT NULL DEFAULT '',
    -- The endpoint that answered.
    endpoint         text        NOT NULL DEFAULT '',
    usage            jsonb       NOT NULL DEFAULT '{}'::jsonb,
    created_at       timestamptz NOT NULL,
    PRIMARY KEY (purl_from, purl_to, classifier, prompt_version)
);

GRANT SELECT ON pr_signals, update_outcomes, update_classifications TO boopd_ro;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION grant_scan_roles()
RETURNS text[]
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
DECLARE
    granted text[] := '{}';
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        GRANT USAGE ON SCHEMA public TO boopd_scan;
        GRANT SELECT ON store_meta, repositories TO boopd_scan;
        GRANT UPDATE (scan_state, last_scan_id, last_scan_at) ON repositories TO boopd_scan;
        GRANT SELECT ON branch_updates, pull_requests, dashboard_items, dependencies TO boopd_scan;
        GRANT SELECT (repo_id, event, received_at, payload) ON webhook_deliveries TO boopd_scan;
        GRANT SELECT, INSERT ON events, event_keys TO boopd_scan;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            scans, sboms, components, advisories, findings, finding_sets, imports, sources,
            purl_matches, update_effects, effect_updates, effect_sets,
            image_refs, images, image_matches,
            pr_signals, update_outcomes, update_classifications
        TO boopd_scan;
        granted := granted || 'boopd_scan'::text;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_import') THEN
        GRANT USAGE ON SCHEMA public TO boopd_import;
        GRANT SELECT ON store_meta TO boopd_import;
        GRANT INSERT ON events TO boopd_import;
        -- Append records the key first and reads it back.
        GRANT SELECT, INSERT ON event_keys TO boopd_import;
        -- ON CONFLICT (id) needs to read the conflict column; source
        -- and received_at count a source's documents in the last hour
        -- for the push API's per_hour cap.
        GRANT SELECT (id, source, received_at), INSERT ON imports TO boopd_import;
        granted := granted || 'boopd_import'::text;
    END IF;
    RETURN granted;
END;
$$;
-- +goose StatementEnd

SELECT grant_scan_roles();

-- +goose Down
UPDATE store_meta SET schema_version = 15;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON pr_signals, update_outcomes, update_classifications FROM boopd_scan;
        REVOKE SELECT (repo_id, event, received_at, payload) ON webhook_deliveries FROM boopd_scan;
    END IF;
END;
$$;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION grant_scan_roles()
RETURNS text[]
LANGUAGE plpgsql
SET search_path = pg_catalog, public
AS $$
DECLARE
    granted text[] := '{}';
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        GRANT USAGE ON SCHEMA public TO boopd_scan;
        GRANT SELECT ON store_meta, repositories TO boopd_scan;
        GRANT UPDATE (scan_state, last_scan_id, last_scan_at) ON repositories TO boopd_scan;
        GRANT SELECT ON branch_updates, pull_requests, dashboard_items, dependencies TO boopd_scan;
        GRANT SELECT, INSERT ON events, event_keys TO boopd_scan;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            scans, sboms, components, advisories, findings, finding_sets, imports, sources,
            purl_matches, update_effects, effect_updates, effect_sets,
            image_refs, images, image_matches
        TO boopd_scan;
        granted := granted || 'boopd_scan'::text;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_import') THEN
        GRANT USAGE ON SCHEMA public TO boopd_import;
        GRANT SELECT ON store_meta TO boopd_import;
        GRANT INSERT ON events TO boopd_import;
        -- Append records the key first and reads it back.
        GRANT SELECT, INSERT ON event_keys TO boopd_import;
        -- ON CONFLICT (id) needs to read the conflict column; source
        -- and received_at count a source's documents in the last hour
        -- for the push API's per_hour cap.
        GRANT SELECT (id, source, received_at), INSERT ON imports TO boopd_import;
        granted := granted || 'boopd_import'::text;
    END IF;
    RETURN granted;
END;
$$;
-- +goose StatementEnd
REVOKE SELECT ON pr_signals, update_outcomes, update_classifications FROM boopd_ro;
DROP TABLE update_classifications, update_outcomes, pr_signals;
ALTER TABLE pull_requests
    DROP COLUMN author,
    DROP COLUMN checks,
    DROP COLUMN changed_files,
    DROP COLUMN deletions,
    DROP COLUMN additions;
