# boopd

![Version: 0.0.0-dev](https://img.shields.io/badge/Version-0.0.0--dev-informational?style=flat-square) ![Type: application](https://img.shields.io/badge/Type-application-informational?style=flat-square) ![AppVersion: 0.0.0-dev](https://img.shields.io/badge/AppVersion-0.0.0--dev-informational?style=flat-square)

boopd runs Renovate per repository with Temporal as the control plane

## Installing

The chart is published as an OCI artifact to GHCR alongside the
container image:

```sh
helm install boopd oci://ghcr.io/donaldgifford/charts/boopd
```

The image tag defaults to the chart's version, which is the release
without a leading `v` (`0.3.0` for `v0.3.0`), the tag the image is
published under. Set `image.tag` to pin another; it is used verbatim.

Render locally against the checked-out chart:

```sh
helm template boopd charts/boopd
```

## Configuration

App configuration flows to the container as environment variables:

- The chart manages `LISTEN_ADDR`, `METRICS_ADDR`, `LOG_LEVEL`, and
  `POD_NAME` from the `config` values.
- `configMap.data` and `secrets.stringData` are projected into a
  chart-managed ConfigMap/Secret and injected via `envFrom`.
- `extraEnv` appends raw env entries. Collisions with the
  chart-managed names fail the render.

`boopd.runs.maxConcurrent` (default 20) caps concurrent runs across
installations. The worker enforces it with a lease taken before a run
mints a token. The chart also renders a ResourceQuota on `pods` in the
runs namespace as a backstop. That quota covers every pod in the
namespace. When runs share the release namespace, the worker replicas
and the redis pod are added to it, but any other pod there takes a run's
slot. A dedicated runs namespace (`boopd.runs.namespace` with
`namespace.create`) avoids that. Set `maxConcurrent: 0` for no cap and no
quota. `resourceQuota.enabled` was removed after v0.2.1, and setting it
fails the render.

Optional monitoring integrations (`serviceMonitor.enabled`,
`prometheusRule.enabled`) are off by default and require the
Prometheus Operator CRDs in the cluster.

Tracing (`boopd.telemetry.tracing`) and Langfuse
(`boopd.assessment.langfuse`) are off by default. Tracing sends every
role's spans, the UI's and, while `jobs` is on, the Renovate and scan
Jobs' to an OTLP endpoint; Langfuse records boopd-scan's classifier
calls. The chart adds the egress rules from their URLs and, with
`prometheusRule.enabled`, the `BoopdTraceExportFailing` alert.
[docs/tracing.md](https://github.com/donaldgifford/boop/blob/main/docs/tracing.md)
covers enabling, what is recorded and rolling back.

## GitOps installs

The redis subchart generates its password on first install and keeps it
across `helm upgrade` through `lookup`. Argo CD, Flux with
post-rendering and kustomize render with `helm template`, where `lookup`
returns nothing, so the password would change on every sync and roll
redis and the worker each time.

Give the chart a password it does not generate:

```sh
kubectl -n boopd create secret generic boopd-redis-password \
  --from-literal=password="$(openssl rand -hex 32)"
```

```yaml
redis:
  auth:
    existingSecret: boopd-redis-password
    existingSecretKey: password # the default
```

The Secret holds only the password, and any characters are allowed. The
chart then renders no password Secret:

- An init container on the redis image hashes the password into redis's
  ACL file, in memory. The `renovate` user and its key prefix are the
  same as with the generated password.
- `boopd.hcl` gets `redis_url` for the subchart's Service and
  `redis_password_secret_ref` for the Secret. The worker puts the
  password into the URL, escaped, when it starts.

External Secrets, Sealed Secrets or SOPS can produce the same one-key
Secret. After rotating the password, restart redis and then the worker:
redis reads the ACL file only when it starts, and the worker reads the
password only when it starts. `just helm-template-stable` checks that two
renders with an existing Secret are identical.

### External Postgres

The chart runs no database, and migrations grant to roles that must
already exist. On an external Postgres such as Amazon RDS, the setup Job
creates them: it connects as the instance's admin and creates or updates
the database and the roles `boopd_owner`, `boopd_worker`, `boopd_ingest`
and `boopd_ro`. It is off by default and safe to run again.

```yaml
store:
  enabled: true
  existingSecret: boopd-store        # owner-dsn, worker-dsn, ingest-dsn, ro-dsn
  migrate:
    hook: argocd-sync                # migrate as a Sync hook, after the setup Job
  setup:
    enabled: true
    host: boopd.abc123.us-east-1.rds.amazonaws.com
    admin:
      existingSecret: boopd-db-admin # username, password
    roles:                           # each: username, password
      owner: {existingSecret: boopd-db-owner}
      worker: {existingSecret: boopd-db-worker}
      ingest: {existingSecret: boopd-db-ingest}
      ro: {existingSecret: boopd-db-ro}
```

Every password comes from a Secret you manage (External Secrets, Sealed
Secrets, SOPS); the chart generates none, so renders stay identical.

Under Argo CD one sync runs in this order:

| Wave | Object | Kind of resource |
| --- | --- | --- |
| `-3` (`store.setup.syncWave`) | the setup ConfigMap, NetworkPolicy and Job | plain |
| `-2` | the migrate ConfigMap and NetworkPolicy | `Sync` hook; plain |
| `-1` (`store.migrate.syncWave`) | the migrate Job | `Sync` hook |
| `0` | everything else | plain |

The setup Job is a plain resource, not a hook, so Argo CD does not run
it on every sync. Its name ends in a hash of its spec and
`store.setup.rotation`: a sync that changes neither leaves the finished
Job alone, and a change renders a new one. After rotating a password,
change `store.setup.rotation`. The Secrets must exist before wave `-3`.

`store.migrate.hook: argocd` (a `PreSync` hook) cannot be combined with
the setup Job and fails the render: `PreSync` finishes before any plain
resource is applied. With `hook: helm` the setup Job is a pre-install
and pre-upgrade hook ahead of migrate.

[docs/config.md](https://github.com/donaldgifford/boop/blob/main/docs/config.md#external-postgres-on-rds)
covers the DSNs, RDS Proxy, rotation and what the Job does not do.

## Requirements

| Repository | Name | Version |
|------------|------|---------|
|  | redis | 0.0.0-dev |

## Values

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| affinity | object | `{}` | Affinity rules |
| api.authz | object | See values.yaml | The authz file (docs/api.md): `owners` (group -> owner logins, or "*"), `operators` (groups allowed to POST actions) and `clients` (a machine client's azp -> groups). Rendered into a ConfigMap and mounted at /etc/boopd/authz.yaml; a change rolls the pods. |
| api.enabled | bool | `false` | Render the API Deployment, ServiceAccount, Service, PDB and authz ConfigMap. Needs store.enabled and boopd.api.auth. |
| api.httpRoute.annotations | object | `{}` | HTTPRoute annotations. |
| api.httpRoute.enabled | bool | `false` | Render a Gateway API HTTPRoute for the API's /api prefix. |
| api.httpRoute.hostnames | list | `[]` | HTTPRoute hostnames. |
| api.httpRoute.parentRefs | list | `[]` | Gateways to attach to. |
| api.ingress.annotations | object | `{}` | Ingress annotations. |
| api.ingress.className | string | `""` | Ingress class. |
| api.ingress.enabled | bool | `false` | Render an Ingress for the API (machine clients; the UI reaches the API in-cluster). |
| api.ingress.hosts | list | `[]` | Hosts: `[{host: boop-api.example.com}]`; each routes /api. |
| api.ingress.tls | list | `[]` | Ingress TLS entries. |
| api.networkPolicy.from | list | `[]` | More peers allowed to the listen port (an ingress controller). |
| api.networkPolicy.idp | list | TCP 443 to anywhere | Egress rules reaching the IdP (discovery and JWKS). |
| api.networkPolicy.metricsFrom | list | `[]` | Peers allowed to the metrics port: Prometheus. |
| api.networkPolicy.temporal | list | TCP 7233 to anywhere | Egress rules reaching Temporal. |
| api.pdb.enabled | bool | `true` | Render a PodDisruptionBudget for the API pods. |
| api.pdb.maxUnavailable | int | `1` | PDB maxUnavailable. |
| api.replicaCount | int | `2` | API replicas; stateless. |
| api.resources | object | `{}` | API container resources. |
| api.service.port | int | `8080` | API Service port, to the listen port. |
| api.service.type | string | `"ClusterIP"` | API Service type. |
| api.temporalOidc.clientId | string | `""` | OIDC client ID for the API. |
| api.temporalOidc.existingSecret | string | `""` | Secret with key `client-secret` for the API's OIDC client. |
| api.terminationGracePeriodSeconds | int | `30` | Above the API's drain of requests in flight. |
| args | list | `["worker","--config","/etc/boopd/boopd.hcl"]` | Container args. The default runs the worker role against the chart-rendered config file. |
| boopd | object | See values.yaml | boopd.hcl, rendered into the `<fullname>-config` ConfigMap and mounted read-only at /etc/boopd/boopd.hcl. The keys mirror the config file's blocks in camelCase (docs/config.md in the boop repository is the reference for every setting and its chart key); an empty or absent key leaves the file's default. |
| command | list | `[]` | Override the container command (default: image entrypoint) |
| config.logLevel | string | `"info"` | Log level (published as LOG_LEVEL) |
| config.metricsPort | int | `9090` | Container metrics port (published as METRICS_ADDR) |
| config.port | int | `8080` | Container HTTP port (published to the container as LISTEN_ADDR) |
| configMap.data | object | `{}` | Key/value pairs projected into a chart-managed ConfigMap and injected into the container via envFrom. Keys must not collide with the chart-managed env vars (LISTEN_ADDR, METRICS_ADDR, LOG_LEVEL, POD_NAME) — the render fails fast on collisions. |
| configMap.existingConfigMap | string | `""` | Use an existing ConfigMap for envFrom instead of rendering one |
| extraEnv | list | `[]` | Additional environment variables (must not collide with the chart-managed env vars — render fails fast) |
| extraObjects | list | `[]` | Extra manifests rendered with the release (passed through `tpl`), e.g. the App key Secret in a dev cluster. |
| extraVolumeMounts | list | `[]` | Additional volume mounts |
| extraVolumes | list | `[]` | Additional volumes |
| fullnameOverride | string | `""` | Override the full release name |
| image.pullPolicy | string | `"IfNotPresent"` | Image pull policy |
| image.repository | string | `"ghcr.io/donaldgifford/boopd"` | Container image repository |
| image.tag | string | `""` | Overrides the image tag, used verbatim (default: appVersion without a leading v) |
| imagePullSecrets | list | `[]` | Image pull secrets |
| importApi.enabled | bool | `false` | Render the push API's Deployment, ServiceAccount, Service and PDB. |
| importApi.httpRoute.annotations | object | `{}` | HTTPRoute annotations. |
| importApi.httpRoute.enabled | bool | `false` | Render a Gateway API HTTPRoute for /api/v1/imports. |
| importApi.httpRoute.hostnames | list | `[]` | HTTPRoute hostnames. |
| importApi.httpRoute.parentRefs | list | `[]` | Gateways to attach to. |
| importApi.ingress.annotations | object | `{}` | Ingress annotations. |
| importApi.ingress.className | string | `""` | Ingress class. |
| importApi.ingress.enabled | bool | `false` | Render an Ingress for the push API (pipelines outside the cluster). |
| importApi.ingress.hosts | list | `[]` | Hosts: `[{host: boop-imports.example.com}]`; each routes /api/v1/imports only. |
| importApi.ingress.tls | list | `[]` | Ingress TLS entries. |
| importApi.networkPolicy.from | list | `[]` | Peers allowed to the listen port (an ingress controller). |
| importApi.networkPolicy.https | list | TCP 443 to anywhere | Egress rules reaching the writers' issuers (discovery and JWKS) and the object store. |
| importApi.networkPolicy.metricsFrom | list | `[]` | Peers allowed to the metrics port: Prometheus. |
| importApi.networkPolicy.temporal | list | TCP 7233 to anywhere | Egress rules reaching Temporal. |
| importApi.pdb.enabled | bool | `true` | Render a PodDisruptionBudget for the push API pods. |
| importApi.pdb.maxUnavailable | int | `1` | PDB maxUnavailable. |
| importApi.replicaCount | int | `2` | Push API replicas; stateless. |
| importApi.resources | object | `{}` | Push API container resources. |
| importApi.service.port | int | `8080` | Push API Service port, to the listen port. |
| importApi.service.type | string | `"ClusterIP"` | Push API Service type. |
| importApi.temporalOidc.clientId | string | `""` | OIDC client ID for the push API. |
| importApi.temporalOidc.existingSecret | string | `""` | Secret with key `client-secret` for the push API's OIDC client. |
| importApi.terminationGracePeriodSeconds | int | `45` | Above the push API's 30s drain of pushes in flight. |
| ingest.enabled | bool | `false` | Render the ingest Deployment, ServiceAccount, Service and PDB. |
| ingest.httpRoute.annotations | object | `{}` | HTTPRoute annotations. |
| ingest.httpRoute.enabled | bool | `false` | Render a Gateway API HTTPRoute routing only `boopd.ingest.path`. |
| ingest.httpRoute.hostnames | list | `[]` | HTTPRoute hostnames. |
| ingest.httpRoute.parentRefs | list | `[]` | Gateways to attach to: `[{name: public-gateway, namespace: gateway-system, sectionName: https}]`. |
| ingest.ingress.annotations | object | `{}` | Ingress annotations. |
| ingest.ingress.className | string | `""` | Ingress class, e.g. tailscale. |
| ingest.ingress.enabled | bool | `false` | Render an Ingress routing only `boopd.ingest.path`. |
| ingest.ingress.hosts | list | `[]` | Hosts: `[{host: boop-hooks.example.com}]`. A host's `paths`, if listed, must be the ingest path. |
| ingest.ingress.tls | list | `[]` | Ingress TLS entries. |
| ingest.networkPolicy.from | list | `[]` | Peers (NetworkPolicyPeer list) allowed to the webhook port: the ingress controller or gateway. Empty admits none. |
| ingest.networkPolicy.metricsFrom | list | `[]` | Peers allowed to the metrics port: Prometheus. Empty admits none. |
| ingest.networkPolicy.temporal | list | TCP 7233 to anywhere | Egress rules (NetworkPolicyEgressRule list) reaching Temporal. With temporal.auth.oidc, add the token endpoint too (Keycloak's port, e.g. 8080): ingest fetches its own token. |
| ingest.pdb.enabled | bool | `true` | Render a PodDisruptionBudget for the ingest pods. |
| ingest.pdb.maxUnavailable | int | `1` | PDB maxUnavailable. |
| ingest.replicaCount | int | `2` | Ingest replicas; stateless, so two for a rollout without loss. |
| ingest.resources | object | `{}` | Ingest container resources. |
| ingest.service.port | int | `8080` | Ingest Service port, to the webhook port. |
| ingest.service.type | string | `"ClusterIP"` | Ingest Service type. |
| ingest.temporalOidc.clientId | string | `""` | OIDC client ID for ingest. |
| ingest.temporalOidc.existingSecret | string | `""` | Secret with key `client-secret` for ingest's OIDC client. |
| ingest.terminationGracePeriodSeconds | int | `30` | Above the 15s drain of deliveries in flight. |
| livenessProbe.httpGet.path | string | `"/healthz"` |  |
| livenessProbe.httpGet.port | string | `"http"` |  |
| livenessProbe.initialDelaySeconds | int | `5` |  |
| livenessProbe.periodSeconds | int | `15` |  |
| nameOverride | string | `""` | Override the chart name |
| namespace.create | bool | `false` | Render the runs namespace with the PodSecurity `restricted` labels (kept on uninstall). Otherwise label it yourself: `pod-security.kubernetes.io/enforce=restricted`. |
| networkPolicies.egress | object | See values.yaml | Egress rules (NetworkPolicyEgressRule list) per class. |
| networkPolicies.enabled | bool | `false` | Render one NetworkPolicy per egress class, selecting Job pods by the `boopd.dev/egress` label their profile sets. Each policy denies ingress and allows DNS plus the listed egress rules. Sandboxed pods are never selected: the sandbox's own policies cover them. |
| networkPolicies.provider | string | `"kubernetes"` | The cluster's network provider, for the sandbox egress policies: `cilium` (CiliumNetworkPolicy with toFQDNs, the only one that filters by host name), `kubernetes` (standard NetworkPolicy, 443 to public addresses) or `vpc-cni` (EKS: `kubernetes` plus the metadata address and the VPC CIDR denied). |
| nodeSelector | object | `{}` | Node selector |
| podAnnotations | object | `{}` | Pod annotations |
| podLabels | object | `{}` | Pod labels |
| podSecurityContext | object | `{"fsGroup":65532,"runAsGroup":65532,"runAsNonRoot":true,"runAsUser":65532,"seccompProfile":{"type":"RuntimeDefault"}}` | Pod security context. fsGroup makes the 0440 credential files readable by the nonroot worker. |
| prometheusRule.alerts | object | `{}` | Per-alert overrides: keys `replicasUnavailable`, `containerRestarting`, `runResourceExhausted`, `runOOMKilled`, `onboardingResult`, `reposStalled`, `budgetLow`, `scheduleStale`, `repoWriteFailed`, `sandboxNotReady`, `runsNeedSandbox`, `sandboxEgressDenied` and, with security.enabled, `vulnDBStale` (BoopdVulnDBStale, a database older than 48h) and, with tracing or Langfuse on, `traceExportFailing`, each accepting `enabled`, `for`, `severity`, and `threshold`. |
| prometheusRule.enabled | bool | `false` | Create the PrometheusRule: the generic DeploymentReplicasUnavailable and ContainerRestarting, plus BoopdRunResourceExhausted (disk-space, out-of-memory), BoopdRunOOMKilled, BoopdOnboardingResult, BoopdReposStalled, BoopdBudgetLow, BoopdScheduleStale (updates held by a Renovate schedule for over eight days) and BoopdRepoWriteFailed (runs that push and then fail, twice in a row). With sandbox.enabled: BoopdSandboxNotReady (with checkRuntimeClass), BoopdRunsNeedSandbox and, with networkPolicies.provider cilium, BoopdSandboxEgressDenied from Hubble's hubble_drop_total (needs the drop metric with labelsContext=source_namespace). With security.enabled: BoopdVulnDBStale. With tracing or Langfuse on: BoopdTraceExportFailing (failed or dropped spans for 15m). |
| prometheusRule.labels | object | `{}` | Additional labels (e.g., to match Prometheus operator `ruleSelector`). |
| rbac.create | bool | `true` | Create the worker's Role and RoleBinding in the runs namespace: jobs create/get/list/watch/patch/delete, pods get/list/watch, pods/log get, secrets create/get/delete (no list); with sandbox.enabled, events list, and with sandbox.checkRuntimeClass a ClusterRole with get on the sandbox's one RuntimeClass. |
| readinessProbe.httpGet.path | string | `"/readyz"` |  |
| readinessProbe.httpGet.port | string | `"http"` |  |
| readinessProbe.initialDelaySeconds | int | `5` |  |
| readinessProbe.periodSeconds | int | `10` |  |
| redis.auth.existingSecret | string | `""` | A Secret you manage holding the renovate user's password. When set, the chart renders no password Secret: an init container hashes the password into redis's ACL file, and boopd builds the Redis URL from it. Use this for GitOps (Argo CD, Flux, kustomize): without it the password comes from `lookup`, which is empty under `helm template`, so it rotates on every render. |
| redis.auth.existingSecretKey | string | `"password"` | Key inside existingSecret holding the password. |
| redis.enabled | bool | `true` | Run the redis subchart. |
| redis.keyPrefix | string | `"renovate:"` | Key prefix the ACL user is limited to; also Renovate's `redisPrefix` unless boopd.renovate.global sets one. |
| redis.maxmemory | string | `"256mb"` | Memory cap; keys are evicted least-recently-used beyond it. |
| redis.resources | object | `{"limits":{"cpu":"500m","memory":"300Mi"},"requests":{"cpu":"50m","memory":"300Mi"}}` | Resources; keep the memory limit above maxmemory. |
| replicaCount | int | `2` | Worker replicas. A fixed, small count (ADR-0008 as amended by ADR-0009): runs are Jobs, so the worker never scales with load. |
| resourceQuota.extraPods | int | `0` | Pods the chart does not manage that share the release namespace (a CNPG instance, a sidecar Deployment), added to the quota's `pods` when runs share it. Ignored with a dedicated `boopd.runs.namespace`. |
| resourceQuota.hard | object | `{}` | Extra `spec.hard` entries, e.g. `limits.memory`. |
| resources | object | `{"limits":{"cpu":"500m","memory":"256Mi"},"requests":{"cpu":"100m","memory":"128Mi"}}` | Container resource requests and limits |
| revisionHistoryLimit | int | `3` | Number of old ReplicaSets retained for rollback. Defaults to 3 to keep the kubectl `get rs` view tidy; bump if you need more rollback headroom. Kubernetes default is 10. |
| sandbox.checkRuntimeClass | bool | `true` | Check the RuntimeClass exists before each sandboxed run and every minute (boopd_sandbox_ready). Needs a ClusterRole with `get` on that one RuntimeClass; false omits it, and a missing RuntimeClass shows as the pod being refused instead. |
| sandbox.egress.allowCIDRs | list | `[]` | Narrow 443 to these ranges (GitHub's published ones, for example) instead of every public address. |
| sandbox.egress.clusterCIDRs | list | `[]` | The cluster's pod and service CIDRs, denied too when they are outside the ranges above. |
| sandbox.egress.denyCIDRs | list | `["10.0.0.0/8","172.16.0.0/12","192.168.0.0/16","127.0.0.0/8","169.254.0.0/16","100.64.0.0/10"]` | Ranges 443 may never reach: private, loopback, link-local (metadata included) and CGNAT. |
| sandbox.egress.dns | object | `{"namespace":"kube-system","podLabels":{"k8s-app":"kube-dns"}}` | Where DNS is: the namespace and pod labels of the cluster DNS. |
| sandbox.egress.vpcCIDR | string | `""` | `vpc-cni` only, required there: the VPC CIDR, denied with the metadata address. |
| sandbox.egressAllow | list | `["github.com","api.github.com","codeload.github.com","objects.githubusercontent.com","release-assets.githubusercontent.com","ghcr.io"]` | Host names every sandboxed run may reach on 443; a profile's `egressAllow` adds to them. `*.` wildcards allowed. Only `cilium` filters by name. |
| sandbox.enabled | bool | `false` | Render the sandbox block and its objects. |
| sandbox.floorAdd | list | `[]` | Renovate managers to sandbox in addition to the built-in floor. |
| sandbox.floorMode | string | `"report"` | `report`: a repository the floor would sandbox runs as an ordinary Job, logged with would_sandbox=true. `enforce`: it runs sandboxed, and ordinary runs force the floor managers off. |
| sandbox.nodeSelector | object | `{}` | Optional dedicated nodes for sandboxed Jobs, on top of the RuntimeClass's scheduling. |
| sandbox.overhead | object | `{"cpu":"250m","memory":"250Mi"}` | The RuntimeClass's pod overhead, added per run to the runs quota's cpu and memory entries (`resourceQuota.hard`) when set. |
| sandbox.pendingTimeout | string | `""` | How long a sandboxed pod may take to reach Running, VM boot included. Empty is runs.pendingTimeout + 60s. |
| sandbox.runtimeClass | string | `"kata"` | The RuntimeClass sandboxed pods run under (Kata); placement comes from it. The cluster must have it; the chart does not create it. |
| sandbox.serviceAccount.create | bool | `true` | Create the sandboxed Jobs' ServiceAccount: no token mounted, no bindings. |
| sandbox.serviceAccount.name | string | `"boopd-sandbox"` | Its name, written into boopd.hcl as `service_account`. |
| sandbox.tokenPermissions | object | `{}` | The sandboxed run's token permissions, each `read` or `write`. Empty keeps boopd's default set (docs/config.md); `workflows`, `administration` and `secrets` are refused. |
| sandbox.tolerations | list | `[]` | Tolerations for those nodes (`key`, `operator`, `value`, `effect`, `tolerationSeconds`). |
| secrets.create | bool | `true` | Create the Secret resource (false = use existingSecret) |
| secrets.existingSecret | string | `""` | Name of an existing Secret for envFrom (when create=false) |
| secrets.stringData | object | `{}` | Key/value pairs projected into the chart-managed Secret (stringData) and injected via envFrom. Same collision guard as configMap.data. |
| security.artifactsSecret.accessKeyId | string | `""` | The access key ID (`access_key_id`). |
| security.artifactsSecret.create | bool | `false` | Create the Secret from the two keys below in the release namespace and the scan namespace. Prefer an existing Secret where values are not kept secret. |
| security.artifactsSecret.secretAccessKey | string | `""` | The secret access key (`secret_access_key`). |
| security.enabled | bool | `false` | Turn the security data and the scanners on. |
| security.image.pullPolicy | string | `"IfNotPresent"` |  |
| security.image.repository | string | `"ghcr.io/donaldgifford/boopd-scan"` | The boopd-scan image; its tag follows the chart's version. |
| security.image.tag | string | `""` | Overrides the chart's appVersion. |
| security.networkPolicy.enabled | bool | `true` | Render the scan Jobs' egress policies (DESIGN-0007 § Components): pods labelled boopd.dev/scan-egress=restricted (scan and match Jobs: GitHub and the object store) and =vulndb (the database Job: also the database host). Each denies ingress and allows DNS plus the rules below. |
| security.networkPolicy.images | list | `[{"ports":[{"port":443,"protocol":"TCP"}],"to":[{"ipBlock":{"cidr":"0.0.0.0/0","except":["10.0.0.0/8","100.64.0.0/10","127.0.0.0/8","169.254.0.0/16","172.16.0.0/12","192.168.0.0/16"]}}]}]` | Egress rules for image Jobs (DESIGN-0012), rendered with boopd.security.images.enabled: registries over 443 at public addresses only. Add a rule for the object store, or for a registry or mirror at a private address (one declared `private: true` in boopd.security.images.registries), e.g. `{to: [{ipBlock: {cidr: 192.168.10.5/32}}], ports: [{port: 443, protocol: TCP}]}` for a LAN registry, or a namespaceSelector and podSelector with its port for an in-cluster one. Setting this replaces the default, so keep the public rule beside it. |
| security.networkPolicy.restricted | list | `[{"ports":[{"port":443,"protocol":"TCP"}]}]` | Egress rules for scan and match Jobs. Narrow to GitHub's and the object store's addresses where the provider allows. |
| security.networkPolicy.vulndb | list | `[{"ports":[{"port":443,"protocol":"TCP"}]}]` | Egress rules for the database Job. |
| security.networkPolicy.worker | object | `{"egress":[],"enabled":false}` | The scan worker's own egress policy (IMPL-0007 17.11), off by default: with `enabled`, DNS, the rules in `egress`, and each classifier endpoint's port at its host (an in-cluster Service's namespace, an IP address, else public addresses) and nothing else. |
| security.networkPolicy.worker.egress | list | `[]` | What else the scan worker reaches: Temporal, Postgres, the object store, GitHub and the Kubernetes API. |
| security.replicaCount | int | `2` | Scan worker replicas: a fixed small count, as the Renovate worker. |
| security.resources | object | `{}` | Scan worker container resources. |
| security.terminationGracePeriodSeconds | int | `3600` | Above the scan activity's StartToClose (58m), so a draining pod finishes its scan. |
| security.trivyImage | string | `"ghcr.io/donaldgifford/boop-trivy"` | boop-trivy, the trivy runner's default image (tag: the chart's version) when boopd.runners.trivy.image is empty. |
| security.vulnDB | object | `{"bindJob":{"enabled":true,"resources":{"limits":{"cpu":"100m","memory":"64Mi"},"requests":{"cpu":"10m","memory":"16Mi"}}},"storageClassName":""}` | The vulnerability database volumes, one per match runner with a `db` block (`boopd-scan-<runner>-db`), sized by its `volumeSize`. |
| security.vulnDB.bindJob.enabled | bool | `true` | Render a Job per volume whose pod mounts it read-only and exits, so a `WaitForFirstConsumer` claim binds at install and `helm --wait` does not wait for the first database Job. Harmless on an `Immediate` class. |
| security.vulnDB.bindJob.resources | object | `{"limits":{"cpu":"100m","memory":"64Mi"},"requests":{"cpu":"10m","memory":"16Mi"}}` | The bind pod's resources, for a quota with cpu or memory entries. |
| security.vulnDB.storageClassName | string | `""` | StorageClass; empty uses the cluster default. |
| securityContext | object | `{"allowPrivilegeEscalation":false,"capabilities":{"drop":["ALL"]},"readOnlyRootFilesystem":true,"runAsNonRoot":true,"runAsUser":65532}` | Container security context (65532 = distroless nonroot uid) |
| service.httpPort | int | `80` | HTTP port |
| service.metricsPort | int | `9090` | Metrics port |
| service.type | string | `"ClusterIP"` | Service type |
| serviceAccount.annotations | object | `{}` | Annotations for the ServiceAccount |
| serviceAccount.create | bool | `true` | Create a ServiceAccount |
| serviceAccount.name | string | `""` | Override the ServiceAccount name |
| serviceMonitor.enabled | bool | `false` | Create Prometheus ServiceMonitors: the worker's, and ingest's, the API's and the scan worker's when those roles are enabled. The UI serves no metrics. |
| serviceMonitor.interval | string | `"30s"` | Scrape interval |
| serviceMonitor.labels | object | `{}` | Additional labels for ServiceMonitor |
| store.enabled | bool | `false` | Record events and projections from the worker and ingest; needed by the API. |
| store.existingSecret | string | `""` | Secret with the four DSNs (keys below). Required with enabled. |
| store.keys | object | owner-dsn, worker-dsn, ingest-dsn, ro-dsn, scan-dsn, import-dsn | The Secret's key per Postgres role; `scan` and `import` are boopd-scan's, read only with security.enabled. |
| store.migrate.activeDeadlineSeconds | int | `600` | Deadline of one migrate run, in seconds. |
| store.migrate.backoffLimit | int | `2` | Retries of the migrate Job. |
| store.migrate.hook | string | `"helm"` | `helm` (pre-install/pre-upgrade hooks), `argocd` (a PreSync hook) or `argocd-sync` (a Sync hook at `syncWave`, which lets the setup Job run first). Either way the migration finishes before the roles roll. |
| store.migrate.resources | object | `{}` | Migrate container resources. |
| store.migrate.syncWave | int | `-1` | With `argocd-sync`, the migrate Job's sync wave; its ConfigMap is one lower. Must be negative: the workloads sync at wave 0. |
| store.networkPolicy.ro | list | TCP 5432 to anywhere | Egress rules to the API's database service: CNPG's `-ro` with replicas, `-r` or `-rw` on a single instance (`-ro` has no endpoints there). |
| store.networkPolicy.rw | list | TCP 5432 to anywhere | Egress rules (NetworkPolicyEgressRule list) to the read-write service (CNPG's `-rw`): ingest and migrate. The worker has no policy of its own. |
| store.setup.activeDeadlineSeconds | int | `300` | Deadline of one setup run, in seconds. |
| store.setup.admin.existingSecret | string | `""` | Secret with the admin's credentials (on RDS the master user). Required. |
| store.setup.admin.passwordKey | string | `"password"` | Key of the admin's password. |
| store.setup.admin.usernameKey | string | `"username"` | Key of the admin's username. |
| store.setup.adminDatabase | string | `"postgres"` | The database the admin connects to first. |
| store.setup.backoffLimit | int | `3` | Retries of the setup Job. |
| store.setup.database | string | `"boopd"` | The store's database, created when missing and given to boopd_owner. |
| store.setup.enabled | bool | `false` | Render the setup Job. Needs `store.enabled`, and `store.migrate.hook` `helm` or `argocd-sync`. |
| store.setup.host | string | `""` | The instance's host. Required. On RDS this is the instance endpoint, never RDS Proxy. |
| store.setup.image.digest | string | `""` | Setup image digest (`sha256:...`), appended to the tag when set. |
| store.setup.image.pullPolicy | string | `"IfNotPresent"` | Setup image pull policy. |
| store.setup.image.repository | string | `"postgres"` | Setup image repository: any image with `psql` and `pg_isready` 15 or later. |
| store.setup.image.tag | string | `"18.4"` | Setup image tag. |
| store.setup.networkPolicy.egress | list | `[]` | With `networkPolicies.enabled`, the egress rules (NetworkPolicyEgressRule list) of the setup pod, beside DNS. Empty allows TCP `store.setup.port` to anywhere. |
| store.setup.port | int | `5432` | The instance's port. |
| store.setup.resources | object | `{}` | Setup container resources. |
| store.setup.roles.import.existingSecret | string | `""` | Secret with boopd_import's credentials. Required with security.enabled. |
| store.setup.roles.import.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.import.usernameKey | string | `"username"` | Key of the username, which must be `boopd_import`. |
| store.setup.roles.ingest.existingSecret | string | `""` | Secret with boopd_ingest's credentials. Required. |
| store.setup.roles.ingest.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.ingest.usernameKey | string | `"username"` | Key of the username, which must be `boopd_ingest`. |
| store.setup.roles.owner.existingSecret | string | `""` | Secret with boopd_owner's credentials. Required. |
| store.setup.roles.owner.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.owner.usernameKey | string | `"username"` | Key of the username, which must be `boopd_owner`. |
| store.setup.roles.ro.existingSecret | string | `""` | Secret with boopd_ro's credentials. Required. |
| store.setup.roles.ro.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.ro.usernameKey | string | `"username"` | Key of the username, which must be `boopd_ro`. |
| store.setup.roles.scan.existingSecret | string | `""` | Secret with boopd_scan's credentials. Required with security.enabled. |
| store.setup.roles.scan.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.scan.usernameKey | string | `"username"` | Key of the username, which must be `boopd_scan`. |
| store.setup.roles.worker.existingSecret | string | `""` | Secret with boopd_worker's credentials. Required. |
| store.setup.roles.worker.passwordKey | string | `"password"` | Key of the password. |
| store.setup.roles.worker.usernameKey | string | `"username"` | Key of the username, which must be `boopd_worker`. |
| store.setup.rotation | string | `""` | Any string; changing it renders a new Job under `argocd-sync`. Change it after a password rotation so the roles get the new passwords, and to run the Job again after one failed for a reason outside its spec (a Secret's content, the network): a failed Job keeps its name and Argo CD does not re-create it. |
| store.setup.sslmode | string | `"require"` | libpq `sslmode` of the admin's connection: `disable`, `allow`, `prefer` or `require`. RDS with `rds.force_ssl=1` needs `require`. The `verify-*` modes need a CA bundle the Job cannot mount yet. |
| store.setup.statementTimeout.ingest | string | `""` | boopd_ingest's statement timeout; empty for none. |
| store.setup.statementTimeout.ro | string | `"5s"` | boopd_ro's statement timeout, the one migration 0003 asks for. |
| store.setup.statementTimeout.worker | string | `""` | boopd_worker's statement timeout; empty for none. |
| store.setup.syncWave | int | `-3` | With `argocd-sync`, the sync wave of the Job, its ConfigMap and its NetworkPolicy. Must be below the migrate ConfigMap's wave (`store.migrate.syncWave` minus one). |
| store.setup.waitTimeoutSeconds | int | `120` | How long to wait for the instance to accept connections, in seconds. |
| temporal.address | string | `""` | Frontend `host:port`. Required. |
| temporal.auth.oidc | object | `{"audience":"","clientId":"","existingSecret":"","scopes":[],"tokenUrl":""}` | Authenticate with a bearer token from an OAuth2 client-credentials grant (Keycloak and the like) instead of mTLS. The token is cached and renewed a minute before it expires. |
| temporal.auth.oidc.audience | string | `""` | `audience` parameter, for IdPs that take one. Keycloak sets the audience with a client-scope mapper instead. |
| temporal.auth.oidc.clientId | string | `""` | OAuth2 client ID. |
| temporal.auth.oidc.existingSecret | string | `""` | Secret holding the client secret under `client-secret`. Mounted as a file, never an env var. |
| temporal.auth.oidc.scopes | list | `[]` | Scopes to request. |
| temporal.auth.oidc.tokenUrl | string | `""` | The IdP's token endpoint, e.g. `https://keycloak/realms/<realm>/protocol/openid-connect/token`. |
| temporal.namespace | string | `"boopd"` | Temporal namespace. |
| temporal.taskQueue | string | `"boopd"` | Task queue the worker polls. |
| temporal.tls.caSecret | string | `""` | Secret with only `ca.crt`: verify the frontend's certificate without presenting one, for `auth.oidc` against a private CA. Empty with OIDC uses the system roots. |
| temporal.tls.disabled | bool | `false` | Plaintext to the frontend (TEMPORAL_TLS_DISABLED). Only for a cluster-internal frontend that serves no TLS; with `auth.oidc` the bearer token is then readable on the wire, and the worker logs a warning. |
| temporal.tls.existingSecret | string | `""` | Secret with `tls.crt`, `tls.key` and (optionally) `ca.crt` for mTLS. Mounted into the worker only. |
| temporal.tls.serverName | string | `""` | Server name to verify the frontend certificate against. |
| terminationGracePeriodSeconds | int | `3600` | Seconds Kubernetes waits after SIGTERM. Must exceed the RunRenovate StartToClose (58m) so a draining worker lets in-flight runs reach their soft deadlines (DESIGN-0001 § Worker shutdown). |
| tolerations | list | `[]` | Tolerations |
| ui.enabled | bool | `false` | Render the UI Deployment, ServiceAccount, Service and PDB. |
| ui.existingSecret | string | `""` | Secret with `client-secret` (the boopd-ui OIDC client) and `session-keys` (comma-separated, 32+ bytes each, newest first). Required. |
| ui.extraEnv | list | `[]` | Extra env for the BFF, e.g. NODE_EXTRA_CA_CERTS for an IdP under a private CA (with extraVolumes and extraVolumeMounts). |
| ui.extraVolumeMounts | list | `[]` | Extra volume mounts for the BFF container. |
| ui.extraVolumes | list | `[]` | Extra volumes for the UI pod. |
| ui.httpRoute.annotations | object | `{}` | HTTPRoute annotations. |
| ui.httpRoute.enabled | bool | `false` | Render a Gateway API HTTPRoute for the UI. |
| ui.httpRoute.hostnames | list | `[]` | HTTPRoute hostnames. |
| ui.httpRoute.parentRefs | list | `[]` | Gateways to attach to. |
| ui.image.pullPolicy | string | `"IfNotPresent"` | UI image pull policy. |
| ui.image.repository | string | `"ghcr.io/donaldgifford/boopd-ui"` | UI image repository. |
| ui.image.tag | string | `""` | UI image tag; empty uses the chart's appVersion (lockstep). |
| ui.ingress.annotations | object | `{}` | Ingress annotations. |
| ui.ingress.className | string | `""` | Ingress class, e.g. tailscale. |
| ui.ingress.enabled | bool | `false` | Render an Ingress for the UI. |
| ui.ingress.hosts | list | `[]` | Hosts: `[{host: boop.example.com}]`. |
| ui.ingress.tls | list | `[]` | Ingress TLS entries. |
| ui.links | list | `[]` | The sidebar's external links: `[{label: Grafana, url: https://...}]`. |
| ui.networkPolicy.from | list | `[]` | Peers allowed to the UI port: the ingress controller or gateway. |
| ui.networkPolicy.idp | list | TCP 443 to anywhere | Egress rules reaching the IdP (discovery, token, revocation). |
| ui.oidc.authorizationParams | object | `{}` | Extra authorize parameters, e.g. `{audience: boopd-api}`. |
| ui.oidc.clientId | string | `"boopd-ui"` | The confidential client (OIDC_CLIENT_ID). |
| ui.oidc.issuer | string | `""` | The issuer (OIDC_ISSUER). Required. |
| ui.oidc.scopes | list | `[]` | Scopes; empty keeps the BFF's default. |
| ui.oidc.tokenAuthMethod | string | `""` | `client_secret_post` or `client_secret_basic`; empty keeps the BFF's default. |
| ui.pdb.enabled | bool | `true` | Render a PodDisruptionBudget for the UI pods. |
| ui.pdb.maxUnavailable | int | `1` | PDB maxUnavailable. |
| ui.publicURL | string | `""` | The UI's public origin (PUBLIC_URL): https, the redirect URI's base; http only on localhost (the e2e). Required. |
| ui.replicaCount | int | `2` | UI replicas; sessions are sealed cookies, so any replica serves. |
| ui.resources | object | See values.yaml | UI container resources. |
| ui.service.port | int | `80` | UI Service port, to the BFF's 3000. |
| ui.service.type | string | `"ClusterIP"` | UI Service type. |
| ui.sessionTTL | string | `""` | A session's absolute end (UI_SESSION_TTL); empty keeps 8h. |
| worker.buildId | string | `""` | Worker deployment build ID (TEMPORAL_BUILD_ID); empty uses image.tag, then appVersion without a leading v. |

## Development

Chart linting, unit tests, and docs generation are wired into the
repo task runner:

```sh
just helm-lint       # helm lint + ct lint
just helm-unittest   # helm-unittest suite in tests/
just helm-docs       # regenerate this README from README.md.gotmpl
```

----------------------------------------------
Autogenerated from chart metadata using [helm-docs v1.14.2](https://github.com/norwoodj/helm-docs/releases/v1.14.2)
