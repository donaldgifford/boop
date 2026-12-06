-- The classifier (DESIGN-0011 § Classification, § Budget; IMPL-0007
-- Phase 17).
--
-- update_classifications gains status and error: a classification that
-- answered off the schema is recorded as failed, with why, so it is not
-- asked again under the same prompt version and the eval counts it.
--
-- classifier_budget counts each classifier's calls per UTC day. A call
-- reserves one with a single upsert that only increments below the cap,
-- so the cap holds however many workers reserve at once. Like
-- update_classifications it is not a projection: a rebuild keeps it.
--
-- pr_signals gains classification, the pointer update.assessed carries:
-- which update_classifications row is shown for the pull request's lead
-- update, or why none is (pending, skipped for the budget, no notes, a
-- private package with no local classifier). It is projected from the
-- events like the rest of the row.
--
-- grant_scan_roles() is redefined for classifier_budget.

-- +goose Up
UPDATE store_meta SET schema_version = 17;

ALTER TABLE update_classifications
    ADD COLUMN status text NOT NULL DEFAULT 'classified',
    ADD COLUMN error  text NOT NULL DEFAULT '';

CREATE TABLE classifier_budget (
    classifier text    NOT NULL,
    day        date    NOT NULL,
    used       integer NOT NULL DEFAULT 0,
    PRIMARY KEY (classifier, day)
);

ALTER TABLE pr_signals ADD COLUMN classification jsonb;

CREATE INDEX update_classifications_purls ON update_classifications (purl_from, purl_to);

GRANT SELECT ON classifier_budget TO boopd_ro;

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
            pr_signals, update_outcomes, update_classifications, classifier_budget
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
UPDATE store_meta SET schema_version = 16;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'boopd_scan') THEN
        REVOKE ALL ON classifier_budget FROM boopd_scan;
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
REVOKE SELECT ON classifier_budget FROM boopd_ro;
DROP INDEX update_classifications_purls;
ALTER TABLE pr_signals DROP COLUMN classification;
DROP TABLE classifier_budget;
ALTER TABLE update_classifications DROP COLUMN error, DROP COLUMN status;
