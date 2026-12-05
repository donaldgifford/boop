-- Grants on the findings tables (DESIGN-0006 § Data Model). boopd_worker
-- and boopd_ro read them. boopd_scan, boopd-scan's role, appends events
-- and keeps the five projections.
--
-- boopd_scan exists only where security is enabled (the chart's
-- security.enabled), and the migration cannot create it: boopd_owner
-- has no CREATEROLE. So its grants are in grant_scan_roles(), which
-- grants to the roles that exist and skips the rest, and boopd migrate
-- calls it on every run. A role created after this migration gets its
-- grants on the next migrate.

-- +goose Up
UPDATE store_meta SET schema_version = 9;

GRANT SELECT ON scans, sboms, components, advisories, findings, finding_sets
TO boopd_worker, boopd_ro;

-- +goose StatementBegin
CREATE FUNCTION grant_scan_roles()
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

SELECT grant_scan_roles();

-- +goose Down
UPDATE store_meta SET schema_version = 8;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON scans, sboms, components, advisories, findings, finding_sets,
            store_meta, repositories, events, event_keys FROM boopd_scan;
        REVOKE USAGE ON SCHEMA public FROM boopd_scan;
    END IF;
END;
$$;
-- +goose StatementEnd
DROP FUNCTION grant_scan_roles();
REVOKE SELECT ON scans, sboms, components, advisories, findings, finding_sets
FROM boopd_worker, boopd_ro;
