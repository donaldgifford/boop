-- A repository's scan state (DESIGN-0007 § Data Model): scan.started and
-- scan.finished set scan_state, last_scan_id and last_scan_at on
-- repositories. boopd_scan, which applies them, may update these three
-- columns and no other, so grant_scan_roles() is redefined to grant
-- them.

-- +goose Up
UPDATE store_meta SET schema_version = 10;

ALTER TABLE repositories
    ADD COLUMN scan_state   text,
    ADD COLUMN last_scan_id text,
    ADD COLUMN last_scan_at timestamptz;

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

SELECT grant_scan_roles();

-- +goose Down
UPDATE store_meta SET schema_version = 9;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE UPDATE (scan_state, last_scan_id, last_scan_at) ON repositories FROM boopd_scan;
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
ALTER TABLE repositories
    DROP COLUMN last_scan_at,
    DROP COLUMN last_scan_id,
    DROP COLUMN scan_state;
