-- The classifier (DESIGN-0011 § Classification, § Budget; IMPL-0007
-- Phase 17): boopd-scan's cache reads and writes, the daily budget and
-- the eval's samples.

-- name: ClassificationsFor :many
-- ClassificationsFor are the classifications of some updates under one
-- prompt version, every classifier's.
SELECT c.purl_from, c.purl_to, c.classifier, c.status
FROM update_classifications c
JOIN (SELECT unnest(@purls_from::text[]) AS purl_from, unnest(@purls_to::text[]) AS purl_to) k
  ON k.purl_from = c.purl_from AND k.purl_to = c.purl_to
WHERE c.prompt_version = @prompt_version;

-- name: InsertClassification :execrows
-- InsertClassification records a classification; one already recorded
-- for the update, classifier and prompt version stays.
INSERT INTO update_classifications (
    purl_from, purl_to, classifier, prompt_version, status, error, breaking_risk, confidence,
    breaking_changes, requires_action, notes_quality, input_sha256, endpoint, usage, created_at
) VALUES (
    @purl_from, @purl_to, @classifier, @prompt_version, @status, @error, @breaking_risk, @confidence,
    @breaking_changes::text[], @requires_action::text[], @notes_quality, @input_sha256, @endpoint, @usage, @created_at
)
ON CONFLICT (purl_from, purl_to, classifier, prompt_version) DO NOTHING;

-- name: ReserveClassifierBudget :many
-- ReserveClassifierBudget takes one of a classifier's calls for a day,
-- only while fewer than cap are taken and, with spend_cap above zero,
-- less than spend_cap is spent: no row back is no budget. The conflict
-- update locks the row, so concurrent reservations serialise.
INSERT INTO classifier_budget (classifier, day, used) VALUES (@classifier, @day, 1)
ON CONFLICT (classifier, day) DO UPDATE SET used = classifier_budget.used + 1
WHERE classifier_budget.used < @cap::integer
  AND (@spend_cap::bigint <= 0 OR classifier_budget.spent_micros < @spend_cap::bigint)
RETURNING used;

-- name: AddClassifierSpend :exec
-- AddClassifierSpend adds an answered call's cost to its day.
UPDATE classifier_budget SET spent_micros = spent_micros + @micros::bigint
WHERE classifier = @classifier AND day = @day;

-- name: ReleaseClassifierBudget :exec
-- ReleaseClassifierBudget gives back a call that reached no endpoint.
UPDATE classifier_budget SET used = used - 1 WHERE classifier = @classifier AND day = @day AND used > 0;

-- name: ClassifierBudgetUsed :many
-- ClassifierBudgetUsed is each classifier's calls and spend on a day.
SELECT classifier, used, spent_micros FROM classifier_budget WHERE day = @day;

-- name: FleetOwners :many
-- FleetOwners are the owners of the fleet's repositories, lower case:
-- a package in one of their namespaces is not public.
SELECT DISTINCT lower(owner)::text AS owner FROM repositories ORDER BY 1;

-- name: EvalSamples :many
-- EvalSamples are the decided pull requests whose lead update has a
-- classification, one row per pull request and classification, with
-- the update type the baseline reads (DESIGN-0011 § Measuring it).
SELECT c.classifier, c.endpoint, c.prompt_version, c.status, c.breaking_risk, c.confidence,
       s.update_type, o.outcome
FROM pr_signals s
JOIN update_outcomes o ON o.repo_id = s.repo_id AND o.number = s.number AND o.final
JOIN update_classifications c
  ON c.purl_from = s.classification->>'purl_from' AND c.purl_to = s.classification->>'purl_to'
WHERE s.classification IS NOT NULL
ORDER BY c.classifier, c.endpoint, c.prompt_version;

-- name: LeadClassifications :many
-- LeadClassifications are the classifications of the lead update of
-- each pull request named, for its outcome's scores (DESIGN-0014 §
-- Outcomes as scores).
SELECT s.repo_id, s.number, c.purl_from, c.purl_to, c.classifier, c.prompt_version, c.status, c.breaking_risk
FROM pr_signals s
JOIN (SELECT unnest(@repo_ids::bigint[]) AS repo_id, unnest(@numbers::integer[]) AS number) k
  ON k.repo_id = s.repo_id AND k.number = s.number
JOIN update_classifications c
  ON c.purl_from = s.classification->>'purl_from' AND c.purl_to = s.classification->>'purl_to'
WHERE s.classification IS NOT NULL
ORDER BY s.repo_id, s.number, c.classifier, c.prompt_version;
