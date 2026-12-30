---
id: DESIGN-0007
title: "Scanner workflows: Syft, Grype and Trivy as runners"
status: Approved
author: Donald Gifford
created: 2026-11-29
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0007: Scanner workflows: Syft, Grype and Trivy as runners

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [Why inside boopd](#why-inside-boopd)
  - [How a scan differs from a Renovate run](#how-a-scan-differs-from-a-renovate-run)
  - [What each tool is for](#what-each-tool-is-for)
- [Detailed Design](#detailed-design)
  - [Components](#components)
  - [The scan App](#the-scan-app)
  - [Triggers](#triggers)
  - [The scan Job](#the-scan-job)
  - [Databases and offline operation](#databases-and-offline-operation)
  - [Matching](#matching)
  - [Runner interface](#runner-interface)
  - [Budget and capacity](#budget-and-capacity)
  - [Failure handling](#failure-handling)
  - [Observability](#observability)
- [API / Interface Changes](#api--interface-changes)
  - [boopd.hcl](#boopdhcl)
  - [Commands](#commands)
  - [Chart](#chart)
  - [Workflow types](#workflow-types)
  - [API](#api)
- [Data Model](#data-model)
- [Testing Strategy](#testing-strategy)
- [Migration / Rollout Plan](#migration--rollout-plan)
- [Open Questions](#open-questions)
- [Resolved Questions](#resolved-questions)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:overview:start-->
## Overview

boopd already does the hard parts of running a tool against every
repository of a GitHub App: discovery, a per-repository entity
workflow, an installation budget, a Job per run, webhook ingest and an
event store. This design adds a second kind of run to the same service:
a **scan**. A scan fetches a repository at a commit, runs one or more
open-source scanners over it with no credentials, and writes SBOMs and
findings in the model of DESIGN-0006.

Three runners ship first. **Syft** produces the SBOM. **Grype** matches
stored SBOMs against its vulnerability database, again whenever that
database changes, without touching GitHub. **Trivy** covers what the
other two do not: IaC misconfiguration, secrets and licences. A runner
is a small declaration (image, arguments, parser, trigger), so adding a
fourth is configuration plus a parser.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- An SBOM for every onboarded repository, refreshed when its default
  branch changes.
- Vulnerability findings that are current with the database, not with
  the last push: a CVE published today is matched today against SBOMs
  made last month.
- Misconfiguration, secret and licence findings from the same pipeline.
- Read-only towards GitHub, under a separate App whose token cannot
  write.
- The scanner process holds no credential and has no network.
- A runner interface small enough that a new scanner is a parser and a
  block of config.
- Scans never slow Renovate runs: separate task queue, separate
  capacity cap, separate budget priority.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Container image scanning. Images are scanned where they are built or
  stored (the registry, the cluster). A repository scan sees
  Dockerfiles and lockfiles, not built layers.
- SAST. Semgrep and CodeQL fit the runner interface, and are left for
  after the first three.
- Scanning pull-request branches. This design scans the default branch.
  DESIGN-0009 says where a PR-head scan would help.
- Blocking merges or failing checks. Findings are data here;
  enforcement is repo-guardian's job.
- Findings from external tools (DESIGN-0008).
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### Why inside boopd

The alternative is a sibling service built on a shared library
(`donaldgifford/x`, ADR-0007). The two were weighed on 2026-11-29:

| | In boopd | Sibling service |
| - | - | - |
| Code reuse | direct; nothing to extract first | needs ADR-0007's Phase 0 extraction first |
| The PR join (DESIGN-0009) | one database, one transaction model | a cross-service API or a shared database |
| GitHub permissions | must be a second App; boopd holds two keys | naturally separate |
| Release coupling | a scanner bug ships with Renovate changes | independent |
| Operations | one chart, one Temporal namespace | two of each |
| Schema | scan tables beside Renovate tables | its own store |

This design takes "in boopd", with the separation a sibling would have
given kept wherever it is cheap: a second App, a second task queue, a
second database role, its own tables and its own `boopd` subcommand, so
that lifting it out later is a move and not a rewrite. OQ1 answered
it on 2026-11-30, and [ADR-0010](../adr/0010-run-scanners-inside-boopd-as-a-separate-role.md)
records it.

With scanners in boopd, ADR-0007's extraction is no longer forced by
this work. It stays worth doing for repo-guardian's sake.

### How a scan differs from a Renovate run

| | Renovate run | Scan |
| - | - | - |
| Writes to GitHub | branches, PRs, issues | nothing |
| Token | contents and PRs write | contents read |
| Runs repository code | some managers do (DESIGN-0005) | no |
| Trigger | cadence, dashboard ticks, config push | default-branch push; database update |
| Needs GitHub at run time | throughout | one tarball download |
| Result | a report | SBOM and findings |

### What each tool is for

Syft and Grype are a pair: Syft catalogues packages, Grype matches a
catalogue to vulnerabilities and accepts Syft's output, CycloneDX, SPDX
or a file of purls as input. Trivy can do both jobs too, plus
misconfiguration, secret and licence scanning. Running Trivy's
vulnerability scanner as well as Grype would report most issues twice
under different names, so each tool gets one job:

| Runner | Job | Kinds written |
| - | - | - |
| `syft` | SBOM generation | `sboms`, `components` |
| `grype` | vulnerability matching of stored SBOMs | `vulnerability` |
| `trivy` | `--scanners misconfig,secret,license` on the tree | `misconfig`, `secret`, `license` |

A deployment that wants Trivy alone can enable `trivy` with the `vuln`
scanner and leave `syft` and `grype` off. The model supports it; the
default does not do it.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Components

```mermaid
flowchart LR
  GH[GitHub: push to default branch] --> ING[boopd ingest]
  ING -->|event signal| SW[ScanWorkflow per repository]
  DISC[DiscoveryWorkflow] -->|discovered signal| SW
  SW --> JOB[Scan Job: fetch then scanners]
  JOB --> OBJ[(Object store)]
  SW --> REC[RecordScan activity]
  REC --> PG[(Postgres)]
  SCHED[db-check Schedule] --> MW[MatchWorkflow]
  MW --> MJOB[Match Job: grype over stored SBOMs]
  MJOB --> OBJ
  MW --> REC
```

- **`boopd-scan worker`**: a new role, in its own binary and image
  (ADR-0010 as amended 2026-12-02). It polls the `boopd-scan` task
  queue and registers the scan workflows and activities. It holds the
  scan Apps' keys and the `boopd_scan` database role. It does not hold
  the Renovate App's key.
- **`ScanWorkflow`**: one entity workflow per repository, ID
  `scan/github/<repository id>` (ADR-0002's pattern). It waits for a
  signal, settles, then scans.
- **`MatchWorkflow`**: one per deployment, started by a Schedule. It
  re-matches stored SBOMs when the vulnerability database has changed.
- **The scan Job** and **the match Job**: Kubernetes Jobs, as ADR-0009
  decided for Renovate.

### The scan App

A second GitHub App, `boop-scan` in the examples. Any number of Apps
of role `scan` may be configured, as with Renovate Apps (IMPL-0007
OQ10). Each has its own discovery Schedule, installations and budgets,
and a repository reached through several is scanned with whichever has
the most budget left. Each has:

- Repository permissions: `contents: read`, `metadata: read`.
- One optional permission, `Dependabot alerts: read`, only when
  DESIGN-0008's `github-dependabot` source is configured for this App.
  It is a read permission, so the App still cannot write.
- Webhook events: `push`, `repository`, `installation`,
  `installation_repositories`.

**Discovery.** Its installations are discovered by the existing
`DiscoveryWorkflow` code, started by the App's own `discovery/<app>`
Schedule on the `boopd-scan` queue. The pass therefore runs in
`scan-worker`, the only role that holds the scan App's key; the
`boopd` worker never lists this App's installations. For an App of
role `scan` the pass differs in three ways: it does not probe for a
Renovate config file, it signals `ScanWorkflow` instead of
`RepoWorkflow`, and it skips the pull-request reconcile. The `app`
column on `installations` already distinguishes the two Apps.

**Onboarding.** Every repository the App is installed on is scanned
unless it is archived, a fork (configurable) or excluded by a rule in
`boopd.hcl`. There is no config file to probe for. ADR-0005 is not
reopened: it governs which repositories get Renovate runs, and that
rule is unchanged. A repository scanned here gets no Renovate run
unless it also contains a Renovate config file.

### Triggers

| Trigger | Result |
| --- | --- |
| `push` to the default branch | `event` signal to `ScanWorkflow`; a scan after the settle time |
| discovery finds a repository with no SBOM | `discovered` signal; a scan |
| the cadence passes with no push (default 7 days) | a scan, to pick up a new scanner version |
| the vulnerability database changed | `MatchWorkflow` re-matches every current SBOM |
| an operator's recheck from the API | a scan, with the actor recorded |

`settle` and `min_interval` work as in DESIGN-0003, with scan-specific
defaults (60 s and 15 min): a busy repository is scanned at most four
times an hour.

### The scan Job

One Job per scan, two phases in one pod:

1. **`fetch` (init container, boopd's own image).** Receives a token
   minted for this one repository with `contents: read`, downloads the
   tarball of the commit (`GET /repos/{owner}/{repo}/tarball/{sha}`,
   one request), unpacks it to an `emptyDir` and exits. The token is in
   this container's environment only.
2. **One container per enabled tree runner** (`syft`, `trivy`), run in
   order. Each mounts the source read-only and an output `emptyDir`.
   Each has no token, no service-account token, no network (a
   deny-all-egress NetworkPolicy selected by label), a read-only root
   filesystem, a non-root user and dropped capabilities.
3. **`upload` (final container, boopd's own image).** Validates each
   output is parseable JSON under a size cap, strips secret match text
   from Trivy's output, and uploads to the object store with a
   credential scoped to `PutObject` on this scan's key prefix.

The activity watches the Job as `RunRenovate` does, then reads the
uploaded objects, parses them and returns a `ScanResult`.

The scanners parse hostile input: any file in any repository. That is
why they get no credential and no network. A scanner compromised by a
crafted file can corrupt its own output and nothing else, and the
upload step treats that output as untrusted.

### Databases and offline operation

No-network scanners need their data delivered:

- **Trivy's misconfiguration checks bundle** is baked into the runner
  image at build time. Renovate keeps the image current.
- **Grype's database** is used only by the match Job, which does have
  egress, to the database host alone. It downloads to a PVC, and the
  database's build timestamp is the `db_version` recorded on each scan.
- **Syft** needs no data.

### Matching

`MatchWorkflow` runs on a Schedule (hourly by default):

1. `CheckVulnDB` activity: starts a small Job that runs
   `grype db update` against the PVC and reports the build timestamp.
2. If the timestamp is unchanged and no SBOM is newer than the last
   match, the workflow ends.
3. Otherwise `MatchSBOMs` runs match Jobs in batches. Each Job reads a
   batch of SBOM objects, runs `grype sbom:<file> -o json` for each,
   and uploads the results.
4. `RecordScan` appends `scan.finished`, `findings.synced` and
   `advisory.updated` for each repository.

A new SBOM from a scan triggers a match of that one SBOM straight away,
so a pushed vulnerable dependency does not wait for the hourly pass.

Matching costs no GitHub requests. At homelab scale one Job matches
every SBOM in seconds; the batching exists for fleet scale.

Grype's database carries EPSS scores and the known-exploited flag, so
`advisory.updated` takes both from the match output.

### Runner interface

A runner is declared in `boopd.hcl` and backed by a parser registered
in Go:

```go
// Runner turns a scanner's output into the records of DESIGN-0006.
type Runner interface {
    Name() string
    // Phase is Tree (runs in the scan Job) or Match (runs over SBOMs).
    Phase() Phase
    // Args returns the container arguments for one target.
    Args(t Target) []string
    // Parse reads one output object. It must tolerate fields it does
    // not know and must fail on a document it cannot identify.
    Parse(r io.Reader, t Target) (*findings.Result, error)
}
```

`findings.Result` holds an optional SBOM, a component list, a findings
set (marked full or partial) and advisories. Adding Semgrep later is a
`Runner` whose `Parse` reads SARIF.

Each runner's output schema is pinned by a golden test against the
image tag in `boopd.hcl`, the way `internal/renovate/unsafe` pins
Renovate's list: a Renovate PR that bumps a scanner image fails CI if
the output shape changed.

### Budget and capacity

- **GitHub budget.** A scan spends one token mint and one tarball
  request. It acquires from the scan App's own `InstallationWorkflow`,
  so the two Apps' budgets never mix.
- **Cluster capacity.** `scans.max_concurrent` is a second cap in
  `CapacityWorkflow`, separate from `runs.max_concurrent`.
- **Priority.** Scans start at low priority. A recheck from the API is
  normal priority.

### Failure handling

| Failure | Result |
| --- | --- |
| tarball over the size cap (default 2 GiB) | `Skipped`, reason `too-large`; a repository event |
| a runner exits non-zero | that runner's result is missing; others are kept; `scan.finished` records the partial outcome |
| unparseable output | treated as a runner failure; the object is kept for debugging |
| object store unavailable | the activity retries; nothing is recorded until objects exist |
| database unavailable for match | the match pass fails and alerts; existing findings are untouched and never resolved by absence |

A failed or partial result never resolves findings. Only a successful
full set from a source does (DESIGN-0006 § Lifecycle).

### Observability

Metrics, all labelled by runner: scans started and finished by outcome,
scan duration, tarball size, components per SBOM, findings by kind and
severity, database age, match duration. Alerts: database older than 48
hours; scan failure ratio; a repository with no successful scan in 14
days.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### boopd.hcl

```hcl
app "boop-scan" {
  role   = "scan" # new; "renovate" is the default
  app_id = 234567
  # endpoint, installations and the key reference as for any app
}

scans {
  namespace       = "boopd"
  max_concurrent  = 10
  cadence         = "168h"
  pending_timeout = "5m"
  max_tarball     = "2Gi"
  include_forks   = false

  exclude {
    owners = []
    repos  = ["donaldgifford/large-fixtures"]
  }
}

runner "syft" {
  image  = "ghcr.io/anchore/syft:v1.x@sha256:..."
  phase  = "tree"
  format = "cyclonedx-json"
}

runner "trivy" {
  image    = "ghcr.io/donaldgifford/boop-trivy:0.x@sha256:..." # checks bundle baked in
  phase    = "tree"
  scanners = ["misconfig", "secret", "license"]
}

runner "grype" {
  image = "ghcr.io/anchore/grype:v0.x@sha256:..."
  phase = "match"

  db {
    check_every = "1h"
    max_age     = "48h"
    volume_size = "15Gi"
  }
}
```

### Commands

- `boopd-scan worker --config <file>`: the new role.
- `boopd config validate` checks runner blocks, that an app with
  `role = "scan"` asks for no write permission, and that a
  `github-dependabot` source names an App of that role.

### Chart

- `security.enabled`, false by default. Everything below renders only
  when it is on, from the `boopd-scan` image.
- A `scanWorker` Deployment, its ServiceAccount and RBAC for Jobs in
  the scan namespace.
- The deny-all-egress NetworkPolicy for scanner containers and the
  database-host-only policy for the match Job.
- The Grype database PVC.
- A second ingest route, or a second webhook secret on the existing
  one, for the scan App.

### Workflow types

`ScanWorkflow`, `MatchWorkflow`; activities `PlanScan`, `RunScan`,
`CheckVulnDB`, `MatchSBOMs`, `RecordScan`. All on the `boopd-scan`
queue. `DiscoveryWorkflow` and its activities are registered there as
well, for Apps of role `scan`. Names are added to `internal/workflows/names.go` and are
permanent once started.

### API

`POST /repositories/{id}/rescan` (operators only), mirroring recheck.
The read endpoints are DESIGN-0006's.

`GET /scanners` (added by DESIGN-0013 OQ10): one row per runner with
its image, the database version and age, and the last successful run.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

No tables beyond DESIGN-0006. `installations.app` already separates the
two Apps. `repositories` gains `scan_state`, `last_scan_id` and
`last_scan_at`, updated by `scan.started` and `scan.finished`.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Parsers**: golden files of real output from each pinned image, for
  a Go, a Node, a Python and a Terraform fixture repository.
- **Job spec**: golden YAML, as `internal/jobspec/testdata` does today,
  proving the scanner containers have no token, no service-account
  token and the egress label.
- **Isolation, in the homelab**: a fixture repository with a file that
  tries to reach the network during parsing, and a check that the
  scanner containers' environment holds no credential.
- **Workflows**: Temporal test-suite tests for settle, min-interval,
  cadence and the match pass; replay tests from recorded histories.
- **End to end**: the existing e2e harness, with a fixture repository
  containing one known-vulnerable dependency, one planted fake secret
  and one misconfigured Terraform file. The test asserts three findings
  and that the secret's text is nowhere in Postgres or the bucket.
- **Database update**: a match pass with an older database, then a
  newer one, proving a finding appears with no new scan.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. DESIGN-0006's schema and endpoints.
2. The scan App, `scan-worker` and `ScanWorkflow` with `syft` only.
   SBOMs appear; nothing is matched.
3. `grype` and `MatchWorkflow`. Vulnerability findings appear.
4. `trivy`. The other three kinds appear.
5. The homelab first, for at least two weeks, before any larger estate.

Each step is a setting. With no `app` of role `scan`, the role starts
nothing.
<!--docz:rollout:end-->

<!--docz:open-questions:start-->
## Open Questions

None open. The answered questions are listed under
[Resolved Questions](#resolved-questions).

## Resolved Questions

Answered 2026-11-30. The body above is written to these decisions.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| OQ | Question | Decision |
| - | - | - |
| 1 | Where do scanners live? | **a**: in boopd, as a separate role, App, queue and database role. Recorded in ADR-0010 |
| 2 | Which tool does which job? | **a**: Syft for SBOM, Grype for vulnerabilities, Trivy for misconfig, secret and licence |
| 3 | How is source fetched? | **a**: the commit tarball through the API, one request |
| 4 | One Job or several per scan? | **a**: one Job, one container per tree runner |
| 5 | Which repositories are scanned? | **a**: every repository the scan App is installed on, minus exclusions |
| 6 | How do offline scanners get data? | **a**: baked into the runner image, kept current by Renovate |
| 7 | Is the match database shared? | **a**: one PVC, updated by the check Job, mounted read-only by match Jobs |
| 8 | Does a push trigger an immediate match? | **a**: yes, of that one SBOM |
| 9 | Are forks scanned? | **a**: no by default, configurable |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- DESIGN-0006 (findings and SBOM model)
- [ADR-0010](../adr/0010-run-scanners-inside-boopd-as-a-separate-role.md) (scanners inside boopd)
- DESIGN-0001 § RepoWorkflow, § InstallationWorkflow; DESIGN-0003
  (settle and min-interval); DESIGN-0005 (pod posture, narrowed tokens)
- ADR-0002 (one entity workflow per repository), ADR-0005 (Renovate
  onboarding, unchanged), ADR-0007 (`x`), ADR-0008 (installation
  budget), ADR-0009 (Job per run)
- [Syft](https://github.com/anchore/syft)
- [Grype scan targets](https://oss.anchore.com/docs/guides/vulnerability/scan-targets/)
  (SBOM and purl input)
- [Trivy](https://trivy.dev/) (`fs`, `--scanners`)
- GitHub REST: download a repository archive (tar); installation access
  tokens (`repository_ids`, `permissions`)
<!--docz:references:end-->
