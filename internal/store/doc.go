/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package store is boopd's Postgres product store (DESIGN-0004, ADR-0006):
// an append-only event log with projections applied in the same
// transaction, and the migrations that create both.
//
// Migrate applies the embedded schema as the owner role. Every other role
// calls RequireVersion at start and refuses to run below SchemaVersion.
//
// Writers record what happened with Store.Append. Each Event carries a
// Kind from the catalogue (Kinds) and that kind's typed, versioned Data.
// Append records the idempotency key first, so a retried event is a
// no-op, then inserts the event and runs the kind's apply on the
// projections, all in one transaction. Every apply compares the source
// timestamp with the row's guard column and ignores older data, so events
// arriving out of order converge on the same rows.
//
// The findings kinds (DESIGN-0006) keep scans, the current SBOM and
// components per repository and source, advisories under their
// canonical identifier, and findings. They are written by boopd-scan's
// role, boopd_scan, whose grants Migrate applies on every run through
// grant_scan_roles, so the role may be created after its migration.
// A full findings.synced set resolves what it omits; a partial one only
// adds. The record types are internal/findings'. A set over
// MaxInlineFindings travels as an object in the artifacts store, which
// Append and Rebuild read through Objects (WithObjects); Rebuild also
// restores an SBOM whose sbom.stored event has aged out from its
// object. FindingsMaintenanceRules are the findings retention, which
// boopd-scan runs.
//
// effects.computed (DESIGN-0009, IMPL-0007 Phase 12) replaces a
// repository's update_effects, effect_updates and finding buckets and
// keeps its history in effect_sets; an event older than the newest set
// adds only to the history, so replay order does not matter.
// purl_matches is the fleet-wide match cache keyed (purl, db_version),
// written directly by the effect pass, not from events, and kept through
// Rebuild; the effects rule prunes it and the history. EffectInput is a
// repository's input to effects.Compute, BranchUpdatesChanged tells
// RecordRun whether to ask for a pass, and BranchEffects, BucketCounts
// and EffectSet serve the API.
//
// Phase 13 annotates pull requests from the same projections:
// branch_updates also keeps Renovate's current and new values (migration
// 13), AnnotationUpdates is a repository's proposed updates with the
// advisories each fixes, and RecordedUrgentFixes is the critical or
// known-exploited fixes of the newest set, which boopd-scan compares to
// decide whether to bring the repository's run forward. effects.capped
// records the updates a run's rule cap left out; it is timeline-only.
//
// Phase 15's security policy (DESIGN-0010, migration 15): policy.planned
// keeps one policy_plans row per plan, deleting a repository's plans
// more than 30 days older than the newest; a pull request takes its tier
// and released_by from the plan in force when it opened, and a plan
// applied late recomputes those opened since it, so a rebuild matches.
// released_by is none, never null, for a pull request no plan covered
// (migration 18 sets the rows recorded before).
// PolicyFacts is what the worker's PlanRun decides from; LatestPolicyPlan,
// PolicyRepositories and RepositorySlugs serve the API.
//
// Rebuild truncates the projections and replays the log through the same
// applies; it equals the incremental result. Two reads serve the worker:
// ReceivedDeliveries for the delivery audit's missed classification, and
// OpenPullRequests for the PR reconcile. Maintain applies one retention
// rule (MaintenanceRules) for the daily StoreMaintenanceWorkflow. The
// queries live in queries/ and are generated into the db package by sqlc.
package store
