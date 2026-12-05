---
id: INV-0007
title: "Generated package rules: matchers, force and annotations on the pinned Renovate"
status: Concluded
author: Donald Gifford
created: 2026-12-02
---

<!-- markdownlint-disable-file MD025 MD041 -->

# INV-0007: Generated package rules: matchers, force and annotations on the pinned Renovate

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Question](#question)
- [Hypothesis](#hypothesis)
- [Context](#context)
- [Approach](#approach)
- [Environment](#environment)
- [Findings](#findings)
  - [Observation 1: rules inside force do not do what DESIGN-0010 needs](#observation-1-rules-inside-force-do-not-do-what-design-0010-needs)
  - [Observation 2: the matchers pin one update, but approval is per branch](#observation-2-the-matchers-pin-one-update-but-approval-is-per-branch)
  - [Observation 3: labels and notes reach an existing pull request, and leave it](#observation-3-labels-and-notes-reach-an-existing-pull-request-and-leave-it)
  - [Observation 4: waiting updates are in the report](#observation-4-waiting-updates-are-in-the-report)
  - [Observation 5: a second prefix collides with boop-bot's branches](#observation-5-a-second-prefix-collides-with-boop-bots-branches)
- [Conclusion](#conclusion)
- [Recommendation](#recommendation)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:question:start-->
## Question

IMPL-0007 task 1.6, for DESIGN-0009 OQ3. Run on 2026-12-02.

1. **Matchers.** Which matchers pin a generated package rule to one
   update without touching others?
2. **Annotation.** Do `addLabels` and `prBodyNotes` from a generated
   rule reach a pull request that already exists?
3. **Waiting updates.** Does the report list the upgrades of a branch
   held for dashboard approval?
4. **Placement.** Added during the run: do generated rules work inside
   `force`, as DESIGN-0010 § Telling Renovate sends them?
<!--docz:question:end-->

<!--docz:hypothesis:start-->
## Hypothesis

1. Package name, current version and new value together pin one
   update (DESIGN-0009 OQ3, option a).
2. Yes. Renovate rewrites labels and the body on every run.
3. Yes.
4. Yes. Not questioned before the run.
<!--docz:hypothesis:end-->

<!--docz:context:start-->
## Context

**Triggered by:** DESIGN-0009 OQ3 and IMPL-0007 task 1.6.

DESIGN-0009 annotates a pull request and DESIGN-0010 releases an
update by generating one Renovate package rule per update. Both assume
a rule can be aimed at exactly one update and that Renovate applies it
where boopd puts it. Phases 12, 13 and 15 of IMPL-0007 are built on
that.
<!--docz:context:end-->

<!--docz:approach:start-->
## Approach

All runs are the pinned Renovate against
`donaldgifford/boop-fixture-image-digests`, the scratch repository of
INV-0006, with the recipe in `internal/renovate/testdata/README.md`.
The repository's own config has one package rule (`pinDigests` for
`alpine`), which is how a lost repository rule shows.

1. Dry runs with `dependencyDashboardApproval: true` as the gate and
   one rule that sets it to `false`. A released branch reports
   `no-work`; a held one reports `needs-approval`. That makes a rule's
   reach visible in the report with nothing written to GitHub.
2. The same rule in three places: inside `force` under a forced gate,
   inside `force` as rules only, and in the global config
   (`RENOVATE_CONFIG`) with nothing forced.
3. Rules with different matchers, to see which updates each releases.
4. Live runs limited to two files with `includePaths`: create two pull
   requests, run again with a rule carrying `addLabels` and
   `prBodyNotes` for one of them, run again without the rule.
<!--docz:approach:end-->

<!--docz:environment:start-->
## Environment

| Component | Version / Value |
| --------- | --------------- |
| Renovate | 44.149.2, the image pinned in `charts/boopd/values.yaml` |
| Repository | `donaldgifford/boop-fixture-image-digests`, also run by the homelab's boopd as `boop-bot` |
| Forced for every run | `schedule`, `dependencyDashboard: false`, `branchPrefix` and `branchPrefixOld` `renovate-fixture/` |
<!--docz:environment:end-->

<!--docz:findings:start-->
## Findings

### Observation 1: rules inside `force` do not do what DESIGN-0010 needs

The rule in every row releases `golang` by name and current version.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Placement | `golang` branch | Repository's own `alpine` pin rule |
| --- | --- | --- |
| gate in `force`, rule in `force.packageRules` | `needs-approval`: not released | lost: the `pin-dependencies` branch is gone |
| gate and rule both as `force.packageRules` (a `*` rule, then the release) | `no-work`: released | lost |
| gate and rule in the global config, nothing forced | `no-work`: released | kept |
<!-- markdownlint-restore -->

- **A forced top-level setting beats every package rule.** With
  `dependencyDashboardApproval: true` in `force`, no rule can turn it
  off for one update. DESIGN-0010's example config holds everything
  and releases nothing.
- **`force.packageRules` replaces the repository's package rules.**
  It does not add to them. The repository's `pinDigests` rule stopped
  applying, and so would its grouping, automerge and label rules.
  DESIGN-0010 says everything else in the repository's config is left
  alone; inside `force` that is not true.
- **Global config rules work and add to the repository's.** They are
  applied before the repository's own, so a repository rule or setting
  that says otherwise wins.

### Observation 2: the matchers pin one update, but approval is per branch

In the global config, with the gate on:

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| Rule | Released | Left held |
| --- | --- | --- |
| `matchPackageNames: [debian]`, `matchNewValue: 13-slim` | `debian` 12 to 13 | the `debian:12-slim` digest update of the same line |
| `matchPackageNames: [alpine]`, `matchCurrentVersion: 3.22`, `matchNewValue: 3.24` | `alpine` 3.22 to 3.24 | the `pinDigest` of the same line |
| `matchPackageNames: [debian]`, `matchCurrentValue: 12-slim`, `matchUpdateTypes: [digest]` | the digest update | `debian` 12 to 13 |
| `matchPackageNames: [golang]`, `matchCurrentVersion: 1.27.2` | both `golang` upgrades (one branch, two files) | everything else |
| `matchPackageNames: [golang]`, `matchFileNames: [pinned/Dockerfile]`, `matchNewValue: 1.27.4` | nothing | the `golang` branch, whose other upgrade is still held |
<!-- markdownlint-restore -->

- **Name, current version and new value pin a version update.** No
  other update was touched in any run.
- **A digest or pin update needs `matchUpdateTypes`.** Its new value
  equals its current value, so `matchNewValue` cannot tell it from the
  line's version update.
- **A branch is released only when every upgrade in it is.** Releasing
  one of two grouped upgrades leaves the branch `needs-approval`.
- **There is no branch-name matcher.** The pinned Renovate's `match*`
  options are names, versions, values, files, managers, datasources,
  dep types, update types, categories, source URLs, registry URLs,
  repositories, base branches, age, confidence and JSONata.

### Observation 3: labels and notes reach an existing pull request, and leave it

Live, on pull requests 11 and 12 of the scratch repository (closed
afterwards):

| Run | `nginx` PR | `redis` PR |
| --- | --- | --- |
| no rules | no labels, no note | no labels, no note |
| a rule for `nginx` with `addLabels` and `prBodyNotes` | `security`, `security:high`, note in the body | unchanged |
| no rules again | labels and note removed | unchanged |

- **An existing pull request is updated** on the next run, and only
  the one the rule matches.
- **Removing the rule removes the labels and the note.** boopd does
  not have to clean up after a finding is resolved.
- **Labels were created in the repository on first use.**

### Observation 4: waiting updates are in the report

Already recorded in INV-0006, Observation 2: with
`dependencyDashboardApproval` on, the report lists every held branch
with result `needs-approval` and the same upgrade fields.

### Observation 5: a second prefix collides with boop-bot's branches

The first runs reported every branch as `pr-edited`. Renovate's
`branchPrefixOld` defaults to `renovate/`, so it took `boop-bot`'s
branches for its own under an old prefix and found them modified by
someone else. Forcing `branchPrefixOld` to the fixture prefix fixed it.
The recipe in `internal/renovate/testdata/README.md` needs that line
for any repository boopd manages.
<!--docz:findings:end-->

<!--docz:conclusion:start-->
## Conclusion

**Answer:** Yes for matchers, annotation and waiting updates. No for
placement.

1. **Matchers.** DESIGN-0009 OQ3 option a holds, with one addition:
   `matchUpdateTypes` for digest and pin updates.
2. **Annotation.** Works as designed, and cleans up after itself.
3. **Waiting updates.** In the report.
4. **Placement.** Generated rules cannot go in `force`. There they
   replace the repository's rules, and a forced gate cannot be opened
   by a rule. They work in the global config, where a repository's own
   config can override them.
<!--docz:conclusion:end-->

<!--docz:recommendation:start-->
## Recommendation

- **Send generated rules in the global config, never in `force`.**
  Annotation rules (DESIGN-0009) and release rules (DESIGN-0010) both.
- **Build rules per update as** name, current version and new value,
  plus `matchUpdateTypes` when the two values are equal. Add
  `matchFileNames` only to split one package at two versions.
- **Release by branch.** The release set of DESIGN-0010 is a set of
  branches; a branch gets rules for every upgrade in it or for none.
- **Rely on Renovate to remove an annotation.** No clean-up pass.
- **Keep `prConcurrentLimit` in `force`.** It is a top-level setting
  and behaves there.
- **Decide what `gate` mode means without a forced gate.** The gate
  can only be a global default, so a repository that sets
  `dependencyDashboardApproval` or its own rule escapes it. Options:
  1. Global default, and boopd detects the override. `CheckRepo`
     already parses the repository's config; a repository whose config
     sets approval is reported as "policy not enforced" in the UI and
     counted. This is the recommendation.
  2. Force the gate and release by something other than a rule. Tested
     here and not possible: nothing in `force` can target one update.
  3. Rebuild the repository's rules inside `force.packageRules`. Needs
     the repository's fully resolved config, presets included, on
     every run.
- **Add `branchPrefixOld` to the fixture recipe.**

DESIGN-0009, DESIGN-0010 and IMPL-0007 phases 13 and 15 are amended
from this.
<!--docz:recommendation:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0009](../design/0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (OQ3; § Surfaces on GitHub; § Waiting updates)
- [DESIGN-0010](../design/0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) (§ Telling Renovate; OQ2)
- [IMPL-0007](../impl/0007-security-data-findings-scanners-imports-update-effects-policy.md) (task 1.6; phases 13 and 15)
- [INV-0006](0006-image-update-effects-digests-in-renovates-report-and-image.md) (Observation 2: waiting updates in the report; the scratch repository)
- [`internal/renovate/testdata/README.md`](../../internal/renovate/testdata/README.md) (the run recipe)
- [Renovate: `packageRules`](https://docs.renovatebot.com/configuration-options/#packagerules)
- [Renovate: `force`](https://docs.renovatebot.com/self-hosted-configuration/#force)
<!-- markdownlint-restore -->
<!--docz:references:end-->
