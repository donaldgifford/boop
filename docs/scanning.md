# Scanning

`boopd-scan` gives boopd its security data: an SBOM of every scanned
repository, the vulnerabilities, secrets, misconfigurations and
licences found in it, findings imported from outside, which proposed
update fixes which finding, and the assessment of each pull request.
It is a second binary and image from this repository, chart and
release, off by default behind the chart value `security.enabled`
(ADR-0010). This guide turns it on in a running boopd, step by step.

- The designs are DESIGN-0006 (the findings and SBOM model) to
  DESIGN-0013 (the UI), planned in
  [IMPL-0007](impl/0007-security-data-findings-scanners-imports-update-effects-policy.md).
- Every setting is in [config.md](config.md#security). Security
  policies have their own guide, [policy.md](policy.md).
- The API's security reads are in [api.md](api.md#endpoints), the push
  API in [api.md](api.md#the-push-api), the UI's pages in
  [ui.md](ui.md#security-pages), and the scan App's webhook in
  [webhooks.md](webhooks.md#a-scan-app).

<!--toc:start-->
- [What you get](#what-you-get)
- [Before you start](#before-you-start)
- [1. Create the scan App](#1-create-the-scan-app)
- [2. Create the bucket and its credential](#2-create-the-bucket-and-its-credential)
- [3. Create the database roles](#3-create-the-database-roles)
- [4. Set the chart values](#4-set-the-chart-values)
- [5. Upgrade the release](#5-upgrade-the-release)
- [6. Verify](#6-verify)
- [The vulnerability database](#the-vulnerability-database)
- [Network policies](#network-policies)
- [What to turn on next](#what-to-turn-on-next)
- [Metrics and alerts](#metrics-and-alerts)
- [Known issues and open items](#known-issues-and-open-items)
- [Rollback](#rollback)
<!--toc:end-->

## What you get

```mermaid
flowchart LR
  GH[GitHub] -- "push (scan App webhook)" --> ING[boopd ingest]
  ING -- "event" --> SW[ScanWorkflow]
  SCAN[boopd-scan worker<br/>queue boopd-scan] --> SW
  SW --> J[scan Job:<br/>fetch, syft, trivy, upload]
  J -- "SBOM, raw output" --> S3[(bucket)]
  MW[MatchWorkflow<br/>hourly] --> M[match Job: grype]
  M -- "findings" --> S3
  SCAN -- "events as boopd_scan" --> PG[(Postgres)]
  API[boopd api] -- "SELECT as boopd_ro" --> PG
  API -- "SBOM download" --> S3
```

- **A second worker.** The `boopd-scan` Deployment polls its own
  Temporal task queue and worker deployment, both `boopd-scan`, in the
  same Temporal namespace as boopd. It holds the scan Apps' keys, the
  `boopd_scan` DSN and the bucket's credential. It never holds a
  Renovate App's key, and the boopd worker never holds a scan App's.
- **A read-only GitHub App.** Scans use their own App with
  `contents: read` and `metadata: read`. Every repository it is
  installed on is scanned, unless it is archived, a fork or excluded;
  no Renovate config file is needed.
- **A Job per scan.** `fetch` (boopd-scan's image) downloads the
  commit's tarball with a token for that one repository, the tree
  runners (Syft for the SBOM, Trivy for misconfigurations, secrets and
  licences) read it with no credential, and `upload` writes their
  output to the bucket. A secret's matched text is stripped before
  anything is written, so it is never stored.
- **Matching follows the database, not the push.** Grype matches the
  stored SBOMs in a match Job whenever its database changes, and a new
  SBOM is matched at once. Matching makes no request to GitHub.
- **Everything else builds on this.** Imports, update effects, the
  pull-request annotation, image effects, security policies and the
  assessment are settings on top, each off until you turn it on
  ([What to turn on next](#what-to-turn-on-next)).

With `security.enabled: false`, the default, the chart renders exactly
the Renovate service: no scan worker, no second image pulled. The
migrations create the security tables either way; they stay empty.

## Before you start

You need:

- **A working store.** `store.enabled` with its migrate hook, and the
  roles of [config.md § store](config.md#store). Security data is
  recorded there.
- **The API**, to see anything: `api.enabled` ([api.md](api.md)), and
  for the pages the UI ([ui.md](ui.md)).
- **A chart release that publishes boopd-scan.** The chart's defaults
  are `ghcr.io/donaldgifford/boopd-scan` and
  `ghcr.io/donaldgifford/boop-trivy` at the chart's version, published
  with it by the release train.
- **An S3-compatible bucket** (Garage, AWS S3 or Backblaze B2).
- **The Temporal CLI** (`temporal`) for the checks in step 6.

The commands below assume the release `boopd` in the namespace `boopd`,
the Temporal namespace `boopd`, and scan Jobs in the release namespace.
They are written for zsh: every value with a special character is in
single quotes.

## 1. Create the scan App

Create a second GitHub App (**Settings → Developer settings → GitHub
Apps → New GitHub App**), `boop-scan` in these examples:

1. **Repository permissions:** **Contents: Read-only** and
   **Metadata: Read-only**. Nothing else, and nothing with write: boopd
   refuses a scan App that asks for write access. Add **Dependabot
   alerts: Read-only** only if you will configure a
   `github-dependabot` import source for this App.
2. **Webhook:** leave it inactive for now. Without it the App's
   repositories are scanned on discovery and on the cadence (7 days by
   default); with it a push to the default branch is scanned within a
   minute. [webhooks.md § A scan App](webhooks.md#a-scan-app) sets it
   up once ingest runs. Its events are **Push** and **Repository**
   (GitHub always sends `installation` and
   `installation_repositories`).
3. Create the App, note its **App ID**, generate a private key, and
   install it on the accounts and repositories to scan.

Store the key in the release namespace:

```sh
kubectl -n boopd create secret generic boop-scan-app \
  --from-file=private-key.pem="$HOME/Downloads/boop-scan.private-key.pem"
```

Only the scan worker mounts this Secret.

## 2. Create the bucket and its credential

One bucket holds SBOMs (`sbom/`), raw scanner output (`scan/`) and
imported documents (`import/`). Objects are immutable and carry their
SHA-256, checked on every read. The scan worker, the scan and match
Jobs' `upload` step, the API (SBOM downloads) and the push API use it,
all with one credential that can read and write the bucket.

On Garage:

```sh
garage bucket create boopd-artifacts
garage key create boopd-scan        # prints the key ID and the secret key
garage bucket allow --read --write boopd-artifacts --key boopd-scan
```

On AWS S3, create the bucket and an access key whose policy allows
`s3:GetObject`, `s3:PutObject`, `s3:DeleteObject` and `s3:ListBucket`
on it. Without a credential Secret the AWS SDK's default chain is used
(IRSA, an instance role), which only AWS provides.

Store the key pair under the keys `access_key_id` and
`secret_access_key`:

```sh
kubectl -n boopd create secret generic boopd-artifacts \
  --from-literal=access_key_id='GK0123456789abcdef' \
  --from-literal=secret_access_key='the-secret-key'
```

The scan and match Jobs read the Secret by the same name in the scan
namespace. With `boopd.scans.namespace` set to another namespace,
the Secret must exist there too. Either create the same Secret there
yourself, or let the chart create it in both namespaces from values:

```yaml
security:
  artifactsSecret:
    create: true
    accessKeyId: GK0123456789abcdef
    secretAccessKey: the-secret-key   # e.g. from --set-file or a values Secret
```

With `create` the chart owns the Secret in the release namespace as
well, so skip the `kubectl create secret` above (Helm refuses to adopt
an existing one). The render fails without
`boopd.store.artifacts.credentialsSecretRef.name` or either key.

## 3. Create the database roles

`boopd-scan` writes as `boopd_scan`, and the push API as
`boopd_import`, which may only append `import.received` and count a
source's recent imports. The migrations grant both roles their rights
on every `boopd migrate` run, whenever the roles exist, so create the
roles first and let the next migrate grant them.

**With the chart's setup Job** (`store.setup.enabled`, for an external
Postgres such as RDS; [config.md § External Postgres on RDS](config.md#external-postgres-on-rds)):
with `security.enabled` it also creates both roles and sets their
passwords. Give it a Secret per role with `username` and `password`:

```sh
kubectl -n boopd create secret generic boopd-db-scan \
  --from-literal=username=boopd_scan --from-literal=password="$(openssl rand -hex 24)"
kubectl -n boopd create secret generic boopd-db-import \
  --from-literal=username=boopd_import --from-literal=password="$(openssl rand -hex 24)"
```

```yaml
store:
  setup:
    roles:
      scan: {existingSecret: boopd-db-scan}
      import: {existingSecret: boopd-db-import}
```

**By hand**, as an admin of the store's database:

```sql
CREATE ROLE boopd_scan LOGIN PASSWORD 'scan-password';
CREATE ROLE boopd_import LOGIN PASSWORD 'import-password';
```

With CloudNativePG, add both to the Cluster's `managed.roles` instead.
Neither role may be a superuser; neither needs any grant from you.

Then add the two DSNs to `store.existingSecret` under the keys
`scan-dsn` and `import-dsn` (`store.keys.scan` and `store.keys.import`
rename them). Percent-encode a password with reserved characters. The
`openssl rand -hex` passwords above need none:

```sh
kubectl -n boopd patch secret boopd-store --type merge -p '{"stringData":{
  "scan-dsn":"postgres://boopd_scan:<password>@<host>:5432/boopd?sslmode=require",
  "import-dsn":"postgres://boopd_import:<password>@<host>:5432/boopd?sslmode=require"}}'
```

The scan worker mounts only `scan-dsn`, and the push API only
`import-dsn`.

## 4. Set the chart values

Add these to the release's values. The scanner images default to the
pinned Syft and Grype and to boop-trivy at the chart's version, so
`boopd.runners` can stay unset.

```yaml
security:
  enabled: true
  # The grype database volume; see "The vulnerability database".
  vulnDB:
    storageClassName: ""          # the cluster default
  networkPolicy:
    # Scan and match Jobs reach GitHub and the bucket. The default
    # allows 443 anywhere; add the bucket's port when it is not 443.
    restricted:
      - ports:
          - {port: 443, protocol: TCP}
          - {port: 3900, protocol: TCP}   # Garage's S3 API

boopd:
  apps:
    boop-scan:
      role: scan
      appId: 654321
      privateKeySecretRef: {name: boop-scan-app, key: private-key.pem}
      # installations: [12345678]       # optional allowlist
  store:
    artifacts:
      bucket: boopd-artifacts
      endpoint: http://garage.storage.svc:3900
      region: garage
      # Garage; leave these three unset for AWS S3.
      pathStyle: true
      requestChecksum: when_required
      responseChecksum: when_required
      credentialsSecretRef: {name: boopd-artifacts}
  scans:
    namespace: ""                 # the release namespace
    maxConcurrent: 10
    exclude:
      repos: [acme/huge-monorepo]
```

The chart fails the render without `store.enabled` or
`boopd.store.artifacts.bucket`. What it adds:

- the `boopd-scan` Deployment (`security.replicaCount`, 2 by default,
  with a grace period above the scan activity's StartToClose), its
  ServiceAccount and metrics Service, and `BOOPD_SCAN_IMAGE` set to its
  own image, which the Jobs' `fetch` and `upload` steps run;
- a Role in the scan namespace for Jobs, Pods, logs and Secrets, as the
  Renovate worker has in the runs namespace;
- the `security`, `scans`, `runner` and `app` blocks in `boopd.hcl`;
- the `boopd-scan-grype-db` PersistentVolumeClaim, and a Job that
  binds it at install (see "The vulnerability database");
- the scan Jobs' NetworkPolicies (`security.networkPolicy.enabled`, on
  by default).

The scan namespace is not created by the chart. With a dedicated
`boopd.scans.namespace`, create it first, with the bucket's Secret in
it unless `security.artifactsSecret.create` is on (step 2).

## 5. Upgrade the release

```sh
helm upgrade --install boopd oci://ghcr.io/donaldgifford/charts/boopd \
  --version 1.2.3 --namespace boopd --values values.yaml
```

Use your chart version. **Do not pass `--wait`** on the first install
with security on, unless `security.vulnDB.storageClassName` names a
class that binds at once: see
[The vulnerability database](#the-vulnerability-database).

The migrate hook runs first and grants the two roles. Then the scan
worker starts, ensures its Schedules (`discovery/boop-scan`,
`match/grype`) and discovers the scan App's installations.

## 6. Verify

The scan worker is ready:

```sh
kubectl -n boopd rollout status deploy/boopd-scan
kubectl -n boopd logs deploy/boopd-scan | grep -i -e error -e ready
```

A crashloop names its cause: a missing Secret file names the path, and
a config error names the setting.

Its Schedules exist, and a discovery pass can be started now instead
of at its interval:

```sh
temporal schedule list --namespace boopd
temporal schedule trigger --namespace boopd --schedule-id discovery/boop-scan
```

Each discovered repository gets a `ScanWorkflow` (ID
`scan/github/<repository id>`) and a scan Job:

```sh
kubectl -n boopd get jobs --watch
temporal workflow list --namespace boopd --query 'WorkflowType="ScanWorkflow"'
```

The first SBOM is matched at once if the database is ready. The
database Job first runs on the `match/grype` Schedule's first hour;
start it now instead:

```sh
temporal schedule trigger --namespace boopd --schedule-id match/grype
```

Through the API (a token as in [api.md § 4. Verify](api.md#4-verify)):

```sh
curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/api/v1/capabilities | jq .
curl -s -H "Authorization: Bearer $TOKEN" localhost:8080/api/v1/scanners | jq .
curl -s -H "Authorization: Bearer $TOKEN" 'localhost:8080/api/v1/findings?limit=5' | jq .
```

`capabilities` shows `findings` and `scans` on. `scanners` lists syft,
trivy and grype, and for grype the database version and age. In the
UI, **Security → Findings** lists the findings and **System → Sources**
the scanners; a repository's page shows its scan state and, for
operators, **Rescan**.

## The vulnerability database

Grype's database lives on a volume, `boopd-scan-grype-db`, sized by
`boopd.runners.grype.db.volumeSize` (15Gi) in the class
`security.vulnDB.storageClassName`. On the `match/grype` Schedule,
every `check_every` (1h), a database Job updates it, the only pod with
the database host in its egress, and a match Job re-matches every
current SBOM when it changed. Match Jobs mount it read-only.

- **Stale database.** Past `max_age` (48h) matching stops and alerts:
  a stale or failed database never resolves a finding.
  `/api/v1/scanners` shows the age, and with `prometheusRule.enabled`
  `BoopdVulnDBStale` fires.
- **The volume's size.** Grype unpacks a new database beside the one in
  use and deletes the old one afterwards, so the volume must hold two
  copies and the download. On 2026-12-30 that was 3.9 GiB a copy and a
  244 MB download: over 8 GiB for an update, where a first install
  needs half. The 15Gi default leaves room for the database to grow.
- **A failed update.** The database Job's `update` step fails without
  failing the Job: the status of the database already on the volume is
  still read, the pass matches against it as stale, and its age is
  still recorded, so `BoopdVulnDBStale` fires once it passes `max_age`.
  The scan worker logs `vulnerability database update failed; matching
  against the last one` with Grype's own error, say `no space left on
  device`. With no database on the volume at all, the check fails with
  that error in the Temporal failure.
- **Upgrading from a 5Gi volume.** Releases before this default made
  the claim at 5Gi, which a first install fits and an update does not.
  The upgrade asks for 15Gi on the same claim, which needs a storage
  class with `allowVolumeExpansion: true`; on one without it the
  upgrade is refused. There, either set
  `boopd.runners.grype.db.volumeSize: 5Gi` to keep the old size (and
  the failing updates), or delete the `boopd-scan-grype-db` claim so
  the chart makes a new one: the next check downloads the database
  again.
- **The bind Job.** On a storage class with `volumeBindingMode:
  WaitForFirstConsumer`, such as k3d's `local-path`, a claim is not
  bound until a pod mounts it, and `helm upgrade --wait` waits for
  every claim. The database Job would first mount it up to an hour
  after the install. So the chart renders a Job,
  `boopd-scan-grype-db-bind-<hash>`, whose one pod mounts the volume
  read-only, prints boopd-scan's version and exits, which binds the
  claim during `--wait`. It runs boopd-scan's image under the chart's
  restricted security contexts, with no ServiceAccount token. It is a
  plain Job, not a Helm hook, because Helm runs post-install hooks
  only after `--wait`. Its name carries a hash of its spec, so a new
  image renders a new Job and Helm removes the old one. It is not
  deleted when it finishes, which would make Argo CD run it again. On
  an `Immediate` class it changes nothing and can be turned off with
  `security.vulnDB.bindJob.enabled: false`.

## Network policies

With `security.networkPolicy.enabled` (the default) the chart renders
one policy per class of scan pod, in the scan namespace. Each denies
ingress and allows DNS plus its rules:

| Policy | Pods (`boopd.dev/scan-egress`) | Default rules | Needs |
| - | - | - | - |
| `boopd-scan-restricted` | scan and match Jobs (`restricted`) | TCP 443 anywhere | GitHub's API and the bucket; add the bucket's port if not 443 |
| `boopd-scan-vulndb` | the database Job (`vulndb`) | TCP 443 anywhere | the database host |
| `boopd-scan-images` | image Jobs (`images`), with image effects | TCP 443 to public addresses only | the registries; add a rule for a registry (declared `private`), mirror or bucket at a private address |

**The runners share the scan pod's network (decided 2026-12-08).**
DESIGN-0007 asks for no network in the runner containers. Kubernetes
has no per-container network, so the runners share the scan Job's
pod, and its policy, with `fetch` and `upload`. This is the design:

- the policy is per pod and allows only what `fetch` and `upload`
  need, GitHub's API and the bucket;
- the runners hold no credential for either. The token is mounted in
  `fetch` alone, the bucket's credential in `upload` alone, and the pod
  mounts no ServiceAccount token;
- the runners are init containers between the two: each starts after
  `fetch` exits and ends before `upload` starts, reads the source
  `fetch` wrote read-only, and writes only the output `upload` sends.

So a compromised runner can reach GitHub and the bucket without
authority on either. Splitting the scan into separate Jobs, with the
runners in a pod that has no egress at all, could be offered later as
an option. It is not planned.

The scan worker's own egress policy is off by default
(`security.networkPolicy.worker.enabled`). On, it allows DNS,
`security.networkPolicy.worker.egress` (Temporal, Postgres, the bucket,
GitHub and the Kubernetes API: list them all), each classifier
endpoint's host and, with them on, the Langfuse host and the tracing
endpoint ([tracing.md](tracing.md)).

With `networkPolicies.enabled`, the API reaches the bucket for SBOM
downloads through `api.networkPolicy.idp`, and the push API through
`importApi.networkPolicy.https`. Both default to 443; add the bucket's
port when it is not 443.

## What to turn on next

Each is a setting on top of scanning, off by default, and can be
turned off again on its own. Run one for a while before the next.

| Feature | Settings | Guide |
| - | - | - |
| Imports: findings and SBOMs from OSV, Dependabot or a pipeline | `boopd.sources`; `importApi.enabled` for pushes | [config.md § source](config.md#source), [api.md § The push API](api.md#the-push-api) |
| Update effects: which update fixes which finding | `boopd.security.effects.enabled` | [config.md § effects](config.md#effects) |
| The annotation on Renovate's pull requests | `boopd.security.annotate` | [config.md § annotate](config.md#annotate) |
| Image effects: what an image update fixes inside the image | `boopd.security.images` | [config.md § images](config.md#images) |
| Security policies: which updates become pull requests | `boopd.securityPolicies`, `policyRules`, `defaultSecurityPolicy` | [policy.md](policy.md) |
| Assessment: signals and outcomes of each pull request | `boopd.assessment.enabled` | [config.md § Assessment](config.md#assessment) |
| A classifier over release notes | `boopd.assessment.classifiers` and the rest | [config.md § Classifier](config.md#classifier) |
| Langfuse: every classifier call, its cost and answer, and outcome scores | `boopd.assessment.langfuse` | [tracing.md](tracing.md#enabling-langfuse) |
| Traces across the roles, Temporal and the Jobs | `boopd.telemetry.tracing` | [tracing.md](tracing.md#enabling-tracing) |

**Image effects** need the most care. Each image update's two images
are resolved to a platform digest, pulled into an image Job by its
`fetch` step and scanned once for the fleet. Keep `allow` to the
registries you trust; a host that is an IP address, or a cluster-local
name not declared private, is refused. Anonymous Docker Hub pulls run out on a small estate,
so give `docker.io` a credential or a mirror:

```sh
kubectl -n boopd create secret generic boopd-image-pull \
  --from-literal=docker.io='user:access-token'
```

```yaml
boopd:
  security:
    effects: {enabled: true}
    images:
      enabled: true
      registries:
        docker.io:
          credentialsSecretRef: {name: boopd-image-pull, key: docker.io}
```

The scan worker mounts the pull credential, and each image Job's
`fetch` step gets a copy in a Secret the Job owns.

A registry on the LAN or in the cluster is refused at its private
address unless its block says `private: true`, and then only that host
name may be dialled there ([config.md § images](config.md#images)).
Both the scan worker, which resolves tags, and the image Jobs reach
it, so give each an egress rule. Setting
`security.networkPolicy.images` replaces the default, so keep the
public rule beside the new one:

```yaml
boopd:
  security:
    images:
      enabled: true
      registries:
        harbor.lan:
          private: true
          credentialsSecretRef: {name: boopd-image-pull, key: harbor.lan}
security:
  networkPolicy:
    images:
      - to:
          - ipBlock:
              cidr: 0.0.0.0/0
              except: [10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16]
        ports: [{port: 443, protocol: TCP}]
      - to: [{ipBlock: {cidr: 192.168.10.5/32}}]
        ports: [{port: 443, protocol: TCP}]
    # With security.networkPolicy.worker.enabled, add the same rule to
    # worker.egress.
```

**The classifier** sends release notes to a model, the only data that
leaves the cluster for it, and only from the scan worker, which alone
mounts the keys. With no classifier named in `usePublic`, `usePrivate`
or `shadow`, nothing is sent anywhere.

Jev starts in shadow (DESIGN-0011 § Migration / Rollout Plan): its
answers are stored and reported by the eval, not shown. Its key is a
TypeSafe API key in a Secret of your own, and the egress policy allows
`api.typesafe.ai` on 443 at public addresses:

```yaml
boopd:
  assessment:
    enabled: true
    classifiers:
      jev:
        provider: systemone
        model: jev-1.14.0
        maxSpendPerDay: 1.00
        allowPrivate: true # also your own packages; their notes go to TypeSafe
        apiKeySecretRef: {name: boopd-classifiers, key: typesafe}
    shadow: [jev]
```

**Langfuse** records each classifier call, shown or shadow, in a
Langfuse project: the model, tokens, cost, status and decision and, by
default, the request and the response the classifier was sent. Once a
pull request's outcome is final, it is pushed as a score on its
classifications' traces, so Langfuse shows which answers were right.
Like the classifiers' keys, the Langfuse secret key is mounted on the
scan worker only, and only the scan worker's policy reaches Langfuse,
by an egress rule the chart derives from the URL (a `<svc>.<ns>.svc`
host by namespace, any other host at public addresses):

```sh
kubectl -n boopd create secret generic boopd-langfuse \
  --from-literal=secret-key='sk-lf-...'
```

```yaml
boopd:
  assessment:
    langfuse:
      enabled: true
      url: https://langfuse.example.com
      projectId: cm4example
      publicKey: pk-lf-example
      secretKeySecretRef: {name: boopd-langfuse, key: secret-key}
      # captureContent: false   # metadata only
```

A Langfuse fault never fails a classification. What is and is not
recorded, the golden set as a Langfuse dataset and rolling back are in
[tracing.md](tracing.md).

## Metrics and alerts

The scan worker serves metrics on the metrics port of its Service,
`boopd-scan`:

- `boopd_scans_total` (by outcome and runner),
  `boopd_scan_duration_seconds`, `boopd_scan_tarball_bytes` and
  `boopd_sbom_components`;
- `boopd_match_duration_seconds`, `boopd_vulndb_age_seconds` (by
  runner) and `boopd_findings_total` (by kind and severity).

The policy metrics come from the boopd worker, which plans each run:
[policy.md § Metrics](policy.md#metrics).

With Langfuse on, `boopd_trace_spans_exported_total{pipeline="langfuse"}`
counts the calls exported, failed or dropped, and
`boopd_langfuse_scores_total` the outcome scores pushed
([tracing.md § Metrics](tracing.md#metrics-and-the-alert)).

With `prometheusRule.enabled`, `BoopdVulnDBStale` fires when a
database is older than 48h (`prometheusRule.alerts.vulnDBStale`
overrides it), and `BoopdTraceExportFailing` when a pipeline has failed
or dropped spans for 15 minutes.

## Known issues and open items

- **The runs quota and scan pods.** The runs ResourceQuota
  (`boopd.runs.maxConcurrent > 0`) covers every pod in the runs
  namespace, and the chart counts boopd-scan's pods in its `pods`.
  When they share it, the scan worker and the push API count as each
  Deployment's replicas plus one surge pod. When scans share it (the
  default, `boopd.scans.namespace` empty), so do their Jobs:
  `boopd.scans.maxConcurrent` (10 when unset) scan and image Jobs, a
  database or match Job per runner with a database, one effects match
  Job with effects on, and the bind Jobs. The quota's cpu and memory
  entries (`resourceQuota.hard`) do not grow for them; raise those
  yourself, or give scans a namespace of their own.
- **Runners share the scan Job's network.** Decided, not a gap: see
  [Network policies](#network-policies).
- **Not yet tested end to end (Blocked):**
  - a gate policy against GitHub (15.11): pull requests for exactly the
    release set and a tick releasing one need a real App and a scratch
    repository, a person's check;
  - the real scanner images in CI: the non-gating "Real Scanners" job
    has passed locally and not yet in CI.

## Rollback

Each feature turns off on its own: remove its setting and upgrade.
Turning off a later feature returns boopd to the behaviour of the one
before it; with effects and policies off, a run's Renovate config is
byte for byte what it was without them.

To turn scanning off entirely, set `security.enabled: false`, and
`importApi.enabled: false` with it (the render fails on the push API
without security), and upgrade:

- The scan worker, the push API, the grype volume, its bind Job, the
  scan NetworkPolicies and, with `security.artifactsSecret.create`, the
  bucket's Secrets are removed. The `security` block leaves `boopd.hcl`,
  so `/api/v1/capabilities` reports every security feature off, the UI
  hides its security pages, and the boopd worker stops sending
  annotation and policy rules to Renovate.
- What was recorded stays: the findings, SBOM and import tables, and
  the bucket's objects. Turning it back on resumes from them.
- The Temporal Schedules and workflows on the `boopd-scan` queue stay
  and wait for a worker. They resume when the scan worker returns. To
  remove them for good:

  ```sh
  temporal schedule delete --namespace boopd --schedule-id discovery/boop-scan
  temporal schedule delete --namespace boopd --schedule-id match/grype
  temporal workflow terminate --namespace boopd \
    --query 'TaskQueue="boopd-scan"' --reason 'security disabled'
  ```

  Delete any `import/<source>` Schedule the same way.
- The roles, the bucket and its Secrets are yours to remove. The roles
  own no objects, only grants, so as an admin of the database
  `DROP OWNED BY boopd_scan, boopd_import;` revokes those and
  `DROP ROLE boopd_scan, boopd_import;` removes them. A later migrate
  grants nothing to a role that does not exist.
