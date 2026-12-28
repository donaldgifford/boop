# UI

`boopd-ui` is boop's management UI: the estate, Renovate's pull
requests, what is waiting on a human, packages, repositories, runs and
events, plus a public status page. With security on, it also shows
findings, advisories and scans. It is a Bun process, a BFF
(backend-for-frontend) that signs users in, holds the session and
proxies `/api` to [`boopd api`](api.md), and it serves the React SPA.

- The design is [DESIGN-0004 § The UI](design/0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md),
  with the security pages in
  [DESIGN-0013](design/0013-boop-ui-security-policy-and-assessment-views.md).
- The code is in [`ui/`](../ui/README.md).
- The security pages appear as their features are turned on:
  [scanning.md](scanning.md) for findings, scans, imports, effects and
  the assessment, [policy.md](policy.md) for security policies.

<!--toc:start-->
- [What you get](#what-you-get)
- [1. Set up the identity provider](#1-set-up-the-identity-provider)
- [2. Create the UI's Secret](#2-create-the-uis-secret)
- [3. Turn on the UI in the chart](#3-turn-on-the-ui-in-the-chart)
- [4. Verify](#4-verify)
- [Sessions and key rotation](#sessions-and-key-rotation)
- [Pages](#pages)
- [Security pages](#security-pages)
- [The status page](#the-status-page)
- [Security](#security)
- [Rollback](#rollback)
<!--toc:end-->

## What you get

```mermaid
flowchart LR
  B[Browser] -- "/ and /assets" --> UI[boopd-ui BFF]
  B -- "/auth/login, /auth/callback" --> UI
  B -- "/api/v1/... (session cookie)" --> UI
  UI -- "Bearer access token" --> API[boopd api]
  UI -. "code + PKCE, refresh" .-> IDP[OIDC issuer]
```

- **The browser never holds a token.** It holds a sealed session
  cookie. The BFF adds the user's access token to each `/api` request
  it forwards, and refreshes the token near expiry.
- **The BFF keeps no state**, so replicas need no shared store.
- **One upstream.** `API_UPSTREAM` is the API Service. Nothing in a
  request chooses where the proxy forwards.

## 1. Set up the identity provider

The UI signs in through the confidential client `boopd-ui` (the
authorization code flow with PKCE). Its access tokens must carry the
API's audience. [api.md § 1](api.md#1-set-up-the-identity-provider)
sets up both clients, the audience mapper and the groups mapper.

For the UI specifically:

- **Redirect URI.** `https://<ui host>/auth/callback`.
- **Post-logout redirect URI.** `https://<ui host>/`. Sign-out ends the
  IdP session when the issuer advertises `end_session_endpoint`.
- **Refresh tokens.** The default scopes include `offline_access`. Keep
  refresh tokens on for the client, or sessions end when the first
  access token expires.
- **Issuers without an audience mapper** take one as an authorize
  parameter: `ui.oidc.authorizationParams: {audience: boopd-api}`.

## 2. Create the UI's Secret

```sh
kubectl -n boopd create secret generic boopd-ui \
  --from-literal=client-secret='<boopd-ui client secret>' \
  --from-literal=session-keys="$(openssl rand -base64 48)"
```

- **`client-secret`** is the `boopd-ui` client's secret.
- **`session-keys`** is a comma-separated list, newest first, of
  secrets of 32 bytes or more. The first seals sessions, and any of
  them opens one (see
  [Sessions and key rotation](#sessions-and-key-rotation)).

## 3. Turn on the UI in the chart

The UI needs the API, which needs the store:

```yaml
api:
  enabled: true
  # ...
ui:
  enabled: true
  publicURL: https://boop.example.com      # the origin; https
  existingSecret: boopd-ui
  oidc:
    issuer: https://keycloak.example/realms/fartlab
    clientId: boopd-ui
  # sessionTTL: 8h
  links:
    - {label: Grafana, url: https://grafana.example.com/d/boopd}
  ingress:
    enabled: true
    className: tailscale
    hosts: [{host: boop.example.com}]
    tls: [{hosts: [boop.example.com]}]
```

- **`publicURL`** is the UI's origin, with no path. The redirect URI is
  built from it. It must be https, because the session cookie is
  `Secure`; http is allowed only on `localhost` (the e2e).
- **Routes.** `ui.ingress` or `ui.httpRoute` routes `/` to the UI.
  `/api` goes to the UI too, which proxies it, so the API needs no
  route of its own for the browser.
- **The UI's pod** has no ServiceAccount token, no volumes and a
  read-only root filesystem. Its secrets arrive as env from
  `ui.existingSecret`.
- **A private CA.** For an IdP under one, add `NODE_EXTRA_CA_CERTS`
  through `ui.extraEnv`, with the CA in `ui.extraVolumes` and
  `ui.extraVolumeMounts`.
- **Network policy.** With `networkPolicies.enabled`, the UI takes
  ingress from `ui.networkPolicy.from` (the ingress controller or
  gateway). It reaches only DNS, the API pods, the IdP
  (`ui.networkPolicy.idp`, port 443 by default) and, with tracing on,
  the tracing endpoint.
- **Tracing.** With `boopd.telemetry.tracing` on, the BFF traces too,
  and a page load is one trace from the BFF to the API's store reads
  ([tracing.md](tracing.md)). `ui.extraEnv` overrides any of the
  `OTEL_*` variables the chart sets.

## 4. Verify

1. Open `publicURL`. You are sent to the IdP and back to the estate.
2. **"No owners visible"** means the token's groups map to no owner in
   the API's authz file. Check the groups mapper and
   [the authz file](api.md#2-write-the-authz-file).
3. **A 401 loop** means the access token lacks the API's audience.
   Check the audience mapper.
4. As an operator, open a repository and press **Recheck**. The
   repository's timeline shows `action.recheck` with your name, and the
   run follows.
5. With scans on, press **Rescan** on the same page. The status line
   says "Rescan requested", and the scan appears on the **Scans** tab.

## Sessions and key rotation

- **The cookie.** A session is a JWE (`dir`, `A256GCM`) in a `__Host-`
  cookie, chunked when it outgrows one. It is `HttpOnly`, `Secure`,
  `SameSite=Lax` and `Path=/`, and it holds the tokens and the
  session's absolute end.
- **Lifetime.** `UI_SESSION_TTL` (`ui.sessionTTL`, default `8h`) bounds
  every session. Refreshing the access token never extends it, so a
  user signs in again at least that often.
- **A failed refresh signs the user out.** This happens when the IdP
  revoked the session or the user was disabled.
- **Sign-out** revokes the refresh token when the issuer has a
  revocation endpoint, then ends the IdP session.

To rotate the session keys without signing anyone out:

1. Prepend a new key: `session-keys=<new>,<old>`. Roll the UI pods.
   New sessions seal under the new key, and existing ones still open
   under the old.
2. After `UI_SESSION_TTL` has passed, drop the old key and roll again.

To sign everyone out at once, replace the list with a single new key.

## Pages

Every page reads the API with the caller's scope, so two users can see
different numbers. Lists refresh every 30 s, events every 15 s, and a
repository with a run in progress every 5 s.

| Page | Path | What |
| - | - | - |
| Estate | `/` | Fleet numbers and their series over a range: repositories, open PRs, waiting items, runs, spend. |
| Pull requests | `/pulls` | Renovate's open PRs, oldest first, with filters as chips; a drawer shows a PR's updates and timeline. |
| Waiting | `/waiting` | Dependency Dashboard items waiting on a human, by section, with links to each dashboard. |
| Packages | `/packages`, `/packages/<purl>` | Packages by purl; a package shows who depends on it and the proposed updates. |
| Repositories | `/repositories`, `/repositories/<id>` | Repositories by slug; a repository has tabs for its timeline, runs, PRs, waiting items, dependencies and config. **Dashboard** opens its Dependency Dashboard on GitHub, and operators get **Recheck**. |
| Runs | `/runs` | Runs across the fleet with outcome, duration and rate-limit spend. |
| Events | `/events` | The event log. |
| Deliveries | `/deliveries` | Webhook deliveries and GitHub's view of them (owners `"*"` only; others see why). |
| Status | `/status` | The public status page. |

The owner scope and the time range stay with you as you move between
pages, and they live in the URL, so a link shares the view.

## Security pages

The UI reads `GET /api/v1/capabilities` once per session and shows a
feature only when the API runs it ([scanning.md](scanning.md#what-to-turn-on-next)
lists the setting behind each). With every capability off, which is
the default, the UI is exactly the pages above. A link to a page whose
feature is off shows an empty state that names the setting that turns
it on.

| Page or control | Where | Needs | What |
| - | - | - | - |
| Findings | `/findings`, under **Security** in the sidebar | `findings` | Known issues by repository, most severe first. One row per repository and issue, whatever the number of sources that reported it. **Kind** picks Vulnerabilities, Misconfiguration, Secrets or Licences. Filters are chips in the URL: `repo`, `severity`, `state`, `source`, `kev`, `fix_state`, `bucket`, `advisory`, `purl`, and `unattached` for operators. A row opens a panel with the advisory summary, each source's report and the location. A report from an import source unseen past the source's `stale_after` is labelled stale. A secret shows its rule, file and lines; its match is never stored. With `effects` on, a **Bucket** column and the panel say where the fix stands, and **fixed by #N** opens the fixing pull request's Security tab. Refreshes every 60 s. |
| Advisory | `/advisories/<id>` | `findings` | One advisory by identifier or alias: severity, CVSS, EPSS, KEV, dates, the affected range, its https references and the repositories it affects that you can see. A row opens that finding. |
| Scan state | repository header | `scans` | The newest scan's state beside the run state, and **Last scan** in the figures. Refreshes every 5 s while a scan runs. |
| **Rescan** | repository header | `scans`, operators | Asks the repository's scan workflow for a scan now, past `min_interval`. A second press within a minute is not signalled again. |
| Scans tab | `/repositories/<id>?tab=scans` | `scans` or `imports` | The repository's scans and imports: source and version, commit, database, outcome and duration. |
| All components | Dependencies tab, `view=components` | `findings` | Every component of the current SBOM, filtered by `scope` and by text in the purl, beside Renovate's declared dependencies. |
| **Download SBOM** | Dependencies tab | `findings` | The current SBOM as the scanner wrote it, streamed by the API through the UI's own origin. |
| Package findings | `/packages/<purl>` | `findings` | A **Findings** card: the repositories with an open vulnerability in the package, the version each has, the advisory, and with `effects` on the update that fixes each. |
| Sources | `/sources`, under **System** | `imports` or `scans` | Each import source's last import, its documents, findings and rejects over the last day, its open and stale findings, its last error and a **stale** badge when no document was applied within `stale_after`; a row links to its imports. Below, boopd's scanners: phase, image, the database a match runner last used, its age and a **stale** badge past `max_age`. An owner sees every source with its counts over their own repositories and the newest rejection of one of their own documents as its last error; operators and a view of every owner (`"*"`) see every count. |
| Imports | `/imports`, under **Activity** | `imports` | Every document an import source received, newest first: source, format, repository or "unattached", outcome and counts. **Outcome** and a `source` chip filter it. A row opens a panel with the reject reason and the subject the document named, as text. An owner sees the imports of their repositories; an import tied to none is for operators. |
| Fixes and Introduces | `/pulls` | `effects` | What each pull request fixes, as counts by severity (`1C 2H`), and a warning mark when it would introduce an advisory. Fixes links to the advisory when the pull request fixes exactly one, else to the pull request's Security tab. An effect boopd cannot know yet is **?**, with the reason on hover, and never a zero: the API's `unknown_reason` for an image (still scanning, registry not allowed, rate-limited, too large, no packages found, and the rest), else what the update shows (an image with image effects off, no package URL, not matched yet); counts known beside an unknown are a floor, marked **+?**. Chips `fixes_severity` and `introduces`; **Sort** puts the most severe fix first. |
| Pull request | `/pulls/<repo id>/<number>` | none | A pull request as a page: **Overview** (state, branch, updates with what each fixes), **Security** with `effects` on (each advisory it fixes, introduces or leaves in place, with severity, KEV, EPSS, both versions, and the database it was matched at), **Assessment** with `assessment` on, and **Timeline**. The list's panel lists the advisories and has **Open**. |
| Waiting fixes | `/waiting`, a repository's Waiting tab | `effects` | What each held branch fixes, as on pull requests, and a `fixes_severity` chip: "waiting criticals" is one click. |
| Security tab | `/repositories/<id>?tab=security` | `effects` | The repository's open vulnerabilities in four buckets (fixed by an open pull request, fixed by a waiting update, fix not proposed, no fix) as a bar list, and each bucket's most severe items with where their fix is. Each links to `/findings`. |
| Estate security | `/` | `effects` | Open criticals, open highs and fix-not-proposed after waiting; criticals and highs by bucket; the fix-not-proposed trend. Each links to `/findings` with its chips set. |
| Image effects | `/pulls`, `/waiting`, a pull request's Overview | `images` | An image update's counts carry an image mark (a box icon) and, after them, what the update leaves in place (`2C 3H remains 5H 10M`): fixing 12 reads differently when 143 remain. An update row gives the summary, such as "412 fixes, 380 in the base image". |
| Policy | `/policy`, under **Security** | `policy` | Read-only. The security policies `boopd.hcl` configures, each with its mode, slots (with the reserved routine slots and the overflow), `min_tier`, `epss_promote`, `introduces_demote`, `renovate_alerts`, the two maximum ages and how many onboarded repositories in your scope it covers; the default policy is marked. Below, the repositories in scope with their policy, the mode their newest plan ran under, slots in use as a meter (over the slots in the warning tone), held updates, when it was planned, and why a plan fell back to annotate or why a gate was not enforced. A row opens the repository's Security tab. The `owner` scope applies. Refreshes every 60 s. |
| Policy card | `/repositories/<id>?tab=security` | `policy` | Above the buckets: the policy that covers the repository and the mode its newest plan ran under; under `gate` the slots as a meter with the open pull requests and free slots; the release set (each branch's tier, how it got its place and the advisories that set its tier); the held queue in rank order, each with why it waits and how many wait ahead of it in its tier (the first 100, then a count of the rest); and the branches opened since the previous plan that nothing released. A plan that fell back to annotate says why and that nothing was held; a gate not enforced names the repository's own setting. |
| Tier | `/pulls`, the panel, a pull request's Overview | `policy` | The tier the plan in force when the pull request opened gave its branch, with what released it (the policy, a person's tick, Renovate's alerts) on hover and to a screen reader; on the panel and the page, both in words. A pull request with no tier and nothing releasing it (`none`, which includes one no plan covered) shows nothing in the list and "opened without a release" on the panel and the page. Chips `tier` and `released_by`. |
| Held position | `/waiting`, a repository's Waiting tab | `policy` | A dashboard item a `gate` plan holds says **held**, why it waits and its place: "waits for a free slot · 3 ahead in tier high, 0 slots free". From the repository's newest plan; an item past the plan's first 100 held entries shows none. |
| Assessment | `/pulls`, the panel, a pull request's Overview | `assessment` | The compact assessment in three short parts: the diff's size (`+12 −4, 2 files`), what became of the same update elsewhere (`merged 11, reverted 0`), and, with the `classifier` capability (a classifier in `use_public` or `use_private`), the model's risk and confidence (`low 95%`) or its state (`risk pending`, `risk skipped`). A warning mark says the model and the computed signals disagree. The list shows only these values, never the model's statements; a risk outside `high`, `medium`, `low` and `unknown` reads `other`. The column is the first to collapse on a narrow screen. Chip `risk`, offered as "risk high (model)" and the rest with the `classifier` capability only: a filter for reading, never a decision. |
| Assessment tab | `/pulls/<repo id>/<number>?tab=assessment` | `assessment` | Every signal with where it comes from (update type, version distance, diff size and shape, CI, fleet history, and fixes and introduces with `effects` on); the outcome once decided (`clean`, `fixed-up`, `reverted`, `abandoned`; provisional until final) with its human commits and the events it was decided from; and the classification: a notice when the model and the signals disagree, its state (or why it was skipped), risk, confidence, notes quality, classifier, endpoint and time, and its breaking changes and required actions in two framed **model output** blocks that name the model and the prompt version. Below, each update's own distance and fleet history. |
| Assessment eval | `/assessment`, under **System** | `assessment`, operators | One row per classifier, endpoint and prompt version: whether it is shown or in shadow, the decided pull requests behind the numbers and how many were not clean, precision and recall of a `high` risk against the `major` baseline, whether it beats the baseline, the rate of `unknown` and the answers that failed. A calibration chart per row: the observed rate by stated confidence, with the numbers as a table. A non-operator gets no nav entry and an empty state, and the eval is not asked for. Read on open. |
| Image card | a pull request's Security tab; `/packages/<purl>` for a `pkg:docker` or `pkg:oci` purl | `images` | On the Security tab, each image update: its fixes, how many are in the base image, what it introduces and leaves, the database, the current and proposed images, and the matches by component (advisory, severity, component, version, base image or application; the first 100 of each). Each image shows its state, digest, repository, platform, size, component count, distribution, scan time, counts by severity and the base image's share, its references, and **Download SBOM** once scanned. An unknown image update says why and shows no zero. The package page shows the images of the first pending update with a pull request, and below them **Known images**: every image boopd resolved for the purl's repository (`GET /images?purl=`), newest referred to first, with its platform, state and references; the newest is shown as an image card until another row is picked, so an image no pull request updates has its card too. |

The command palette (⌘K) also looks up an advisory when you type its
identifier (`CVE-2024-1234`, `GHSA-…`) and a package when you type a
purl (`pkg:npm/lodash`), with findings on.

## The status page

`/status` needs no sign-in. It shows aggregates only, with no owner or
repository names:

- an overall state and the boopd version;
- each component's state and age: the API, ingest, the workers,
  Temporal, Postgres, discovery, deliveries and the GitHub budget;
- the fleet's totals: repositories and open PRs.

With `boopd.api.statusPublic: false`, the API wants a token for it, and
the page then works only for signed-in users.

## Security

- **CSP.** `default-src 'self'; connect-src 'self'; frame-ancestors
  'none'; script-src 'self'`. The build is checked for `data:` URLs and
  third-party font URLs (`check:dist`), so the policy needs no
  exceptions.
- **The proxy is read-only except two actions.** It forwards GET and
  HEAD. The only POSTs it forwards are
  `/api/v1/repositories/{id}/recheck` and
  `/api/v1/repositories/{id}/rescan`, and only from the UI's own
  `Origin`, which refuses cross-site requests. Any other write is a 403.
  The API still checks the operator group.
- **Tokens stay server-side.** They live in the sealed cookie, which
  only the BFF can open, and never reach the page's JavaScript.
- **Traces carry no session.** With `boopd.telemetry.tracing` on, the
  chart passes it to the BFF as `OTEL_*` variables and the BFF traces
  its requests and its `/api` calls (`ui/README.md`). No span holds a
  header, a cookie, a body, a path or a query string, and a caller's own
  `traceparent` is not forwarded to the API. The BFF exports
  `http/protobuf` only; under `grpc` it serves untraced.
- **Authorization is the API's.** The UI hides **Recheck** and
  **Rescan** from non-operators as a courtesy; the API is what refuses
  them.
- **Text boopd did not write stays text.** Advisory summaries, finding
  titles and references come from scanners and advisory databases;
  an import's subject and reject reason and a source's last error from
  the documents sources send. They
  are rendered as plain text and cut at a length cap, never as Markdown
  or HTML; ESLint bans Markdown and HTML renderers and
  `dangerouslySetInnerHTML` in the SPA. A URL becomes a link only when
  it is `https`, shows its host, and opens in a new tab with
  `rel="noopener noreferrer"`.
- **Model output is framed.** A classifier's statements appear only on
  a pull request's Assessment tab, inside a block labelled "model
  output" with the model and the prompt version, as text cut at 200
  characters. They never appear in a table cell, a tooltip or a page
  title, where the frame would be lost; the list and the panel show
  only the risk from its enum, the confidence and the state. The API
  never sends a failed answer's text.

## Rollback

Set `ui.enabled: false`. The UI holds no state; signed-in users get a
404 from the route, and the API is unaffected.
