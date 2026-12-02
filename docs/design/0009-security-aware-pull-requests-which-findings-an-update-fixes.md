---
id: DESIGN-0009
title: "Security-aware pull requests: which findings an update fixes"
status: Approved
author: Donald Gifford
created: 2026-11-29
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0009: Security-aware pull requests: which findings an update fixes

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [What boopd has](#what-boopd-has)
  - [Why the scanner does the comparing](#why-the-scanner-does-the-comparing)
  - [What Renovate already says](#what-renovate-already-says)
- [Detailed Design](#detailed-design)
  - [The effect of an update](#the-effect-of-an-update)
  - [Computing V](#computing-v)
  - [Waiting updates](#waiting-updates)
  - [Buckets for a finding](#buckets-for-a-finding)
  - [Surfaces in boopd](#surfaces-in-boopd)
  - [Surfaces on GitHub](#surfaces-on-github)
  - [What is disclosed](#what-is-disclosed)
  - [Limits](#limits)
- [API / Interface Changes](#api--interface-changes)
  - [Endpoints](#endpoints)
  - [boopd.hcl](#boopdhcl)
  - [Workflow types](#workflow-types)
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

A repository owner looking at twelve open Renovate pull requests cannot
tell which of them matter. boopd can: it knows the version each update
moves from and to, and with DESIGN-0006 it knows the open findings in
the repository. This design joins the two and shows the answer where
people look.

For every proposed update, open or still waiting in the Dependency
Dashboard, boopd records which findings it **fixes** and which it would
**introduce**. For every open finding it records whether an open pull
request fixes it, a waiting update would, a fix exists that Renovate
has not proposed, or no fix exists. The result is shown in boopd's UI
and API, and on the pull request itself as labels and a note.

This design only reports. Acting on the answer is DESIGN-0010.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- "This PR fixes 2 critical and 1 high" on every Renovate pull request
  where it is true, in boopd and on GitHub.
- "This update would introduce a known vulnerability" as a warning.
- Every open package finding placed in one of four buckets: fixed by
  an open PR, fixed by a waiting update, fix available but not
  proposed, no fix available.
- No version-range logic in boopd. The scanner compares versions.
- No extra GitHub write requests for the on-PR annotation in the common
  path.
- The answer is explainable: which finding, which source, which
  version, when it was computed and against which database.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Changing which pull requests Renovate creates, or their order
  (DESIGN-0010).
- Judging whether an update is safe to merge (DESIGN-0011).
- Findings that are not about a package: misconfiguration, secrets,
  licences. A dependency update does not fix them.
- Proving a vulnerability is reachable or exploitable in this
  repository.
- Container image contents. An update to a `FROM` line changes many
  packages at once; see [Limits](#limits).
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### What boopd has

- `branch_updates`: per proposed update, `purl_from`, `purl_to`,
  `from_version`, `to_version`, the branch and, once it exists, the PR
  number. Replaced on every run from Renovate's report.
- `dashboard_items`: updates waiting in the Dependency Dashboard, with
  their section (Pending Approval, Rate-Limited, Awaiting Schedule) and
  the dependencies each covers.
- `findings` and `components` (DESIGN-0006), keyed by `purl_base` and
  `version`.

### Why the scanner does the comparing

DESIGN-0004 sketched the join as "from in range, to at or above fixed".
DESIGN-0006 explains why boopd does not store ranges. The join here
asks a simpler question twice: is `purl_from` vulnerable, and is
`purl_to`? The difference between the two answers is what the update
changes. Grype answers that question for a file of purls in one run,
with no repository and no SBOM.

This also finds what a range comparison of one advisory would miss: a
`to` version that fixes one issue and has another.

### What Renovate already says

Renovate's own vulnerability PRs (`vulnerabilityAlerts`,
`osvVulnerabilityAlerts`) carry a `[SECURITY]` suffix and advisory
notes. They cover the updates Renovate raised because of an alert. They
say nothing about an ordinary update that happens to cross a fixed
version, which is the common case this design covers.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### The effect of an update

For one row of `branch_updates` with both purls set:

```text
V(from) = advisories matched for purl_from
V(to)   = advisories matched for purl_to

fixes      = V(from) - V(to)
introduces = V(to)   - V(from)
remains    = V(from) ∩ V(to)
```

`fixes` is then narrowed to what is real for this repository: an
advisory counts only if the repository has an open finding for that
`purl_base` at `from_version`, from any source. An advisory in
`V(from)` with no such finding is recorded as `fixes-unreported` and
shown separately. It usually means the matcher that produced `V` knows
something the repository's own scan did not, and it is worth seeing.

### Computing V

`EffectWorkflow` runs after any event that can change the answer: a
`run.finished` that changed `branch_updates`, a `findings.synced`, or a
new vulnerability database (`MatchWorkflow` signals it).

1. Collect the distinct `purl_from` and `purl_to` values that have no
   cached result for the current database version.
2. Write them, one per line, to an object and start a match Job
   (DESIGN-0007) that runs `grype purl:<file> -o json`.
3. Store each purl's advisory list in `purl_matches`, keyed
   `(purl, db_version)`.
4. Recompute `update_effects` for the affected repositories and append
   one `effects.computed` event per repository.

The cache is fleet-wide. The same bump proposed in fifty repositories
is matched once. A database update invalidates by key, and old rows are
dropped by retention.

### Waiting updates

A Dependency Dashboard item has no pull request yet. Renovate's report
lists a held branch's upgrades with their target versions all the
same, with result `needs-approval` (INV-0006, Observation 2). Where
the report has it, the effect is computed the same way
and attached to the dashboard item by branch name. Where it does not (an item boopd only knows from the
dashboard's text), the effect is `unknown` and the item says so.

### Buckets for a finding

Every open `vulnerability` finding with a purl gets one bucket,
recomputed with the effects:

| Bucket | Meaning |
| --- | --- |
| `fixed-by-open-pr` | an update with an open PR has this advisory in `fixes` |
| `fixed-by-waiting-update` | an update without a PR does (dashboard, rate limit, schedule) |
| `fix-not-proposed` | the finding has `fixed_versions`, and no update covers it |
| `no-fix` | the source reports no fixed version |

`fix-not-proposed` is the bucket to investigate. Its usual causes are a
transitive dependency Renovate does not update directly, a package rule
that disables or pins the dependency, a manager Renovate does not run
in this repository, or a fix that exists only in a major version the
repository's rules hold back. The UI shows the dependency's
`components.scope` and any Renovate skip reason from the report beside
it.

### Surfaces in boopd

- **Pull requests list**: a "Fixes" column with counts by severity, and
  an "Introduces" warning. Filters: `fixes_severity`, `introduces`.
- **Pull request page**: the advisories fixed, each with its sources,
  severity, EPSS, known-exploited flag, and the versions on both sides.
- **Repository page**: a Security tab with the four buckets.
- **Dashboard items**: the same column, so a waiting critical fix is
  visible without opening GitHub.
- **Estate view**: open criticals and highs by bucket; the trend of
  `fix-not-proposed`.
- **Packages page**: per `purl_base`, the repositories affected and the
  update that fixes each.

### Surfaces on GitHub

The pull request is Renovate's. boopd runs Renovate, so it can ask
Renovate to do the writing: the per-run config boopd builds
(`internal/config/jobinput.go`) gains package rules generated from
`update_effects`.

```json
{
  "packageRules": [
    {
      "matchPackageNames": ["golang.org/x/crypto"],
      "matchCurrentVersion": "0.31.0",
      "matchNewValue": "0.35.0",
      "addLabels": ["security", "security:high"],
      "prBodyNotes": [
        "**boop:** this update fixes 1 high finding in this repository: CVE-YYYY-NNNNN."
      ]
    }
  ]
}
```

Renovate applies labels and notes as part of the update it would make
anyway, inside its own request budget. The cost is latency: the effect
is known after the run that first reports the update, so the label
lands on the next run. A new critical finding asks for that run sooner
(the `event` signal with raised priority, as a dashboard tick does).

[INV-0007](../investigation/0007-generated-package-rules-matchers-force-and-annotations-on-the.md) checked this on the pinned Renovate:

- **Name, current version and new value pin one version update.** A
  digest or pin update has the same value on both sides, so its rule
  uses `matchCurrentValue` and `matchUpdateTypes`. `matchFileNames` is
  added only to split one package held at two versions. There is no
  branch-name matcher.
- **The rules go in the run's global config, not in `force`.** Inside
  `force`, `packageRules` replaces the repository's own rules.
- **An existing pull request is updated** on the next run, and only
  the one the rule matches.
- **Dropping the rule removes the labels and the note.** boopd writes
  no clean-up for a finding that is resolved.

The number of generated rules per run is capped (default 100, most
severe first). The run's log and a repository event record a cap that
was hit.

### What is disclosed

A label that says "security:critical" on a public repository tells a
reader which unmerged PR closes a hole. The advisory is already public,
and Renovate's own security PRs do the same, but it is a choice. The
on-PR annotation is a setting per owner with three values: `off`,
`labels` (a single `security` label, no severity, no advisory IDs) and
`full`. The default is `full` for private repositories and `labels` for
public ones.

### Limits

- **No purl, no effect.** A Renovate datasource with no purl type gives
  `unknown`.
- **Docker and OCI images.** A purl for an image tag identifies the
  image, not its packages, and a purl matcher has nothing to compare.
  Effects for image updates are `unknown` in this design (OQ8).
  DESIGN-0012 computes them from an SBOM of each image.
- **Transitive changes.** An update to a direct dependency can change
  transitive versions in the lockfile. `branch_updates` lists only the
  direct change, so fixes that arrive transitively are not counted. The
  precise answer is to scan the PR's head and compare findings with the
  default branch. That costs a scan per PR and is a later phase (OQ5).
- **Grouped updates.** A branch with several upgrades has the union of
  their effects.
- **Staleness.** An effect is only as fresh as the database. Every
  effect carries `db_version`, and the UI shows its age.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/pull-requests` | gains `fixes_severity`, `introduces` and `sort=severity` (DESIGN-0013); rows gain `fixes` and `introduces` counts |
| GET | `/pull-requests/{repo_id}/{number}` | gains the effect detail |
| GET | `/updates` | rows gain `effect` |
| GET | `/dashboard-items` | rows gain `fixes` counts |
| GET | `/findings` | gains `bucket`; rows gain `bucket` and `fixed_by` |
| GET | `/repositories/{id}/security` | the four buckets with counts and the top items |
| GET | `/estate` | gains finding counts by severity and bucket |
| GET | `/estate/series` | gains open findings by bucket over the range (DESIGN-0013) |

### boopd.hcl

```hcl
security {
  effects {
    enabled   = true
    max_rules = 100 # generated package rules per run
  }

  annotate {
    private = "full"   # off | labels | full
    public  = "labels"
    label   = "security"
  }
}
```

### Workflow types

`EffectWorkflow` on the `boopd-scan` queue; activities `CollectPurls`,
`MatchPurls`, `RecordEffects`. `PlanRun` gains the generated rules in
its plan, read from the store.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

- **`purl_matches`**: `purl`, `db_version`, `advisory_ids` (array),
  `matched_at`. Keyed `(purl, db_version)`.
- **`update_effects`**: `repo_id`, `branch`, `package_file`,
  `package_name` (the key of `branch_updates`), `advisory_id`,
  `effect` (`fixes`, `fixes-unreported`, `introduces`, `remains`),
  `severity`, `db_version`, `computed_at`.
- **`findings`** gains `bucket` and `fixed_by_branch`.

Event `effects.computed` replaces a repository's `update_effects` and
its findings' buckets. It is rebuildable: `purl_matches` plus
`branch_updates` plus `findings` reproduce it.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Set arithmetic**: table tests for fixes, introduces, remains and
  `fixes-unreported`, including grouped branches.
- **Buckets**: one fixture repository per bucket, plus a finding that
  moves between buckets as a PR opens, merges and is closed unmerged.
- **Generated rules**: golden JSON; a Renovate dry run in the e2e
  harness proving a generated rule labels exactly the intended update
  and no other.
- **Cap**: more effects than `max_rules` keeps the most severe and
  records the cap.
- **Disclosure setting**: a public fixture gets one label and no
  advisory ID anywhere in the PR.
- **Against Renovate's own answer**: for repositories with Dependabot
  alerts, compare boopd's `fixes` with the PRs Renovate marked
  `[SECURITY]`, and review every difference.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. `purl_matches`, `update_effects` and the API fields. boopd's UI
   shows effects; nothing is written to GitHub.
2. Two weeks of comparing against Renovate's own security PRs and
   against a hand review of the homelab's open PRs.
3. `annotate = "labels"` for one owner.
4. `annotate = "full"` for private repositories.

DESIGN-0010 is not started before step 2 is done: it acts on these
numbers.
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
| 1 | How is the effect computed? | **a**: match both purls and take the difference |
| 2 | How does the annotation reach the PR? | **a**: generated Renovate package rules (labels and body notes) |
| 3 | Which matcher pins a rule to one update? | **a**: package name, current version and new value. Confirmed by INV-0007 on 2026-12-02, with `matchUpdateTypes` added for digest and pin updates, and the rules sent in the global config, not `force` |
| 4 | Default disclosure on public repositories? | **a**: one generic label |
| 5 | When are PR-head scans added? | **a**: later, only for PRs whose effect is `unknown` or whose lockfile changed beyond the direct bump |
| 6 | Is `fixes-unreported` shown? | **a**: yes, separately |
| 7 | Which sources count for "has an open finding"? | **a**: any source |
| 8 | Are image updates in scope? | **a**: `unknown` in this design. Image updates are designed in DESIGN-0012 |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- DESIGN-0006 (findings and SBOM model), DESIGN-0007 (match Jobs),
  DESIGN-0010 (prioritized PR creation)
- DESIGN-0004 § Package identity and the security join; § Sources of
  PR, dashboard and dependency data
- DESIGN-0003 (the `event` signal and priority)
- [Grype: purl input](https://oss.anchore.com/docs/reference/grype/cli/)
- [Renovate: `packageRules`, `addLabels`, `prBodyNotes`](https://docs.renovatebot.com/configuration-options/)
- [Renovate: `vulnerabilityAlerts`, `osvVulnerabilityAlerts`](https://docs.renovatebot.com/configuration-options/#vulnerabilityalerts)
<!--docz:references:end-->
