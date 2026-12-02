---
id: DESIGN-0008
title: "External finding sources: importing SBOMs and findings"
status: Approved
author: Donald Gifford
created: 2026-11-29
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0008: External finding sources: importing SBOMs and findings

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [What external tools can hand over](#what-external-tools-can-hand-over)
  - [The subject problem](#the-subject-problem)
- [Detailed Design](#detailed-design)
  - [The three ways in](#the-three-ways-in)
  - [Formats](#formats)
  - [The adapter interface](#the-adapter-interface)
  - [Resolving the subject](#resolving-the-subject)
  - [Full and partial results](#full-and-partial-results)
  - [Trust](#trust)
  - [Authentication for push](#authentication-for-push)
  - [Freshness in the UI and API](#freshness-in-the-ui-and-api)
- [API / Interface Changes](#api--interface-changes)
  - [boopd.hcl](#boopdhcl)
  - [Endpoints](#endpoints)
  - [Commands and chart](#commands-and-chart)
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

DESIGN-0007 has boopd run scanners itself. Many estates already pay for
a tool that has the same answers, and some answers only that tool has:
what is actually running, what is exposed, what the vendor's research
team rated. This design lets boopd take SBOMs and findings from outside
and store them in the model of DESIGN-0006, so the features built on
that model (DESIGN-0009 to DESIGN-0011) work the same whether a finding
came from Grype in a Job or from Wiz.

There are three ways in: a **pull source** that boopd polls, a **drop
source** that reads documents from a bucket, and a **push API** that a
pipeline calls. All three end in the same importer, which accepts
standard formats first (CycloneDX, SPDX, SARIF, OSV) and vendor formats
through adapters.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- Findings and SBOMs from an external tool appear in the same tables,
  API and UI as boopd's own, marked with their source.
- Standard formats work with no vendor code.
- A vendor adapter is one package behind one interface.
- Every imported finding is tied to a repository where that can be
  proven, and kept unattached where it cannot.
- An external source can go stale or go away without leaving findings
  open forever or closing them wrongly.
- Importing is a separate privilege. A source's credential can write
  findings and nothing else.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Writing back to the external tool (closing a Wiz issue, commenting).
- Mirroring a vendor's whole data model. boopd takes what DESIGN-0006
  has a column for.
- Deciding between two sources that disagree. Both are kept
  (DESIGN-0006 § One issue, several sources).
- Cloud-resource findings with no package or repository. They belong in
  the graph (the homelab's Cartography design), not here.
- A Wiz adapter in the first release. The interface is designed for it;
  the homelab has no Wiz to test against.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### What external tools can hand over

| Tool | SBOM out | Findings out |
| --- | --- | --- |
| Wiz | SPDX or CycloneDX per resource, downloadable or exported to S3 on a schedule | its API and scheduled reports |
| GitHub | dependency-graph SBOM export (SPDX) per repository | Dependabot alerts API |
| OSV.dev | none | query by purl and version |
| Any CI scanner | whatever it emits | SARIF, CycloneDX VEX, native JSON |

Wiz's exact API surface, and whether its graph exposes purl as a field
or only inside an exported SBOM, has not been verified for this design.
It is OQ6, and it only matters when the adapter is built.

### The subject problem

boopd's findings are about a repository at a commit. An external tool's
findings are usually about something else: a container image, a running
workload, a VM. Three cases:

1. **The tool scanned the repository** (GitHub Dependabot, a CI
   scanner, Wiz's code scanning). The repository is named; the mapping
   is direct.
2. **The tool scanned an artifact built from the repository** (an
   image). The mapping needs provenance: the image's
   `org.opencontainers.image.source` label, or its SLSA provenance.
3. **The tool scanned something with no traceable source.** There is no
   mapping.

boopd handles case 1 fully, case 2 when the source supplies the
repository URL or the provenance, and stores case 3 with a null
`repo_id`. Resolving case 2 from the image alone is graph work and is
left to Cartography.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### The three ways in

```mermaid
flowchart LR
  P[Pull source: boopd polls an API] --> IMP[Importer]
  D[Drop source: documents in a bucket] --> IMP
  A[Push API: POST /imports] --> IMP
  IMP --> FMT{Format}
  FMT --> N[Normalize to findings.Result]
  N --> SUBJ[Resolve subject to a repository]
  SUBJ --> REC[RecordImport activity]
  REC --> PG[(Postgres)]
  IMP --> OBJ[(Object store: the original document)]
```

- **Pull.** `ImportWorkflow`, one per configured source, started by a
  Schedule. An activity calls the source's API with the source's own
  credential, pages through results and hands documents to the
  importer. It runs on the `boopd-scan` queue under `scan-worker`.
- **Drop.** The same workflow, with an activity that lists a bucket
  prefix for objects newer than its cursor. This is the shape of a
  scheduled SBOM export to S3.
- **Push.** `POST /api/v1/imports` on a new `boopd-scan import-api`
  role.
  The body is one document. The handler stores it as an object,
  appends an `import.received` event and signals the workflow; it does
  no parsing in the request.

Every document is stored unmodified under `import/<source>/…` before it
is parsed, so a parser fix can re-import history.

### Formats

| Format | Gives | Notes |
| --- | --- | --- |
| CycloneDX JSON | SBOM, components; findings when it has a `vulnerabilities` section (VEX) | the preferred format |
| SPDX JSON | SBOM, components | purls are read from `externalRefs` |
| SARIF | `misconfig`, `secret` and code findings | rule and location only; no package |
| OSV JSON | advisories | used by the OSV pull source |
| boopd JSON | everything in `findings.Result` | the documented native format, for scripts |
| vendor adapters | whatever the adapter maps | one package each, behind `Adapter` |

An unknown or malformed document is rejected with a reason, recorded on
the import, and never partially applied.

### The adapter interface

```go
// Adapter fetches from, or decodes the format of, one external tool.
type Adapter interface {
    Name() string
    // Pull returns documents newer than cursor. Sources that are
    // push- or drop-only return ErrNotSupported.
    Pull(ctx context.Context, cursor string) (docs []Document, next string, err error)
    // Decode turns one document into records. It sets Result.Partial
    // unless the document is the source's complete view of its subject.
    Decode(doc Document) (*findings.Result, error)
}
```

Built in: `cyclonedx`, `spdx`, `sarif`, `osv`, `boopd`. First pull
sources: `osv` (query by the purls boopd already has) and
`github-dependabot` (alerts per repository). `wiz` is the first vendor
adapter, built when there is an environment to test it in.

### Resolving the subject

A document names its subject in one of these ways, tried in order:

1. An explicit `repo_id` or `owner/name` in the push request's
   parameters. The caller must be allowed to write for that owner.
2. A repository URL in the document: CycloneDX
   `metadata.component.externalReferences` of type `vcs`, an SPDX
   package download location, SARIF `versionControlProvenance`.
3. An image reference plus a source label supplied by the adapter.
4. Nothing: `repo_id` stays null.

A URL is matched to `repositories` by GitHub's numeric ID when the
source provides it, otherwise by current owner and slug. A repository
boopd does not know is not created; the finding is stored unattached
and the import records the unmatched name.

### Full and partial results

DESIGN-0006 resolves findings that a source's full set omits. An import
is **full** only when the document claims to be the source's complete
current view of one repository: a CycloneDX SBOM with its
vulnerabilities, or a pull adapter that fetched every open issue for
that repository. Everything else is **partial**: it adds and refreshes
findings and resolves nothing.

Partial findings close by age. Each source has a `stale_after`
(default 14 days): a finding from that source not seen again within it
is resolved with reason `stale`. A source that stops reporting
therefore drains, instead of leaving its last view open forever.

### Trust

- **A source is configured, not self-declared.** The `source` on a
  finding comes from the credential that wrote it, never from the
  document.
- **Severity is kept as reported**, with the source named. A source
  cannot change another source's rows or the shared advisory's
  identity; it can add aliases and raise the advisory's maximum
  severity.
- **Imported text is untrusted.** Titles, descriptions and URLs are
  stored as plain text, length-capped, and rendered escaped. URLs are
  shown only with an `https` scheme.
- **Imported purls are canonicalized** by the same function as
  boopd's own, and a string that does not parse as a purl is dropped
  from the package columns, not stored raw.
- **Size and rate caps** per source: document size, documents per
  hour, findings per document.

### Authentication for push

`import-api` accepts OIDC tokens only, validated as `boopd api` does.
A mapping in `boopd.hcl` ties a token's subject or claim to a source
name and to the owners it may write for. A GitHub Actions workflow can
therefore push its own repository's SARIF with its workflow identity
and no stored secret.

### Freshness in the UI and API

Every finding shows its source and `last_seen_at`. Each source has a
status row: last successful import, documents and findings in the last
day, rejects, and whether it is past `stale_after`. A source that is
stale raises an alert; its findings are labelled stale before they are
resolved.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### boopd.hcl

```hcl
source "osv" {
  adapter     = "osv"
  mode        = "pull"
  every       = "6h"
  stale_after = "14d"
}

source "dependabot" {
  adapter = "github-dependabot"
  mode    = "pull"
  app     = "boop-scan" # needs Dependabot alerts: read (DESIGN-0007 § The scan App)
  every   = "1h"
}

source "ci" {
  adapter = "sarif"
  mode    = "push"

  writer {
    issuer  = "https://token.actions.githubusercontent.com"
    claim   = "repository_owner"
    owners  = ["donaldgifford"]
    formats = ["sarif", "cyclonedx"]
  }

  limits {
    max_document = "20Mi"
    per_hour     = 600
  }
}

# Shape of a vendor drop source; not built in the first release.
# source "wiz" {
#   adapter = "wiz"
#   mode    = "drop"
#   bucket  = "wiz-sbom-exports"
#   prefix  = "sbom/"
#   every   = "1h"
# }
```

### Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| POST | `/imports` | `source`, optional `repo`; body is the document; 202 with an import ID |
| GET | `/imports` | `source`, `outcome`, range |
| GET | `/imports/{id}` | outcome, counts, rejects, unmatched subjects |
| GET | `/sources` | the status rows |

### Commands and chart

- `boopd-scan import-api --config <file>`: the push endpoint, with its own
  Service and Ingress or HTTPRoute, separate from the read API.
- `boopd-scan import --source <name> --file <path>`: the same importer from
  a shell, for backfills.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

- **`imports`**: `id`, `source`, `mode`, `format`, `object_key`,
  `sha256`, `repo_id` (nullable), `outcome`, `reject_reason`, counts,
  `received_at`, `applied_at`.
- **`sources`**: `name`, `adapter`, `mode`, `cursor`, `last_ok_at`,
  `last_error`, `stale`.
- `findings.source` and `sboms.source` already carry the name.

Events: `import.received`, `import.applied`, `import.rejected`,
`source.stale`. `import.applied` is the event that carries or points to
the `sbom.stored` and `findings.synced` it caused, through `cause_key`.

Database role `boopd_import`: INSERT on `events` and `imports`. The
apply runs in the worker, so the push endpoint can never write a
finding directly.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Format decoders**: golden documents per format, including the
  CycloneDX and SPDX files Syft and Trivy produce and at least one
  exported by a commercial tool, with expected `findings.Result`.
- **Hostile documents**: oversized, deeply nested, wrong type, script
  in a title, a `javascript:` URL, a non-purl in a purl field.
- **Subject resolution**: each of the four cases, plus a renamed
  repository and an unknown one.
- **Full versus partial**: a full import resolves omissions; a partial
  one does not; `stale_after` drains a silent source.
- **Authorisation**: a token for one owner cannot write for another; a
  token for source A cannot write as source B.
- **Round trip**: boopd's own SBOM, exported and re-imported under
  another source name, produces the same components.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. The importer and the `boopd-scan import` command, with CycloneDX
   and SPDX. Useful at once for backfills.
2. The `osv` pull source in the homelab, as a second opinion beside
   Grype. Differences between the two are reviewed before anything
   else is added.
3. `import-api` with SARIF, and one repository's CI pushing to it.
4. `github-dependabot`.
5. A vendor adapter, when there is an environment for it.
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
| 1 | Is this its own design or part of DESIGN-0007? | **a**: its own, because trust and freshness differ |
| 2 | Which ways in ship first? | **a**: the CLI and pull |
| 3 | Which format is preferred? | **a**: CycloneDX JSON, with SPDX and SARIF accepted |
| 4 | Where does the push endpoint live? | **a**: a separate `import-api` role and route |
| 5 | How do partial findings close? | **a**: by `stale_after` per source |
| 6 | What does the Wiz adapter read? | **a**: scheduled SBOM exports from a bucket. To be answered against a real tenant |
| 7 | Unattached findings? | **a**: stored with a null repository, operators only |
| 8 | Does an import create a repository boopd does not know? | **a**: no |
| 9 | Who may push? | **a**: OIDC only, mapped to source and owners in the config file |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- DESIGN-0006 (findings and SBOM model), DESIGN-0007 (scanner
  workflows)
- DESIGN-0004 § Package identity and the security join ("a later
  correlator … through its own role and API")
- [CycloneDX](https://cyclonedx.org/specification/overview/),
  [SPDX](https://spdx.dev/), [SARIF 2.1.0](https://docs.oasis-open.org/sarif/sarif/v2.1.0/sarif-v2.1.0.html),
  [OSV schema and API](https://google.github.io/osv.dev/api/)
- [Wiz: agentless SBOM, SPDX and CycloneDX export](https://www.wiz.io/blog/streamline-software-bill-of-materials-sbom-generation-with-wiz-s-agentless-sbom)
- GitHub REST: Dependabot alerts; dependency-graph SBOM export
- OCI image annotations (`org.opencontainers.image.source`)
<!--docz:references:end-->
