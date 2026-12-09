-- A classifier's daily spend (DESIGN-0011 § Budget, amended 2026-12-08).
--
-- classifier_budget gains spent_micros: what a classifier's calls cost
-- on a UTC day, in millionths of a US dollar, from each answer's tokens
-- and the classifier's prices. A call is reserved only while the count
-- is under max_per_day and the spend under max_spend_per_day; the spend
-- is added once the call is answered, so calls already in flight when
-- the cap is reached can pass it by their own cost.

-- +goose Up
UPDATE store_meta SET schema_version = 19;

ALTER TABLE classifier_budget ADD COLUMN spent_micros bigint NOT NULL DEFAULT 0;

-- +goose Down
UPDATE store_meta SET schema_version = 18;

ALTER TABLE classifier_budget DROP COLUMN spent_micros;
