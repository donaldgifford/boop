# Implementation Plans

This directory contains implementation plans with concrete tasks and milestones.

## What are Implementation Plans?

Implementation plans describe **the concrete steps to build a feature or system**.
Each plan includes:

- **Objective**: What is being implemented and which RFC/design it implements
- **Scope**: What is in and out of scope
- **Implementation Steps**: Ordered tasks with checkboxes
- **File Changes**: Key files that will be created or modified
- **Testing Plan**: How the implementation will be validated

## Creating a New Implementation Plan

```bash
docz create impl "Your Implementation Title"
```

## Implementation Status

- **Draft**: Plan is being written
- **In Progress**: Implementation is underway
- **Completed**: Implementation is finished
- **Paused**: Work is temporarily stopped
- **Cancelled**: Plan was abandoned

<!-- BEGIN DOCZ AUTO-GENERATED -->
## All Implementation Plans

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| ID | Title | Status | Date | Author | Link |
| --- | --- | --- | --- | --- | --- |
| IMPL-0001 | boopd spike: Temporal control plane, Job per run, discovery and the homelab deploy | In Progress | 2026-10-10 | Donald Gifford | [0001-boopd-spike-temporal-control-plane-job-per-run-discovery-and.md](0001-boopd-spike-temporal-control-plane-job-per-run-discovery-and.md) |
| IMPL-0002 | Release signing, chart tag, GitOps Redis secret and the run cap (issues 8-11) | Completed | 2026-10-12 | Donald Gifford | [0002-release-signing-chart-tag-gitops-redis-secret-and-the-run-cap.md](0002-release-signing-chart-tag-gitops-redis-secret-and-the-run-cap.md) |
| IMPL-0003 | GraphQL probe lookup budget, timeout split and REST fallback (issue 14) | Completed | 2026-10-15 | Donald Gifford | [0003-graphql-probe-lookup-budget-timeout-split-and-rest-fallback.md](0003-graphql-probe-lookup-budget-timeout-split-and-rest-fallback.md) |
| IMPL-0004 | Webhook ingest: ingest role, RepoWorkflow event and changed signals, delivery audit | In Progress | 2026-10-18 | Donald Gifford | [0004-webhook-ingest-ingest-role-repoworkflow-event-and-changed.md](0004-webhook-ingest-ingest-role-repoworkflow-event-and-changed.md) |
| IMPL-0005 | Event store, API and management UI | Completed | 2026-10-18 | Donald Gifford | [0005-event-store-api-and-management-ui.md](0005-event-store-api-and-management-ui.md) |
| IMPL-0006 | Sandboxed execution of repository code in Renovate runs | In Progress | 2026-10-25 | Donald Gifford | [0006-sandboxed-execution-of-repository-code-in-renovate-runs.md](0006-sandboxed-execution-of-repository-code-in-renovate-runs.md) |
| IMPL-0007 | Security data: findings, scanners, imports, update effects, policy, assessment and UI | In Progress | 2026-12-02 | Donald Gifford | [0007-security-data-findings-scanners-imports-update-effects-policy.md](0007-security-data-findings-scanners-imports-update-effects-policy.md) |
| IMPL-0008 | Store setup Job: database roles on external Postgres and Argo CD sync ordering | In Progress | 2026-12-03 | Donald Gifford | [0008-store-setup-job-database-roles-on-external-postgres-and-argo-cd.md](0008-store-setup-job-database-roles-on-external-postgres-and-argo-cd.md) |
| IMPL-0009 | Tracing and Langfuse for the classifier | Draft | 2026-12-15 | Donald Gifford | [0009-tracing-and-langfuse-for-the-classifier.md](0009-tracing-and-langfuse-for-the-classifier.md) |
| IMPL-0010 | Faster cadence while updates wait on a schedule | In Progress | 2026-12-30 | Donald Gifford | [0010-faster-cadence-while-updates-wait-on-a-schedule.md](0010-faster-cadence-while-updates-wait-on-a-schedule.md) |
| IMPL-0011 | Stop retrying a run that already wrote | In Progress | 2026-12-30 | Donald Gifford | [0011-stop-retrying-a-run-that-already-wrote.md](0011-stop-retrying-a-run-that-already-wrote.md) |
<!-- markdownlint-restore -->
<!-- END DOCZ AUTO-GENERATED -->
