---
id: DESIGN-0013
title: "boop UI: security, policy and assessment views"
status: Approved
author: Donald Gifford
created: 2026-11-30
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0013: boop UI: security, policy and assessment views

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [The UI today](#the-ui-today)
  - [Constraints that shape this design](#constraints-that-shape-this-design)
  - [What each design asks of the UI](#what-each-design-asks-of-the-ui)
- [Detailed Design](#detailed-design)
  - [Site map](#site-map)
  - [Navigation](#navigation)
  - [Capabilities](#capabilities)
  - [Shared vocabulary](#shared-vocabulary)
  - [New components](#new-components)
  - [Pull requests list](#pull-requests-list)
  - [Pull request page](#pull-request-page)
  - [Waiting](#waiting)
  - [Findings](#findings)
  - [Advisory](#advisory)
  - [Repository](#repository)
  - [Packages](#packages)
  - [Estate](#estate)
  - [Policy](#policy)
  - [Sources and imports](#sources-and-imports)
  - [Assessment eval](#assessment-eval)
  - [Text that boopd did not write](#text-that-boopd-did-not-write)
  - [BFF changes](#bff-changes)
  - [Data fetching](#data-fetching)
  - [API gaps](#api-gaps)
- [API / Interface Changes](#api--interface-changes)
  - [Routes](#routes)
  - [Packages and pins](#packages-and-pins)
  - [Documentation](#documentation)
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

The UI shows what Renovate is doing: pull requests, waiting items,
packages, repositories, runs and events (DESIGN-0004). DESIGN-0006 to
DESIGN-0012 add what boopd knows about security: findings, SBOMs,
scans, imports, what each update fixes, which updates policy releases,
and an assessment of each update. Each of those designs names the API
fields and says "shown in the UI" in a sentence or two.

This design is the UI side of all seven. It says which pages are new,
what changes on the existing ones, which components are needed and
where they live, and what the BFF has to allow. It adds no data of its
own. Where the UI needs something the API designs do not give, it says
so in [API gaps](#api-gaps).
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- Every endpoint and field added by DESIGN-0006 to DESIGN-0012 has one
  stated place in the UI.
- From the pull requests list, a person can see which pull requests fix
  something without opening one, and why in one click.
- From a finding, a person can reach the pull request that fixes it, or
  see why none does.
- The same shell, tokens and components as today. No colour, font or
  spacing value defined in `ui/`.
- Text from outside boopd (advisories, imported findings, model output)
  can never become markup or a script.
- The UI works against an API where a feature is off: the page is not
  offered, and nothing errors.
- The work ships in the order the backend designs ship, one phase per
  design.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- Editing anything but the two actions the API allows: recheck and
  rescan. Policy stays in `boopd.hcl` (DESIGN-0010 OQ7).
- Suppressing, assigning or commenting on a finding.
- Changing the public status page. It gains nothing from these designs
  (DESIGN-0006 § Authorisation).
- A light theme, a new chart library or a categorical colour palette.
- A redesign of the existing pages beyond the additions listed here.
- Operational dashboards. Metrics stay in Grafana, reached through the
  configured external links.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### The UI today

- **Stack.** Vite, React 19 and TypeScript in `ui/web`; TanStack Router
  with code-based routes and TanStack Query; `openapi-fetch` on types
  generated from `api/openapi.yaml`; a Bun and Hono BFF in
  `ui/server`.
- **Design system.** `@donaldgifford/design-system`, pinned at 0.4.0.
  Pages are composed from its blocks (`DataTable`, `FilterBar`,
  `FilterChip`, `Kpi`, `StatStrip`, `BarList`, `BarBuckets`,
  `TrendChart`, `StackedBarsOverTime`, `Timeline`, `DetailsGrid`,
  `PageHeader`) and its `DetailPanel`.
- **Pages.** Ten routes inside the shell and the public `/status`.
  `NAV` in `ui/web/src/shell/nav.ts` is one array in three groups:
  Fleet, Activity and System.
- **State in the URL.** The owner scope and range ride along between
  pages. A page's filters and its open detail (`?open=`) are search
  parameters.
- **Gates.** `check:api` (generated types match the spec),
  `check:tokens` (no colour outside the package's tokens),
  `check:dist` (no `data:` or third-party URLs), an ESLint ban list,
  `bun test`, Playwright flows and pinned screenshots.

### Constraints that shape this design

| Constraint | Source | Consequence here |
| --- | --- | --- |
| The proxy forwards GET, HEAD and one POST | `ui/server/proxy.ts` | rescan is a second allowlisted POST |
| CSP is `'self'` only | docs/ui.md § Security | no fetch to an object store; an SBOM download cannot be a cross-origin fetch |
| No tokens defined in `ui/` | DESIGN-0004 § Visual design | severity has to map to the package's status tokens or the package has to grow |
| Shared components belong in the package | INV-0005 OQ7 | new blocks are released there, then pinned here |
| Enums are open | DESIGN-0004 § Visual design | every new badge map has a `muted` fallback |
| Authorisation is the API's | docs/ui.md § Security | the UI hides, the API refuses |

### What each design asks of the UI

| Design | Asks for |
| --- | --- |
| DESIGN-0006 | findings, advisories, components, SBOM download, scans |
| DESIGN-0007 | scan state on a repository, a rescan action |
| DESIGN-0008 | source status, imports, stale labels, unattached findings |
| DESIGN-0009 | "Fixes" and "Introduces" on pull requests, updates and dashboard items; four buckets per repository; estate counts; packages affected |
| DESIGN-0010 | resolved policy, slots, the release set, the held queue, tier and `released_by` on a pull request |
| DESIGN-0011 | a compact assessment in lists; signals, model statements and conflicts in detail; an eval page |
| DESIGN-0012 | image effects marked as such, `remains`, the reason for `unknown`, an image card |
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Site map

```mermaid
flowchart TB
  subgraph FLEET
    E["Estate /"]
    P["Pull requests /pulls"]
    PD["Pull request /pulls/:repo/:number"]
    W["Waiting /waiting"]
    K["Packages /packages"]
    KD["Package /packages/:purl"]
    R["Repositories /repositories"]
    RD["Repository /repositories/:id"]
  end
  subgraph SECURITY
    F["Findings /findings"]
    A["Advisory /advisories/:id"]
    PO["Policy /policy"]
  end
  subgraph ACTIVITY
    RU["Runs /runs"]
    EV["Events /events"]
    DE["Deliveries /deliveries"]
    IM["Imports /imports"]
  end
  subgraph SYSTEM
    SO["Sources /sources"]
    AE["Assessment eval /assessment"]
    ST["Status /status"]
  end
  P --> PD
  K --> KD
  R --> RD
  F --> A
  F -->|fixed by| PD
  PD -->|fixes| A
  RD -->|Security tab| F
  PO --> RD
  E -->|open criticals| F
  IM --> SO
```

New: Pull request (a full page), Findings, Advisory, Policy, Imports,
Sources and Assessment eval. Changed: Estate, Pull requests, Waiting,
Package, Repositories and Repository. Unchanged: Runs, Events,
Deliveries and Status.

### Navigation

`NAV` gains a `SECURITY` group between Fleet and Activity, and three
entries elsewhere:

| Group | Entries |
| --- | --- |
| Fleet | Estate, Pull requests, Waiting, Packages, Repositories |
| Security (new) | Findings, Policy |
| Activity | Runs, Events, Deliveries, Imports (new) |
| System | Sources (new), Assessment eval (new, operators), Status |

Advisory and Pull request are detail pages with no entry of their own;
`sectionFor` already places a detail path under its section.

An entry is shown only when the API reports its feature
([Capabilities](#capabilities)). The command palette lists the same
entries and adds two lookups: an advisory by its identifier and a
package by purl.

### Capabilities

A deployment can run with any subset of these designs enabled. The UI
reads `GET /api/v1/capabilities` once per session and keeps it in the
query cache:

```json
{
  "findings": true,
  "scans": true,
  "imports": false,
  "effects": true,
  "images": false,
  "policy": true,
  "assessment": false
}
```

A capability that is off hides its navigation entry, its columns and
its tabs. A route opened by a stale link shows the package's
`EmptyState` with the name of the setting that turns it on. This
endpoint is not in the API designs; it is the first of the
[API gaps](#api-gaps).

### Shared vocabulary

New badge maps go beside `stateVariant` in
`ui/web/src/components/badges.tsx`. Each uses the package's existing
`Badge` variants, always with its text, and falls back to `muted`.

| Value | Variant |
| --- | --- |
| severity `critical` | `destructive` |
| severity `high` | `warning` |
| severity `medium` | `info` |
| severity `low`, `unknown` | `muted` |
| known-exploited | `destructive`, with the text `KEV` |
| bucket `fixed-by-open-pr` | `success` |
| bucket `fixed-by-waiting-update` | `pending` |
| bucket `fix-not-proposed` | `warning` |
| bucket `no-fix` | `ignored` |
| finding state `open` / `resolved` / `suppressed` | `info` / `success` / `ignored` |
| source `stale` | `warning` |
| policy mode `gate` / `prioritize` / `annotate` / `off` | `info` / `info` / `muted` / `ignored` |
| policy fallback | `warning` |
| `breaking_risk` `high` / `medium` / `low` / `unknown` | `warning` / `info` / `muted` / `muted` |
| outcome `clean` / `fixed-up` / `reverted` / `abandoned` | `success` / `info` / `destructive` / `ignored` |

Severity is never shown by colour alone. A count is written with its
letter, in mono: `2C 1H 4M`.

### New components

| Component | What it is | Where it lives |
| --- | --- | --- |
| `SeverityCounts` | counts by severity in one line | design system |
| `EffectCounts` | `SeverityCounts` with an optional image mark and a "remains" figure | `ui/` |
| `SlotMeter` | filled and free slots, overflow and the reserved routine slot | design system |
| `ModelOutput` | a framed block for model text, with the model and prompt version in its header | design system |
| `SeverityBadge`, `BucketBadge`, `TierBadge` | the maps above on `Badge` | `ui/`, like `StateBadge` |
| `FindingRow`, `EffectList`, `SignalList` | boop's rows, composed from `ListRow` and `DetailsGrid` | `ui/` |

The three package components ship in a design-system release first and
boop's pin moves to it in its own pull request, as INV-0005 OQ7 set
out. Everything else is composition.

*Amended 2026-12-24:* the image mark and the "remains" figure were props
of `SeverityCounts`. They are boop's own ideas (DESIGN-0012), so they
moved to `EffectCounts` in `ui/`, and design-system issue 39 is for the
counts alone, with `tally` and `SEVERITIES` exported.

*Done 2026-12-28:* design-system 0.7.0 carries all three, boop's pin is
there and the local copies are deleted.

### Pull requests list

| Addition | Detail |
| --- | --- |
| Column **Fixes** | `EffectCounts` of what the pull request fixes; an image mark for an image effect; empty when it fixes nothing; `?` with the reason on hover for `unknown` |
| Column **Introduces** | a warning mark when the update would introduce a finding |
| Column **Tier** | `TierBadge`, with `released_by` in the tooltip (`policy`, `tick`, `renovate-alert`) |
| Column **Assessment** | three short parts: size (`+12 −4, 2 files`), fleet (`merged 11, reverted 0`) and risk; a conflict mark when signals and the model disagree |
| Filter chips | `fixes_severity`, `introduces`, `tier`, `released_by`, `risk` |
| Sort control | "Oldest" (today's default) or "Most severe fix" |

Columns appear only when their capability is on. On a narrow screen
Assessment collapses first, then Tier.

### Pull request page

Today a pull request opens in the `DetailPanel` with its updates and
timeline. The designs add four more bodies of detail, which is more
than a side panel can hold. The panel stays as a summary and gains an
"Open" link to a full page at `/pulls/$repo/$number`.

| Tab | Content | Source |
| --- | --- | --- |
| Overview | state, branch, updates (package, from, to), tier and why, the compact assessment, link to GitHub | DESIGN-0004, DESIGN-0010 |
| Security | advisories fixed, each with severity, EPSS, KEV, sources and both versions; `introduces` and `remains`; for an image, the matches by component and the two digests; the database version and its age | DESIGN-0009, DESIGN-0012 |
| Assessment | every signal with its source; the model's statements in a `ModelOutput` block; a conflict notice; the outcome once known | DESIGN-0011 |
| Timeline | finding opened, policy released this update, run started, pull request opened | DESIGN-0010 § Explaining a decision |

### Waiting

- A **Fixes** column, as on pull requests.
- Under a `gate` policy, each held item shows its position:
  "3 ahead in tier high, 0 slots free". It comes from the item's
  `held` field on `/dashboard-items` (amended 2026-12-08; see
  [API gaps](#api-gaps)).
- A filter chip `fixes_severity`, so "waiting criticals" is one click.

### Findings

A new list at `/findings`.

- **Kind** is a `SegmentedControl`: Vulnerabilities, Misconfiguration,
  Secrets, Licences. Vulnerabilities is the default.
- **Rows are grouped**: one row per repository, advisory and package
  version, with the sources that reported it as a count. The API reads
  that way (DESIGN-0006 § One issue, several sources).
- **Columns**: severity, advisory or rule (mono), package and version
  (mono), repository, bucket, sources, first seen, state.
- **Chips**: `repo`, `severity`, `state`, `source`, `kev`, `fix_state`,
  `bucket`, `advisory`, `purl`.
- **Detail panel** (`?open=`): the advisory summary; each source's own
  severity and `last_seen_at`, with a stale label; fixed versions; the
  bucket and, for the two "fixed by" buckets, a link to the pull
  request or the waiting item; the file and line range.
- **Secrets** show the rule, file and line range. There is no match
  text to show, because none is stored.
- **Unattached findings** (no repository) appear only for operators,
  under a chip `unattached`.

### Advisory

`/advisories/$id`: the identifier and aliases, severity, CVSS, EPSS and
KEV, published and modified times, the advisory's range text, and a
table of the affected repositories with each one's bucket and fixing
pull request. The table is owner-filtered by the API, so two users see
different rows.

### Repository

| Change | Detail |
| --- | --- |
| Header | scan state and last scan time beside the run state; **Rescan** for operators, next to **Recheck** |
| Tab **Security** (new) | a policy card (mode, `SlotMeter`, the release set, the held queue, any fallback reason); the four buckets as a `BarList`; the top items of each bucket |
| Tab **Dependencies** | a `SegmentedControl`: "Declared" (Renovate's view, as today) or "All components" (the SBOM view, with `scope` and `q` filters); a **Download SBOM** button |
| Tab **Scans** (new) | scans with source, version, commit, database version, outcome and duration |
| Tab **Timeline** | the new event kinds render with the existing `EventTimeline`; no change beyond labels |

The repositories list gains two columns: open criticals and highs, and
the policy name.

### Packages

A package page gains a **Findings** card: for this `purl_base`, the
repositories affected, the version each has, and the update that fixes
each. For an image purl it gains an **Image** card: state, digest,
platform, size, component count and counts by severity (DESIGN-0012).

### Estate

- Three KPIs after "waiting": open criticals, open highs, and
  `fix-not-proposed`.
- A `BarList` of open criticals and highs by bucket.
- A `TrendChart` of `fix-not-proposed` over the range.

Each KPI links to `/findings` with the matching chips set.

### Policy

`/policy`, read-only: the configured policies with their settings and
the number of repositories each covers, and a table of repositories
with policy, mode, slots in use and any fallback reason. A row opens
the repository's Security tab.

### Sources and imports

- **Sources** (`/sources`): one row per configured source with adapter,
  mode, last successful import, documents and findings in the last
  day, rejects, and a stale badge. Below it, the scanners: runner,
  image, database version and database age
  ([API gaps](#api-gaps)).
- **Imports** (`/imports`): source, format, repository or "unattached",
  outcome and counts. The detail panel shows the reject reason and the
  unmatched subject names.
- **Who sees them.** Operators see every source and import. An owner
  sees the source status rows and the imports for their own
  repositories (OQ12).

### Assessment eval

`/assessment`, operators only: one row per classifier and prompt
version with precision and recall for `high`, the rate of `unknown`,
the number of outcomes behind the numbers, and the same figures for
the `update_type` baseline. A classifier in shadow is marked. A
`BarBuckets` shows calibration: stated confidence against observed
rate.

### Text that boopd did not write

Three kinds of text come from outside: advisory summaries and URLs,
imported finding titles, and a model's statements.

- **Rendered as text nodes.** No Markdown renderer and no
  `dangerouslySetInnerHTML`. The ESLint ban list gains both, with a
  test, as it has for its current entries.
- **Links.** A URL is a link only when its scheme is `https`. It opens
  in a new tab with `rel="noopener noreferrer"`, and its host is shown
  as the link text.
- **Model output is framed.** `ModelOutput` always carries the label
  "model output", the model and the prompt version. It never appears
  in a table cell, a tooltip or a page title, where the frame would be
  lost.
- **Length.** The API caps these strings; the UI truncates at the cap
  as well and never grows a row for them.

### BFF changes

- **Rescan.** `actionPaths` gains
  `^/api/v1/repositories/[1-9][0-9]*/rescan$`. The Origin check and the
  405 for every other method are unchanged. (Amended 2026-12-27: the
  proxy is `@donaldgifford/ui-server`'s. The list is `writes` in
  `ui/server/operations.ts`, and an unlisted write is a 403.)
- **SBOM download.** DESIGN-0006 has the API redirect to a short-lived
  object URL. The browser would then fetch from the object store's
  host, which in the homelab is inside the cluster and not reachable
  from a browser. This design has the API stream the object instead,
  so the download is a same-origin GET through the proxy (OQ7).
- **Nothing else.** No new upstream, no new header, no state.

### Data fetching

| Data | Refresh |
| --- | --- |
| capabilities | once per session |
| findings, policy, sources, imports | 60 s |
| a repository with a scan in progress | 5 s, as for a run in progress |
| pull request effect and assessment | with the pull request, 30 s |
| eval | on open |

Query keys follow `ui/web/src/api/queries.ts`: one hook per endpoint,
filters in the key.

### API gaps

Things this UI needs that DESIGN-0006 to DESIGN-0012 did not define.
Each is an amendment to the design named, and each of those designs
now carries it. `GET /capabilities` is new here, because DESIGN-0004
is implemented.

| Gap | Needed for | Amends |
| --- | --- | --- |
| `GET /capabilities` | hiding what is off | DESIGN-0004 (the API) |
| `sort=severity` on `/pull-requests` | the "Most severe fix" sort | DESIGN-0009 |
| security series on `/estate/series` | the `fix-not-proposed` trend | DESIGN-0009 |
| `GET /scanners` | database age on the Sources page | DESIGN-0007 |
| a streamed `/repositories/{id}/sbom` | a download that works behind the proxy | DESIGN-0006 |
| `risk` and `tier` filters on `/pull-requests` | the chips | DESIGN-0010, DESIGN-0011 |
| `held` on `/dashboard-items` (amended 2026-12-08) | a held item's position on Waiting | DESIGN-0010 |

**`held` on dashboard items** (amended 2026-12-08 from IMPL-0007 20.3):
the held position on Waiting needed a read the gaps above did not list.
Each item on `/dashboard-items` gains `held` (`HeldPosition`): its
tier, the reason it waits, how many wait ahead of it in its tier, the
plan's free slots, the advisories that set the tier and when the plan
was made, from the repository's newest plan under `gate`. It is absent
with the policy capability off, when the newest plan did not run under
`gate`, or when the branch is past the plan's first 100 held entries.
DESIGN-0010 § Endpoints carries the same amendment.
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### Routes

| Route | View | Search parameters |
| --- | --- | --- |
| `/pulls/$repo/$number` | `PullView` | `tab` |
| `/findings` | `FindingsView` | `kind`, `repo`, `severity`, `state`, `source`, `kev`, `fix_state`, `bucket`, `advisory`, `purl`, `unattached`, `open` |
| `/advisories/$id` | `AdvisoryView` | none |
| `/policy` | `PolicyView` | `policy`, `mode` |
| `/imports` | `ImportsView` | `source`, `outcome`, `open` |
| `/sources` | `SourcesView` | none |
| `/assessment` | `AssessmentView` | none |

Existing routes gain: `/pulls` the five filters and `sort`; `/waiting`
`fixes_severity`; `/repositories/$id` the tabs `security` and `scans`
and `view` on the dependencies tab.

### Packages and pins

- `@donaldgifford/design-system` moves to the release that carries
  `SeverityCounts`, `SlotMeter` and `ModelOutput`.
- `ui/web/src/api/schema.gen.ts` is regenerated in each phase;
  `check:api` fails the build if it lags the spec.

### Documentation

`docs/ui.md` § Pages gains the new rows, and § Security gains the
second POST and the untrusted-text rules.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

None. The UI stores nothing. Its state is the URL, the session cookie
the BFF already holds, and the query cache.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

- **Views**: `bun test` with Testing Library per new view and per
  changed view, over fixtures added to `ui/web/testing/data.ts`: a
  pull request that fixes, one that introduces, one with an image
  effect, one `unknown`; a finding in each bucket; a stale source; a
  policy in fallback.
- **Capabilities**: each capability off hides its entries, columns and
  tabs, and a direct link shows the empty state.
- **Untrusted text**: fixtures with markup, a `javascript:` URL and
  instructions addressed to a model, in an advisory summary, an
  imported title and a model statement. The rendered DOM has no element
  from them and no link.
- **Badge maps**: every enum value and an unknown one.
- **Proxy**: rescan POST is forwarded from the UI's origin and refused
  from another; every other POST is still a 405 (403 since 2026-12-27).
- **Playwright**: the seeded store gains findings, effects, a policy
  plan and an assessment. Flows: from the pull requests list to the
  advisory a pull request fixes; from a finding to its fixing pull
  request; an operator's rescan; a non-operator sees no Rescan and no
  Assessment eval.
- **Screenshots**: one pinned screenshot per new page and per changed
  page.
- **Accessibility**: axe on every new page; severity readable without
  colour.
- **Gates**: `check:tokens`, `check:dist` and the ESLint ban list run
  unchanged and must pass.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

One phase per backend design, each shippable alone because of
capabilities:

| Phase | With | Ships |
| --- | --- | --- |
| 0 | now | capabilities, the Security nav group, badge maps, the design-system release |
| 1 | DESIGN-0006, DESIGN-0007 | Findings, Advisory, the repository's Scans tab and components view, Rescan, SBOM download |
| 2 | DESIGN-0008 | Sources, Imports, stale labels |
| 3 | DESIGN-0009 | Fixes and Introduces columns, the pull request page with its Security tab, the repository's buckets, estate KPIs, package findings |
| 4 | DESIGN-0012 | image marks, `remains`, the image card |
| 5 | DESIGN-0010 | Policy, the policy card, tier and held positions |
| 6 | DESIGN-0011 | the assessment column and tab, Assessment eval |

Rolling back a phase is turning its capability off in the API. The UI
needs no flag of its own.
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
| 1 | Where does pull request detail live? | **a**: the side panel stays as a summary and links to a full page with tabs |
| 2 | How is the navigation grouped? | **a**: a new Security group (Findings, Policy); Imports under Activity; Sources and Assessment eval under System |
| 3 | How is severity coloured? | **a**: the package's existing status tokens (critical `destructive`, high `warning`, medium `info`, low `muted`), always with text |
| 4 | Where do the new components live? | **a**: `SeverityCounts`, `SlotMeter` and `ModelOutput` in a design-system release first; the rest composed in `ui/` |
| 5 | How does the UI learn which features are on? | **a**: a `GET /api/v1/capabilities` endpoint |
| 6 | How do the repository's tabs grow? | **a**: new Security and Scans tabs; components are a second view inside Dependencies |
| 7 | How is an SBOM downloaded? | **a**: the API streams it, so it is a same-origin GET. This amends DESIGN-0006 |
| 8 | How are findings listed? | **a**: grouped, one row per repository, advisory and package version, with its sources counted |
| 9 | What is the default order of the pull requests list? | **a**: oldest first, as today, with "Most severe fix" as a second sort |
| 10 | Where is scanner and database health shown? | **a**: on the Sources page, from a new `GET /scanners` |
| 11 | Is there a fleet-wide scans page? | **a**: no. Scans are per repository, and the event log covers the fleet |
| 12 | Who sees the Sources and Imports pages? | **a**: operators see everything; owners see imports for their repositories and the source status rows |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0004](0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md) § The UI; § Visual design; § Pages; § Estate view and status page
- [DESIGN-0006](0006-findings-and-sbom-model-purl-identity-storage-and-events.md) (endpoints, authorisation)
- [DESIGN-0007](0007-scanner-workflows-syft-grype-and-trivy-as-runners.md) (rescan)
- [DESIGN-0008](0008-external-finding-sources-importing-sboms-and-findings.md) (sources and imports)
- [DESIGN-0009](0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (effects and buckets)
- [DESIGN-0010](0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) (policy)
- [DESIGN-0011](0011-update-assessment-computed-signals-and-a-classifier-model.md) (assessment)
- [DESIGN-0012](0012-image-update-effects-sboms-of-both-images-decide-what-an-update.md) (image effects)
- [INV-0005](../investigation/0005-boop-ui-its-own-app-on-the-design-system-or-a-backend-of-repo.md) (the UI on the design system; OQ7, shared components)
- [docs/ui.md](../ui.md) (pages, security, the proxy)
- [`ui/web/src/router.tsx`](../../ui/web/src/router.tsx) (routes)
- [`ui/web/src/shell/nav.ts`](../../ui/web/src/shell/nav.ts) (`NAV`)
- [`ui/web/src/components/badges.tsx`](../../ui/web/src/components/badges.tsx) (badge maps)
- [`ui/server/operations.ts`](../../ui/server/operations.ts) (`writes`)
<!-- markdownlint-restore -->
<!--docz:references:end-->
