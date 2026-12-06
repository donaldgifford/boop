-- Imports and sources (DESIGN-0008 § Data Model). imports is one row per
-- document a source delivered, from import.received to its outcome;
-- sources is one status row per source, with the pull cursor. Findings
-- gain the stale label and the reason a finding was resolved, which a
-- source's stale_after writes (IMPL-0007 10.10).
--
-- boopd_import is the push endpoint's role (Phase 11): it appends
-- import.received and inserts the imports row, and nothing else, so it
-- can never write a finding. It reads three columns of imports, to
-- count a source's recent documents. Like boopd_scan it exists only with
-- security enabled, so its grants are in grant_scan_roles(), redefined
-- here.

-- +goose Up
UPDATE store_meta SET schema_version = 11;

CREATE TABLE imports (
    id            text PRIMARY KEY,
    source        text        NOT NULL,
    mode          text        NOT NULL DEFAULT '',
    format        text        NOT NULL DEFAULT '',
    -- The document as received, under import/<source>/…; empty for one
    -- refused before it was stored (over the size cap).
    object_key    text        NOT NULL DEFAULT '',
    sha256        text        NOT NULL DEFAULT '',
    size          bigint      NOT NULL DEFAULT 0,
    -- The repository the subject resolved to; null when it named none,
    -- or one boopd does not know (subject then holds the name).
    repo_id       bigint,
    subject       text        NOT NULL DEFAULT '',
    unmatched     boolean     NOT NULL DEFAULT false,
    -- received, applied or rejected.
    outcome       text        NOT NULL DEFAULT 'received',
    reject_reason text        NOT NULL DEFAULT '',
    components    integer     NOT NULL DEFAULT 0,
    findings      integer     NOT NULL DEFAULT 0,
    advisories    integer     NOT NULL DEFAULT 0,
    full_set      boolean     NOT NULL DEFAULT false,
    received_at   timestamptz NOT NULL,
    applied_at    timestamptz
);

CREATE INDEX imports_received_idx ON imports (received_at DESC, id DESC);
CREATE INDEX imports_source_received_idx ON imports (source, received_at DESC);
CREATE INDEX imports_repo_idx ON imports (repo_id);

CREATE TABLE sources (
    name             text PRIMARY KEY,
    adapter          text        NOT NULL DEFAULT '',
    mode             text        NOT NULL DEFAULT '',
    -- The pull adapter's cursor after the newest applied import.
    cursor           text        NOT NULL DEFAULT '',
    last_ok_at       timestamptz,
    last_error       text        NOT NULL DEFAULT '',
    last_error_at    timestamptz,
    -- Past stale_after at the last check: no import applied within it.
    stale            boolean     NOT NULL DEFAULT false,
    stale_checked_at timestamptz
);

ALTER TABLE findings
    ADD COLUMN stale           boolean NOT NULL DEFAULT false,
    ADD COLUMN resolved_reason text;

GRANT SELECT ON imports, sources TO boopd_worker, boopd_ro;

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

SELECT grant_scan_roles();

-- +goose Down
UPDATE store_meta SET schema_version = 10;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_import') THEN
        REVOKE ALL ON store_meta, events, event_keys, imports FROM boopd_import;
        REVOKE USAGE ON SCHEMA public FROM boopd_import;
    END IF;
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON imports, sources FROM boopd_scan;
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
            scans, sboms, components, advisories, findings, finding_sets
        TO boopd_scan;
        granted := granted || 'boopd_scan'::text;
    END IF;
    RETURN granted;
END;
$$;
-- +goose StatementEnd
REVOKE SELECT ON imports, sources FROM boopd_worker, boopd_ro;
ALTER TABLE findings
    DROP COLUMN resolved_reason,
    DROP COLUMN stale;
DROP TABLE sources, imports;
