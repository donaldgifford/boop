-- Update effects and buckets (DESIGN-0009 § Data Model, IMPL-0007
-- Phase 12). purl_matches is the fleet-wide cache of what a match
-- runner says about one purl at one database build; it is not a
-- projection, so a rebuild keeps it. update_effects is what each
-- proposed update fixes, introduces or leaves; effect_updates says, per
-- update, whether its effect is known; effect_sets is each
-- effects.computed applied, its time the order guard and its counts by
-- bucket the estate's series. findings gain the bucket of DESIGN-0009 §
-- Buckets for a finding and the branch that fixes it.
--
-- boopd_scan computes and applies effects, so grant_scan_roles() is
-- redefined: it reads the branch updates, pull requests and dashboard
-- items the effects are computed from, and keeps the four tables.

-- +goose Up
UPDATE store_meta SET schema_version = 12;

CREATE TABLE purl_matches (
    purl         text        NOT NULL,
    -- The match runner's database build, RFC 3339 like scans.db_version.
    db_version   text        NOT NULL,
    advisory_ids text[]      NOT NULL DEFAULT '{}',
    matched_at   timestamptz NOT NULL,
    PRIMARY KEY (purl, db_version)
);

CREATE INDEX purl_matches_db_idx ON purl_matches (db_version, matched_at);

-- One row per proposed update (the key of branch_updates) and advisory.
CREATE TABLE update_effects (
    repo_id      bigint      NOT NULL,
    branch       text        NOT NULL,
    package_file text        NOT NULL,
    package_name text        NOT NULL,
    advisory_id  text        NOT NULL,
    -- fixes, fixes-unreported, introduces or remains.
    effect       text        NOT NULL,
    severity     text        NOT NULL DEFAULT 'unknown',
    db_version   text        NOT NULL DEFAULT '',
    computed_at  timestamptz NOT NULL,
    PRIMARY KEY (repo_id, branch, package_file, package_name, advisory_id)
);

CREATE INDEX update_effects_advisory_idx ON update_effects (advisory_id);

-- One row per proposed update an effects.computed covered: known when
-- both purls were matched, unknown when either has no purl, is an image,
-- or was not matched.
CREATE TABLE effect_updates (
    repo_id      bigint      NOT NULL,
    branch       text        NOT NULL,
    package_file text        NOT NULL,
    package_name text        NOT NULL,
    state        text        NOT NULL,
    db_version   text        NOT NULL DEFAULT '',
    computed_at  timestamptz NOT NULL,
    PRIMARY KEY (repo_id, branch, package_file, package_name)
);

-- Every effects.computed applied: the newest per repository is the
-- order guard, and counts (open findings per bucket) feed the series.
CREATE TABLE effect_sets (
    repo_id     bigint      NOT NULL,
    computed_at timestamptz NOT NULL,
    db_version  text        NOT NULL DEFAULT '',
    -- The effects' digest: a pass that computes the same skips its event.
    digest      text        NOT NULL DEFAULT '',
    counts      jsonb       NOT NULL DEFAULT '{}'::jsonb,
    PRIMARY KEY (repo_id, computed_at)
);

CREATE INDEX effect_sets_computed_idx ON effect_sets (computed_at);

ALTER TABLE findings
    ADD COLUMN bucket          text,
    ADD COLUMN fixed_by_branch text;

CREATE INDEX findings_repo_bucket_idx ON findings (repo_id, bucket);

GRANT SELECT ON purl_matches, update_effects, effect_updates, effect_sets TO boopd_worker, boopd_ro;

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
        GRANT SELECT ON branch_updates, pull_requests, dashboard_items TO boopd_scan;
        GRANT SELECT, INSERT ON events, event_keys TO boopd_scan;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            scans, sboms, components, advisories, findings, finding_sets, imports, sources,
            purl_matches, update_effects, effect_updates, effect_sets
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
UPDATE store_meta SET schema_version = 11;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON purl_matches, update_effects, effect_updates, effect_sets FROM boopd_scan;
        REVOKE SELECT ON branch_updates, pull_requests, dashboard_items FROM boopd_scan;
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
        GRANT SELECT, INSERT ON events, event_keys TO boopd_scan;
        GRANT SELECT, INSERT, UPDATE, DELETE ON
            scans, sboms, components, advisories, findings, finding_sets, imports, sources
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
REVOKE SELECT ON purl_matches, update_effects, effect_updates, effect_sets FROM boopd_worker, boopd_ro;
DROP INDEX findings_repo_bucket_idx;
ALTER TABLE findings
    DROP COLUMN fixed_by_branch,
    DROP COLUMN bucket;
DROP TABLE effect_sets, effect_updates, update_effects, purl_matches;
