# Design Documents

This directory contains detailed design documents for feature implementation.

## What are Design Documents?

Design documents describe **how a feature or system will be built**. Each design
document includes:

- **Overview**: What is being designed and why
- **Goals and Non-Goals**: Scope boundaries
- **Detailed Design**: Architecture, APIs, data models
- **Testing Strategy**: How the design will be validated
- **Migration Plan**: How to roll out the changes

## Creating a New Design Document

```bash
docz create design "Your Design Title"
```

## Design Status

- **Draft**: Initial draft, still being written
- **In Review**: Ready for review and feedback
- **Approved**: Approved and ready for implementation
- **Implemented**: Design has been fully implemented
- **Abandoned**: Design was not pursued

<!-- BEGIN DOCZ AUTO-GENERATED -->
## All Design

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| ID | Title | Status | Date | Author | Link |
| --- | --- | --- | --- | --- | --- |
| DESIGN-0001 | boopd spike: workflows, RunRenovate activity and worker | Approved | 2026-10-01 | Donald Gifford | [0001-boopd-spike-workflows-runrenovate-activity-and-worker.md](0001-boopd-spike-workflows-runrenovate-activity-and-worker.md) |
| DESIGN-0002 | Valkey as the bundled Renovate cache | Draft | 2026-10-15 | Donald Gifford | [0002-valkey-as-the-bundled-renovate-cache.md](0002-valkey-as-the-bundled-renovate-cache.md) |
| DESIGN-0003 | Webhook ingest: GitHub events to RepoWorkflow signals | Implemented | 2026-10-17 | Donald Gifford | [0003-webhook-ingest-github-events-to-repoworkflow-signals.md](0003-webhook-ingest-github-events-to-repoworkflow-signals.md) |
| DESIGN-0004 | boopd API and management UI: event store, PR inventory and estate view | Implemented | 2026-10-18 | Donald Gifford | [0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md](0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md) |
| DESIGN-0005 | Sandboxed execution of repository code in Renovate runs | Approved | 2026-10-24 | Donald Gifford | [0005-sandboxed-execution-of-repository-code-in-renovate-runs.md](0005-sandboxed-execution-of-repository-code-in-renovate-runs.md) |
| DESIGN-0006 | Findings and SBOM model: purl identity, storage and events | Approved | 2026-11-29 | Donald Gifford | [0006-findings-and-sbom-model-purl-identity-storage-and-events.md](0006-findings-and-sbom-model-purl-identity-storage-and-events.md) |
| DESIGN-0007 | Scanner workflows: Syft, Grype and Trivy as runners | Approved | 2026-11-29 | Donald Gifford | [0007-scanner-workflows-syft-grype-and-trivy-as-runners.md](0007-scanner-workflows-syft-grype-and-trivy-as-runners.md) |
| DESIGN-0008 | External finding sources: importing SBOMs and findings | Approved | 2026-11-29 | Donald Gifford | [0008-external-finding-sources-importing-sboms-and-findings.md](0008-external-finding-sources-importing-sboms-and-findings.md) |
| DESIGN-0009 | Security-aware pull requests: which findings an update fixes | Approved | 2026-11-29 | Donald Gifford | [0009-security-aware-pull-requests-which-findings-an-update-fixes.md](0009-security-aware-pull-requests-which-findings-an-update-fixes.md) |
| DESIGN-0010 | Security-prioritized pull request creation: tiers, slots and policy | Approved | 2026-11-29 | Donald Gifford | [0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md](0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) |
| DESIGN-0011 | Update assessment: computed signals and a classifier model | Approved | 2026-11-29 | Donald Gifford | [0011-update-assessment-computed-signals-and-a-classifier-model.md](0011-update-assessment-computed-signals-and-a-classifier-model.md) |
| DESIGN-0012 | Image update effects: SBOMs of both images decide what an update fixes | Approved | 2026-11-30 | Donald Gifford | [0012-image-update-effects-sboms-of-both-images-decide-what-an-update.md](0012-image-update-effects-sboms-of-both-images-decide-what-an-update.md) |
| DESIGN-0013 | boop UI: security, policy and assessment views | Approved | 2026-11-30 | Donald Gifford | [0013-boop-ui-security-policy-and-assessment-views.md](0013-boop-ui-security-policy-and-assessment-views.md) |
| DESIGN-0014 | OpenTelemetry tracing and Langfuse for the classifier | Approved | 2026-12-15 | Donald Gifford | [0014-opentelemetry-tracing-and-langfuse-for-the-classifier.md](0014-opentelemetry-tracing-and-langfuse-for-the-classifier.md) |
<!-- markdownlint-restore -->
<!-- END DOCZ AUTO-GENERATED -->
