-- released_by is never null (IMPL-0007 note of 2026-12-08).
--
-- A pull request no plan covered was left with a null released_by; it is
-- now none, DESIGN-0010's value for a pull request nothing released, so
-- the column holds the design's four values (policy, tick,
-- renovate-alert, none). The apply writes none from this version on; this
-- sets the rows recorded before it, which is what a rebuild gives. tier
-- stays null for a pull request no plan names.

-- +goose Up
UPDATE store_meta SET schema_version = 18;

UPDATE pull_requests SET released_by = 'none' WHERE released_by IS NULL;

-- +goose Down
UPDATE store_meta SET schema_version = 17;

UPDATE pull_requests p SET released_by = NULL
WHERE p.released_by = 'none'
  AND NOT EXISTS (
      SELECT 1 FROM policy_plans pp
      WHERE pp.repo_id = p.repo_id AND pp.planned_at <= coalesce(p.opened_at, p.gh_updated_at)
  );
