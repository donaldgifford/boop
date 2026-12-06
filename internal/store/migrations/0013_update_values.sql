-- The values Renovate's report gives each proposed update, before and
-- after (currentValue, newValue), beside the versions branch_updates
-- already keeps. The package rules boopd generates from update effects
-- match an update by them (IMPL-0007 13.3, INV-0007): a version update
-- by its new value, a digest or pin update by its current value. An
-- update recorded before has neither until its repository's next run.

-- +goose Up
UPDATE store_meta SET schema_version = 13;
ALTER TABLE branch_updates
    ADD COLUMN current_value text NOT NULL DEFAULT '',
    ADD COLUMN new_value     text NOT NULL DEFAULT '';

-- +goose Down
UPDATE store_meta SET schema_version = 12;
ALTER TABLE branch_updates
    DROP COLUMN new_value,
    DROP COLUMN current_value;
