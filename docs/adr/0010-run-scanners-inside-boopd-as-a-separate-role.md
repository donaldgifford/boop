---
id: ADR-0010
title: "Run scanners inside boopd as a separate role"
status: Accepted
author: Donald Gifford
created: 2026-11-30
---

<!-- markdownlint-disable-file MD025 MD041 -->

# ADR-0010: Run scanners inside boopd as a separate role

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Summary](#summary)
- [Context](#context)
- [Decision](#decision)
  - [Supporting Data](#supporting-data)
- [Consequences](#consequences)
  - [Positive](#positive)
  - [Negative](#negative)
  - [Neutral](#neutral)
- [Alternatives Considered](#alternatives-considered)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:summary:start-->
## Summary

Repository scanners (Syft, Grype, Trivy and whatever follows them) run
inside `boopd`, not in a sibling service. They get their own role
(`boopd scan-worker`), their own GitHub App, task queue, database role
and tables, so the boundary a separate service would have given is kept
wherever it is cheap. This answers DESIGN-0007 OQ1.
<!--docz:summary:end-->

<!--docz:context:start-->
## Context

DESIGN-0006 to DESIGN-0012 add security data to boop: SBOMs and
findings per repository, what each Renovate update fixes, and policy
that decides which updates become pull requests. Something has to run
the scanners that produce that data.

boopd already has every part a scanner service would need: discovery of
a GitHub App's repositories, an entity workflow per repository, an
installation budget, a Job per run, webhook ingest and an event store.
The question was whether scanning is a second kind of run in boopd or a
second service built on shared code.

Three earlier decisions bear on it:

- **ADR-0007** moves shared code to `donaldgifford/x` in a Phase 0 that
  has not happened. A sibling service would need that extraction first.
- **ADR-0006** puts product data in one Postgres store written through
  the event log. DESIGN-0009 joins findings to Renovate's proposed
  updates, which is simplest in one database.
- **CLAUDE.md** records that `boop-bot` is used by boopd only, so its
  `/rate_limit` readings reflect only its own spend. A scanner must not
  spend that App's budget or hold its write permissions.
<!--docz:context:end-->

<!--docz:decision:start-->
## Decision

- **Scanners are a role of `boopd`.** `boopd scan-worker` registers the
  scan workflows and activities. It is the same binary, image and
  chart, and the same Temporal namespace.
- **A second GitHub App** (`boop-scan` in the examples) with read-only
  permissions. Its installations have their own `InstallationWorkflow`
  budget, so the two Apps' spend never mixes.
- **A second task queue**, `boopd-scan`. Scans never wait behind
  Renovate runs or the reverse. The scan App's discovery runs on this
  queue too, because only `scan-worker` holds that App's key.
- **A second database role**, `boopd_scan`, which writes the scan
  tables and appends events. `boopd_worker` reads them and cannot write
  them.
- **Keys do not cross.** `scan-worker` does not hold the Renovate App's
  key, and the `boopd` worker does not hold the scan App's key.
- **A second capacity cap**, `scans.max_concurrent`, beside
  `runs.max_concurrent` in `CapacityWorkflow` (ADR-0008).
- **Each scan is a Kubernetes Job**, as ADR-0009 decided for Renovate.
  The scanner containers hold no credential and have no network.
- **ADR-0005 is unchanged.** It governs which repositories get Renovate
  runs. Which repositories are scanned is a separate rule
  (DESIGN-0007 OQ5).
- **ADR-0007's extraction is no longer forced by this work.** It stays
  worth doing for repo-guardian.

Work that reads scan data and is not Renovate's also runs under
`scan-worker` on the `boopd-scan` queue: imports (DESIGN-0008), effect
computation (DESIGN-0009), image scans (DESIGN-0012) and the classifier
call (DESIGN-0011).

### Supporting Data

DESIGN-0007 § Why inside boopd weighed the two on 2026-11-29:

| | In boopd | Sibling service |
| - | - | - |
| Code reuse | direct; nothing to extract first | needs ADR-0007's Phase 0 extraction first |
| The PR join (DESIGN-0009) | one database, one transaction model | a cross-service API or a shared database |
| GitHub permissions | must be a second App; boopd holds two keys | naturally separate |
| Release coupling | a scanner bug ships with Renovate changes | independent |
| Operations | one chart, one Temporal namespace | two of each |
| Schema | scan tables beside Renovate tables | its own store |
<!--docz:decision:end-->

<!--docz:consequences:start-->
## Consequences

<!--docz:positive:start-->
### Positive

- No extraction is needed before the first scanner runs. Discovery, the
  budget entity, the Job runner, ingest and the store are used as they
  are.
- Findings and Renovate's updates are in one database, so "which pull
  request fixes this finding" is a query and the policy in DESIGN-0010
  reads it inside `PlanRun`.
- One chart, one image and one Temporal namespace to operate.
- With no App of role `scan` configured, the role starts nothing, so a
  deployment that wants only Renovate is unchanged.
<!--docz:positive:end-->

<!--docz:negative:start-->
### Negative

- A scanner bug ships in the same release as Renovate changes. The
  lockstep release train has one version for both.
- boopd as a deployment holds two App keys, in two different pods. A
  mistake in the chart could mount one where the other belongs; the
  chart tests have to prove it does not.
- The store's schema grows by the scan tables, and a migration for one
  concern runs for both.
- boopd's scope widens from "runs Renovate" to "runs Renovate and knows
  what it fixes". The repository's description and RFC-0001 say less
  than that today.
<!--docz:negative:end-->

<!--docz:neutral:start-->
### Neutral

- The separation is kept so that lifting the scanners out later is a
  move and not a rewrite: its own subcommand, queue, App, database role
  and tables. Nothing in the Renovate path imports scan code.
- The fixed, small replica count of ADR-0008 applies to `scan-worker`
  as it does to the worker. Scans scale as Jobs.
<!--docz:neutral:end-->
<!--docz:consequences:end-->

<!--docz:alternatives:start-->
## Alternatives Considered

- **A sibling service on `donaldgifford/x`.** Independent releases and
  naturally separate permissions. Rejected for now: it needs ADR-0007's
  extraction first, a second chart and Temporal namespace, and either a
  cross-service API or a shared database for the join DESIGN-0009 is
  built on. The separation kept above leaves this open.
- **Scanners in the existing worker and App.** The least new surface.
  Rejected: the scanner would spend `boop-bot`'s budget, run with an
  App that can write to repositories, and share a queue with Renovate
  runs.
- **Scan in CI and import the results.** No scanner in boopd at all;
  every repository's pipeline pushes SARIF or an SBOM. Rejected as the
  only path: it needs every repository to adopt a workflow, and a
  vulnerability published today would not be matched until a
  repository's next build. DESIGN-0008 keeps it as an additional source.
<!--docz:alternatives:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0007](../design/0007-scanner-workflows-syft-grype-and-trivy-as-runners.md) (§ Why inside boopd; OQ1, answered 2026-11-30)
- [DESIGN-0006](../design/0006-findings-and-sbom-model-purl-identity-storage-and-events.md) (the `boopd_scan` role and the scan tables)
- [DESIGN-0009](../design/0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (the join that wants one database)
- [ADR-0005](0005-onboard-only-repositories-that-contain-a-renovate-config-file.md) (Renovate onboarding, unchanged)
- [ADR-0006](0006-postgres-product-store-written-by-activities.md) (one store, written through the event log)
- [ADR-0007](0007-share-code-through-x-after-the-spike.md) (the extraction a sibling would have needed)
- [ADR-0008](0008-scale-runs-within-the-installation-budget.md) (budgets and the capacity cap)
- [ADR-0009](0009-run-each-renovate-run-as-a-kubernetes-job.md) (a Job per run)
<!-- markdownlint-restore -->
<!--docz:references:end-->
