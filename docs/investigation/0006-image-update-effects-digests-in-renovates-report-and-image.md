---
id: INV-0006
title: "Image update effects: digests in Renovate's report, and image fixes in policy tiers"
status: Open
author: Donald Gifford
created: 2026-11-30
---

<!-- markdownlint-disable-file MD025 MD041 -->

# INV-0006: Image update effects: digests in Renovate's report, and image fixes in policy tiers

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Question](#question)
- [Hypothesis](#hypothesis)
- [Context](#context)
- [Approach](#approach)
  - [Part 1: digests](#part-1-digests)
  - [Part 2: tiers](#part-2-tiers)
- [Environment](#environment)
- [Findings](#findings)
  - [Observation 1: the report has newDigest, and boopd drops it](#observation-1-the-report-has-newdigest-and-boopd-drops-it)
  - [Observation 2](#observation-2)
  - [Observation 3](#observation-3)
- [Conclusion](#conclusion)
- [Recommendation](#recommendation)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:question:start-->
## Question

**Not run yet.** Opened on 2026-11-30 from DESIGN-0012. Its IMPL waits
on the two answers below. Observation 1 is already recorded, from
fixtures in this repository.

1. **Digests.** For an update of the `docker` datasource, what does the
   pinned Renovate's report say about the digest on each side, and is
   it enough for boopd to name the `from` and `to` image without asking
   the registry? (DESIGN-0012 OQ8.)
2. **Tiers.** If image fixes set a DESIGN-0010 tier the way package
   fixes do, how many of the homelab's image updates would land in
   `kev`, `critical` or `high`, and would a person have released them
   in that order? (DESIGN-0012 OQ6.)
<!--docz:question:end-->

<!--docz:hypothesis:start-->
## Hypothesis

1. **Digests.** The report carries `newDigest` whenever Renovate
   resolved one, and `currentDigest` only when the repository already
   pins a digest. It is not enough alone: an update of a tag that is
   not pinned has no digest on either side, so boopd still resolves
   tags with a `HEAD` request. When a digest is present, it is the
   digest of the image index, not of one platform's manifest.
2. **Tiers.** Most base-image updates fix at least one critical or
   high vulnerability in an OS package, so counting them like package
   fixes would put nearly every image update in the top tiers. Counting
   only known-exploited advisories would release few of them.
<!--docz:hypothesis:end-->

<!--docz:context:start-->
## Context

**Triggered by:** DESIGN-0012 OQ8 and OQ6, both answered **a** on
2026-11-30 with work left to do before an IMPL.

- OQ8 chose "resolve with a `HEAD` request, and take Renovate's digest
  from the report when it has one". Whether the report has one, and
  for which update types, was assumed.
- OQ6 chose "image effects do not set a tier by default; a per-policy
  setting, turned on after a review". The review was placed in the
  rollout, after the feature exists. Its main number can be had now,
  by hand, and it decides whether `drive_tiers_from_images` is worth
  building in the first IMPL at all.

The answers change DESIGN-0012's data model (`image_refs` and what
`ResolveImages` reads) and its scope, so they come before the IMPL.
<!--docz:context:end-->

<!--docz:approach:start-->
## Approach

### Part 1: digests

1. Make a scratch repository with one file per case:

   | Case | Example line |
   | --- | --- |
   | tag, not pinned, newer tag exists | `FROM golang:1.27.2` |
   | tag and digest pinned, newer tag exists | `FROM golang:1.27.2@sha256:…` |
   | tag and digest pinned, same tag rebuilt | `FROM debian:12-slim@sha256:…` (an old digest) |
   | digest only | `FROM gcr.io/distroless/static-debian12@sha256:…` |
   | tag, not pinned, with `pinDigests` on | `FROM alpine:3.22` |
   | a non-Dockerfile manager | an `image:` in a Compose file and in a Kubernetes manifest |
   | a private registry | one image on the homelab's registry |

2. Run the Renovate image pinned in `examples/boopd.hcl` against it
   with `RENOVATE_REPORT_TYPE=logging` and `dryRun=full`, as
   `internal/renovate/testdata/README.md` records for the existing
   fixtures.
3. For every upgrade of the `docker` datasource, record `updateType`,
   `currentValue`, `newValue`, `currentVersion`, `newVersion`,
   `currentDigest` and `newDigest`.
4. For each digest found, ask the registry what it names (an image
   index or a platform manifest) with `crane manifest`.
5. Run the same repository through boopd's parser and record the
   `purl_from` and `purl_to` it stores today.
6. Repeat step 2 for a dashboard item that has no branch yet (an
   update held by `dependencyDashboardApproval`), since DESIGN-0012
   computes effects for waiting updates too.

### Part 2: tiers

1. From the homelab's store, list the distinct `docker` updates in
   `branch_updates` and `dashboard_items`, with the repositories that
   have each.
2. For each, resolve both sides to a digest for `linux/amd64` and
   record the compressed size.
3. Run `syft registry:<image>@<digest> -o cyclonedx-json` and
   `grype sbom:<file> -o json` on both sides, with one Grype database
   for the whole pass.
4. Compute `fixes`, `introduces` and `remains` with DESIGN-0012's
   keyed difference, and the tier each update would get under
   DESIGN-0010's table.
5. Tabulate, per update: tier as a package fix would be counted; tier
   counting known-exploited only; counts by severity; how many of the
   fixed vulnerabilities have `fix_state` other than `fixed` on the
   `from` side.
6. Go through the list by hand and mark, for each update, whether it
   should have been released ahead of a routine update, and why.
7. Record how many images had no usable SBOM (`empty`) and how many
   were over 4 GiB.
<!--docz:approach:end-->

<!--docz:environment:start-->
## Environment

| Component | Version / Value |
| --------- | --------------- |
| Renovate | the image pinned in `examples/boopd.hcl` (`renovate:44-full`); Observation 1 is from 44.179.2 |
| Syft, Grype | the versions DESIGN-0007's runners would pin; recorded when run |
| Grype database | one build for the whole of Part 2; its timestamp recorded |
| Platform | `linux/amd64` |
| Data | the homelab's boopd store, read through `boopd_ro` |
<!--docz:environment:end-->

<!--docz:findings:start-->
## Findings

### Observation 1: the report has `newDigest`, and boopd drops it

From `internal/renovate/testdata/renovate-44-live.log`, a real run of
Renovate 44.179.2 recorded on 2026-10-23. Its report has two upgrades
of the `docker` datasource, both of type `pinDigest`:

| `depName` | `currentValue` | `newValue` | `newDigest` |
| --- | --- | --- | --- |
| `docker/dockerfile` | `1.7` | `1.7` | `sha256:a57df69d…` |
| `gcr.io/distroless/static-debian12` | `nonroot` | `nonroot` | `sha256:afa5c872…` |

- **`newDigest` is in the report** for these upgrades.
- **boopd does not read it.** `reportUpgrade` in
  `internal/renovate/report.go` decodes the versions and values only.
- **The two sides get the same purl today.** With `currentValue` and
  `newValue` equal, `purl_from` and `purl_to` are the same string, so a
  rebuilt tag looks like no change. DESIGN-0012 cannot tell the sides
  apart from what is stored now.

Not shown by this fixture: an upgrade to a newer tag, a repository that
already pins a digest (`currentDigest`), a waiting dashboard item, and
what kind of manifest the digest names. Part 1 covers those.

### Observation 2

Pending Part 1.

### Observation 3

Pending Part 2.
<!--docz:findings:end-->

<!--docz:conclusion:start-->
## Conclusion

**Answer:** Inconclusive. The spike has not been run. Observation 1
already shows that boopd must read `newDigest` and `currentDigest` from
the report for digest updates, whatever the rest finds.
<!--docz:conclusion:end-->

<!--docz:recommendation:start-->
## Recommendation

To be written from the findings. What it has to settle:

- Whether `branch_updates` gains `digest_from` and `digest_to`, and
  whether `internal/purl` should emit a `pkg:oci` purl when a digest is
  known.
- Whether `ResolveImages` can skip the registry when the report gives
  both digests.
- Whether DESIGN-0012's first IMPL includes `drive_tiers_from_images`,
  and with which rule: every fix, known-exploited only, or none.

DESIGN-0012 is amended with the answers before its IMPL is created.
<!--docz:recommendation:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0012](../design/0012-image-update-effects-sboms-of-both-images-decide-what-an-update.md) (OQ6, OQ8; § From purl to digest; § Image effects and policy tiers)
- [DESIGN-0010](../design/0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) (§ Tiers)
- [DESIGN-0009](../design/0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (§ Waiting updates)
- [`internal/renovate/report.go`](../../internal/renovate/report.go) (`reportUpgrade`)
- [`internal/renovate/testdata/README.md`](../../internal/renovate/testdata/README.md) (how the Renovate 44 fixtures were recorded)
- [`internal/purl/purl.go`](../../internal/purl/purl.go) (`docker`)
- [Renovate: Docker digest pinning](https://docs.renovatebot.com/docker/#digest-pinning)
<!-- markdownlint-restore -->
<!--docz:references:end-->
