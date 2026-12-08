---
id: DESIGN-0010
title: "Security-prioritized pull request creation: tiers, slots and policy"
status: Approved
author: Donald Gifford
created: 2026-11-29
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0010: Security-prioritized pull request creation: tiers, slots and policy

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [The Renovate controls involved](#the-renovate-controls-involved)
  - [What Renovate does without boopd](#what-renovate-does-without-boopd)
  - [Where the limits come from](#where-the-limits-come-from)
- [Detailed Design](#detailed-design)
  - [Tiers](#tiers)
  - [Modes](#modes)
  - [Slots in gate mode](#slots-in-gate-mode)
  - [Telling Renovate](#telling-renovate)
  - [Getting a run when it matters](#getting-a-run-when-it-matters)
  - [Renovate's own alerts](#renovates-own-alerts)
  - [Failing open](#failing-open)
  - [Explaining a decision](#explaining-a-decision)
  - [Policy scope](#policy-scope)
- [API / Interface Changes](#api--interface-changes)
  - [boopd.hcl](#boopdhcl)
  - [Endpoints](#endpoints)
  - [Workflow and activity changes](#workflow-and-activity-changes)
  - [Metrics](#metrics)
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

Renovate opens pull requests in the order it finds them, up to its
limits. On a repository that is behind, the limit fills with routine
bumps while the update that fixes a critical vulnerability waits in the
Dependency Dashboard. DESIGN-0009 makes boopd able to tell the two
apart. This design uses that to decide which updates become pull
requests.

A **policy** gives each repository a number of pull-request **slots**
and an order of **tiers**. boopd fills the slots from the highest tier
down: known-exploited first, then critical, high and so on, then
routine updates. Everything that does not get a slot stays in the
Dependency Dashboard, where a person can still release it by ticking a
box, and is listed in boopd's UI, which has no limit.

boopd does not create pull requests itself. It tells Renovate which
updates to release, through the config it already builds for each run.
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- An update that fixes a critical or known-exploited finding gets a
  pull request before any routine update does.
- The number of open Renovate pull requests per repository is bounded
  by policy, and the bound is spent on what matters most.
- A person can always override: tick the dashboard, and the update is
  released.
- Every release is explained: which tier, which finding, which policy.
- Routine updates are never starved completely.
- If findings are missing or stale, Renovate behaves as it would
  without this design. Security data failing must not stop dependency
  updates.
- Policy is declared in `boopd.hcl` and scoped by owner and
  repository.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- boopd opening, closing or merging pull requests through the GitHub
  API.
- Automerge decisions. Whether a released update merges by itself is
  the repository's Renovate config, as today.
- Blocking merges of other pull requests while criticals are open.
  That is enforcement, and repo-guardian's.
- Editing policy from the UI. The UI shows the effective policy
  (DESIGN-0004 OQ14 keeps UI actions to recheck).
- Using the classifier's judgment (DESIGN-0011) to order updates in
  the first version.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### The Renovate controls involved

| Option | What it does | Used here for |
| --- | --- | --- |
| `prConcurrentLimit` | most open PRs at once | the slot count |
| `prHourlyLimit` | most PRs created per hour | left to the repository and to the operator's `renovate.global`; boopd sets no value of its own |
| `dependencyDashboardApproval` | hold an update in the dashboard until its box is ticked | holding what has no slot |
| `prPriority` | order in which branches are processed | ordering inside the slots |
| `packageRules` | apply options to matching updates | targeting single updates |
| `force` (global config) | override the repository's own config | only where policy must win |

### What Renovate does without boopd

`vulnerabilityAlerts` (from GitHub's Dependabot alerts) and the
experimental `osvVulnerabilityAlerts` (from OSV) raise fix PRs.
Renovate's documentation is explicit that a vulnerability-alert PR
ignores `prConcurrentLimit`, `branchConcurrentLimit`, `prHourlyLimit`
and `schedule`: it "skips the line". It also targets the lowest version
that fixes the alert rather than the newest.

So Renovate already has a security fast lane. It differs from this
design in four ways:

1. It has two tiers, alert or no alert. There is no "criticals before
   highs".
2. It is unbounded. Twenty alerts make twenty PRs regardless of any
   limit.
3. Its sources are fixed: GitHub's alerts or OSV. Findings from Grype,
   Trivy or an imported source (DESIGN-0008) do not feed it.
4. It only acts on alerts for the dependency itself. An ordinary update
   that fixes a finding boopd knows about gets no priority.

This design has to say how it lives beside that feature. See
[Renovate's own alerts](#renovates-own-alerts).

### Where the limits come from

"Fighting GitHub limits" is two different limits. One is the API rate
budget, which boopd already manages per installation (ADR-0008). The
other is human attention and CI capacity, which is what
`prConcurrentLimit` protects. Slots are about the second. The first is
unchanged: releasing an update costs the same requests whichever update
it is.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Tiers

A candidate update's tier is the highest of the findings it fixes
(DESIGN-0009 `fixes`, not `fixes-unreported`):

| Tier | An update is in it when it fixes |
| --- | --- |
| `kev` | an advisory flagged known-exploited |
| `critical` | a critical finding |
| `high` | a high finding |
| `medium` | a medium finding |
| `low` | a low or unknown-severity finding |
| `routine` | nothing |

Two modifiers, both settings:

- `epss_promote` (default 0.5): an update fixing an advisory with an
  EPSS score at or above this is promoted one tier.
- `introduces_demote` (default true): an update that would introduce a
  finding at or above the tier it fixes is not released automatically.
  It is flagged for a person.

Inside a tier, older first: by the finding's `first_seen_at`, then the
dashboard item's `first_seen_at`.

### Modes

A policy has one of four modes:

| Mode | What boopd does |
| --- | --- |
| `off` | nothing; Renovate behaves as configured |
| `annotate` | DESIGN-0009 only |
| `prioritize` | sets `prPriority` by tier; Renovate's own limits still decide how many |
| `gate` | fills slots by tier; every other update is held for dashboard approval |

`prioritize` changes order and nothing else, and is the safe first
step. `gate` is the feature described in the overview.

### Slots in gate mode

```text
slots     = policy.slots                      (e.g. 5)
open      = open Renovate PRs in the repository
reserved  = policy.reserved_routine           (e.g. 1)

security candidates fill up to (slots - reserved) minus the open PRs
that are themselves security updates; routine candidates fill what is
left, and always at least `reserved` when a routine slot is free.
```

Rules:

- **An open PR keeps its slot** until it merges or closes. boopd never
  asks Renovate to close a PR to make room.
- **`kev` and `critical` may exceed the slot count** up to
  `overflow` (default 2), so a full set of open routine PRs cannot
  block a critical fix. Beyond `overflow` the fix waits and the
  repository page says why.
- **`min_tier`** stops security release below a tier: with
  `min_tier = "high"`, medium and low fixes compete as routine.
- **Cascade.** "Criticals first, then highs" needs no extra rule. Slots
  go to the highest tier that has candidates; when it is empty, the
  next tier gets them.
- **The reserved routine slot** keeps ordinary updates moving in a
  repository whose security backlog never empties.

### Telling Renovate

`PlanRun` already decides the profile for a run. It gains a
**release set**: the candidate updates that hold or are granted a slot.
The run's config then carries:

1. A base setting that holds everything:
   `dependencyDashboardApproval: true`.
2. Generated package rules for every upgrade of each released branch,
   which turn approval off and set `prPriority` from the tier.
   Renovate releases a branch only when all of its upgrades are
   released, so the release set is a set of branches.
3. `prConcurrentLimit` set to `slots + overflow`, so Renovate's own
   limit never blocks a release boopd decided on.

```json
{
  "dependencyDashboardApproval": true,
  "prConcurrentLimit": 7,
  "packageRules": [
    {
      "matchPackageNames": ["golang.org/x/crypto"],
      "matchCurrentVersion": "0.31.0",
      "dependencyDashboardApproval": false,
      "prPriority": 50
    }
  ]
}
```

**Where each part goes** (amended 2026-12-02 from [INV-0007](../investigation/0007-generated-package-rules-matchers-force-and-annotations-on-the.md)):

| Part | Sent in | Why |
| --- | --- | --- |
| `prConcurrentLimit` | `force` | a top-level setting; a repository's own limit must not block a release |
| the approval gate | the run's global config | a forced gate beats every package rule, so no rule could release anything |
| the release rules | the run's global config | `force.packageRules` replaces the repository's own rules: its grouping, automerge and labels would stop applying |

The repository's config is applied after the global config, so a
repository that sets `dependencyDashboardApproval` itself, or has a
package rule that sets it, is not held by the gate. boopd does not
fight that. `CheckRepo` already parses the repository's config; when
it finds approval set there, the repository is marked **policy not
enforced**, with the reason, in `policy_plans`, the API and the UI,
and counted in a metric. A policy in `gate` mode on such a repository
behaves as `prioritize`. An approval setting that arrives through a
preset is not seen by this check and shows up as a release boopd did
not plan, which the plan-against-result comparison reports.

Everything else in the repository's config is left alone: grouping,
schedules, automerge, labels.

A box ticked in the Dependency Dashboard still releases an update.
That is Renovate's own approval mechanism, and boopd does not interfere
with it. The tick arrives as `dashboard.ticked`, so the timeline shows
a person released it and not the policy. An update released by a tick
takes a slot like any other open PR.

The generated rules for DESIGN-0009's annotation and for release are
built together and share one cap.

### Getting a run when it matters

A new finding that puts an update in `kev` or `critical` sends the
repository's `RepoWorkflow` an `event` signal at high priority, which
skips `min_interval` the way a dashboard tick does (DESIGN-0003). The
run is still subject to the installation budget. Lower tiers wait for
the next ordinary run.

### Renovate's own alerts

Per policy, `renovate_alerts` is one of:

- `keep` (default in `prioritize`): leave `vulnerabilityAlerts` and
  `osvVulnerabilityAlerts` as the repository set them. Their PRs skip
  the line and are counted as open security PRs against the slots.
- `disable` (default in `gate`): force both off. boopd is the only
  thing deciding security PRs, the bound holds, and every source of
  findings is treated the same.

`disable` gives up one behaviour: Renovate's alert PRs pick the lowest
fixing version. A boopd-released update is whatever Renovate would
normally propose, usually the newest. For most repositories that is the
better update; for one pinned to an old major line it may be a bigger
jump than the fix needs. OQ4.

### Failing open

`PlanRun` falls back to mode `annotate` for a run, and records why,
when any of these is true:

- the store is unreachable;
- the repository has no successful scan or import within
  `max_findings_age` (default 7 days);
- effects have not been computed against a database newer than
  `max_db_age` (default 72 hours);
- the generated rule count would exceed the cap.

In fallback the base "hold everything" rule is not sent. The repository
gets ordinary Renovate behaviour instead of a dashboard full of held
updates nobody released.

### Explaining a decision

`PlanRun` records `policy.planned` on each run with the release set,
and for each released update the tier, the advisories and the rule that
applied. The pull request's timeline in boopd then reads: finding
opened, policy released this update as `critical`, run started, PR
opened. Held updates show their position: "waiting: 3 ahead in tier
high, 0 slots free".

### Policy scope

Policies are named blocks. Rules select one by owner, repository glob
or repository custom property; the most specific match wins. The
resolved policy for a repository is visible in the API and UI.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### boopd.hcl

```hcl
security_policy "default" {
  mode             = "prioritize"
  renovate_alerts  = "keep"
}

security_policy "gated" {
  mode             = "gate"
  slots            = 5
  reserved_routine = 1
  overflow         = 2
  min_tier         = "high"
  epss_promote     = 0.5
  introduces_demote = true
  renovate_alerts  = "disable"

  max_findings_age = "168h"
  max_db_age       = "72h"
}

policy_rule {
  owners = ["donaldgifford"]
  repos  = ["donaldgifford/boop", "donaldgifford/repo-guardian"]
  policy = "gated"
}

default_security_policy = "default"
```

`boopd config validate` rejects `reserved_routine >= slots`, an unknown
tier and a rule naming a missing policy.

### Endpoints

| Method | Path | Notes |
| --- | --- | --- |
| GET | `/repositories/{id}/policy` | the resolved policy, slots in use, the release set and the held queue with positions |
| GET | `/policies` | the configured policies and how many repositories each covers |
| GET | `/pull-requests` | rows gain `tier` and `released_by` (`policy`, `tick`, `renovate-alert`, `none`); both are filters too (DESIGN-0013) |
| GET | `/dashboard-items` | under gate, a held item gains `held` (amended 2026-12-08): its tier, the reason it waits, how many wait `ahead` of it in its tier, the plan's `free` slots, the advisories that set the tier and `planned_at` |

**`held` on dashboard items** (amended 2026-12-08 from IMPL-0007 20.3):
the position [Explaining a decision](#explaining-a-decision) shows a
held update needs a read per waiting item, which the endpoints above
did not give. `/dashboard-items` gives each item `held` (`HeldPosition`
in the API) from the repository's newest plan when that plan ran under
`gate` and lists the item's branch among its held entries (the first
100); otherwise it is absent, as it is with the policy capability off.
It reads the plans already recorded, so nothing new is stored.

### Workflow and activity changes

- `PlanRun` reads effects and open PRs, computes the release set and
  returns it in `RunPlan`. The set travels in the plan, not the
  workflow input, so config never enters history beyond the decision.
- `RunRenovate` adds the generated rules to the run's config.
- A version gate covers the new `RunPlan` fields, as earlier additions
  did.

### Metrics

Releases by tier and policy; held updates by tier; time from finding
opened to PR opened and to PR merged, by tier; fallback runs by reason;
slots in use.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

- **`policy_plans`**: `repo_id`, `run_id`, `policy`, `mode`,
  `fallback_reason`, `slots`, `open`, `released` (`jsonb`), `held`
  (`jsonb`, capped), `planned_at`. Written by `policy.planned`; the
  latest row per repository answers the policy endpoint.
- **`pull_requests`** gains `tier` and `released_by`.

No policy state lives outside the config file and the event log.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Slot arithmetic**: table tests for every combination of open PRs,
  tiers, reserve, overflow and `min_tier`, including the cascade and
  the starvation case.
- **Rule generation**: golden JSON, shared with DESIGN-0009's tests.
- **Against real Renovate**: e2e fixtures with more candidates than
  slots. Assert exactly the release set gets PRs, the rest appear under
  Pending Approval, a tick releases one, and a repository-level
  `prConcurrentLimit: 1` does not block a release.
- **Fallback**: each condition yields ordinary Renovate behaviour and a
  recorded reason.
- **Renovate alerts**: with `keep`, an alert PR counts against slots;
  with `disable`, none is raised.
- **Replay**: workflow histories from before the change replay cleanly.
- **Dry run in the homelab**: `mode = "gate"` with Renovate's
  `dry_run = "full"` for a week, comparing the planned release sets
  with what a person would have picked.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

1. DESIGN-0009 is live and its numbers trusted.
2. `prioritize` as the default policy. Order changes; counts do not.
3. `gate` for two homelab repositories, in dry run.
4. `gate` for those two for real; then by rule.
5. Review after a month: time to PR and time to merge by tier, before
   and after; fallback rate; ticks that overrode the policy.

Turning a policy back to `off` removes the generated rules on the next
run. Updates held under Pending Approval are then created by Renovate
as its own limits allow.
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
| 1 | How does boopd control creation? | **a**: generated Renovate config per run (approval and priority rules) |
| 2 | Is the policy forced over repository config? | **a**, amended 2026-12-02: `prConcurrentLimit` only. INV-0007 showed the approval gate and the release rules cannot be forced; they go in the global config, and a repository that overrides approval is reported as policy not enforced |
| 3 | What bounds security PRs? | **a**: slots with a small overflow for `kev` and `critical` |
| 4 | Renovate's own vulnerability alerts in gate mode? | **a**: disabled, so one system decides |
| 5 | Are routine updates guaranteed a slot? | **a**: yes, `reserved_routine` |
| 6 | What happens when findings are stale? | **a**: fall back to ordinary Renovate for the run |
| 7 | Is the policy editable at run time? | **a**: no, the config file only (ADR-0004) |
| 8 | Does severity alone set the tier? | **a**: severity, with known-exploited on top and EPSS promotion |
| 9 | Which sources may drive a release? | **a**: any source in DESIGN-0006 |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- DESIGN-0009 (update effects), DESIGN-0006, DESIGN-0007, DESIGN-0011
- DESIGN-0001 § RepoWorkflow (priority), DESIGN-0003 (signals, settle
  and `min_interval`), DESIGN-0004 § Sources of PR, dashboard and
  dependency data
- ADR-0004 (configuration from a chart-shipped file), ADR-0008
  (installation budget)
- [Renovate: `vulnerabilityAlerts`](https://docs.renovatebot.com/configuration-options/#vulnerabilityalerts)
  (alert PRs ignore the concurrent, hourly and schedule limits)
- [Renovate: `dependencyDashboardApproval`, `prPriority`, `prConcurrentLimit`](https://docs.renovatebot.com/configuration-options/)
- [Renovate security presets](https://docs.renovatebot.com/presets-security/)
  (`security:only-security-updates`)
- [CISA Known Exploited Vulnerabilities](https://www.cisa.gov/known-exploited-vulnerabilities-catalog);
  [EPSS](https://www.first.org/epss/)
<!--docz:references:end-->
