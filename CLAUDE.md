# CLAUDE.md

Per-repo orientation for `donaldgifford/boop`.

## What this is

`boop` runs Renovate per repository with Temporal as the control plane.
The service is `boopd`. It is a separate product from
`donaldgifford/renovate-operator` (the kubebuilder/CRD option) and does
not have to match it.

**Read [INV-0001](docs/investigation/0001-temporal-as-the-renovate-control-plane.md)
first**, starting with its "Handoff: starting boop" section. It is the
founding document: workflow shapes, execution model, spike scope and
success criteria, and the Renovate behaviours the process builder must
reproduce.

### Decisions already made

Do not re-open these without a new document that says why:

- Temporal is the control plane. No hand-built queue, scheduler or
  leader election.
- One `RepoWorkflow` per repository (ID `repo/<platform>/<repo id>`),
  one `InstallationWorkflow` per installation, a `DiscoveryWorkflow` on a
  Temporal Schedule.
- Execution: each run is a Kubernetes Job created by the `RunRenovate`
  activity from the upstream Renovate image (ADR-0009, superseding
  ADR-0003's worker pool). The Job pod holds one repository-scoped token
  and nothing else; the worker holds the App key and a namespaced Role for
  Jobs, Pods, logs and Secrets. An ecosystem profile (config, not a CRD)
  picks the pod overlay and Renovate overrides per repository; Python gets
  the strict one (DESIGN-0001).
- No CRDs. Config is an HCL file shipped with the chart, decoded with
  `hclkit` (`github.com/donaldgifford/hclkit` today, `x/hclkit` after
  ADR-0007's Phase 0) (IMPL-0001 OQ2).
- Tests lean on end-to-end runs: a k3d cluster locally (`just e2e`) and
  in CI, with stub Renovate and GitHub images. Mocks and unit tests cover
  what e2e cannot reach cheaply (IMPL-0001 OQ3).
- A repository is onboarded only if it contains a Renovate config file,
  which repo-guardian writes. Any of Renovate's GitHub config file names
  counts (`renovate.json5` in practice), parsed as JSON5 (DESIGN-0001 OQ3,
  amended 2026-10-12). Renovate's own onboarding is off.
- Postgres store behind an HTTP API and UI, but not in the spike. Where
  each piece of data lives is decided in the DESIGN after the spike.
- Naming: repository `boop`, service `boopd` (binary, image, chart,
  Temporal namespace), bot `boop-bot` (GitHub App).
  `boop-bot` is used by `boopd` only, so `/rate_limit` readings reflect
  only its spend.
- GitHub only (github.com, App auth). No Forgejo; renovate-operator
  covers it.
- Scaling (ADR-0008):
  - workflows scale with the repository count;
  - concurrent runs are capped by each installation's budget, discovered
    from `/rate_limit` for REST and GraphQL and never configured, and
    across installations by `runs.max_concurrent` through a
    `CapacityWorkflow` lease (DESIGN-0001 OQ12 as amended by IMPL-0002);
  - admitted runs are Jobs; nothing else scales. The `boopd` worker runs a
    fixed, small replica count (ADR-0008 as amended by ADR-0009).
- Scanners (SBOMs and findings) are part of this repository, chart and
  release, as a second binary and image, `boopd-scan`, with their own
  read-only GitHub Apps, task queue (`boopd-scan`) and database role.
  Off by default behind the chart value `security.enabled` (ADR-0010 as
  amended 2026-12-02). Designed in DESIGN-0006 to DESIGN-0013, planned
  in IMPL-0007 and built through its Phase 21; the homelab rollouts
  (Phase 22) are a person's.
- Shared code goes to `donaldgifford/x` (one Go module, versioned
  together) in Phase 0, after the spike. The spike copies.

### Spike status

The checklist is [IMPL-0001](docs/impl/0001-boopd-spike-temporal-control-plane-job-per-run-discovery-and.md):
phases with tasks, success criteria and the implementation open questions.
Check tasks off there as they land. The summary below tracks INV-0001
§ "First steps, in order":

1. Repo, module, tooling — done (Go 1.27.5; `go.mod` and `mise.toml` pin it).
2. Investigation in `docs/`, this file — done.
3. `internal/platform` copied from renovate-operator `0183661` — done.
   Changes: Forgejo client dropped, lint fixes (`%w: %w` wrapping,
   formatting).
4. Process builder — done: `internal/jobspec` ported from renovate-operator
   `0183661` (one repository per Job, profile overlay, owned token Secret)
   with the env-table behaviour tests.
5. Temporal plumbing and budget entity — done: `internal/temporal`
   (config, mTLS/OIDC, dial, worker versioning, schedules, SDK metric
   views, dev-server test helper), `internal/workflows` (names, priority
   presets, `InstallationWorkflow`) and `internal/activities`
   (`AcquireBudget`) ported from repo-guardian `feat/impl-0028-controls-foundations` @ `d1f20a0`.
   Changes: one task queue and worker deployment (`boopd`); the budget is
   discovered from `/rate_limit` by a `ReadRateLimit` activity the entity
   runs itself, tracks `core` and `graphql`, counts open leases against
   the per-resource EWMA, caps concurrent runs and honours a
   secondary-limit `retryAt` (DESIGN-0001 § InstallationWorkflow).
6. Activities — done (IMPL-0001 Phase 5): `ListInstallations`,
   `DiscoverInstallation`, `CheckRepo`, `ReadRateLimit`, `RunRenovate`
   with classification, run metrics; e2e in k3d against
   `test/fakegithub`. Workflows and the worker role — done (Phase 6):
   `RepoWorkflow` (convergence table, absence check, ContinueAsNew),
   `DiscoveryWorkflow` on per-App schedules, search attributes,
   `internal/observability` (slog, Prometheus exporter, health) and
   `boopd worker`, with the worker e2e.
7. Chart — done (IMPL-0001 Phase 7): `charts/boopd` runs the worker
   (two replicas, grace period above StartToClose), renders `boopd.hcl`
   from `.Values.boopd` into a ConfigMap, a Role with the design's verbs
   (plus `patch` on jobs to unsuspend), worker-only credential mounts,
   the Temporal block from repo-guardian, optional restricted namespace,
   runs quota and egress NetworkPolicies, and a local `redis` subchart.
   The chart e2e is the CI gate. No custom Renovate image; Jobs run the
   upstream one. Deferred to a human: the `just k3d-install` run against
   a scratch repository (7.9) and the homelab deploy (7.10).
8. Run the success criteria; record results in a new investigation.

Sibling checkouts used as sources: `~/code/renovate-operator`,
`~/code/repo-guardian` (`feat/impl-0028-controls-foundations`), `~/code/x`.

### Scaffold note

The rest of this file, along with the Dockerfile and the chart, comes
from the generic service template. The distroless image and the
`LISTEN_ADDR`/probe contract fit the worker and API roles. Renovate runs
use the upstream image in Jobs (ADR-0009), so the image stays; the chart
gains RBAC and profiles in step 7.

The container image and the chart are published together as OCI
artifacts on every release.

- Service entrypoint under `cmd/boopd/`; library code under
  `internal/` (private to the module).
- Built into a distroless container via `docker buildx bake`
  (`docker-bake.hcl` defines the local / ci / release targets).
- Helm chart in `charts/boopd/` with helm-unittest suites in
  `tests/` — the chart is the deployment contract, not an afterthought.

## Layout

```text
cmd/boopd/                # main package: `boopd worker`, `boopd ingest`, `boopd api`, `boopd migrate`, `boopd store rebuild`, `boopd config validate`
cmd/boopd-scan/           # second main package (ADR-0010, IMPL-0007 OQ11): `boopd-scan worker` (the scan Apps on the boopd-scan queue), `import`, `import-api`, and the Job steps `fetch`, `exec`, `tools`, `upload`, `fetch-image`, `match-fetch`, `match`, `match-upload`; Dockerfile stage and bake target `boopd-scan`
internal/                 # library code; not importable outside this module
internal/platform/        # GitHub discovery, config probe, token minting
internal/temporal/        # Temporal client config, worker, versioning, schedules
internal/workflows/       # deterministic workflow code; InstallationWorkflow budget and CapacityWorkflow run-cap entities; boopd-scan's ScanWorkflow, MatchWorkflow, ImportWorkflow, ImportPushWorkflow, EffectWorkflow, ImageScanWorkflow, AssessWorkflow
internal/activities/      # side effects, registered by name: discovery, CheckRepo, ReadRateLimit, AcquireBudget, AcquireCapacity, RunRenovate, PlanRun (with the security policy)
internal/observability/   # slog logger, OTel meter provider + Prometheus exporter, boopd metric set, /healthz and /readyz
internal/worker/          # worker role: search attributes, register, start, promote, schedules, readiness, graceful stop; RunScan is boopd-scan's worker on the boopd-scan queue
api/                      # the v1 contract: openapi.yaml (embedded as api.Spec), vacuum ruleset, oapi-codegen config
internal/api/             # API role (DESIGN-0004): strict server for api/openapi.yaml, OIDC authn, authz file, problem, cursor, reads, security reads, capabilities, recheck, estate, status page, Run; gen/ is generated, apitest/ and oidctest/ are the contract harness
internal/ingest/          # ingest role (DESIGN-0003): signature check, typed payloads, routing table (and the scan App's), delivery records, StoreSink, handler, assess asks, Run
internal/jobspec/         # Job + env builder for one Renovate run (ported from renovate-operator); boopd-scan's scan, match, database and image Jobs
internal/config/          # HCL config file via hclkit: decode, defaults, validation, secrets, BuildInput
internal/profiles/        # pure profile resolver: extends + managers -> strictest profile
internal/kube/            # Job lifecycle Runner: suspended create, Secret, unsuspend, log follow, exit, delete
internal/renovate/        # log scanner + report parser: progress, Repository finished, update tuples, dependencies
internal/renovate/dashboard/ # Dependency Dashboard parser keyed on markers; Diff finds human ticks
internal/purl/            # package URLs from Renovate datasources (DESIGN-0004 § Package identity)
internal/store/           # Postgres event store (DESIGN-0004): goose migrations, Append + per-kind applies (scans, findings, imports, effects, images, policy plans, assessments too), Rebuild, the API's scoped reads (api.go); sqlc queries in queries/, generated db/
internal/store/storetest/ # throwaway Postgres container with the six roles (boopd_scan, boopd_import too), for integration tests; RunSetup runs the chart's store setup files as an RDS-like admin
internal/artifacts/       # the S3-compatible object store (DESIGN-0006): SBOM, scan and import objects with a SHA-256 checked on read; artifactstest/ starts Floci and Garage for integration tests
internal/findings/        # the DESIGN-0006 records: scans, SBOMs, components, advisories, findings; severity, advisory identity, fingerprint
internal/scan/            # boopd-scan's runner layer (DESIGN-0007): Runner, registry; syft/, grype/, trivy/ the runners; scanrun/ the scan, match, database, effect and image activities; registry/ the container registry client for image effects
internal/imports/         # the importer (DESIGN-0008): Adapter, Document, subject resolution; decode/ the decoders, osv/ and dependabot/ the pull sources, importrun/ the activities, api/ the push API
internal/effects/         # pure update effects (DESIGN-0009, DESIGN-0012): fixes, introduces, buckets, urgent fixes
internal/images/          # pure: the two images of a Renovate image update (DESIGN-0012)
internal/policy/          # pure security policy (DESIGN-0010): tiers, order, slots, release set and held queue
internal/assess/          # pure assessment (DESIGN-0011): version distance, diff shape, fleet signals, outcomes; assessrun/ the AssessWorkflow activities (boopd-scan only)
internal/classify/        # the classifier (DESIGN-0011): openai-compatible and anthropic clients, the systemone (Jev) provider with its truth table, endpoint order, strict parse, public/private; prompts/ the versioned prompt, questions/ the versioned question set; langfuse/ the Langfuse recorder (DESIGN-0014 pipeline 2, boopd-scan only)
images/boop-trivy/        # Trivy with its checks bundle baked in, the trivy runner's image (bake targets boop-trivy, boop-trivy-release)
test/stub-renovate/       # stub Renovate image for e2e (bake target stub-renovate; never pushed)
test/stub-github/         # test/fakegithub over TLS as an image for the chart e2e (bake target stub-github; never pushed)
test/stub-oidc/           # the UI's mock OIDC issuer as an image for the store, API and UI e2e (bake target stub-oidc; never pushed)
test/stub-otlp/           # OTLP/HTTP receiver recording spans for the tracing and Langfuse e2e, GET /records; also a canned OpenAI-compatible model (bake target stub-otlp; never pushed)
test/stub-scanner/        # replays recorded Syft, Grype and Trivy output for the scan e2e (bake target stub-scanner; never pushed)
test/e2e/                 # k3d e2e suite, build tag e2e; `just e2e`
test/fakegithub/          # in-process GitHub (App, mint/revoke, paging, probes, /rate_limit, a scan App, tarballs, push deliveries, Dependabot alerts) for tests
examples/boopd.hcl        # the design's example config; `boopd config validate` keeps it loadable
docs/webhooks.md          # enabling webhook ingest: App settings, secret, exposure, verification, audit, rollback
docs/config.md            # boopd.hcl reference: every setting, default, chart key; a test keeps it complete
docs/api.md               # the API: IdP clients and mappers, authz file, endpoints, paging, errors, correlator entry points
docs/ui.md                # the UI: enabling, sessions and key rotation, pages, security pages, status page, security
docs/scanning.md          # enabling boopd-scan: scan App, bucket, roles and DSNs, values, checks, vuln DB, egress, features on top, known issues, rollback
docs/policy.md            # security policies (DESIGN-0010): modes, tiers, slots, release rules, fallbacks, rollout, metrics
docs/tracing.md           # tracing and Langfuse (DESIGN-0014): enabling each pipeline, settings, what is recorded, Job tracing, Tempo joins, scores, golden recipe, metrics, rollback
docs/investigation/       # INV-0001 is the founding document
ui/                       # boopd-ui (DESIGN-0004): server/ the Bun + Hono BFF (OIDC, sealed session, /api proxy), web/ the React SPA on @donaldgifford/design-system, scripts/ the gates; ui.just recipes
charts/boopd/             # Helm chart + unittest suites + values.schema.json; charts/redis is the cache subchart; files/ is the store setup script and SQL
Dockerfile                # multi-stage distroless build (VERSION/COMMIT/DATE args): the boopd and boopd-scan stages
docker-bake.hcl           # bake targets: default (local), ci, release; boopd-scan and boop-trivy (and their -ci, -release); ui-*; the stubs
justfile                  # task runner; imports docker.just + helm.just
mise.toml                 # pinned toolchain: go, golangci-lint, helm, ct, k3d, ...
.github/workflows/        # ci.yml + release.yml (per-registry train)
```

## Workflows

- `just check` — lint + test (pre-commit gate)
- `just e2e` — create the k3d cluster, build and import the boopd,
  boopd-scan, stub Renovate, stub GitHub, stub OIDC, stub OTLP and stub
  scanner images, run `go test -tags e2e
  ./test/e2e/...` against it (`just e2e-down` deletes the cluster). The
  chart e2e (`TestChart_*`) helm-installs `charts/boopd` with the stubs
  and a host dev server; CI's "E2E Tests" job does the same and is the
  chart gate
- `just e2e-ui` — after `just e2e`: build and import `boopd-ui`, run
  `TestUI_Playwright` (store, API and UI installed and seeded; the
  Playwright flows from the host). CI's "UI E2E Tests" job. Needs Bun
  and Playwright's Chromium
- `just golden-langfuse` — `TestGolden_Endpoint` against a real
  endpoint, recorded in Langfuse as a run of the `boopd-golden`
  dataset; every `BOOPD_GOLDEN_*` and `LANGFUSE_*` setting comes
  from the caller's environment (`op run --env-file`)
- `just e2e-renovate` — the pinned Renovate in dry run over boopd's
  generated rules and a gate policy's config (no cluster)
- `just test-scanners` — the real Syft, Grype and boop-trivy images over
  the fixture trees (build tag `scanners`); CI's non-gating "Real
  Scanners" job
- `just lint-api` / `just lint-sql` — vacuum over `api/openapi.yaml`,
  sqlc vet, and fail on `internal/api/gen` / `internal/store/db` drift
- `just ui-install`, `ui-lint`, `ui-test`, `ui-build` — the UI's gates
  (`NPM_TOKEN`, else `gh auth token` with `read:packages`, installs the
  design system and `@donaldgifford/ui-server`, which has the BFF's
  sign-in, session and proxy: fix those there)
- `just build` — binary into `build/bin/boopd`
- `just docker-build` — host-native image via bake
- `just helm-test` — chart lint (helm + ct) and helm-unittest suites
- `just helm-docs` — regenerate the chart README from README.md.gotmpl
- `just k3d-install` — build dev image → import into local k3d cluster
  → `helm upgrade --install` (the inner dev loop; `just k3d-down` to
  tear down)

## Configuration contract

The chart manages the container environment — the service must honor:

- `LISTEN_ADDR` / `METRICS_ADDR` / `LOG_LEVEL` (from `config.*` values)
  and `POD_NAME` (injected from the pod spec).
- `TEMPORAL_*` from the `temporal.*` values (address, namespace, task
  queue, build ID, mTLS/CA/OIDC paths under `/etc/boopd/temporal-*`).
- `worker --config /etc/boopd/boopd.hcl`: the file is rendered from
  `.Values.boopd`; the Secrets it names are mounted at
  `<secretsDir>/<name>/<key>`. `just helm-test` and CI run
  `boopd config validate` on the rendered file.
- `configMap.data` / `secrets.stringData` arrive via `envFrom`;
  `extraEnv` appends raw entries. Colliding with the chart-managed
  names fails the render (`validateEnvCollisions` helper).
- Probes hit `/healthz` and `/readyz` on the listen port.
- The roles beside the worker read the same file: `ingest`, `api`
  (`api.*`, authz at `/etc/boopd/authz.yaml`) and the `migrate` hook
  (`store.enabled`). Each mounts only its own DSN key of
  `store.existingSecret`. `boopd-ui` is configured by env from `ui.*`
  and `ui.existingSecret` (`ui/README.md`).
- `boopd-scan` (`security.enabled`, off by default; [docs/scanning.md](docs/scanning.md)):
  - the scan worker runs `boopd-scan worker --config
    /etc/boopd/boopd.hcl` from `security.image` (the chart's version by
    default) with the worker's `TEMPORAL_*`, but always polls the
    `boopd-scan` task queue and worker deployment. `BOOPD_SCAN_IMAGE`
    is its own image, which the scan, match and image Jobs' steps run;
  - it mounts the `store.keys.scan` (`scan-dsn`) key of
    `store.existingSecret`, the scan Apps' keys (never a renovate
    App's; the boopd worker never mounts a scan App's), the artifacts
    credential (`access_key_id`, `secret_access_key`), the image-effects
    registry pull credentials, which it copies into each image Job's own
    Secret, and the classifiers' API keys, all under
    `<secretsDir>/<name>/<key>`. The scan and match Jobs read the
    artifacts Secret by name in `boopd.scans.namespace`, which
    `security.artifactsSecret.create` makes the chart create there and
    in the release namespace;
  - a plain Job per vulnerability database volume
    (`security.vulnDB.bindJob`, on with security) mounts it read-only
    and exits, so a `WaitForFirstConsumer` claim binds during
    `helm --wait`; the runs quota counts boopd-scan's pods;
  - the push API runs `boopd-scan import-api` (`importApi.enabled`,
    needs `security.enabled`) with `import-dsn` and the artifacts
    credential, and no App key. The read API also mounts the artifacts
    credential, for SBOM downloads;
  - `security.trivyImage` (boop-trivy) at the chart's version is the
    trivy runner's default image.
- Tracing and Langfuse ([docs/tracing.md](docs/tracing.md)), both off
  by default:
  - `boopd.telemetry.tracing` renders the `telemetry` block every role
    reads, with `OTEL_*` overrides (`OTEL_SERVICE_NAME` defaults to the
    role: `boopd`, `boopd-ingest`, `boopd-api`, `boopd-scan`,
    `boopd-scan-import-api`); the UI gets it as `OTEL_*` variables.
    `headersSecretRef` is mounted on every role, and while it is set
    Jobs do not trace. A sampled run's Renovate Job gets `OTEL_*` with
    `always_on` and `boop.run_id`; scan steps get `TRACEPARENT`;
  - `boopd.assessment.langfuse` renders the `langfuse` block; only the
    scan worker mounts its secret key and reaches Langfuse. `LANGFUSE_*`
    and `BOOPD_LANGFUSE_*` override it.
- The store setup Job (`store.setup.enabled`, off by default; IMPL-0008)
  is the one pod that does not run boopd: `psql` from the pinned
  `postgres` image runs `files/store-setup.sh` and `store-setup.sql` as
  the instance's admin, with every credential as env from the Secrets
  the values name. Its mode follows `store.migrate.hook`: a Helm hook
  ahead of migrate, or with `argocd-sync` a plain Job named with a hash
  of its spec while migrate is a `Sync` hook. The chart's unit tests pin
  that hash, so a change to either file means updating
  `tests/store_setup_test.yaml`.

## Releases

Releases happen on merge to `main`, not on manual tags, and versions
are **lockstep** — binary, image, and chart all carry the same tag:

- The merged PR's semver label (`major`/`minor`/`patch`, or
  `dont-release` to skip everything) drives `bump-version`, which
  creates and pushes the tag.
- goreleaser publishes the GitHub Release (binary archives with
  `boopd` and `boopd-scan`, checksums, SBOMs); bake builds the
  multi-arch images `boopd`, `boopd-ui`, `boopd-scan` and `boop-trivy`,
  each in its own job, cosign-signed with SLSA provenance;
  `VERSION`/`COMMIT`/`DATE` are stamped into the binaries and images
  (boop-trivy's as labels, its binary being upstream's).
- The chart publishes at the tag-derived version
  (`helm package --version <tag> --app-version <tag>`); `Chart.yaml`
  keeps a `0.0.0-dev` placeholder and is never bumped by hand.
- Chart-only changes ship with the next release — merge them with a
  `patch` label if they need to go out on their own.

Do NOT push tags by hand — the release train owns them.

## Conventions

- Conventional Commits; changelogs are git-cliff-generated (root
  `cliff.toml` for the repo, `charts/boopd/cliff.toml` for
  the chart-only changelog).
- Lint gates: `golangci-lint` (config in `.golangci.yml`), `yamllint`,
  `markdownlint-cli2`, `actionlint`. Run `just --list` for the menu.
