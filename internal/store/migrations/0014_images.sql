-- Image update effects (DESIGN-0012 § Data Model, IMPL-0007 Phase 14).
--
-- branch_updates gains the digests Renovate's report gives each side
-- (currentDigest, newDigest, INV-0006); the values as written are
-- current_value and new_value, kept since migration 0013. dependencies
-- gains dep_type, so a kustomize HelmChart entry is told from an image
-- with no registry request.
--
-- image_refs is each (repository, reference, platform) resolved to the
-- platform manifest's digest, or the reason it could not be; images is
-- one row per platform digest, scanned once for the fleet; image_matches
-- is an image's match at one database build, kept per build.
--
-- update_effects gains the image rows: subject 'image', no advisory, one
-- row per effect and severity with a count, the count of those in OS
-- packages (base_count) and, on fixes rows, what remains at that
-- severity. effect_updates gains the subject, the unknown reason and the
-- two digests an image effect was computed from.
--
-- boopd_scan resolves, scans, matches and applies, so
-- grant_scan_roles() is redefined to keep the three tables and read
-- dependencies.

-- +goose Up
UPDATE store_meta SET schema_version = 14;

ALTER TABLE branch_updates
    ADD COLUMN current_digest text NOT NULL DEFAULT '',
    ADD COLUMN new_digest     text NOT NULL DEFAULT '';

ALTER TABLE dependencies
    ADD COLUMN dep_type text NOT NULL DEFAULT '';

CREATE TABLE image_refs (
    -- The registry host and path, docker.io/library/debian.
    repository     text        NOT NULL,
    -- A tag as written or a digest.
    reference      text        NOT NULL,
    -- os/arch, linux/amd64.
    platform       text        NOT NULL,
    -- The digest the reference names: an index, or a single manifest.
    index_digest   text        NOT NULL DEFAULT '',
    -- The platform manifest's digest; empty when unknown_reason is set.
    digest         text        NOT NULL DEFAULT '',
    size_bytes     bigint      NOT NULL DEFAULT 0,
    unknown_reason text        NOT NULL DEFAULT '',
    retry_at       timestamptz,
    resolved_at    timestamptz NOT NULL,
    PRIMARY KEY (repository, reference, platform)
);

CREATE INDEX image_refs_digest_idx ON image_refs (digest);

CREATE TABLE images (
    digest           text        PRIMARY KEY,
    -- The first repository the digest was seen under.
    repository       text        NOT NULL,
    platform         text        NOT NULL,
    size_bytes       bigint      NOT NULL DEFAULT 0,
    -- scanned, empty, too-large, failed or rate-limited.
    state            text        NOT NULL,
    sbom_key         text,
    sha256           text,
    component_count  integer     NOT NULL DEFAULT 0,
    distro           text        NOT NULL DEFAULT '',
    attempts         integer     NOT NULL DEFAULT 0,
    retry_at         timestamptz,
    scanned_at       timestamptz NOT NULL,
    last_referred_at timestamptz NOT NULL
);

CREATE TABLE image_matches (
    digest     text        NOT NULL,
    db_version text        NOT NULL,
    -- One row per advisory and component: advisory_id, purl_base,
    -- version, type, severity, fix_state, fixed_versions.
    matches    jsonb       NOT NULL DEFAULT '[]'::jsonb,
    -- By severity, and by severity for OS packages under "base".
    counts     jsonb       NOT NULL DEFAULT '{}'::jsonb,
    matched_at timestamptz NOT NULL,
    PRIMARY KEY (digest, db_version)
);

ALTER TABLE update_effects
    ADD COLUMN subject    text    NOT NULL DEFAULT 'package',
    ADD COLUMN count      integer NOT NULL DEFAULT 1,
    ADD COLUMN base_count integer NOT NULL DEFAULT 0,
    ADD COLUMN remains    integer NOT NULL DEFAULT 0,
    DROP CONSTRAINT update_effects_pkey,
    ADD PRIMARY KEY (repo_id, branch, package_file, package_name, subject, effect, severity, advisory_id);

ALTER TABLE effect_updates
    ADD COLUMN subject        text NOT NULL DEFAULT 'package',
    ADD COLUMN unknown_reason text NOT NULL DEFAULT '',
    ADD COLUMN digest_from    text NOT NULL DEFAULT '',
    ADD COLUMN digest_to      text NOT NULL DEFAULT '';

CREATE INDEX effect_updates_digest_from_idx ON effect_updates (digest_from) WHERE digest_from <> '';
CREATE INDEX effect_updates_digest_to_idx ON effect_updates (digest_to) WHERE digest_to <> '';

GRANT SELECT ON image_refs, images, image_matches TO boopd_worker, boopd_ro;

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

SELECT grant_scan_roles();

-- +goose Down
UPDATE store_meta SET schema_version = 13;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON image_refs, images, image_matches FROM boopd_scan;
        REVOKE SELECT ON dependencies FROM boopd_scan;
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
REVOKE SELECT ON image_refs, images, image_matches FROM boopd_worker, boopd_ro;
DROP INDEX effect_updates_digest_to_idx;
DROP INDEX effect_updates_digest_from_idx;
ALTER TABLE effect_updates
    DROP COLUMN digest_to,
    DROP COLUMN digest_from,
    DROP COLUMN unknown_reason,
    DROP COLUMN subject;
DELETE FROM update_effects WHERE subject <> 'package';
ALTER TABLE update_effects
    DROP CONSTRAINT update_effects_pkey,
    ADD PRIMARY KEY (repo_id, branch, package_file, package_name, advisory_id),
    DROP COLUMN remains,
    DROP COLUMN base_count,
    DROP COLUMN count,
    DROP COLUMN subject;
DROP TABLE image_matches, images, image_refs;
ALTER TABLE dependencies DROP COLUMN dep_type;
ALTER TABLE branch_updates
    DROP COLUMN new_digest,
    DROP COLUMN current_digest;
