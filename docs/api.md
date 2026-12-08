# API

`boopd api` serves boop's read API, its two actions (a recheck and,
with scanning, a rescan) and the public status summary, from the event store behind OIDC. The UI is
its main client, and machine clients (a correlator, scripts) use the
same contract. This guide covers turning it on, the identity setup, the
authz file and how to call it.

- The design is [DESIGN-0004](design/0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md).
- The contract is [`api/openapi.yaml`](../api/openapi.yaml), served at
  `/api/v1/openapi.yaml`.
- The config reference is [config.md](config.md#api), and the UI is
  covered in [ui.md](ui.md).
- The security reads (findings, scans, imports, effects, policies,
  assessments) need scanning on: [scanning.md](scanning.md), and for
  policies [policy.md](policy.md).

<!--toc:start-->
- [What you get](#what-you-get)
- [1. Set up the identity provider](#1-set-up-the-identity-provider)
- [2. Write the authz file](#2-write-the-authz-file)
- [3. Turn on the API in the chart](#3-turn-on-the-api-in-the-chart)
- [4. Verify](#4-verify)
- [Endpoints](#endpoints)
- [Paging](#paging)
- [Errors](#errors)
- [The correlator's entry points](#the-correlators-entry-points)
- [The push API](#the-push-api)
- [Rollback](#rollback)
<!--toc:end-->

## What you get

```mermaid
flowchart LR
  UI[boopd-ui BFF] -- "Bearer token" --> API[boopd api]
  M[machine client] -- "Bearer token" --> API
  API -- "SELECT as boopd_ro" --> PG[(Postgres)]
  API -- "signal recheck" --> T[Temporal]
  API -. "JWKS" .-> IDP[OIDC issuer]
```

- **Read-only on the store.** The API connects as `boopd_ro`, the role
  with SELECT and nothing else.
- **Two actions.** `POST /repositories/{id}/recheck` signals the
  repository's workflow through Temporal. The run and its
  `action.recheck` event, which names the caller, follow
  asynchronously. With scanning on, `POST /repositories/{id}/rescan`
  does the same for the repository's `ScanWorkflow`.
- **The bucket, with security on.** The API streams SBOMs from the
  object store (`/repositories/{id}/sbom`, `/images/{digest}/sbom`),
  checking each one's SHA-256, so it mounts the artifacts credential.
- **Stateless.** Tokens are verified against the issuer's JWKS, and the
  authz file is read once at start. Replicas need no coordination.

## 1. Set up the identity provider

The API accepts **access tokens** whose `aud` holds its audience, and
refuses ID tokens. With Keycloak:

1. **`boopd-api` client.** Create an OpenID Connect client with client
   authentication off and every flow off. It exists only to name the
   audience; nothing signs in as it.
2. **`boopd-ui` client.** Create a confidential client with the standard
   flow (authorization code), PKCE method `S256`, and the redirect URI
   `https://<ui host>/auth/callback`. The UI signs users in through it
   (see [ui.md](ui.md#1-set-up-the-identity-provider)).
3. **Audience mapper.** On `boopd-ui`'s dedicated client scope, add an
   *Audience* mapper with included client audience `boopd-api` and
   "Add to access token" on. Without it the UI's tokens are refused with
   401.
4. **Groups mapper.** Add a *Group Membership* mapper, token claim name
   `groups`, with "Full group path" off and "Add to access token" on.
   The authz file matches these names.
5. **Machine clients.** Give each one a confidential client with the
   service-accounts (client credentials) flow and the same audience
   mapper. The API identifies it by `azp`, which the authz file's
   `clients` maps to groups.

Then set `boopd.api.auth` in the chart:

```yaml
boopd:
  api:
    auth:
      issuer: https://keycloak.example/realms/fartlab
      audience: boopd-api
      # nameClaim: preferred_username   # what /me shows
      # groupsClaim: groups
```

Discovery of the issuer runs in the background. `/readyz` fails until
it succeeds, so a wrong issuer shows as an unready pod, not a crash.

## 2. Write the authz file

The authz file maps the token's groups to what the caller may see and
do:

```yaml
owners:              # group -> GitHub owners it may see ("*" = all)
  platform: ["*"]
  team-web: [acme-web, acme-design]
operators:           # groups allowed to POST actions
  - platform
clients:             # a machine client's azp -> groups
  correlator: [platform]
```

- **Owners** are installation account logins, compared
  case-insensitively. A caller's scope is the union over its groups, so
  a caller in no mapped group sees nothing, and the UI says so rather
  than showing empty pages.
- **A repository outside the scope answers 404**, the same as an
  unknown one. Its existence does not leak.
- **Actions need an operator group.** Without one, an action answers
  403.
- **`/deliveries` needs `"*"`.** Deliveries are installation-wide, so a
  narrower scope gets 403. The UI explains this instead of asking.
- **The file is strict.** Unknown keys fail the load. So does a client
  mapped to a group the file defines under neither `owners` nor
  `operators`.

In the chart the file is `api.authz`. It is rendered into a ConfigMap,
mounted at `/etc/boopd/authz.yaml`, and a change rolls the pods.

## 3. Turn on the API in the chart

The API needs the store ([config.md § store](config.md#store)):

```yaml
store:
  enabled: true
  existingSecret: boopd-store     # owner-dsn, worker-dsn, ingest-dsn, ro-dsn
api:
  enabled: true
  authz:
    owners: {platform: ["*"]}
    operators: [platform]
  # temporalOidc: {clientId: boopd-api, existingSecret: boopd-api-temporal}
boopd:
  api:
    auth: {issuer: https://keycloak.example/realms/fartlab, audience: boopd-api}
    statusPublic: true
```

- **The API pod mounts only `ro-dsn`,** and with `security.enabled` the
  artifacts credential. It carries no App key, GitHub token or
  ServiceAccount token.
- **Temporal.** It reaches Temporal with the worker's settings. With
  Temporal OIDC, `api.temporalOidc` gives it its own client.
- **Exposure.** The UI reaches the API in-cluster. Expose `/api` only
  for machine clients, through `api.ingress` or `api.httpRoute`.
- **Network policy.** With `networkPolicies.enabled`, the API takes
  ingress from the UI pods and `api.networkPolicy.from`. It reaches
  only DNS, Postgres's read-only service (`store.networkPolicy.ro`),
  Temporal and the IdP. With security on it also needs the object
  store: add its port to `api.networkPolicy.idp` when it is not 443.

## 4. Verify

```sh
kubectl -n boopd port-forward svc/boopd-api 8080 &
curl -s localhost:8080/api/v1/status | jq .          # public unless statusPublic: false
TOKEN=$(...)   # an access token for boopd-api, e.g. a client-credentials grant
curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/api/v1/me | jq .
```

`/me` shows the caller's name, groups, visible owners and whether they
are an operator. An empty `owners` means the groups claim is missing or
unmapped.

## Endpoints

Every path is under `/api/v1`. All but one are GETs, and all but
`/status` and `/openapi.yaml` need a token. Lists answer
`{items, next_cursor}`.

| Path | What |
| - | - |
| `/me` | The caller: name, groups, visible owners, operator. |
| `/estate`, `/estate/series` | Fleet numbers (repositories, open PRs, waiting items, runs, spend) and their daily series over a range. With effects on, `/estate` adds `findings_by_bucket` (open findings by bucket and severity) and the series takes `metric=findings_by_bucket`, its counts per bucket in `by`. |
| `/installations` | Installations with onboarded repositories and the latest spend. |
| `/repositories` | Repositories by slug: `q` (prefix), `state`, `profile`, `has_open_prs`. |
| `/repositories/{id}` | One repository's state, schedule and counts. |
| `/repositories/{id}/events`, `/runs`, `/dependencies` | Its timeline, runs and dependencies from the latest run. With annotations on, the timeline has `effects.capped` when a run's rule cap (`security.effects.max_rules`) left updates unannotated: how many rules were generated, the cap, and the updates dropped. Under a security policy it has `policy.planned` for each run's plan. With assessment on it has `update.assessed` and `update.outcome` for its pull requests. |
| `POST /repositories/{id}/recheck` | Ask for a run now (operators). 202 with the request ID; a repeat within a minute is 202 without a second signal; 409 `workflow_missing`; 503 when Temporal is down. |
| `POST /repositories/{id}/rescan` | Ask the repository's `ScanWorkflow` for a scan now (operators; DESIGN-0007). As recheck: the caller as actor, the request ID as the scan rows' cause, the same per-minute dedupe (kept apart from recheck's), 409 `workflow_missing` when no scan App reaches the repository or security is off, 503 when Temporal is down. |
| `/policies` | The configured security policies, not paged, each with its settings and the onboarded repositories in the caller's scope it covers, and `default_policy`; then a page of those repositories by slug (`owner`), each with its resolved policy and its newest plan's policy, mode, effective mode, fallback or not-enforced reason, and under `gate` slots, slots in use and held. |
| `/scanners` | The configured scan runners (DESIGN-0007), not paged: image, phase, the last successful run and, for a match runner, the database version, its age and whether it is past `max_age`. Empty with scans off. |
| `/pull-requests` | Renovate's PRs, oldest first: `state`, `manager`, `update_type`, `older_than` (days), `automerge`, `label`. With effects on (DESIGN-0009), each PR has `fixes` and `introduces` (distinct advisories by severity), `fixes_advisory` when its updates fix exactly one advisory and no image update adds fixes, and each update an `effect`; filters `fixes_severity` (fixes one of this severity or worse) and `introduces`; `sort=severity` puts the most severe fix first, then the most fixes. With images on (DESIGN-0012), an image update's `effect` has `subject: image`, its `remains` and `fixes_base` (the fixes in OS packages), a `summary` such as "412 fixes, 380 in the base image", and when `unknown` an `unknown_reason` (`pending`, `registry-denied`, `unauthorized`, `not-found`, `not-an-image`, `no-reference`, `rate-limited`, `too-large`, `no-platform`, `empty`, `failed`); its counts add to the PR's `fixes` and `introduces` but not to `sort=severity` or `fixes_severity`. Under a security policy (DESIGN-0010), a PR has `tier` and `released_by` (`policy`, `tick`, `renovate-alert`, `none`) from the plan in force when it opened; with no plan, `tier` is absent and `released_by` is `none`. Both are filters. With assessment on (DESIGN-0011), a PR has `assessment`: the lead update's `update_type` and `distance` (majors, minors, patches, `other`), `additions`, `deletions`, `changed_files`, `diff_shape`, `ci`, `fleet` (other repositories where the same update `merged`, was `reverted` or `closed`, and its `open` pull requests with their median `open_days`), `fixes` and `introduces` counts, `computed_at`, and once decided its `outcome` (`clean`, `fixed-up`, `reverted`, `abandoned`, with `decided_at`, `final` and `human_commits`); each update has its own `assessment` with its own type, distance and fleet. Absent before the first pass. With a classifier (IMPL-0007 Phase 17), `assessment.classification` is the shown classifier's reading of the lead update's release notes: `status` (`pending`, `classified`, `failed`, `skipped` with a `reason`: `budget`, `no-notes`, `private`, `not-shown`), and when classified `breaking_risk`, `confidence` and any `conflict` with the signals; the lead update's own row carries it too. It is model output, shown escaped, never acted on; a shadow classifier's answer is never here. Filter `risk` (`low`, `medium`, `high`, `unknown`) matches the shown classifier's answer. |
| `/pull-requests/{repo_id}/{number}` | One PR with its updates and timeline; with effects on, `effects` lists each advisory its updates fix, leave unreported, introduce or leave in place, with its severity, its `kev` flag and its `epss` score (null when unknown). With images on, `image_effects` lists each image update: both platform digests, the database build, the counts and summary, and `matches`, each advisory in each component it fixes, introduces or leaves (`base` marks an OS package). `effects` stays the packages' advisories. With assessment on, `assessment_detail` adds each update with its distance and fleet, the outcome's `evidence` (the event keys it was decided from), and `classification` with the compact fields plus `classifier`, `prompt_version`, `model`, `endpoint`, `created_at` and, when classified, `breaking_changes`, `requires_action` (up to three statements each) and `notes_quality`; absent until a classifier decides. A failed answer's text is not shown. |
| `/assessments/eval` | The classifier eval (DESIGN-0011 § Measuring it), operators only (403 otherwise), 404 with assessment off: one row per classifier, endpoint and prompt version, marked `shown` or `shadow`, over the decided pull requests whose lead update was classified: `outcomes`, `not_clean`, `unknown`, `failed`, `unknown_rate`, `high` and `baseline` (`update_type` major) as predictions of not clean with `precision` and `recall`, `beats_baseline`, and `calibration` in four confidence buckets (`stated` against `observed`). |
| `/dashboard-items` | Dependency Dashboard items waiting on a human, by section. With effects on, an item with a branch has the `effect` of its updates; `unknown` when the report did not list them or a purl is not matched yet. `fixes_severity` keeps the items whose branch fixes one of this severity or worse. With a security policy (the `policy` capability), an item whose branch the repository's newest plan holds under `gate` has `held`: its `tier`, `reason`, `ahead` (how many wait before it in its tier), the plan's `free` slots, its `advisories` and `planned_at`; absent past the plan's first 100 held entries. |
| `/packages` | Packages by purl, with how many repositories use each. |
| `/dependencies` | Dependencies across the visible repositories: `purl`, `manager`, `owner`. |
| `/updates` | Proposed updates from the latest runs: `purl`, `from`, `to`, `update_type`. With effects on, each has its `effect`: `state` (`known`, `unknown`) and the `fixes` and `introduces` counts. With assessment on, an update on a pull request has `assessment`: its own type, distance and fleet with its pull request's size, shape, CI and outcome. |
| `/runs`, `/events` | Runs and events across the visible repositories. |
| `/deliveries` | Webhook deliveries with GitHub's status from the audit (owners `"*"` only). |
| `/capabilities` | Which optional features run (`findings`, `scans`, `imports`, `effects`, `images`, `policy`, `assessment`, `classifier`); `classifier` is on with assessment and a classifier in `use_public` or `use_private`, whose answers are shown (shadow classifiers alone leave it off). Answers without a visible owner. |
| `/findings` | Findings, most severe first, one item per repository and issue with the sources that reported it: `owner`, `repo`, `kind`, `severity`, `state`, `source`, `advisory` (identifier or alias), `purl`, `kev`, `fix_state`, `bucket`, `unattached` (operators). With effects on, an open vulnerability finding has its `bucket` (`fixed-by-open-pr`, `fixed-by-waiting-update`, `fix-not-proposed`, `no-fix`) and, for the first two, `fixed_by` (the branch and its PR). |
| `/findings/{id}` | One finding by any of its reports' ids, with each source's report and the advisory. One tied to no repository is 404 to anyone but an operator. |
| `/advisories/{id}` | One advisory by identifier or alias, with the visible repositories it affects. |
| `/repositories/{id}/components`, `/scans` | Its components from the current SBOMs (`scope`, `source`, `purl`, `q`), and its scans newest first. |
| `/repositories/{id}/security` | Its open findings in the four buckets, each with counts by severity and its five most severe findings, and when the effects were last computed against which database. 404 with effects off. |
| `/repositories/{id}/policy` | The security policy `boopd.hcl` resolves for it (DESIGN-0010), with its settings, and its newest plan: mode and effective mode, any `fallback_reason` or `not_enforced`, slots, reserve, overflow, open and free, the release set (`released`, each with its tier, advisories and `via`: `open`, `slot`, `overflow`, `priority`), the held queue (`held`, at most 100, each with its `reason` and `ahead`, how many wait before it in its tier; `held_total` counts every one) and `unplanned`. `policy` is null when no policy covers it, `plan` until one is recorded. |
| `/repositories/{id}/sbom` | Its current SBOM (`source`, `format`), streamed from the object store as an attachment after its SHA-256 is checked. |
| `/images` | `purl` (required, a `pkg:docker` or `pkg:oci` package URL): the image `repository` it names and the platform images boopd resolved for it, newest referred to first, at most 50, not paged: each with its digest, platform, state, scan time, when an update last named it, and the repository's tags and digests that resolve to it. A digest version narrows the list to that image; a tag version does not, as Renovate's version is not always the tag. Visible as `/images/{digest}` is. 400 for another purl type; 404 with images off. |
| `/images/{digest}` | One platform image (`sha256:` digest) a visible repository's update refers to: its registry repository, platform, size, state (`scanned`, `empty`, `too-large`, `failed`, `rate-limited`), components, the references that resolve to it, and its newest match's counts and base-image counts with the database build. 404 with images off or out of scope. |
| `/images/{digest}/sbom` | Its SBOM (CycloneDX JSON), streamed as an attachment after its SHA-256 is checked; 404 when it has none. |
| `/imports` | Documents the import sources received (DESIGN-0008), newest first: `source`, `outcome` (`applied`, `rejected`), `since`, `until`. Each has its subject (matched or not), counts, whether it was a full set, and a rejection's reason. One tied to no repository is listed only to operators. |
| `/imports/{id}` | One import; one tied to no repository is 404 to anyone but an operator. |
| `/sources` | The configured import sources, not paged: adapter, mode, `every` and `stale_after` in seconds, the last applied document and rejection, whether the source is stale, its documents, findings and rejects over the last day, and its open and stale findings. Operators and owners `"*"` see every count; an owner sees every source with its counts over their own repositories, and the newest rejection of one of their own documents as its last error (DESIGN-0013 OQ12). Empty with imports off. |
| `/status` | Public aggregate status: no owner or repository names, and nothing from the security tables. |
| `/openapi.yaml` | The contract. |

**Conventions:**

- JSON fields are snake_case, and times are RFC 3339 UTC.
- Enums documented as open may gain values within `/api/v1`. Treat an
  unknown value as opaque.

## Paging

Lists are keyset-paged with `?cursor=&limit=`:

- `limit` defaults to 50, and the most is 200.
- Pass back `next_cursor` until it is absent.
- A cursor is bound to the filters it was issued for. Reusing it with
  different filters is a 400; restart without it.

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem
details (`application/problem+json`) carrying `request_id`. Every
response also carries `X-Request-Id`, and the API's log lines carry
the same ID.

| Status | When |
| - | - |
| 400 | A bad parameter or a cursor reused with other filters. |
| 401 | No token, an ID token, the wrong audience or an expired token. |
| 403 | An action without an operator group, or `/deliveries` without `"*"`. |
| 404 | Unknown, or outside the caller's owners. |
| 409 | A recheck or rescan for a repository with no running workflow. |
| 503 | Temporal is unreachable (recheck, rescan), or the issuer has not been discovered yet. |

## The correlator's entry points

To answer "where is this package, and what does Renovate want to do
about it?", a client starts from a package URL
([purl](https://github.com/package-url/purl-spec)):

- **`GET /dependencies?purl=pkg:npm/react`** lists every visible
  repository that depends on the package, with the manager, file and
  current version.
- **`GET /updates?purl=pkg:npm/react@18.3.1`** lists the proposed
  updates from that version, with the target version, update type and
  branch. Without a version, it covers every version.

Purls come from Renovate's datasource and package name, so the same
package matches across repositories.

## The push API

`POST /api/v1/imports` is not part of `boopd api`. `boopd-scan
import-api` serves it (DESIGN-0008 § The push API), a role of its own
with its own Deployment, Service and route (`importApi.*` in the chart),
so the read API never writes. It is outside `api/openapi.yaml`, and
it answers with the same problem details and `X-Request-Id`.

A pipeline pushes one document per request. The body is the document
itself, as the source's format reads it. The query names the rest:

| Parameter | Required | What |
| - | - | - |
| `source` | yes | A `source` with `mode = "push"` and at least one `writer`. Anything else is 404. |
| `format` | no | The document's format; the source's adapter by default. It must be one of the writer's `formats`. |
| `repo` | no | The repository, `owner/name` or its GitHub ID. It wins over anything the document says. |

The bearer token is an OIDC token from one of the source's writers'
issuers, such as a GitHub Actions identity token. The push API checks
its signature against the issuer's keys and its `aud` against the
writer's `audience`. The writer's `claim` (`repository_owner` for
GitHub Actions) must name one of its `owners`. A token can write only
for its own owners' repositories:

- A `repo` named `owner/name` for another owner is refused with 403
  before anything is stored.
- A `repo` named by ID, or a subject the document names, is checked
  when the scan worker applies the document. One for another owner is
  recorded as `import.rejected` and changes no finding.

On success the document is stored in the object store, `import.received`
is appended to the store as `boopd_import`, and the source's
`ImportPushWorkflow` (`import/<source>/push`) is signalled to apply it.
The answer is `202` with the import's `id`, `source`, `format`,
`outcome` (`received`), `sha256` and `size`. `Location` points at
`/api/v1/imports/{id}` on the read API, where the outcome shows once
the document is applied. A lost signal is not lost work: the source's
Schedule applies any import still `received` after ten minutes.

| Status | When |
| - | - |
| 202 | Stored and queued for apply. |
| 400 | No `source`, an empty body, or a `repo` that is neither `owner/name` nor an ID. |
| 401 | No token, a bad signature, the wrong audience, an expired token, or an issuer no writer of the source names. |
| 403 | The claim names no writer's owner, the format is not one the writer allows, or `repo` belongs to another owner. |
| 404 | No push source by that name, or one with no writer. |
| 413 | The body is over the source's `max_document`. |
| 429 | The source took `per_hour` documents in the last hour. `Retry-After` is in seconds. |
| 503 | The store or the object store could not record the document, or the issuer has not been discovered yet. Retry. |

A GitHub Actions job that pushes Grype's SARIF for its own repository:

```yaml
permissions:
  id-token: write
steps:
  - run: grype . -o sarif > grype.sarif
  - name: Push to boop
    run: |
      token=$(curl -sSf -H "Authorization: bearer $ACTIONS_ID_TOKEN_REQUEST_TOKEN" \
        "$ACTIONS_ID_TOKEN_REQUEST_URL&audience=boopd" | jq -r .value)
      curl -sSf -X POST -H "Authorization: Bearer $token" \
        --data-binary @grype.sarif \
        "https://boop-imports.example.com/api/v1/imports?source=ci-grype&format=sarif&repo=$GITHUB_REPOSITORY"
```

with the source in `boopd.hcl` ([config.md](config.md#source)):

```hcl
source "ci-grype" {
  adapter = "sarif"
  mode    = "push"

  writer {
    issuer   = "https://token.actions.githubusercontent.com"
    audience = "boopd"
    claim    = "repository_owner"
    owners   = ["acme"]
  }
}
```

In the chart, set `security.enabled`, add the source under
`boopd.sources` (`writers` as a list), turn on `importApi.enabled`, and
expose it with `importApi.ingress` or `importApi.httpRoute`. Either
routes `/api/v1/imports` only. The pods mount the `store.keys.import`
key of `store.existingSecret` and the object store's credential, and
no App key. Set `importApi.enabled: false` to stop taking pushes. What
was received stays, and the sweep applies anything left `received`.

## Rollback

Set `api.enabled: false`. The API holds no state, and the store keeps
recording without it. The UI needs the API, so disable `ui.enabled`
with it.
