---
id: DESIGN-0006
title: "Findings and SBOM model: purl identity, storage and events"
status: Approved
author: Donald Gifford
created: 2026-11-29
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0006: Findings and SBOM model: purl identity, storage and events

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [What DESIGN-0004 already decided](#what-design-0004-already-decided)
  - [Why not store affected ranges](#why-not-store-affected-ranges)
  - [Renovate's dependencies are not an SBOM](#renovates-dependencies-are-not-an-sbom)
- [Detailed Design](#detailed-design)
  - [Package identity](#package-identity)
  - [Records](#records)
  - [Advisory identity](#advisory-identity)
  - [Severity](#severity)
  - [One issue, several sources](#one-issue-several-sources)
  - [Lifecycle](#lifecycle)
  - [Secrets](#secrets)
  - [Object storage](#object-storage)
  - [Events](#events)
  - [Authorisation](#authorisation)
  - [Retention](#retention)
- [API / Interface Changes](#api--interface-changes)
  - [Endpoints](#endpoints)
  - [boopd.hcl](#boopdhcl)
  - [Packages](#packages)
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

boopd knows what every repository depends on and what Renovate proposes
to change. It does not know which of those dependencies have a known
security issue. DESIGN-0004 left a place for that: every dependency and
update row carries a package URL, and a "later correlator" was to write
a `findings` table and join on it.

This design is that data model. It defines the finding record, the
advisory record, the SBOM and component records, where raw artifacts are
stored, the events that write them and the rules for package identity.
It does not define who produces the data (DESIGN-0007 and DESIGN-0008)
or what is done with it (DESIGN-0009, DESIGN-0010 and DESIGN-0011).
Those designs, and the Cartography module in the homelab's graph design,
all read and write this model, so it is written first.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- One normalized finding record that a scanner run inside boopd, an
  imported SBOM and an external tool such as Wiz can all write.
- Package identity by purl, with one stated normalization, so a finding,
  a dependency and a proposed update join by equality.
- SBOMs and raw scanner output kept as objects, addressed by repository
  and commit, so matching can be repeated without cloning again.
- Written through the existing event log (DESIGN-0004 § The event log):
  idempotent, order-tolerant and rebuildable by replay.
- Findings follow the same owner-scoped authorisation as every other
  row. The public status page never shows them.
- A secret finding never stores the secret.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Running scanners, or deciding which scanner does what (DESIGN-0007).
- Importing from Wiz or another external tool (DESIGN-0008).
- Deciding which findings a proposed update fixes (DESIGN-0009).
- A general vulnerability-management product: no ticketing, no SLA
  tracking, no exception workflow in this design.
- Replacing `dependencies`. Renovate's view of a repository stays as it
  is; components are a second, wider view.
- Container image, VM or cluster findings as first-class subjects. A
  finding here is about a repository. An external finding that cannot
  be tied to a repository is kept but joins to nothing.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### What DESIGN-0004 already decided

- `dependencies.purl`, `branch_updates.purl_from` and
  `branch_updates.purl_to` are computed at write time by
  `internal/purl` from Renovate's datasource and package name
  (DESIGN-0004 OQ13). A datasource with no purl type stores `null`.
- A correlator "writes `findings(source, external_id, purl,
  affected_range, fixed_in, severity, repo_id?)` through its own role
  and API, and joins on `purl` without its version".
- `/api/v1/updates` and `/api/v1/dependencies` already filter by purl.

This design keeps the join key and the separate role. It changes the
table sketch in three ways, each explained below: vulnerability
metadata moves to its own `advisories` table, a finding is tied to a
component version rather than carrying a range, and non-package
findings (misconfiguration, secret, licence) get a place.

### Why not store affected ranges

The DESIGN-0004 sketch joins with "from in range, to at or above
fixed". That needs a version comparator for every ecosystem: semver,
PEP 440, Maven, Debian and RPM epochs, Go pseudo-versions. Scanners
already implement those comparators. A finding here therefore records
the exact version a scanner matched, and DESIGN-0009 asks the scanner
about the `to` version instead of comparing ranges itself. The
advisory's own range text is kept for display only.

### Renovate's dependencies are not an SBOM

`dependencies` holds what Renovate extracted from manifests: mostly
declared, direct dependencies, capped at 2,000 per repository
(`MaxDependencies`). A lockfile's transitive set is usually larger and
is where many findings sit. An SBOM generator reads lockfiles and
resolves that set. Both views are kept, joined by purl.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Package identity

Three forms of one identifier are stored, all strings:

| Column | Content | Example |
| --- | --- | --- |
| `purl` | the full purl as the source gave it, canonicalized | `pkg:npm/%40types/node@22.1.0` |
| `purl_base` | type, namespace and name only | `pkg:npm/%40types/node` |
| `version` | the version component, verbatim | `22.1.0` |

Rules:

- **Canonical form** comes from `github.com/package-url/packageurl-go`
  (`FromString` then `ToString`), which applies the per-type case and
  encoding rules of ECMA-427.
- **`purl_base` drops version, qualifiers and subpath.** Joins between
  boopd's own tables use `purl_base` plus `version`.
- **Qualifiers are kept in `purl` and ignored in joins**, with one
  exception: for OS package types (`deb`, `rpm`, `apk`) the `distro`
  qualifier is part of identity and is copied to a `distro` column,
  because the same name and version on two distributions are different
  packages.
- **`internal/purl` stays the only producer for Renovate data.** Its
  mapping table grows; nothing else guesses a purl from a datasource.
- **No purl, no package join.** A row without a purl keeps its native
  identity (datasource and name, or scanner type and name) and is
  shown, but joins to nothing.

### Records

```mermaid
erDiagram
  repositories ||--o{ sboms : has
  repositories ||--o{ components : contains
  repositories ||--o{ findings : has
  repositories ||--o{ scans : had
  advisories ||--o{ findings : describes
  components ||--o{ findings : "matched at purl_base + version"
  sboms ||--o{ components : listed
```

- **`scans`**: one row per scanner execution or import. `id`,
  `repo_id`, `source`, `source_version`, `commit_sha`, `db_version`
  (the vulnerability database build, when there is one), `outcome`,
  `started_at`, `finished_at`, `cause_key`.
- **`sboms`**: `repo_id`, `commit_sha`, `source`, `format`,
  `object_key`, `sha256`, `component_count`, `generated_at`. One
  current row per `(repo_id, source)`; older ones are history in
  `events`.
- **`components`**: the current component set of a repository, replaced
  per SBOM. Keyed `(repo_id, source, purl)`. Carries `purl_base`,
  `version`, `distro`, `scope` (`direct`, `transitive`, `unknown`) and
  `locations` (the files it was found in).
- **`advisories`**: one row per vulnerability, shared by every finding.
  `id` is the canonical identifier (see below). Carries `aliases`,
  `summary`, `severity`, `cvss`, `epss`, `kev`, `published_at`,
  `modified_at`, `urls` and `range_text` (display only).
- **`findings`**: one row per issue per repository per source.

| `findings` column | Meaning |
| --- | --- |
| `id` | `bigint` identity |
| `fingerprint` | stable hash of the identity fields; unique with `repo_id` and `source` |
| `repo_id` | nullable for an external finding with no repository |
| `source` | `grype`, `trivy`, `osv`, `wiz`, … (open enum) |
| `kind` | `vulnerability`, `misconfig`, `secret`, `license` |
| `advisory_id` | set for `vulnerability`; null otherwise |
| `rule_id` | the scanner's rule for the other kinds |
| `purl`, `purl_base`, `version`, `distro` | set when the finding is about a package |
| `fixed_versions` | text array, as the source reported |
| `fix_state` | `fixed`, `not-fixed`, `wont-fix`, `unknown` |
| `severity` | the source's own rating, normalized to five levels |
| `location` | `jsonb`: file, line range, component path |
| `state` | `open`, `resolved`, `suppressed` |
| `first_seen_at`, `last_seen_at`, `resolved_at` | lifecycle |
| `scan_id` | the scan that last saw it |

### Advisory identity

One vulnerability has several names (a CVE, a GHSA, a distribution
advisory). `advisories.id` is chosen in this order: CVE, then GHSA,
then the source's own identifier. Every other name goes in `aliases`.
A finding whose source reports only a GHSA is attached to the CVE row
when the alias is known, and re-attached when an alias arrives later.

`epss` and `kev` are refreshed by whoever supplies them (DESIGN-0007
uses the scanner's database, which carries both). They are properties
of the advisory, not of a finding, so one refresh updates every
repository.

### Severity

Each finding keeps the severity its source reported. Sources disagree,
and the disagreement is information. The five levels are `critical`,
`high`, `medium`, `low` and `unknown`. `negligible` and `info` map to
`low`. A read that needs one answer per advisory uses the advisory's
own `severity`, which is the highest any source has reported.

### One issue, several sources

Grype, Trivy and Wiz can all report the same CVE in the same package.
Rows are stored per source and never merged at write time: merging
loses who said what and makes a source's "no longer present" impossible
to apply. Reads group by `(repo_id, advisory_id, purl_base, version)`
and list the sources.

### Lifecycle

- A source's result for a repository is a **full set**. Applying it
  upserts the findings it contains, sets `last_seen_at`, and marks every
  other open finding of that `(repo_id, source)` as `resolved`.
- A finding that reappears reopens, keeping `first_seen_at`.
- A source that only sends partial results (DESIGN-0008) says so, and
  nothing is resolved from its absence; its findings expire by age
  instead.
- `suppressed` is set only by a suppression record (a later design).
  Until then the state exists and nothing writes it.

### Secrets

A secret finding stores the rule, the file, the line range and a
fingerprint. The fingerprint is a SHA-256 of the rule, the file path
and the scanner's own redacted match. The matched text is never stored,
never logged and never put in an event's `data`. The raw scanner output
for the `secret` kind is not written to the object store either: the
producer strips match text before upload (DESIGN-0007).

### Object storage

Raw artifacts go to one S3-compatible bucket (Garage in the homelab).

| Key | Content |
| --- | --- |
| `sbom/<repo_id>/<commit_sha>/<source>.<format>.json` | an SBOM |
| `scan/<repo_id>/<commit_sha>/<source>.json` | raw scanner output, secrets stripped |
| `import/<source>/<yyyy>/<mm>/<dd>/<id>.json` | an imported document |

Objects are immutable. The row in `sboms` or `scans` holds the key and
the SHA-256. An object is the source of truth for its content; the
tables are projections that can be rebuilt from `events`, and
`components` can be rebuilt from the SBOM object.

### Events

| Kind | Source | Projection it updates |
| --- | --- | --- |
| `scan.started`, `scan.finished` | worker | `scans` |
| `sbom.stored` | worker, import | `sboms`, `components` (replace for the repository and source) |
| `findings.synced` | worker, import | `findings` (apply a full or partial set) |
| `advisory.updated` | worker, import | `advisories` |

`findings.synced` carries the set in `data`, capped like
`RunResult.Dependencies`. A set over the cap is written as an object
and the event carries its key; the apply function reads the object.
Idempotency keys are `scan:<scan id>:finished`,
`sbom:<repo_id>:<source>:<sha256>` and
`findings:<repo_id>:<source>:<scan id>`.

### Authorisation

Findings, components, SBOMs and scans are filtered by visible owner in
SQL, exactly as repositories are (DESIGN-0004 § Authentication and
authorisation). A finding with no `repo_id` is visible to operators
only. `/api/v1/status` gains no field derived from these tables, and
the privacy-guard test is extended to prove it.

### Retention

| Data | Kept |
| --- | --- |
| open findings | until resolved |
| resolved findings | 400 days after `resolved_at` |
| `scans` rows | 400 days |
| SBOM objects | the current one per repository and source, plus 90 days of older ones |
| raw scan objects | 90 days |

All are settings under `store`, applied by `StoreMaintenanceWorkflow`.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/findings` | `owner`, `repo`, `kind`, `severity`, `state`, `source`, `advisory`, `purl`, `kev`, `fix_state` |
| GET | `/findings/{id}` | with its advisory and the sources that agree |
| GET | `/advisories/{id}` | with the repositories affected, owner-filtered |
| GET | `/repositories/{id}/components` | `scope`, `purl`, `q` |
| GET | `/repositories/{id}/sbom` | streamed by the API, so the UI's proxy can serve it (amended by DESIGN-0013 OQ7; it was a redirect to a short-lived object URL); `source`, `format` |
| GET | `/repositories/{id}/scans` | |

`/dependencies` and `/updates` are unchanged.

### boopd.hcl

```hcl
store {
  # existing settings ...

  artifacts {
    endpoint = "https://garage.example.internal"
    bucket   = "boopd-artifacts"
    region   = "garage"
    credentials_secret_ref {
      name = "boopd-artifacts"
    }

    # S3 client settings. Unset means the AWS SDK's default, which is
    # right for AWS S3. Garage needs all three (IMPL-0007 OQ3).
    path_style        = true
    request_checksum  = "when_required"
    response_checksum = "when_required"
  }

  retention {
    findings_resolved = "400d"
    scans             = "400d"
    sbom_objects      = "90d"
    scan_objects      = "90d"
  }
}
```

### Packages

- `internal/purl` gains `Base(purl) (base, version, distro string)` and
  the canonicalization above.
- `internal/findings` (new) holds the Go types for the records and the
  fingerprint function. Producers and importers build these types;
  only `internal/store` writes them.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

One migration adds `scans`, `sboms`, `components`, `advisories` and
`findings`, with these indexes:

- `findings (repo_id, state, severity)`
- `findings (advisory_id)`
- `findings (purl_base, version)`
- `components (purl_base, version)`
- `components (repo_id)`
- a unique index on `findings (repo_id, source, fingerprint)`

Database roles:

| Role | Grants |
| --- | --- |
| `boopd_scan` (new) | INSERT on `events`; INSERT/UPDATE/DELETE on `scans`, `sboms`, `components`, `advisories`, `findings` |
| `boopd_worker` | unchanged; SELECT on the new tables |
| `boopd_ro` | SELECT on the new tables |

The existing `findings`-free schema needs no change, and the purl
columns it already has are the join.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Purl normalization**: table tests per purl type, including the npm
  scope encoding, Go module case, Maven namespace and the `distro`
  rule. A round-trip test against `internal/purl`'s existing output
  proves no stored purl changes.
- **Apply functions**: integration tests against Postgres, in the style
  of `apply_integration_test.go`. A full set resolves what it omits; a
  partial set does not; a duplicate key is a no-op; an older set never
  overwrites a newer one.
- **Rebuild**: `boopd store rebuild` reproduces the five tables from
  `events` and the object store.
- **Secrets**: a test fixture with a planted secret proves the match
  text is absent from the table, the event and the uploaded object.
- **Authorisation**: every new endpoint in the existing
  owner-visibility matrix; the status-page privacy guard.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. Ship the migration, the types and the apply functions with no
   producer. The tables stay empty.
2. Ship the read endpoints. They return empty lists.
3. DESIGN-0007 adds the first producer behind its own setting.

Nothing existing changes behaviour, so there is no rollback beyond not
enabling a producer.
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
| 1 | Where do findings live? | **a**: boopd's Postgres, new tables, own role |
| 2 | Range join or version match? | **a**: store the matched version and let the scanner compare versions (this design) |
| 3 | Advisory identity? | **a**: CVE, then GHSA, then source ID, with aliases |
| 4 | SBOM format stored? | **a**: CycloneDX JSON as the stored format, plus the generator's native format when a matcher reads it better |
| 5 | Same issue from two sources? | **a**: one row per source, grouped on read |
| 6 | Are components kept as rows? | **a**: yes, the current set per repository |
| 7 | How large can a `findings.synced` event be? | **a**: inline up to a cap, then by object key |
| 8 | Is `suppressed` in v1? | **a**: the state exists, nothing writes it |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- DESIGN-0004 § Package identity and the security join; § The event
  log; § Append and apply; § Authentication and authorisation
- ADR-0006 (Postgres product store written by activities)
- INV-0001 § Beyond v1 (security findings)
- DESIGN-0007 (scanner workflows), DESIGN-0008 (external finding
  sources), DESIGN-0009 (PR annotation)
- [ECMA-427: Package-URL specification](https://ecma-international.org/publications-and-standards/standards/ecma-427/)
- [packageurl-go](https://github.com/package-url/packageurl-go)
- [CycloneDX specification](https://cyclonedx.org/specification/overview/)
- [OSV schema](https://ossf.github.io/osv-schema/) (aliases)
<!--docz:references:end-->
