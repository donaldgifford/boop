---
id: INV-0006
title: "Image update effects: digests in Renovate's report, and image fixes in policy tiers"
status: Concluded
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
  - [Observation 2: digests are in the report only where the repository pins them](#observation-2-digests-are-in-the-report-only-where-the-repository-pins-them)
  - [Observation 3: nearly every image update lands in a top tier](#observation-3-nearly-every-image-update-lands-in-a-top-tier)
- [Conclusion](#conclusion)
- [Recommendation](#recommendation)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:question:start-->
## Question

**Both parts were run on 2026-12-02.** Part 2 covers 81 of 101 image
updates; 19 were stopped by Docker Hub's pull limit. Opened on
2026-11-30 from DESIGN-0012. IMPL-0007 Phase 14 waits on Part 1 and
its task 14.10 on Part 2.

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
| Renovate | Part 1: 44.149.2, the image pinned in `charts/boopd/values.yaml` (`renovate:44-full@sha256:fc07a287…`); Observation 1 is from 44.179.2 |
| Scratch repository | `donaldgifford/boop-fixture-image-digests` (private), commit of 2026-12-02 |
| Registry client | `crane` 0.20.6 |
| Syft, Grype | 1.54.1 and 0.117.0, run on a workstation with `registry:<image>@<digest>` |
| Grype database | schema v6.1.10, built 2026-12-02T06:27:14Z, one build for the whole of Part 2 |
| Platform | `linux/amd64` |
| Data | the homelab's boopd store, read through `boopd_ro` on 2026-12-02: `branch_updates` where `datasource = 'docker'` |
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

### Observation 2: digests are in the report only where the repository pins them

Part 1, run on 2026-12-02 with Renovate 44.149.2 in `dryRun: full`. The
log is kept as `internal/renovate/testdata/renovate-44-image-digests.log`.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Case | `updateType` | `currentValue` → `newValue` | `currentVersion` → `newVersion` | `currentDigest` | `newDigest` |
| --- | --- | --- | --- | --- | --- |
| tag, not pinned (`golang:1.27.2`) | `patch` | `1.27.2` → `1.27.4` | `1.27.2` → `1.27.4` | absent | absent |
| tag and digest, newer tag (`golang:1.27.2@…`) | `patch` | `1.27.2` → `1.27.4` | `1.27.2` → `1.27.4` | `820153096fda…` | `6c84d962396d…` |
| tag and digest, same tag rebuilt (`debian:12-slim@…`) | `digest` | `12-slim` → `12-slim` | `12` → absent | `56ff6d36d4eb…` | `e67eeead736f…` |
| the same line, next major | `major` | `12-slim` → `13-slim` | `12` → `13` | `56ff6d36d4eb…` | `8aa5a7bf5a19…` |
| digest only (`static-debian12@…`) | `digest` | absent → absent | absent → absent | `afa5c872c891…` | `d75cdd72874d…` |
| tag with `pinDigests` on (`alpine:3.22`) | `pinDigest` | `3.22` → `3.22` | `3.22` → absent | absent | `49340b346798…` |
| the same line, newer tag | `minor` | `3.22` → `3.24` | `3.22` → `3.24` | absent | `f59abe656b69…` |
| Compose (`nginx:1.30.0`) | `minor` | `1.30.0` → `1.31.10` | `1.30.0` → `1.31.10` | absent | absent |
| Kubernetes manifest (`redis:8.10.0`) | `minor` | `8.10.0` → `8.12.0` | `8.10.0` → `8.12.0` | absent | absent |
<!-- markdownlint-restore -->

- **`currentDigest` is what the file says.** It is present exactly when
  the line pins a digest.
- **`newDigest` is present when the result will be pinned:** the line
  already pins a digest, or `pinDigests` applies. An update of a plain
  tag has no digest on either side: three of the nine upgrades here,
  and the manager made no difference.
- **Every digest names an image index.** All nine distinct digests are
  `application/vnd.oci.image.index.v1+json` with 5 to 16 entries. None
  is a platform manifest, so one more request per side is always needed
  to reach `linux/amd64`.
- **The digests match the registry.** Each `newDigest` equals what
  `crane digest <image>:<newValue>` returned the same day, and each
  `currentDigest` is the one in the file.
- **A waiting update has the same fields.** The run repeated with
  `dependencyDashboardApproval` on gave the same nine upgrades with the
  same digests, each branch with result `needs-approval`.
- **The digest-only line is followed as `latest`.** Renovate proposed
  the digest of `static-debian12:latest`, though the pinned digest was
  the `nonroot` tag's. With no tag in the file, neither side has a
  value or a version.

What boopd's parser stores for these today:

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Case | `purl_from` | `purl_to` |
| --- | --- | --- |
| `debian:12-slim`, rebuilt | `pkg:docker/library/debian@12` | `pkg:docker/library/debian@12-slim` |
| `debian:12-slim` → `13-slim` | `pkg:docker/library/debian@12` | `pkg:docker/library/debian@13` |
| `alpine:3.22`, `pinDigest` | `pkg:docker/library/alpine@3.22` | `pkg:docker/library/alpine@3.22` |
| digest only | `pkg:docker/distroless/static-debian12?repository_url=gcr.io` | the same |
| the rest | `…@<currentVersion>` | `…@<newVersion>` |
<!-- markdownlint-restore -->

- **The stored version is not always a tag that can be pulled.**
  `tuples()` prefers `currentVersion` to `currentValue`, and Renovate's
  version drops the variant: `12-slim` becomes `12`. `debian:12` is a
  different and much larger image than `debian:12-slim`. Resolving the
  stored purl by tag would compare the wrong images. This was not in
  the hypothesis.
- **Two of the nine have equal purls on both sides**, as Observation 1
  found for `pinDigest`; a digest-only update is the second kind.

Not run: the private-registry case. The homelab registry's address and
a pull credential were not at hand.

### Observation 3: nearly every image update lands in a top tier

Part 2, run on 2026-12-02.

**What the store holds.** 378 rows of the `docker` datasource in 28
repositories, 183 distinct updates:

| Updates | What they are | Scanned |
| --- | --- | --- |
| 101 | a tag changed, on a public registry | yes |
| 53 | `pinDigest`: the same image on both sides | no, nothing changes |
| 22 | Helm charts and devcontainer features in an OCI registry | no, not images |
| 4 | `digest`: the old digest is in the repository file only | no |
| 3 | a private registry or package | no |

- **`dashboard_items` could not be used.** Its `deps` column holds
  names only, with no versions. Every waiting update that was scanned
  came from `branch_updates`.
- **Charts come through the `docker` datasource.** 22 of 183 updates
  are OCI Helm charts (`…/charts/…`, `…-helm/…`) or devcontainer
  features. DESIGN-0012 has no rule for them.

**What could be scanned.** 174 images for the 101 updates:

| Outcome | Images |
| --- | --- |
| SBOM and match | 147 |
| Docker Hub `TOOMANYREQUESTS` (anonymous pull limit) | 25 |
| tag unknown (`rancher/k3s:v1.36.5`; the real tag is `v1.36.5-k3s1`) | 1 |
| Syft failed (`node:24.23.0`) | 1 |

- **Sizes are small.** Compressed `linux/amd64` size: median 75 MiB,
  90th percentile 322 MiB, largest 544 MiB, 18.9 GiB for all 147. None
  is near 4 GiB.
- **Two images gave an empty SBOM** (`jdxcode/mise`, both sides).
- **The anonymous pull limit was reached partway through one pass** of
  about 100 Docker Hub images from one address.
- **The stored version is not the tag, again.** `golang:1.26.10` was
  scanned where a repository uses `1.26.10-bookworm` or an Alpine
  variant, and `rancher/k3s` could not be resolved at all. The tiers
  below are for the default variant of each image.

**Tiers.** 81 updates had both sides matched; one more was `empty` and
19 were `unknown`.

| Tier | Counting every fix (DESIGN-0010's table) | Counting known-exploited only |
| --- | --- | --- |
| `kev` | 40 | 40 |
| `critical` | 23 | 0 |
| `high` | 9 | 0 |
| `medium` | 4 | 0 |
| `low` | 0 | 0 |
| `routine` | 5 | 41 |

- **72 of 81 (89%) are `kev`, `critical` or `high`.** Counting image
  fixes like package fixes ranks almost nothing.
- **Known-exploited alone still takes half.** 40 of 81. The hypothesis
  said few.
- **One advisory is most of the `kev` tier.** CVE-2026-111497 in
  brotli is fixed by 29 of the 40, as a Debian, Alpine or RPM package,
  a Go module or inside the `node` binary. CVE-2023-4911 in glibc is
  fixed by 11, the Harbor images among them. In 33 of the 40 a
  known-exploited fix is in an OS package, and in 30 only there, not
  in the application the image is for.
- **The fixes are mostly the base image.** 20,554 fixed matches across
  the 81 updates, 15,637 of them (76%) in `deb`, `apk` or `rpm`
  packages. One `localstack` update alone fixes 4,009.
- **A quarter of the fixes had no fix upstream on the old side.** 5,249
  of 20,554 have a `fix_state` other than `fixed` in the `from` image.
  They vanish because the package was removed or the distribution
  changed, not because a patch was applied.
- **`introduces_demote` rarely fires.** 2 of 81 updates introduce a
  finding at or above the tier they fix.
- **By update type the tiers do not separate either.** Of 10 patch
  updates, 2 are `kev`, 1 `critical` and 4 `high`.

Not done: step 6, the hand review of whether each update should have
gone ahead of a routine one. With 72 of 81 in the top three tiers there
is no order to compare a person's against.
<!--docz:findings:end-->

<!--docz:conclusion:start-->
## Conclusion

**Answer:** No, on both: the report is not enough to name the images
without the registry, and image fixes should not set a tier the way
package fixes do.

1. **Digests.** The hypothesis held. The report is enough to name both
   images only when the repository pins digests. For a plain tag
   update it has no digest, so boopd resolves both tags itself. When a
   digest is given it is always an image index. One thing the
   hypothesis missed: boopd must resolve from the tag as written
   (`currentValue`, `newValue`), which it does not store today.
2. **Tiers.** The first half of the hypothesis held and the second
   did not. 89% of image updates would be `kev`, `critical` or `high`.
   Counting known-exploited advisories only still puts 49% in `kev`,
   29 of those 40 from one advisory in a compression library. Neither
   rule tells a person which image update to take first. 19 of 101
   updates are missing from the numbers; they are well-known images
   (`postgres`, `redis`, `python`, `node`) and are unlikely to move the
   result.
<!--docz:conclusion:end-->

<!--docz:recommendation:start-->
## Recommendation

From Part 1, for DESIGN-0012 and IMPL-0007 Phase 14:

- **Read four more fields from the report:** `currentValue`,
  `newValue`, `currentDigest` and `newDigest`, kept beside the versions
  on `branch_updates` and `dashboard_items` (`value_from`, `value_to`,
  `digest_from`, `digest_to`).
- **Leave `purl_from` and `purl_to` as they are.** They join to
  package findings by version. The image is named by repository plus
  digest in `image_refs`, not by a new purl form on the update row.
- **`ResolveImages` works per side:** take the report's digest when it
  has one, else resolve `<image>:<value>` with a `HEAD` request; a
  side with neither a digest nor a value is `unknown`. Then one
  manifest request per side to pick the platform, always.
- **Skipping the registry is not possible.** Even with both digests
  from the report, the platform manifest still has to be fetched.
- **Use the committed log as the parser's golden fixture.**

From Part 2:

- **Leave `drive_tiers_from_images` out of IMPL-0007.** Drop task
  14.10. Image effects are shown and counted and do not set a tier,
  which is what DESIGN-0012 OQ6 chose as the default. A rule that
  ranks image updates needs something neither tested rule has, such as
  whether the vulnerable package is one the image's application uses.
  That is a later design.
- **Give `unknown` a reason for things that are not images:** an OCI
  Helm chart or devcontainer feature under the `docker` datasource is
  `not-an-image` and is never pulled.
- **Registry credentials and a pull budget are required from the
  start.** One pass over this small estate ran out of anonymous Docker
  Hub pulls. `ResolveImages` and the fetch step need an authenticated
  pull Secret per registry or a pull-through cache, and a `429` has to
  end as `unknown: rate-limited` with a retry time, not as a failure.
- **Store the tag as written** (Part 1's `value_from` and `value_to`)
  before any of this is built. Without it the wrong variant is
  scanned.
- **Carry versions on waiting dashboard items**, or accept that image
  effects cover only updates that have a branch.
- **Summarise by package type in the UI.** "412 fixes, 380 in the base
  image" says more than a tier.

DESIGN-0012 and IMPL-0007 Phase 14 were amended with these on
2026-12-02. Waiting updates turned out to need nothing new: a branch
held for approval has a `branch_updates` row (Observation 2), so
`dashboard_items` is not read. The 19 updates stopped by the pull limit can be run
again with a Docker Hub login to complete the table.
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
