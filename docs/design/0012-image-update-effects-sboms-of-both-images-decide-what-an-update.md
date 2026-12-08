---
id: DESIGN-0012
title: "Image update effects: SBOMs of both images decide what an update fixes"
status: Approved
author: Donald Gifford
created: 2026-11-30
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0012: Image update effects: SBOMs of both images decide what an update fixes

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [What boopd has for an image update](#what-boopd-has-for-an-image-update)
  - [Why an image needs an SBOM](#why-an-image-needs-an-sbom)
  - [Where an image SBOM can come from](#where-an-image-sbom-can-come-from)
  - [How an image effect differs from a package effect](#how-an-image-effect-differs-from-a-package-effect)
- [Detailed Design](#detailed-design)
  - [Components](#components)
  - [From an update to two digests](#from-an-update-to-two-digests)
  - [The image Job](#the-image-job)
  - [Which hosts boopd will fetch from](#which-hosts-boopd-will-fetch-from)
  - [Matching](#matching)
  - [The effect](#the-effect)
  - [When the effect is unknown](#when-the-effect-is-unknown)
  - [Surfaces](#surfaces)
  - [Image effects and policy tiers](#image-effects-and-policy-tiers)
  - [Budget and failure handling](#budget-and-failure-handling)
  - [Retention](#retention)
- [API / Interface Changes](#api--interface-changes)
  - [Endpoints](#endpoints)
  - [boopd.hcl](#boopdhcl)
  - [Workflow types](#workflow-types)
  - [Chart](#chart)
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

DESIGN-0009 says what a package update fixes by matching the `from` and
`to` purls and taking the difference. That does not work for a
container image: a purl for `golang:1.27.2` names the image, not the
packages inside it, so a purl matcher has nothing to compare.
DESIGN-0009 therefore reports every image update as `unknown`
(DESIGN-0009 OQ8).

This design fills that gap. For an image update, boopd makes an SBOM of
the `from` image and of the `to` image, matches both against the
vulnerability database, and takes the same difference. The answer reads
"this update removes 3 critical and 12 high vulnerabilities from the
image; 143 remain". SBOMs and matches are stored once per image digest
for the whole fleet, so `debian:12.8` is scanned once however many
repositories use it.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- An effect for every Renovate update whose datasource is `docker`:
  what it fixes, what it introduces and what remains.
- One scan per image digest across the fleet, repeated only when the
  digest is new. Re-matching on a database update costs no pull.
- The same set arithmetic, tables, API fields and UI columns as
  DESIGN-0009, so a reader does not learn a second model.
- The scanner still holds no credential and has no network. Only a
  fetch step talks to a registry.
- A repository cannot make boopd fetch from an arbitrary host.
- Every `unknown` has a stated reason.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Scanning images boopd's repositories **build**. This design scans
  images a repository **references** and Renovate proposes to change.
  DESIGN-0007's non-goal (built images are scanned where they are
  built or stored) stands.
- Image findings as rows of `findings`. DESIGN-0006 keeps a finding
  about a repository; image results are kept per digest (OQ5).
- Helm chart, Terraform module or GitHub Action updates. They are not
  images. Their effect stays `unknown`.
- Verifying image signatures or provenance.
- Runtime state: which image a cluster actually runs. That is the
  graph's (the homelab's Cartography design).
- Rebuilding or patching an image.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### What boopd has for an image update

- `branch_updates.purl_from` and `purl_to`, written by `internal/purl`:
  - a tag gives `pkg:docker/library/golang@1.27.2`, with
    `repository_url` for a registry other than Docker Hub;
  - a digest gives `pkg:oci/golang@sha256:…?repository_url=…`.
- `update_type`, which is `digest` when Renovate proposes the same tag
  at a new digest. That is the usual shape of "the base image was
  rebuilt with fixes".
- The `docker` datasource covers every manager that references an
  image: Dockerfiles, Compose files, Kubernetes manifests, Helm values
  and `docker://` actions. This design keys on the datasource, so it
  covers all of them.
- `github.com/google/go-containerregistry` is already in the module
  graph.

What [INV-0006](../investigation/0006-image-update-effects-digests-in-renovates-report-and-image.md) found on 2026-12-02, which the rest of this design is
written to:

- **The report has a digest only where the repository pins one.**
  `currentDigest` is present when the line pins a digest, `newDigest`
  when the result will be pinned. An update of a plain tag has neither.
- **A reported digest always names an image index**, never one
  platform's manifest.
- **boopd stores Renovate's version, which is not always the tag.**
  `debian:12-slim` is stored as version `12`, and `rancher/k3s`
  `v1.36.5-k3s1` as `v1.36.5`. The purl cannot be pulled from.
- **Not everything under the `docker` datasource is an image.** 22 of
  the homelab's 183 distinct updates were OCI Helm charts or
  devcontainer features.
- **Waiting updates are in the report.** A branch held for approval is
  listed with result `needs-approval` and the same fields, so it has a
  `branch_updates` row. `dashboard_items` holds names only.

### Why an image needs an SBOM

A package update changes one package. An image update changes a file
system: an OS release, its packages, a language runtime and whatever
the image's author added. The only way to know what changed is to list
the packages of both images. Syft does that for an image as it does for
a source tree, and Grype matches the result (DESIGN-0007).

### Where an image SBOM can come from

| Source | How | For | Against |
| --- | --- | --- | --- |
| Generate with Syft | pull the image, catalogue its file system | works for every image; same cataloguer for both sides | pulls every layer |
| BuildKit attestation | an SPDX document in the image index, written by `docker buildx build --sbom` | a few kilobytes | few images have one; written by the publisher |
| OCI referrers or a cosign attestation | an artifact that points at the image digest | a few kilobytes | rare; format and generator vary |

The difference `V(from) - V(to)` is only meaningful when both sides
were catalogued the same way. Two generators name the same package
differently often enough to report fixes that are not real. This design
therefore generates both SBOMs with Syft and treats a published SBOM as
a later optimisation (OQ1).

### How an image effect differs from a package effect

| | Package update | Image update |
| --- | --- | --- |
| What is matched | two purls | two SBOMs |
| Advisory identity | the advisory | the advisory and the component it is in |
| Typical size of `V` | 0 to 5 | 0 to several hundred |
| Narrowed to the repository's findings | yes | no; the repository has no findings for image contents |
| Cost of a cache miss | one line in a purl file | a pull of the image |
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Components

```mermaid
flowchart LR
  EW[EffectWorkflow] -->|docker and oci purls| RES[ResolveImages activity]
  RES -->|HEAD manifest| REG[(Registry)]
  RES --> PG[(Postgres)]
  EW -->|one per new digest| IW[ImageScanWorkflow]
  IW --> JOB[Image Job]
  JOB --> F[fetch: pull to OCI layout]
  F --> REG
  F --> S[syft: no network, no credential]
  S --> U[upload]
  U --> OBJ[(Object store)]
  IW --> REC[RecordImage activity]
  REC --> PG
  EW --> MJ[Match Job: grype over image SBOMs]
  MJ --> OBJ
  EW --> RE[RecordEffects activity]
  RE --> PG
  MW[MatchWorkflow] -->|database changed| MJ
```

Everything runs under `scan-worker` on the `boopd-scan` queue
(DESIGN-0007). Nothing here spends GitHub budget.

### From an update to two digests

A tag is mutable, so the unit of work is a digest. The purl is not
used here: it carries Renovate's version, not the tag.

`branch_updates` keeps four more fields from the report: `value_from`
and `value_to` (the tag as written, `currentValue` and `newValue`) and
`digest_from` and `digest_to` (`currentDigest` and `newDigest`).

1. `ResolveImages` takes the `docker` rows of `branch_updates` that
   `EffectWorkflow` collected, with or without a pull request.
2. Each side is resolved alone. A side with a reported digest uses
   it. A side with only a value is resolved with a `HEAD` on
   `<repository>:<value>`; Docker Hub does not count a `HEAD` against
   its pull limit. A side with neither is `unknown`, reason
   `no-reference`.
3. Both sides the same digest is a real answer: no change, no scan.
   That is every `pinDigest` update.
4. The index is narrowed to the configured platforms (default
   `linux/amd64`) with one manifest request. This request is always
   made, because a reported digest is an index. The platform
   manifest's digest is the key of everything that follows.
5. A manifest that is not a container image is `unknown`, reason
   `not-an-image`, and no layer is pulled. It is told by the config
   media type: `application/vnd.cncf.helm.config.v1+json` for a chart,
   and anything other than an OCI or Docker image config otherwise.
   The manager cannot decide it: in the homelab every chart came
   through `kustomize`, which also lists real images. Renovate does
   mark those entries, though: its kustomize extractor gives a
   `helmCharts` entry `depType: "HelmChart"` (checked in 44.149.2),
   and boopd stores `dep_type` on `dependencies`. A row whose
   dependency has that type is `not-an-image` with no request at all.
   Other managers name their chart entries differently, so the media
   type stays as the rule and the `dep_type` list is a shortcut.
   This is not something a Renovate setting changes: an OCI chart is
   looked up through the `docker` datasource by design.
6. The mapping is stored in `image_refs` and resolved again after
   `tag_ttl` (default 24 hours), or at once when a later report gives
   a digest for that reference.

A registry outside the allowlist, a missing tag and a refused
credential each end here, with the reason stored on the reference.

### The image Job

One Job per new digest, three steps in one pod. It mirrors the scan Job
of DESIGN-0007.

1. **`fetch` (init container, boopd's own image).** Reads the manifest
   and sums the layer sizes. Over `max_image_size` (default 4 GiB
   compressed) it stops with `too-large` before pulling anything.
   Otherwise it pulls the image by digest into an OCI layout on an
   `emptyDir` with a size limit. It holds the pull credential for that
   one registry, when there is one, and has egress on port 443 to
   public addresses only.
2. **`syft`.** Runs `syft oci-dir:/work/image -o cyclonedx-json`. No
   token, no service-account token, no network, a read-only root file
   system, a non-root user and dropped capabilities. It unpacks layers
   inside its own `emptyDir`.
3. **`upload` (boopd's own image).** Validates the output and writes it
   to `sbom/image/<digest>/syft.cyclonedx.json`.

`ImageScanWorkflow` has the ID `image/<digest>`, so two repositories
that ask for the same image at the same moment share one Job.

An image is hostile input in two ways. Its contents can attack the
cataloguer, which is why Syft is isolated as it is for source trees.
Its layers can be an archive bomb, which is why layers are unpacked
only in the isolated step and under a storage limit.

### Which hosts boopd will fetch from

The image name comes from a file in a repository. Without a limit, a
repository could point boopd at any host, including one inside the
cluster's network.

- `allow` lists registry hosts. The default is the common public
  registries: `docker.io`, `ghcr.io`, `quay.io`, `gcr.io`,
  `registry.k8s.io`, `mcr.microsoft.com` and `public.ecr.aws`.
- A `registry` block adds a private registry and its pull credential.
  It can also name an allowlisted public host, to give it a credential
  or a `mirror` (a pull-through cache boopd fetches from in its
  place). `docker.io` needs one of the two: one pass over the
  homelab's 174 images ran out of anonymous pulls (INV-0006).
- The fetch step's NetworkPolicy denies private and cluster address
  ranges, so an allowlisted name that resolves to an internal address
  is refused as well.
- Anything else gets the effect `unknown`, reason `registry-denied`.

Amended 2026-12-08, to let a LAN or in-cluster registry be used (and
the end-to-end test's in-cluster registry). Before, every host was
refused at a private address and in config a cluster-local name was an
error, so such a registry could not be used at all. A `registry` block
may now say `private = true`:

- **Only that host.** The block's host, compared by name without its
  port, may resolve to and be dialled at a private or shared address
  (RFC 1918, `fc00::/7`, `100.64.0.0/10`). Every other host is refused
  there exactly as before. Loopback, link-local (the cloud metadata
  address), unspecified and multicast addresses stay refused for every
  name.
- **Names, not addresses.** A private block may name a cluster-local
  host (`registry.boopd.svc:5000`); an IP address stays an error, as
  does a `localhost` name and a cluster-local `allow` entry. The check
  is keyed on the name dialled, and an operator gives a LAN address a
  name in DNS; allowing literals would add a second kind of key for no
  case a name does not cover.
- **A mirror is its own host.** A mirror is dialled at a private
  address only when the mirror's host has a block with
  `private = true`. `private` on `registry "docker.io"` says nothing
  about its mirror.
- **Per fetch, redirects included.** Registries redirect blob pulls to
  storage hosts and token requests to an auth host. A fetch whose
  target (the host, or its mirror) is private uses a transport that
  lets the declared names, and only those, reach private addresses;
  any other fetch uses one that allows no private address at all. The
  check runs on the address each request's host name resolves to, so a
  public registry cannot redirect boopd to a private name, nor a private
  registry to an undeclared private one. The two transports keep
  separate connection pools, so a connection opened for a private
  fetch is never reused by a public one. A registry whose storage or
  auth host is at a private address needs a `private` block for that
  host too.
- **Both fetchers.** The scan worker's resolution and the image Job's
  `fetch` step apply it; the Job is given the private hosts only when
  its target is one.
- **The NetworkPolicy is not widened.** A private registry needs an
  egress rule added to the image Jobs' policy, and to the scan worker's
  when that policy is on.

### Matching

Image SBOMs are matched like repository SBOMs: a match Job runs
`grype sbom:<file> -o json` and the result is stored per digest and
database version in `image_matches`. A row of the result is:

```text
advisory_id, component purl_base, component version,
severity, fix_state, fixed_versions
```

`MatchWorkflow` re-matches image SBOMs when the database changes, but
only for digests an open update or a waiting dashboard item still
refers to. A digest nobody refers to is matched again when it is next
needed.

### The effect

For one image update, with digests `F` and `T`:

```text
key(m)     = (m.advisory_id, m.component purl_base)

fixes      = { m in V(F) : key(m) not in keys(V(T)) }
introduces = { m in V(T) : key(m) not in keys(V(F)) }
remains    = { m in V(T) : key(m) in keys(V(F)) }
```

- **The component is part of the key.** One CVE can sit in two
  packages of an image, and an update can fix one of them.
- **No narrowing to repository findings.** A repository that uses an
  image has every vulnerability of that image, so `fixes` is the whole
  difference and `fixes-unreported` is never used.
- **Counts, not rows, in the common path.** `update_effects` stores one
  row per image update and severity with a count, and the list of
  matches is read from `image_matches` when a person opens the detail.
  A base-image bump can fix several hundred low-severity issues, and a
  row per issue per repository would be most of the table.

### When the effect is unknown

| Reason | Meaning |
| --- | --- |
| `pending` | a scan or match is still running |
| `registry-denied` | the host is not in the allowlist |
| `unauthorized` | the registry refused the credential, or there is none |
| `not-found` | the tag or digest does not exist |
| `not-an-image` | a Helm chart, devcontainer feature or other artifact under the `docker` datasource |
| `no-reference` | the side has neither a tag nor a digest in the report |
| `rate-limited` | the registry answered `429`; `retry_at` says when it is tried again |
| `too-large` | the image is over `max_image_size` |
| `no-platform` | the image has no manifest for a configured platform |
| `empty` | Syft found no packages (a `scratch` image with one static binary, for example) |
| `failed` | the Job failed; the scan record has the detail |

`empty` matters: reporting "fixes 0, introduces 0" for an image nothing
could be read from would look like a clean answer.

### Surfaces

Image effects appear wherever DESIGN-0009's do, marked as image
effects:

- **Pull requests and dashboard items.** The "Fixes" column shows the
  image counts with an image mark, critical and high first. `remains`
  is shown beside them, because "fixes 12" means something different
  when 143 remain.
- **Pull request detail.** The matches removed and added, grouped by
  component, with the component's version on each side, and the two
  digests.
- **Packages page.** For an image purl: the repositories that use it,
  its vulnerability counts by severity, and the update that would
  change it.
- **On the pull request.** A note through the same generated package
  rule as DESIGN-0009: "this image update removes 3 critical and 12
  high known vulnerabilities from the image; 143 remain". It adds the
  generic `security` label and no severity label (OQ9).

### Image effects and policy tiers

DESIGN-0010 gives an update the tier of the worst finding it fixes.
Image effects do not set a tier, and there is no setting to make them.

[INV-0006](../investigation/0006-image-update-effects-digests-in-renovates-report-and-image.md) measured it on 99 of the homelab's image updates:

| Tier | Counting every fix | Counting known-exploited only |
| --- | --- | --- |
| `kev` | 41 | 41 |
| `critical` | 34 | 0 |
| `high` | 12 | 0 |
| `medium` | 5 | 0 |
| `routine` | 7 | 58 |

- Counted like package fixes, 88% of image updates are in the top
  three tiers and would take every slot.
- Known-exploited alone still takes four in ten, and 30 of those 41
  are one
  advisory in a compression library that most base images ship.
- 81% of the fixed matches are in OS packages, and over a quarter had no
  fix upstream on the old side.

Neither rule tells a person which image update to take first. A rule
that does needs something this design does not have, such as whether
the image's application uses the vulnerable package. That is a later
design. `drive_tiers_from_images`, which the first version of this
document proposed, is not built.

What is shown instead is the count by severity and by where the
package comes from: "412 fixes, 380 in the base image". `image_matches`
keeps `counts` by severity and by package type (OS package or
application package) for it.

### Budget and failure handling

- **Concurrency.** `max_concurrent` (default 2) image Jobs, counted
  against `scans.max_concurrent` in `CapacityWorkflow`.
- **Registry limits.** A `429` from a registry backs that registry off
  for the time it states. The references waiting on it are `unknown`,
  reason `rate-limited`, with the retry time, and are resolved again
  then. It is not a failure and uses none of the three retries.
  Fetches go through the registry's credential or mirror, and one
  digest is pulled once however many repositories refer to it.
- **A failed Job** is retried with backoff three times, then recorded
  as `failed` and tried again after `tag_ttl`.
- **Nothing here resolves a finding** or changes Renovate's behaviour.
  A missing image effect is `unknown`, and DESIGN-0010's fallback rules
  are unchanged.

### Retention

An image row, its SBOM object and its matches are kept while any
update, dashboard item or dependency refers to the digest, and for
`retention` (default 30 days) after the last one stops.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/updates`, `/pull-requests`, `/dashboard-items` | the `effect` and `fixes` fields gain `subject` (`package` or `image`), `remains` and `unknown_reason` |
| GET | `/pull-requests/{repo_id}/{number}` | the effect detail gains the two digests and the matches by component |
| GET | `/images/{digest}` | state, platform, size, component count, counts by severity, the purls that resolve to it; operators and owners of a repository that refers to it |
| GET | `/images/{digest}/sbom` | redirects to a short-lived object URL |

### boopd.hcl

```hcl
security {
  images {
    enabled        = true
    platforms      = ["linux/amd64"]
    max_image_size = "4Gi"
    max_concurrent = 2
    tag_ttl        = "24h"
    retention      = "720h"

    allow = [
      "docker.io", "ghcr.io", "quay.io", "gcr.io",
      "registry.k8s.io", "mcr.microsoft.com", "public.ecr.aws",
    ]

    registry "registry.example.internal" {
      credentials_secret_ref {
        name = "boopd-image-pull"
        key  = "registry.example.internal"
      }
    }

    # A public host: a credential, a mirror, or both.
    registry "docker.io" {
      mirror = "registry.example.internal/dockerhub"
      credentials_secret_ref {
        name = "boopd-image-pull"
        key  = "docker.io"
      }
    }

    # A registry at a private address (amended 2026-12-08).
    registry "harbor.lan" {
      private = true
    }
  }
}
```

`boopd config validate` warns when `docker.io` is allowed and has
neither a credential nor a mirror.

`boopd config validate` rejects a `registry` host that is an IP address
or a cluster-local name, and a platform that is not `os/arch`. A block
with `private = true` may name a cluster-local host (amended
2026-12-08).

### Workflow types

`ImageScanWorkflow` (ID `image/<digest>`); activities `ResolveImages`,
`RunImageScan`, `RecordImage`, `MatchImages`. `EffectWorkflow` gains
the image branch. All on the `boopd-scan` queue.

### Chart

- The fetch step's NetworkPolicy: egress on 443 to public addresses,
  DNS, nothing else. A registry declared private needs a rule added
  (amended 2026-12-08).
- The pull Secrets named in `registry` blocks, mounted in the fetch
  container only.
- An ephemeral-storage limit on the image Job from `max_image_size`.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

```mermaid
erDiagram
  image_refs }o--|| images : "resolves to"
  images ||--o{ image_matches : "matched per db_version"
  branch_updates }o--o{ image_refs : "repository and reference, each side"
  update_effects }o--|| branch_updates : describes
```

- **`branch_updates`** gains `value_from`, `value_to`, `digest_from`
  and `digest_to`. `purl_from` and `purl_to` are unchanged; they join
  package findings by version and are not used to name an image.
- **`image_refs`**: `repository`, `reference` (a tag or a digest) and
  `platform` are the key. `index_digest`, `digest`, `resolved_at`,
  `unknown_reason`, `retry_at`.
- **`images`**: `digest` is the key. `repository` (the first registry
  path it was seen under), `platform`, `size_bytes`, `state`,
  `sbom_key`, `sha256`, `component_count`, `distro`, `scanned_at`,
  `last_referred_at`.
- **`image_matches`**: keyed `(digest, db_version)`. `matches`
  (`jsonb`, the rows above), `counts` (by severity), `matched_at`.
- **`update_effects`** gains `subject`, `count`, `remains` and
  `unknown_reason`. A package effect keeps one row per advisory; an
  image effect has one row per severity.

Events, all from the scan worker: `image.resolved`, `image.scanned`,
`image.matched`. `effects.computed` (DESIGN-0009) carries image effects
as it carries package effects. Idempotency keys are
`image:<digest>:scanned` and `image:<digest>:<db_version>:matched`.

`boopd_scan` gets INSERT, UPDATE and DELETE on the three new tables;
`boopd_worker` and `boopd_ro` get SELECT. `advisories` is updated from
image matches as from any other match.

Images are fleet-wide rows with no owner. The API shows an image only
to a caller who can see a repository that refers to it.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Set arithmetic**: table tests for the keyed difference, including
  one CVE in two components, a component removed, and a component
  whose version changed without fixing anything.
- **Resolution**: a fake registry in-process (go-containerregistry's
  `registry` package) for tags, digests, a multi-platform index, a
  missing tag, a `401` and a `429`.
- **Allowlist**: a purl for a host outside the list, an IP address, and
  an allowlisted name that resolves to a private address.
- **Job spec**: golden YAML proving the Syft container has no
  credential and no network, and that only `fetch` mounts the pull
  Secret.
- **Hostile image**: a layer that expands past the storage limit ends
  as `failed` and leaves the node healthy.
- **End to end**: the e2e harness with an in-cluster registry holding
  two small fixture images, one with a known-vulnerable package and one
  with it fixed. A fixture repository's Dockerfile update between them
  must show one fix, with one pull per digest across two repositories.
- **Database update**: a newer database changes an image effect with no
  new pull.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. DESIGN-0009 step 1 is live for packages.
2. Resolution only: `image_refs` fills, nothing is pulled. This shows
   how many distinct digests the homelab's updates refer to and how
   large they are.
3. Image Jobs and matching. Effects appear in boopd's UI only.
4. Two weeks of review: for each image update, does the difference
   agree with a hand run of Grype on both images?
5. The on-PR note.

`security.images.enabled = false` returns every image effect to
`unknown`. Nothing else depends on these tables.
<!--docz:rollout:end-->

<!--docz:open-questions:start-->
## Open Questions

None open. The answered questions are listed under
[Resolved Questions](#resolved-questions).

## Resolved Questions

Answered 2026-11-30. OQ3, OQ6 and OQ8 were amended on 2026-12-02 from
INV-0006, and OQ7 on 2026-12-08 for registries at private addresses.
The body above is written to these decisions.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| OQ | Question | Decision |
| - | - | - |
| 1 | Where does an image SBOM come from? | **a**: generate both with Syft, so the two sides are catalogued the same way |
| 2 | How does Syft get the image? | **a**: a fetch container pulls it to an OCI layout and Syft reads that with no network and no credential |
| 3 | Which images are scanned? | **a**: only the `from` and `to` of a proposed update, waiting ones included. Amended: both come from `branch_updates`, which has a row for a branch held for approval; `dashboard_items` has no versions and is not read |
| 4 | Which platforms? | **a**: `linux/amd64` only, configurable |
| 5 | Do image vulnerabilities become rows of `findings`? | **a**: no. They are kept per digest and joined on read, and DESIGN-0006's rule that a finding is about a repository stands |
| 6 | Do image effects set a DESIGN-0010 tier? | **a**, amended: no, and no setting. INV-0006 found 88% of image updates in the top three tiers and 41% in `kev` alone, so `drive_tiers_from_images` is not built |
| 7 | Which registries may boopd fetch from? | **a**, amended: an allowlist of hosts with the common public registries as the default, plus configured private ones, and private address ranges denied in the NetworkPolicy. A `registry` block with `private = true` lets that host name alone, and a fetch from it alone, reach a private address; IP addresses stay refused (§ Which hosts boopd will fetch from) |
| 8 | How does boopd learn a tag's digest? | **a**: resolve it with a `HEAD` request, again after `tag_ttl`, and take Renovate's digest from the report when it has one. Confirmed by INV-0006, with two changes: the tag comes from `currentValue` and `newValue`, not from the purl, and the platform manifest is always fetched because a reported digest is an index |
| 9 | What is written to the pull request for an image effect? | **a**: a body note with counts and the generic `security` label, with no severity label |
| 10 | How are private registries authenticated? | **a**: boopd's own read-only pull Secret per registry, named in `boopd.hcl` and mounted by the fetch container only |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0009](0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (update effects; OQ8 and § Limits)
- [DESIGN-0007](0007-scanner-workflows-syft-grype-and-trivy-as-runners.md) (scan and match Jobs, runner isolation)
- [DESIGN-0006](0006-findings-and-sbom-model-purl-identity-storage-and-events.md) (SBOM storage, advisories)
- [DESIGN-0010](0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) (tiers)
- [INV-0006](../investigation/0006-image-update-effects-digests-in-renovates-report-and-image.md) (the spike for OQ6 and OQ8, concluded 2026-12-02)
- [DESIGN-0004](0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md) § Package identity and the security join (the `docker` and `oci` purl mapping)
- [`internal/purl/purl.go`](../../internal/purl/purl.go) (`docker`, `splitRegistry`)
<!-- markdownlint-restore -->
- [Syft: supported sources](https://oss.anchore.com/docs/guides/sbom/scan-targets/)
  (`oci-dir`, `registry`)
- [Grype scan targets](https://oss.anchore.com/docs/guides/vulnerability/scan-targets/)
  (SBOM input)
- [OCI distribution specification](https://github.com/opencontainers/distribution-spec/blob/main/spec.md)
  (manifests, the referrers API)
- [BuildKit SBOM attestations](https://docs.docker.com/build/metadata/attestations/sbom/)
- [Docker Hub pull usage and limits](https://docs.docker.com/docker-hub/usage/pulls/)
- [go-containerregistry](https://github.com/google/go-containerregistry)
  (`remote`, `layout`, `registry`)
<!--docz:references:end-->
