# Security policy

A security policy decides which of Renovate's proposed updates become
pull requests, and in what order, from what each update fixes. Without
one, Renovate opens pull requests as its own limits allow and a
critical fix can wait behind routine bumps. With one in `gate` mode,
fixes take the open pull-request slots first, highest tier first, and
everything else waits on the Dependency Dashboard until a slot frees
or a person ticks it.

- The design is
  [DESIGN-0010](design/0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md),
  with the Renovate behaviour it relies on in
  [INV-0007](investigation/0007-generated-package-rules-matchers-force-and-annotations-on-the.md).
- Every setting is in [config.md § Security policy](config.md#security-policy).
- Policies need scanning and update effects:
  [scanning.md](scanning.md).

<!--toc:start-->
- [Before you start](#before-you-start)
- [Modes](#modes)
- [Tiers](#tiers)
- [Slots](#slots)
- [What a run is sent](#what-a-run-is-sent)
- [Renovate's own alerts](#renovates-own-alerts)
- [Not enforced](#not-enforced)
- [Failing open](#failing-open)
- [Choosing a policy per repository](#choosing-a-policy-per-repository)
- [Seeing a decision](#seeing-a-decision)
- [Rollout](#rollout)
- [Metrics](#metrics)
- [Known issues](#known-issues)
- [Rollback](#rollback)
<!--toc:end-->

## Before you start

A policy reads what the effect pass computes, so it needs:

- scanning on ([scanning.md](scanning.md)), with a match runner;
- `boopd.security.effects.enabled: true`, run long enough that you
  trust its numbers: compare what boopd says each update fixes with
  what you know of the repositories for a couple of weeks first.

A policy in any mode but `off` without effects fails
`boopd config validate`. The `policy` capability, and the UI's policy
pages, are on with effects and at least one policy in `prioritize` or
`gate`.

## Modes

| Mode | What boopd does |
| - | - |
| `off` | Nothing. The run's config is byte for byte what it is without a policy. |
| `annotate` | Only the pull-request annotation, if `security.annotate` is set (DESIGN-0009). |
| `prioritize` | Sets `prPriority` on each security branch by its tier, so Renovate creates and rebases fixes first. Renovate's own limits still decide how many. |
| `gate` | Fills the open pull-request slots by tier; every other update is held for dashboard approval. |

`prioritize` changes the order and nothing else; it is the safe first
step. `gate` is the one that holds updates back.

## Tiers

An update's tier is the highest of the findings it fixes:

| Tier | Fixes | `prPriority` |
| - | - | - |
| `kev` | an advisory known to be exploited | 50 |
| `critical` | a critical finding | 40 |
| `high` | a high finding | 30 |
| `medium` | a medium finding | 20 |
| `low` | a low or unknown-severity finding | 10 |
| `routine` | nothing | 0 (Renovate's default) |

Two settings move an update:

- `epss_promote` (0.5): an update fixing an advisory whose EPSS score is
  at or above it goes up one tier. `0` turns this off.
- `introduces_demote` (on): an update that would introduce a finding at
  or above the tier it fixes is held for a person instead of released.

Inside a tier, the oldest finding goes first. A Renovate branch is
released or held as a whole: Renovate releases a branch only when all
of its upgrades are released, so the policy plans branches, and a
branch's tier is its highest upgrade's.

## Slots

In `gate` mode, with the defaults:

| Setting | Default | Meaning |
| - | - | - |
| `slots` | 5 | Open Renovate pull requests the policy plans for. |
| `reserved_routine` | 1 | Slots kept for routine updates, so they keep moving in a repository whose security backlog never empties. |
| `overflow` | 2 | How far `kev` and `critical` fixes may go past `slots`. |
| `min_tier` | `low` | The lowest tier released as security; below it a fix competes as routine. |

Each run's plan works it out:

- **An open pull request keeps its slot** until it merges or closes.
  boopd never asks Renovate to close one to make room.
- **Security fixes** fill up to `slots - reserved_routine`, minus the
  open pull requests that are themselves security fixes. Slots go to
  the highest tier with candidates; when it is empty the next tier gets
  them, so "criticals first, then highs" needs no rule.
- **Routine updates** fill what is left, and get at least
  `reserved_routine` whenever a slot is free.
- **`kev` and `critical`** may go past `slots` by up to `overflow`, so a
  full set of routine pull requests cannot block a critical fix. Past
  that they wait.
- **A ticked dashboard box** still releases an update: that is
  Renovate's own approval, and boopd does not interfere. The pull
  request takes a slot like any other and is recorded as released by a
  tick.

A held update has a reason: `no-slot` (waits for a free slot),
`overflow-full` (a `kev` or `critical` fix with the overflow spent),
`introduces` (held by `introduces_demote`) or `no-matcher` (an upgrade
boopd cannot write a rule for yet), and its place in its tier: "waits
for a free slot, 3 ahead in tier high, 0 slots free".

## What a run is sent

`PlanRun` decides the plan before each run and records it as
`policy.planned`. Under `gate` the run gets:

| Part | Where | Why |
| - | - | - |
| `dependencyDashboardApproval: true` | the run's global config | holds every update by default |
| a package rule per upgrade of each released branch, with `dependencyDashboardApproval: false` and the tier's `prPriority` | the run's global config | releases exactly those branches; the repository's own package rules still apply |
| `prConcurrentLimit` = `slots` + `overflow` | `force` | the repository's own limit cannot block a release |
| `vulnerabilityAlerts` and `osvVulnerabilityAlerts` off, with `renovate_alerts = "disable"` | `force` | boopd alone decides security pull requests |

The gate and the release rules are not forced: a forced gate would beat
every package rule, and forced package rules would replace the
repository's own, with its grouping, automerge and labels (INV-0007).
Everything else in the repository's config is left alone.

`prioritize` sends only the `prPriority` rules. A branch that already
has an open pull request keeps its slot and needs no rule.

The release rules come before the annotation's rules and share
`security.effects.max_rules` (100) with them.

**When the plan reaches Renovate.** A plan is made at the start of each
run. With the annotation on (`security.annotate`), a new `kev` or
`critical` fix asks the repository's next run sooner, within its
installation's budget. A policy alone does not: without the annotation
a new fix waits for the repository's next ordinary run, as lower tiers
always do.

## Renovate's own alerts

`renovate_alerts` decides what happens to Renovate's
`vulnerabilityAlerts` and `osvVulnerabilityAlerts`:

- `keep`, the default outside `gate`, leaves them as the repository set
  them. Their pull requests skip the line and count as open security
  pull requests against the slots.
- `disable`, the default in `gate`, forces both off, so the slot bound
  holds and every source of findings is treated the same. The cost:
  Renovate's alert pull requests pick the lowest fixing version, while a
  released update is whatever Renovate would propose, usually the
  newest. For a repository pinned to an old major line that may be a
  bigger jump than the fix needs.

## Not enforced

A repository's config is applied after the global config, so one that
sets `dependencyDashboardApproval` itself, at the top level or in a
package rule, is not held by the gate. boopd does not fight it:
discovery and the config check report it, the run takes the policy as
`prioritize`, and the plan records `not_enforced` (`top-level` or
`package-rule`), counted in `boopd_policy_not_enforced_total`. An
approval setting that comes through a preset is not seen by the check;
it shows up as pull requests nothing released (`unplanned`) in the
next plan.

## Failing open

The run falls back to `annotate` (no gate, no forced option, no policy
rule: ordinary Renovate behaviour), and records why, when:

| Reason | When |
| - | - |
| `store-unreachable` | the store cannot be read |
| `findings-stale` | no scan or import succeeded within `max_findings_age` (168h) |
| `db-stale` | the effects were not computed against a database within `max_db_age` (72h) |
| `rule-cap` | the release rules alone would exceed `max_rules` |

A fallback never sends the "hold everything" setting, so the
repository does not end up with a dashboard full of held updates that
nobody releases. Each is counted in
`boopd_policy_fallback_total{policy,reason}` and shown on the
repository's policy card.

## Choosing a policy per repository

Policies are named `security_policy` blocks (in the chart,
`boopd.securityPolicies`). `policy_rule` blocks (`boopd.policyRules`)
pick one by `owners` and `repos` (globs), and
`default_security_policy` (`boopd.defaultSecurityPolicy`) covers every
other repository. The most specific rule wins: an exact repository,
then a glob, then an owner alone, then the first in the file. A
repository nothing selects has no policy, which is `off`.

```yaml
boopd:
  securityPolicies:
    default: {mode: prioritize}
    gated:
      mode: gate
      slots: 5
      reservedRoutine: 1
      overflow: 2
      minTier: high
  policyRules:
    - repos: [acme/payments, acme/web]
      policy: gated
  defaultSecurityPolicy: default
```

Selection by a repository's custom property (DESIGN-0010 § Policy
scope) is not built.

## Seeing a decision

- **API.** `/repositories/{id}/policy` is the policy that covers a
  repository and its newest plan: mode and effective mode, any
  fallback or not-enforced reason, slots, the release set (each branch
  with its tier, advisories and how it got its place: `open`, `slot`,
  `overflow`, `priority`), the held queue and `unplanned`. `/policies`
  lists every policy and the repositories it covers. A pull request
  carries the `tier` and `released_by` (`policy`, `tick`,
  `renovate-alert`, `none`) of the plan in force when it opened (`none`
  when no plan covered it);
  `/dashboard-items` gives a held item its place. See
  [api.md](api.md#endpoints).
- **UI.** **Security → Policy** lists the policies and each
  repository's newest plan; a repository's Security tab has the policy
  card with its slots, release set and held queue; `/pulls` has a Tier
  column and `/waiting` each held item's place. See
  [ui.md](ui.md#security-pages).
- **Timeline.** Each run's `policy.planned` is on the repository's
  timeline beside the run it planned.

Plans are kept 30 days per repository.

## Rollout

1. Run update effects for a couple of weeks and check their numbers.
2. Make `prioritize` the default policy. Order changes; counts do not.
3. Put two repositories you watch under `gate` with a policy rule, and
   read their plans (`/repositories/{id}/policy`, the policy card)
   after each run. A policy has no dry-run setting of its own.
4. Widen `gate` by rule.
5. After a month, compare time to pull request and to merge by tier
   before and after, the fallback rate and the ticks that overrode the
   policy.

## Metrics

From the boopd worker, which plans each run:

| Metric | What |
| - | - |
| `boopd_policy_releases_total{policy,tier}` | Branches newly released. |
| `boopd_policy_held_updates{policy,tier}` | Updates held, per gate plan. |
| `boopd_policy_slots_in_use{policy}` | Slots in use, per gate plan. |
| `boopd_policy_fallback_total{policy,reason}` | Runs that fell back to `annotate`, by reason. |
| `boopd_policy_not_enforced_total` | Runs whose repository sets approval itself. |
| `boopd_policy_unplanned_total{policy}` | Pull requests opened since a gate plan that nothing released. |
| `boopd_policy_finding_to_pr_seconds{tier,stage}` | From the oldest open finding a branch fixes to its pull request `opened` or `merged`. |

## Known issues

- **Not yet run against GitHub (IMPL-0007 15.11, Blocked).** Against
  Renovate's local platform, in dry run, the released branches resolve
  without approval, the held one needs it, the forced limit beats a
  repository's own `prConcurrentLimit` and the repository's own package
  rules still apply. That Renovate then opens pull requests for exactly
  the release set, holds the rest under Pending Approval, and opens one
  when a box is ticked is its documented behaviour, still to be checked
  by a person with a real App and a scratch repository.
- **Whether a closed pull request should ask for an effect pass is
  open.** Closing one unmerged does not ask for a pass; the next pass,
  at the next run that changes the updates or a rescan, moves its
  findings back to `fix-not-proposed`.

## Rollback

Set a policy's mode to `off`, or remove the rule or the default that
selects it, and upgrade. The next run gets no gate and no generated
rule; Renovate then creates the updates held under Pending Approval as
its own limits allow. To turn effects off, turn every policy off or
remove it in the same upgrade: `boopd config validate` refuses a policy
without effects. Recorded plans stay, and age out after 30 days.
