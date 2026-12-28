---
id: IMPL-0007
title: "Security data: findings, scanners, imports, update effects, policy, assessment and UI"
status: In Progress
author: Donald Gifford
created: 2026-12-02
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0007: Security data: findings, scanners, imports, update effects, policy, assessment and UI

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Working Rules](#working-rules)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: Decisions, spikes and the test harness](#phase-1-decisions-spikes-and-the-test-harness)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: Package identity, types and schema](#phase-2-package-identity-types-and-schema)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: The object store](#phase-3-the-object-store)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: The read API](#phase-4-the-read-api)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
  - [Phase 5: The scan role, the scan App and discovery](#phase-5-the-scan-role-the-scan-app-and-discovery)
    - [Tasks](#tasks-4)
    - [Success Criteria](#success-criteria-4)
  - [Phase 6: ScanWorkflow and the scan Job, with Syft](#phase-6-scanworkflow-and-the-scan-job-with-syft)
    - [Tasks](#tasks-5)
    - [Success Criteria](#success-criteria-5)
  - [Phase 7: Matching with Grype](#phase-7-matching-with-grype)
    - [Tasks](#tasks-6)
    - [Success Criteria](#success-criteria-6)
  - [Phase 8: Trivy for misconfiguration, secrets and licences](#phase-8-trivy-for-misconfiguration-secrets-and-licences)
    - [Tasks](#tasks-7)
    - [Success Criteria](#success-criteria-7)
  - [Phase 9: The chart for scanning](#phase-9-the-chart-for-scanning)
    - [Tasks](#tasks-8)
    - [Success Criteria](#success-criteria-8)
  - [Phase 10: The importer, the CLI and pull sources](#phase-10-the-importer-the-cli-and-pull-sources)
    - [Tasks](#tasks-9)
    - [Success Criteria](#success-criteria-9)
  - [Phase 11: The push API and the Dependabot source](#phase-11-the-push-api-and-the-dependabot-source)
    - [Tasks](#tasks-10)
    - [Success Criteria](#success-criteria-10)
  - [Phase 12: Update effects and buckets](#phase-12-update-effects-and-buckets)
    - [Tasks](#tasks-11)
    - [Success Criteria](#success-criteria-11)
  - [Phase 13: The annotation on the pull request](#phase-13-the-annotation-on-the-pull-request)
    - [Tasks](#tasks-12)
    - [Success Criteria](#success-criteria-12)
  - [Phase 14: Image update effects](#phase-14-image-update-effects)
    - [Tasks](#tasks-13)
    - [Success Criteria](#success-criteria-13)
  - [Phase 15: Security policy](#phase-15-security-policy)
    - [Tasks](#tasks-14)
    - [Success Criteria](#success-criteria-14)
  - [Phase 16: Signals and outcomes](#phase-16-signals-and-outcomes)
    - [Tasks](#tasks-15)
    - [Success Criteria](#success-criteria-15)
  - [Phase 17: The classifier](#phase-17-the-classifier)
    - [Tasks](#tasks-16)
    - [Success Criteria](#success-criteria-16)
  - [Phase 18: UI foundation, findings and scans](#phase-18-ui-foundation-findings-and-scans)
    - [Tasks](#tasks-17)
    - [Success Criteria](#success-criteria-17)
  - [Phase 19: UI for sources, effects and images](#phase-19-ui-for-sources-effects-and-images)
    - [Tasks](#tasks-18)
    - [Success Criteria](#success-criteria-18)
  - [Phase 20: UI for policy and assessment](#phase-20-ui-for-policy-and-assessment)
    - [Tasks](#tasks-19)
    - [Success Criteria](#success-criteria-19)
  - [Phase 21: End to end, CI and documentation](#phase-21-end-to-end-ci-and-documentation)
    - [Tasks](#tasks-20)
    - [Success Criteria](#success-criteria-20)
  - [Phase 22: Pull requests, releases and the homelab](#phase-22-pull-requests-releases-and-the-homelab)
    - [Tasks](#tasks-21)
    - [Success Criteria](#success-criteria-21)
- [File Changes](#file-changes)
- [Testing Plan](#testing-plan)
- [Dependencies](#dependencies)
- [Open Questions](#open-questions)
- [Resolved Questions](#resolved-questions)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:objective:start-->
## Objective

Build what DESIGN-0006 to DESIGN-0013 describe: boopd learns which
dependencies have known security issues, says which Renovate update
fixes which finding, lets policy decide which updates become pull
requests, assesses each update, and shows all of it in the UI.

**Implements:** DESIGN-0006, DESIGN-0007, DESIGN-0008, DESIGN-0009,
DESIGN-0010, DESIGN-0011, DESIGN-0012 and DESIGN-0013, under ADR-0010.

The work is in seven milestones. Each can ship and be turned off
without the ones after it.

| Milestone | Phases | Delivers | Design |
| - | - | - | - |
| M1 Model | 1 to 4 | tables, object store, read API; all empty | DESIGN-0006 |
| M2 Scanning | 5 to 9 | SBOMs and findings for every scanned repository | DESIGN-0007 |
| M3 Imports | 10, 11 | findings and SBOMs from outside | DESIGN-0008 |
| M4 Effects | 12 to 14 | what each update fixes, on boopd and on the pull request | DESIGN-0009, DESIGN-0012 |
| M5 Policy | 15 | tiers and slots decide which updates are released | DESIGN-0010 |
| M6 Assessment | 16, 17 | signals, outcomes and a classifier | DESIGN-0011 |
| M7 UI | 18 to 20 | pages for all of the above, shipped beside each milestone | DESIGN-0013 |

Phases 21 and 22 are the end-to-end tests, CI, documentation, pull
requests and the homelab.
<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- The schema, events, applies and rebuild for scans, SBOMs, components,
  advisories, findings, imports, sources, effects, images, policy plans
  and assessments.
- An object store client and the `store.artifacts` settings.
- The `boopd-scan` binary and image, off by default behind the chart
  value `security.enabled` (OQ11); its `worker` role, the scan Apps,
  the `boopd-scan` queue, the `boopd_scan` database role and the
  three runners.
- The importer, `boopd-scan import`, pull sources and
  `boopd-scan import-api`.
- `EffectWorkflow`, buckets, generated Renovate package rules.
- Image effects, after INV-0006.
- Security policies, the release set in `PlanRun` and its fallback.
- Signals, outcomes, the classifier with several endpoints, the eval.
- The UI pages, the design-system components and the BFF changes.
- The chart, e2e, CI and documentation for each of these.
<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- Pooling several Renovate Apps over the same repositories. Several
  Renovate Apps are already allowed, each over its own
  installations. Sharing one repository between them changes who
  authors a branch and a pull request, which Renovate uses to
  decide whether a branch was edited by someone else. It needs its
  own design, and is to be picked up after this document together
  with a UI view of each App's API limits (the `core` and `graphql`
  budgets `InstallationWorkflow` already tracks).
- A Wiz adapter (DESIGN-0008: no tenant to test against).
- Suppression records, SAST runners and pull-request-head scans.
- Scanning images that repositories build.
- Automation on the classifier's output.
- Moving shared code to `donaldgifford/x` (ADR-0007).
- Creating the scan App, the bucket and the database roles in the
  homelab. A person does those; Phase 22 lists them.
<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Working Rules

For whoever works this plan, a person or an agent in a loop. Decided
2026-12-02.

- **Order.** Phases in number order. The next task is the first
  unchecked one that is not marked (human). Check a task off in the
  commit that completes it.
- **Branches and pull requests.** One branch per milestone, named
  `feat/impl-0007-<milestone>`, each stacked on the one before, one
  pull request per milestone (task 22.1) labelled `minor`. Do not
  merge; a person does.
- **Everything off by default.** Each feature sits behind a setting
  that defaults off, starting with `security.enabled`. With defaults,
  the chart and the run config are unchanged. The waiting periods of
  Phase 22 are about turning things on, not about writing them.
- **Gates before a task is checked off:** `just check`; `just
  helm-test` when the chart changed; `just lint-api` and `just
  lint-sql` when the contract or queries changed; `just ui-lint` and
  `just ui-test` when the UI changed; the phase's own tests. `just
  e2e` and `just e2e-ui` before a milestone's pull request is opened.
- **Tasks marked (human)** are skipped and left unchecked: 1.7 and
  22.2 to 22.8. Nothing touches the homelab, its cluster or its
  Secrets.
- **Design-system components** are built here first and proposed
  upstream by issue (task 18.1). Nothing waits for a release.
- **The classifier** is built and tested against a stub
  OpenAI-compatible server. No real model endpoint is called.
- **When a task cannot be done,** write why under it as a `Blocked:`
  line, leave it unchecked and take the next task that does not depend
  on it. Do not weaken a test or a success criterion to get past it.
- **When a design turns out wrong,** stop that phase, record what was
  found in a new investigation, and continue with phases that do not
  depend on it. Do not amend an Approved design without a person.
- **Done** is every task that is not marked (human) checked, every
  milestone's pull request open with its gates green, and no `Blocked:`
  line left without an investigation.

## Implementation Phases

Each phase builds on the previous one. A phase is complete when all its tasks
are checked off and its success criteria are met.

---

<!--docz:phase:start-->
### Phase 1: Decisions, spikes and the test harness

What has to be known and in place before any schema is written.

<!--docz:tasks:start-->
#### Tasks

- [x] 1.1 ADR-0010 accepted (scanners inside boopd).
- [x] 1.2 Open questions of DESIGN-0006 to DESIGN-0013 answered
  (2026-11-30).
- [x] 1.3 Answer this document's open questions and mark the designs
  per OQ9.
- [x] 1.4 INV-0006 Part 1 (digests in Renovate's report). Gates
  Phase 14.
- [x] 1.5 INV-0006 Part 2 (image fixes and tiers). It removed
  `drive_tiers_from_images` from Phase 14.
- [x] 1.6 Spike for DESIGN-0009 OQ3, on the pinned Renovate image,
  recorded as INV-0007 (2026-12-02):
  - which matchers pin a package rule to one update
    (`matchPackageNames`, `matchCurrentVersion`, `matchNewValue`, or a
    branch name) without touching others;
  - whether `addLabels` and `prBodyNotes` from a `force` rule reach an
    existing pull request;
  - whether the report lists the upgrades of a branch that is held for
    dashboard approval.
- [x] 1.7 (human) Jev's endpoints: URL, model name and whether input
  leaves the deployment, for each provider that will be configured.
  They go into `examples/boopd.hcl` and `docs/config.md`. Phase 17 is
  built and tested against a stub OpenAI-compatible server and does
  not wait for them; turning the classifier on does.
  Note (2026-12-08): answered by Donald. Jev is reached through
  TypeSafe's System One API (`https://api.typesafe.ai`, `POST
  /v1/systemone`), model `jev-1.14.0` pinned (`jev-latest` is the
  alias), `local = false`: input leaves the deployment, so it
  classifies public packages only. It is not a chat API, so DESIGN-0011
  is amended (§ A System One classifier, OQ11) and a `systemone`
  provider is added: typed questions, a truth table in Go, statements
  quoted from the notes. Both docs carry it.
- [x] 1.8 New Go modules: `packageurl-go`, `aws-sdk-go-v2` (`config`,
  `credentials`, `service/s3`; OQ3), `go-containerregistry` as a direct
  dependency, and the decoders of OQ7: `cyclonedx-go`, `tools-golang`,
  `go-sarif`. Check whether the OSV schema's Go bindings cover the
  fields read; if not, OSV keeps a boopd struct. `testcontainers-go`
  as a test dependency (OQ4).
  Done: the OSV bindings (`ossf/osv-schema/bindings/go/osvschema`,
  protobuf decoded with `protojson`) cover what is read (id, aliases,
  summary, severity, affected ranges and fixed events, references), so
  OSV needs no boopd struct.
- [x] 1.9 `internal/store/storetest` gains the roles `boopd_scan` and
  `boopd_import`.
- [x] 1.10 `internal/artifacts/artifactstest`: two throwaway object
  stores for integration tests, started with `testcontainers-go`
  (OQ4). `Floci(t)` runs `floci/floci` and
  returns settings at the SDK's defaults. `Garage(t)` runs
  `dxflrs/garage`, assigns its layout, creates a bucket and a key, and
  returns the settings Garage needs. Both images are pinned by tag and
  digest with a Renovate annotation.
- [x] 1.11 `test/stub-scanner`: an image that replays recorded Syft,
  Grype and Trivy output for a fixture repository, as
  `test/stub-renovate` does for Renovate (OQ5). Bake target
  `stub-scanner`, never pushed.
- [x] 1.12 Record real output from the three pinned scanner images for
  four fixture trees (Go, Node, Python, Terraform) into
  `internal/scan/testdata`, with a README that says how, as
  `internal/renovate/testdata/README.md` does.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The investigation for 1.6 is concluded and DESIGN-0009 is amended if
  its answer differs from option a. Done: INV-0007; DESIGN-0009 and
  DESIGN-0010 amended.
- `go build ./...` and `just check` pass with the new modules.
- An integration test writes and reads one object through the test
  object store.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 2: Package identity, types and schema

DESIGN-0006's data model, with no producer.

<!--docz:tasks:start-->
#### Tasks

- [x] 2.1 `internal/purl`: canonical form through `packageurl-go`;
  `Base(purl) (base, version, distro string)`; the `distro` rule for
  `deb`, `rpm` and `apk`.
- [x] 2.2 A round-trip test over every case in `purl_test.go` proving
  no purl boopd already stores changes under the new canonical form.
  Resolved 2026-12-05 (decided by Donald): packageurl-go re-encodes two
  forms `FromRenovate` wrote, the `pkg:oci` digest purl
  (`sha256%3A…?repository_url=docker.io/library/x` becomes
  `sha256:…?repository_url=docker.io%2Flibrary%2Fx`) and `golang` names
  with upper case (lower-cased). `FromRenovate` now returns the
  canonical form, so stored purls change once, on the next write or a
  `boopd store rebuild`, and the test proves none changes after that.
- [x] 2.3 `internal/findings`: the Go types (`Scan`, `SBOM`,
  `Component`, `Advisory`, `Finding`, `Result` with its full or partial
  mark), the five-level severity map and the fingerprint function.
- [x] 2.4 `internal/store/migrations/0008_findings.sql`: `scans`,
  `sboms`, `components`, `advisories`, `findings` and the indexes of
  DESIGN-0006 § Data Model.
- [x] 2.5 `0009_findings_grants.sql`: `boopd_scan` (INSERT on `events`;
  INSERT, UPDATE and DELETE on the five tables); SELECT for
  `boopd_worker` and `boopd_ro`.
  Done: `boopd_scan` exists only where security is enabled and the
  owner cannot create roles, so its grants are in `grant_scan_roles()`,
  which skips a missing role and which `boopd migrate` calls on every
  run.
- [x] 2.6 Event kinds in `internal/store/event.go`: `scan.started`,
  `scan.finished`, `sbom.stored`, `findings.synced`,
  `advisory.updated`, with the idempotency keys of DESIGN-0006
  § Events.
- [x] 2.7 `internal/store/apply_scan.go`: the applies.
  - `sbom.stored` replaces `components` for the repository and source.
  - `findings.synced` full: upsert, set `last_seen_at`, resolve what
    the set omits, reopen what returns.
  - `findings.synced` partial: upsert only.
  - `advisory.updated`: CVE, then GHSA, then source identifier;
    aliases; re-attach findings when an alias arrives; severity is the
    highest reported.
- [x] 2.8 sqlc queries in `internal/store/queries/findings.sql`;
  regenerate `internal/store/db`.
- [x] 2.9 `Rebuild` covers the five tables.
- [x] 2.10 Tests (integration, in the style of
  `apply_integration_test.go`): full resolves omissions, partial does
  not, a duplicate key is a no-op, an older set never overwrites a
  newer one, alias re-attachment, grants per role.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `boopd migrate` applies 0008 and 0009 to the test database twice
  without error.
- `boopd store rebuild` reproduces the five tables from `events`.
- `just lint-sql` passes with no drift.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 3: The object store

Raw artifacts, their retention, and events that are too large to carry
their data.

<!--docz:tasks:start-->
#### Tasks

- [x] 3.1 `internal/artifacts`: `Put`, `Get`, `Stat`, `Delete` and
  `List` over an S3-compatible bucket with `aws-sdk-go-v2`; keys built
  by typed helpers for `sbom/…`, `scan/…` and `import/…`; SHA-256
  computed on write and checked on read. The client takes its
  addressing style and its two checksum modes from the config and sets
  nothing the config does not (OQ3). Its tests run against both stores
  of task 1.10, and one test proves the SDK's defaults fail against
  Garage, so the documented Garage settings stay true.
  Done: against Garage v2.6.0 the defaults fail on virtual-hosted
  addressing; a small `PutObject` at the default request checksum
  alone succeeded, so the test asserts that the defaults fail, not
  which setting makes them.
- [x] 3.2 `internal/config`: `store.artifacts` (endpoint, bucket,
  region, `credentials_secret_ref`, `path_style`, `request_checksum`
  and `response_checksum`, each `when_supported` or `when_required`)
  and the four `store.retention` settings; validation;
  `docs/config.md`, with a table of the settings Garage, AWS S3 and B2
  need, and `examples/boopd.hcl`. Unset means the SDK's default:
  virtual-hosted addressing and `when_supported`. Garage needs
  `path_style = true` and both checksums `when_required`, because the
  SDK's default CRC32 trailers (since its 2025-01-15 release) make
  uploads to Garage fail or hang.
- [x] 3.3 `findings.synced` over the inline cap carries an object key,
  and its apply reads the object (DESIGN-0006 OQ7). The cap is the one
  `RunResult.Dependencies` uses.
- [x] 3.4 `components` can be rebuilt from the SBOM object when the
  event that carried it has aged out.
- [x] 3.5 `StoreMaintenanceWorkflow` gains the four retention passes:
  resolved findings, `scans` rows, older SBOM objects, raw scan
  objects.
- [x] 3.6 Tests: an oversized set round-trips through an object; a
  tampered object fails its checksum; each retention pass keeps what it
  must.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A findings set above the cap is applied from its object, and rebuild
  produces the same rows.
- `boopd config validate` accepts the example file and rejects an
  `artifacts` block with no bucket.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 4: The read API

DESIGN-0006's endpoints and the capabilities endpoint the UI needs.
They return empty lists until a producer exists.

<!--docz:tasks:start-->
#### Tasks

- [x] 4.1 `api/openapi.yaml`: `/findings`, `/findings/{id}`,
  `/advisories/{id}`, `/repositories/{id}/components`,
  `/repositories/{id}/sbom`, `/repositories/{id}/scans` and
  `/capabilities`; regenerate `internal/api/gen`.
- [x] 4.2 `internal/store/api.go`: owner-scoped reads. Findings are
  grouped by repository, advisory, `purl_base` and version, with their
  sources listed.
- [x] 4.3 Handlers in `internal/api`. `/repositories/{id}/sbom` streams
  the object (DESIGN-0013 OQ7). A finding with no repository is visible
  to operators only.
- [x] 4.4 `/capabilities` is computed from the config: `findings`,
  `scans`, `imports`, `effects`, `images`, `policy`, `assessment`.
- [x] 4.5 The status page's privacy-guard test is extended to prove
  `/status` gains no field from the new tables.
- [x] 4.6 Tests: the contract tests for each endpoint; every endpoint
  in the owner-visibility matrix.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just lint-api` passes with no drift.
- Against an empty store every new endpoint returns 200 and an empty
  list, and `/capabilities` reports every feature off.
- A caller scoped to one owner sees no other owner's rows in any new
  endpoint.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 5: The scan role, the scan App and discovery

A second role and a second App that discover repositories and do
nothing else yet.

<!--docz:tasks:start-->
#### Tasks

- [x] 5.1 `internal/config`: `role` on `app` (`renovate` by default,
  `scan`); the `scans` block; `runner` blocks; `security.enabled`.
  Any number of Apps of either role (OQ10). Validation: no write
  permission asked by a scan App.
- [x] 5.2 `cmd/boopd-scan`: a second main package (OQ11) with
  `boopd-scan worker --config`. It reads the scan Apps' keys and the
  `boopd_scan` DSN and never a Renovate App's key. `Dockerfile` and
  `docker-bake.hcl` gain a `boopd-scan` target, `.goreleaser.yml` a
  second build, and `just e2e` imports the image. A test fails if
  `cmd/boopd` comes to import `internal/scan`, `internal/imports` or
  the classifier packages.
- [x] 5.3 `internal/worker`: a second registration set on the
  `boopd-scan` queue, with its own readiness and graceful stop.
- [x] 5.4 `DiscoveryWorkflow` for an App of role `scan`: no config
  probe, no pull-request reconcile, a `discovered` signal to
  `ScanWorkflow`. Behind a version gate, with replay tests from the
  recorded histories proving Renovate discovery is unchanged.
- [x] 5.5 The `discovery/<app>` Schedule of each scan App targets the
  `boopd-scan` queue.
- [x] 5.6 `InstallationWorkflow` runs for each scan App's
  installations with `ReadRateLimit` through that App's key.
- [x] 5.7 `CapacityWorkflow` gains the second cap,
  `scans.max_concurrent`, with its own lease kind. Replay tests.
- [x] 5.8 Onboarding rules: skip archived repositories, forks unless
  `include_forks`, and the `exclude` lists.
- [x] 5.9 `internal/ingest`: the scan App's webhook secret and route;
  `push` to the default branch becomes an `event` signal to
  `ScanWorkflow`.
- [x] 5.10 `test/fakegithub`: a second App, the tarball endpoint, and
  `push` deliveries.
- [x] 5.11 Names in `internal/workflows/names.go` for every workflow
  and activity of phases 5 to 8.
- [x] 5.12 Several scan Apps over one repository: `ScanWorkflow`
  keeps the installations that reach it, and `PlanScan` takes its
  lease from the one with the most budget left. A test with two scan
  Apps, one of them exhausted.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- With no App of role `scan`, `boopd-scan worker` starts, registers
  nothing and stays ready.
- With two scan Apps over one repository and one out of budget, the
  scan runs on the other.
- With one, a discovery pass lists its repositories and the Renovate
  worker's histories replay unchanged.
- The scan worker's pod spec in the chart mounts only the scan App's
  key (proven in Phase 9).
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 6: ScanWorkflow and the scan Job, with Syft

The first producer: an SBOM for every scanned repository.

<!--docz:tasks:start-->
#### Tasks

- [x] 6.1 `internal/scan`: the `Runner` interface, `Phase`, `Target`
  and a registry of runners by name.
- [x] 6.2 `internal/scan/syft`: `Args` and `Parse` for CycloneDX JSON
  through the decoder of task 10.2, with golden tests over the recordings of task 1.12.
- [x] 6.3 `boopd-scan fetch` and `boopd-scan upload` (OQ6): the init
  and final containers. Fetch downloads the commit tarball and refuses
  one over `max_tarball`. Upload validates, enforces the size cap and
  writes objects under this scan's key prefix only.
- [x] 6.4 `internal/jobspec`: the scan Job. One init container, one
  container per tree runner, one upload container; no token, no
  service-account token and the deny-egress label on the runners;
  read-only root, non-root, dropped capabilities. Golden YAML in
  `internal/jobspec/testdata`.
  Note (2026-12-05): Kubernetes has no per-container network, so the
  egress label (`boopd.dev/scan-egress`) is on the pod, which `fetch`
  and `upload` share with the runners. The chart's policy for it
  (Phase 9) can allow only GitHub and the object store; the runners
  hold no credential for either. DESIGN-0007's "no network" for the
  runners needs a person to accept this or choose separate Jobs. The
  runners are ordered init containers under `boopd-scan exec`, which
  records each exit in `/out/<runner>.exit` so one failure loses only
  its own output; `upload` reports the exits in its termination
  message.
  Decided (2026-12-08): the shared pod network is accepted as the
  design. The runners share the pod, and its per-pod egress policy,
  with `fetch` and `upload`, and hold no credential: the token is in
  `fetch` alone, the bucket's credential in `upload` alone, and the pod
  mounts no ServiceAccount token. `docs/scanning.md` § Network policies
  records it. Separate Jobs, with the runners in a pod without egress,
  could be offered later as an option; not planned.
- [x] 6.5 `internal/kube`: the Runner drives a multi-container Job and
  reports each container's exit.
- [x] 6.6 Activities `PlanScan`, `RunScan` and `RecordScan`. `RunScan`
  mints a `contents: read` token for one repository and revokes it at
  the end.
- [x] 6.7 `ScanWorkflow` (ID `scan/github/<repository id>`): signals
  `discovered`, `event` and `rescan`; `settle` and `min_interval`;
  cadence; ContinueAsNew; budget and capacity leases; low priority by
  default.
- [x] 6.8 Migration `0010_scan_state.sql`: `scan_state`,
  `last_scan_id` and `last_scan_at` on `repositories`.
- [x] 6.9 `POST /repositories/{id}/rescan` (operators), with the actor
  recorded as recheck does.
- [x] 6.10 Failure handling of DESIGN-0007 § Failure handling: a
  partial outcome is recorded and never resolves a finding.
- [x] 6.11 Metrics: scans by outcome and runner, duration, tarball
  size, components per SBOM.
- [x] 6.12 Tests: Temporal test-suite tests for settle, min-interval,
  cadence and rescan; a replay test; the Job golden.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- In k3d with the stub scanner, a `push` delivery produces one Job, an
  SBOM object, an `sbom.stored` event and rows in `components`.
- The Job golden shows no credential in any runner container.
- A tarball over the cap ends as `Skipped` with reason `too-large`.

Note (2026-12-05): the second and third criteria pass in unit tests
(`internal/jobspec` golden `scan.yaml`, `TestRunScan_Outcomes`). The
first needs the scan worker in the chart (Phase 9) and the object store
in k3d; it is verified by 21.1's `test/e2e/scan_test.go`, which runs
the same push → Job → SBOM → `components` path.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 7: Matching with Grype

Vulnerability findings that follow the database, not the last push.

<!--docz:tasks:start-->
#### Tasks

- [x] 7.1 `internal/scan/grype`: `Args` for `sbom:<file>` and for a
  purl file; `Parse` into findings and advisories, with EPSS and the
  known-exploited flag; golden tests.
- [x] 7.2 The match Job in `internal/jobspec`: reads a batch of SBOM
  objects, mounts the database volume read-only, uploads results.
- [x] 7.3 `CheckVulnDB`: a small Job that runs `grype db update`
  against the volume and reports the build timestamp.
- [x] 7.4 `MatchSBOMs` and `MatchWorkflow` on an hourly Schedule: skip
  when neither the database nor any SBOM changed; batch otherwise.
- [x] 7.5 A new SBOM triggers a match of that one SBOM at once
  (DESIGN-0007 OQ8).
- [x] 7.6 `RecordScan` appends `findings.synced` (full) and
  `advisory.updated` per repository, with `db_version` on the scan.
- [x] 7.7 A failed or stale database never resolves a finding.
- [x] 7.8 Metrics and alerts: database age, match duration, findings by
  kind and severity; `PrometheusRule` entries for a database older
  than 48 hours.
- [x] 7.9 `GET /scanners`: one row per runner with its image, the
  database version and age, and the last successful run.
- [x] 7.10 Tests: a match pass against an older then a newer database
  fixture shows a finding appear with no new scan.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A fixture repository with one known-vulnerable dependency shows one
  open `vulnerability` finding and its advisory.
- Replacing the database fixture changes the findings without a scan
  Job.
- Matching makes no request to GitHub.

Note (2026-12-05): the criteria pass in unit tests: `TestMatchSBOMs`
(one finding and its advisory from a match), `TestMatchSBOMs_NewDatabaseNoScan`
(a newer database fixture changes the findings with no scan Job) and
the activity's dependencies (`MatchSBOMs` reads the store and the
object store only; it holds no GitHub client). The k3d run is 21.1's
`test/e2e/scan_test.go`.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 8: Trivy for misconfiguration, secrets and licences

<!--docz:tasks:start-->
#### Tasks

- [x] 8.1 `images/boop-trivy`: Trivy with its checks bundle
  baked in; bake targets; published with the release; a Renovate rule
  that keeps the base image and bundle current.
- [x] 8.2 `internal/scan/trivy`: `Args` for
  `--scanners misconfig,secret,license`, offline; `Parse` into the
  three kinds; golden tests.
- [x] 8.3 `boopd-scan upload` strips secret match text before any
  object is written, and the parser never reads it.
- [x] 8.4 The secret fingerprint: SHA-256 of rule, file path and the
  scanner's redacted match.
- [x] 8.5 A golden test per runner pins its output schema to the image
  tag in `examples/boopd.hcl`, so a Renovate bump of a scanner image
  fails CI when the shape changed.
- [x] 8.6 Tests: a fixture with a planted fake secret proves its text
  is absent from the table, the event and the object.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The fixture repository shows one finding of each kind.
- A search of Postgres and the bucket for the planted secret's text
  finds nothing.

Note (2026-12-05): the second criterion is
`internal/scan/scanrun/secret_integration_test.go`: an unredacted Trivy
output goes through the upload step, `RecordScan` and Postgres, and no
object, event or table row holds any text of the match. The first holds
across the recorded fixtures (`internal/scan/trivy` goldens: misconfig,
secret and licence; grype's: vulnerability); one repository with all
four is 21.1's e2e.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 9: The chart for scanning

<!--docz:tasks:start-->
#### Tasks

- [x] 9.1 `charts/boopd/templates/scan-worker.yaml`: the Deployment,
  its ServiceAccount, and a Role for Jobs, Pods, logs and Secrets in
  the scan namespace.
- [x] 9.2 Credential mounts: the scan App's key and the `boopd_scan`
  DSN in the scan worker only; the artifacts credential in the scan
  worker and the API.
  Note (2026-12-08): the scan and match Jobs read the artifacts
  credential by the same name in the scan namespace. With
  `security.artifactsSecret.create` (off by default) the chart creates
  the Secret from `accessKeyId` and `secretAccessKey` in the release
  namespace and, when it differs, the scan namespace; otherwise the
  Secret must already exist in each. The render fails on `create`
  without `credentialsSecretRef.name` or either key.
- [x] 9.3 NetworkPolicies: deny-all egress for runner containers; the
  database-host-only policy for the match and check Jobs.
- [x] 9.4 The Grype database PVC.
  Note (2026-12-08): on a `WaitForFirstConsumer` class the claim stayed
  Pending until the hourly database Job mounted it, so `helm --wait`
  hung. `security.vulnDB.bindJob.enabled` (on with security) renders a
  plain Job per database volume, `boopd-scan-<runner>-db-bind-<hash>`,
  whose restricted pod mounts the claim read-only and runs
  `boopd-scan version`. Not a hook: Helm runs post-install hooks only
  after `--wait`. Its name hashes its spec (a Job's template is
  immutable), and it has no `ttlSecondsAfterFinished` (Argo CD). The
  e2e's own bind pod is gone.
- [x] 9.5 The second ingest secret and route.
  Note (2026-12-05): ingest already verifies and routes each App's
  deliveries under its own secret on the one path (DESIGN-0003 as
  built), so the chart's part is mounting the scan App's webhook
  secret in ingest, which `scan_test.yaml` pins.
- [x] 9.6 `values.yaml`, `values.schema.json` and `_config.tpl` render
  the new `boopd.hcl` blocks.
- [x] 9.7 helm-unittest suites: with `security.enabled` off the
  rendered manifests equal the chart's output before this work; the
  Renovate worker never mounts the scan App's key and the reverse; the
  collision check covers the new names.
- [x] 9.8 `just helm-docs`.
- [x] 9.9 `security.enabled`, false by default, gates every template
  and every `boopd.hcl` block of phases 9, 11, 13 to 15 and 17, and
  is rendered into `boopd.hcl` so `/capabilities` (task 4.4) and
  `PlanRun` read it. `security.image` names the `boopd-scan` image,
  which follows the chart's version. Migrations run either way; the
  tables stay empty.
- [x] 9.10 The store setup Job (IMPL-0008, `charts/boopd/files/
  store-setup.sql`) also creates `boopd_scan` and `boopd_import` and
  sets their passwords when `security.enabled` is on, with their DSN
  keys in `store.existingSecret`; its helm-unittest suite and
  `internal/store/setup_integration_test.go` cover both roles.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just helm-test` passes, and `boopd config validate` accepts the
  rendered file with `security.enabled` on and off.
- An install with default values is the Renovate service and nothing
  else: no scan worker, no second image pulled.
- The chart e2e (`TestChart_*`) installs with it on, and a scan
  completes against the stubs.

Note (2026-12-05): the first two hold: `just helm-test` validates
`tests/values/security.yaml`'s rendered file, and every existing values
file renders the same manifests as before this phase (ignoring the
per-render Redis password). The third is the k3d run of 21.1, before
the M2 pull request (22.1).
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 10: The importer, the CLI and pull sources

<!--docz:tasks:start-->
#### Tasks

- [x] 10.1 `internal/imports`: `Adapter`, `Document`, the importer and
  subject resolution in the four steps of DESIGN-0008 § Resolving the
  subject.
- [x] 10.2 `internal/imports/decode`: decoders `cyclonedx`, `spdx`,
  `sarif`, `osv` and `boopd` (OQ7). Each is a boopd type that embeds
  the upstream library's document (`cyclonedx-go`, `tools-golang`,
  `go-sarif`) and has one method that returns `imports.Document`. No
  other package imports those libraries; a test checks it. Golden
  documents for each, including the files Syft and Trivy produce, and
  a document the library accepts and boopd must refuse.
- [x] 10.3 Hostile-document handling: size, depth and count caps; text
  stored plain and length-capped; a non-purl dropped from the package
  columns; URLs kept only with an `https` scheme.
- [x] 10.4 Migration `0011_imports.sql`: `imports`, `sources`; the
  role `boopd_import` (INSERT on `events` and `imports`).
- [x] 10.5 Events `import.received`, `import.applied`,
  `import.rejected` and `source.stale`, with applies and rebuild.
- [x] 10.6 `internal/config`: `source` blocks (adapter, mode, `every`,
  `stale_after`, limits).
- [x] 10.7 `boopd-scan import --source <name> --file <path>`.
- [x] 10.8 `ImportWorkflow` per source on a Schedule, on the
  `boopd-scan` queue; a cursor in `sources`.
- [x] 10.9 The `osv` pull source: queries by the purls boopd already
  has, in batches, and writes a partial result.
- [x] 10.10 `stale_after`: a partial source's findings are labelled
  stale, then resolved with reason `stale`.
- [x] 10.11 `GET /imports`, `/imports/{id}` and `/sources`.
- [x] 10.12 Tests: each subject case, a renamed and an unknown
  repository; full against partial; a silent source drains; boopd's
  own SBOM re-imported under another source gives the same components.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `boopd-scan import` of a CycloneDX file with a `vulnerabilities` section
  produces components and findings under the named source.
- A hostile fixture set is rejected or stored inert, never partially
  applied.
- The `osv` source and Grype can both report one advisory for one
  package, and the read groups them as one row with two sources.

Note (2026-12-05): the three hold in integration tests against
Postgres (`internal/imports/imports_integration_test.go`). The first
is `TestImport_CycloneDXWithVulnerabilities`: the recorded Grype
CycloneDX document, imported through the importer the CLI wraps, gives
components, findings and an SBOM under `ci-grype`, and its object is
kept. The second is `TestImport_HostileSetLeavesNothing` (oversized,
over a count cap, deeply nested, not JSON, the wrong format, an unknown
field, a vulnerability with no advisory: each recorded as rejected and
nothing applied; script and a `javascript:` URL stored inert), with
`TestImport_Hostile` in the unit tests. The third is
`TestImport_OSVAndGrypeOneRow`: Grype's parsed match and the osv pull,
through `PullSource` against an httptest `/v1/querybatch`, report
CVE-2021-23337 on lodash@4.17.15 and `store.Findings` reads one row
with sources `grype` and `osv`. `boopd-scan import` itself, the
Schedules and a pull against the dev server in k3d are deferred to the
21.x e2e run. The chart does not render `source` blocks yet, which no
Phase 10 task covers.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 11: The push API and the Dependabot source

<!--docz:tasks:start-->
#### Tasks

- [x] 11.1 `cmd/boopd-scan/import_api.go` and `internal/imports/api`:
  `POST /imports`. The handler stores the document, appends
  `import.received` and signals the workflow; it parses nothing.
- [x] 11.2 OIDC validation as `boopd api` does it, and the `writer`
  mapping from issuer and claim to a source and its owners.
- [x] 11.3 Per-source limits: document size, documents per hour.
- [x] 11.4 The `github-dependabot` pull source through the scan App,
  which needs `Dependabot alerts: read`; `config validate` checks the
  App's role.
- [x] 11.5 `test/fakegithub`: the Dependabot alerts endpoint.
- [x] 11.6 Chart: the `importApi` Deployment, its Service and its
  Ingress or HTTPRoute, separate from the read API; its DSN mount.
- [x] 11.7 Tests: a token for one owner cannot write for another; a
  token for source A cannot write as source B; an over-limit push is
  refused.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A GitHub Actions identity token from the mock issuer pushes a SARIF
  document for its own repository, and the findings appear.
- The same token is refused for another owner's repository.

Note (2026-12-06): both criteria pass against Postgres in
`TestPush_SARIFForItsOwnRepository` (`internal/imports/api`, build tag
integration). A token from the `oidctest` mock issuer with GitHub
Actions' `repository_owner` claim pushes SARIF for its own repository
through the handler, `ApplyImport` applies it, and `store.Findings`
reads the findings. The same token is refused three ways for another
owner: by `repo=owner/name` with 403 before anything is stored, and by
a repository ID or a document that names the other repository with
`import.rejected` at apply and no finding. `TestPush_Refused` covers
another source, issuer, audience, format and a forged signature;
`TestPush_Limits` and `TestPush_LimitAndSweep` cover max_document,
per_hour (429 with `Retry-After`) and the sweep of imports left
`received`. `TestImport_DependabotPull` pulls alerts through
`test/fakegithub`. The chart's `importApi` is covered by helm-unittest
(`import_api_test.yaml`) and `boopd config validate` on its rendered
file. A push through the chart's Service and Temporal in k3d is
deferred to 21.3's `test/e2e/import_test.go`.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 12: Update effects and buckets

What each proposed update fixes, shown in boopd only.

<!--docz:tasks:start-->
#### Tasks

- [x] 12.1 Migration `0012_effects.sql`: `purl_matches`,
  `update_effects`; `bucket` and `fixed_by_branch` on `findings`.
- [x] 12.2 `internal/effects`: the set arithmetic (`fixes`,
  `fixes-unreported`, `introduces`, `remains`), the narrowing to the
  repository's open findings, grouped branches, and the four buckets.
  Pure code with table tests.
- [x] 12.3 `internal/renovate/report.go`: read the upgrades of a
  pending branch, if the spike of task 1.6 shows the report has them.
- [x] 12.4 Activities `CollectPurls`, `MatchPurls` (a match Job running
  `grype purl:<file>`) and `RecordEffects`.
- [x] 12.5 `EffectWorkflow` on the `boopd-scan` queue, signalled by a
  `run.finished` that changed `branch_updates`, by `findings.synced`
  and by `MatchWorkflow` on a new database.
- [x] 12.6 The fleet-wide cache keyed `(purl, db_version)`, and its
  retention.
- [x] 12.7 The event `effects.computed`, its apply and rebuild.
- [x] 12.8 API: `fixes` and `introduces` on `/pull-requests`,
  `/updates` and `/dashboard-items`; `bucket` and `fixed_by` on
  `/findings`; `/repositories/{id}/security`; counts on `/estate` and
  a series on `/estate/series`; `sort=severity`.
- [x] 12.9 Tests: one fixture per bucket; a finding that moves between
  buckets as a pull request opens, merges and closes unmerged; the same
  bump in two repositories is matched once.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- For the fixture repository, the update that crosses the fixed
  version shows `fixes: 1`, and its finding is in `fixed-by-open-pr`.
- A new database build changes an effect with no Renovate run.
- No code in boopd compares version ranges.

Note (2026-12-06): the three hold in tests. The k3d run, with a real
grype database over the fixture repository, is deferred to 21.x. The
first is `TestEffects_BucketMoves` (`internal/store`, build tag
integration): the update across the fixed version records `fixes` for
the advisory. Its finding moves from `fixed-by-waiting-update` to
`fixed-by-open-pr` when the PR opens, to `fix-not-proposed` when the
PR closes unmerged, and out of every bucket when a rescan resolves it.
`TestAPI_Effects` (`internal/api`, integration) reads the same answer
through the API: the PR's `fixes.critical` is 1 and its finding is
listed under `bucket=fixed-by-open-pr` with `fixed_by`. Table tests
in `internal/effects` cover the set arithmetic and one fixture per
bucket.

The second is `TestEffects_NewDatabaseNoRun`: the same proposed
updates gain a fix when the purl cache answers at a newer database,
with no new `run.finished`. In `TestEffects_Notify`
(`internal/scan/scanrun`), a match pass against a new database asks
for a pass over every repository. `TestMatchPurls` caches the purl
matches per database. In `TestEffects_SameBumpMatchedOnce`, the same
bump in two repositories is one purl in the cache.

The third: `internal/effects` compares versions only for equality, to
tie a finding to the side of an update it is about. grype answers V
for each purl, and nothing in boopd parses a version range; the only
`semver` import is `internal/temporal`'s server and build checks.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 13: The annotation on the pull request

<!--docz:tasks:start-->
#### Tasks

- [x] 13.1 `internal/config`: `security.effects` and
  `security.annotate` (`off`, `labels`, `full`; private and public).
- [x] 13.2 `PlanRun` reads the repository's effects and returns the
  generated rules in `RunPlan`, behind a version gate.
- [x] 13.3 `internal/config/jobinput.go`: package rules built from
  effects and sent in the run's global config, never in `force`
  (INV-0007). Matchers: name, current version and new value;
  `matchCurrentValue` and `matchUpdateTypes` when the two values are
  equal; `matchFileNames` only to split one package at two versions.
  `addLabels` and `prBodyNotes`; the cap (`max_rules`, most severe first) and the event
  that records a cap being hit.
- [x] 13.4 The disclosure setting: one generic label and no advisory
  identifier on a public repository under `labels`.
- [x] 13.5 A new `kev` or `critical` effect sends the repository's
  `RepoWorkflow` an `event` signal at raised priority.
  Note (2026-12-08): decided: the signal no longer needs the
  annotation. `scanExtras` wired the `RepoSignaler` only with
  `security.annotate` on, so a policy alone left a new `kev` or
  `critical` fix waiting for the next ordinary run, against
  DESIGN-0010 § Getting a run when it matters. It is wired whenever
  effects are on; `docs/policy.md` and `docs/config.md` say so.
- [x] 13.6 Tests: golden JSON for the generated rules; replay tests for
  the `RunPlan` change.
- [x] 13.7 A Renovate dry run in the e2e harness proving a generated
  rule labels exactly the intended update and no other, and that a
  repository's own package rule still applies beside it. No clean-up
  code: a rule that is no longer generated takes its labels and note
  with it.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- Against real Renovate in dry run, the intended update carries the
  label and note, and no other update does.
- With `annotate = "off"` the run's config is byte-identical to today's.
- Histories recorded before this phase replay cleanly.

Note (2026-12-06): the three hold. The first runs locally, not in CI:
`TestRenovate_GeneratedRuleDryRun` (`test/e2e`, build tag e2e, run by
`just e2e-renovate`, which sets `BOOPD_E2E_RENOVATE=1`) runs the
chart's pinned Renovate image (`44-full` by digest) twice in dry run
on Renovate's `local` platform over a fixture with lodash and minimist
updates and the repository's own `repo-own` rule. The first run has no
generated rules and nothing is annotated. The second carries the rule
`AnnotationRules` builds from the first run's report for lodash, with
one critical fix. Lodash gets `security`, `security:critical`, the note
and `repo-own`. Minimist gets `repo-own` and nothing generated. Running
it in the k3d harness and in CI is deferred to 21.x.

The second is `TestAnnotationRules_RunConfig` (`internal/config`):
`RENOVATE_CONFIG` with the rules generated under `off` equals the one
built with no rules, byte for byte. `TestBuildEnv_PackageRules`
(`internal/jobspec`) pins the same for an empty rule list, and
`TestRunRenovate_PackageRulesInGlobalConfig` (`internal/activities`)
checks that the rules go into the global config and never into
`force`. With no `security.effects` block, effects are off, PlanRun
reads nothing, and the config is unchanged.

The third is `TestReplay_Histories` (`internal/workflows`): every
history recorded before this phase replays under the `annotate-rules`
gate. `TestRecordAnnotateHistories` adds `repo-annotate-rules.json`,
recorded with the gate on and replayed with the rest.
`TestRepoWorkflow_PackageRulesToRun` checks that the plan's rules reach
`RunRenovate` on the new version and are not carried on
`DefaultVersion`.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 14: Image update effects

INV-0006 concluded on 2026-12-02 and DESIGN-0012 was amended from it.
The tasks below follow the amended design.

<!--docz:tasks:start-->
#### Tasks

- [x] 14.1 `internal/renovate/report.go` reads `currentValue`,
  `newValue`, `currentDigest` and `newDigest` into `UpdateTuple`;
  `branch_updates` stores them as `value_from`, `value_to`,
  `digest_from` and `digest_to`. The purls are unchanged. A golden
  test over `testdata/renovate-44-image-digests.log` pins all nine
  upgrades, `debian:12-slim` keeping its `-slim`. First, because the
  rest of the phase resolves from these fields.
  Note (2026-12-06): Phase 13 already stored the values as
  `current_value` and `new_value` (migration 0013, for the generated
  rules' matchers), so they are reused, and the digests follow the same
  naming: `current_digest` and `new_digest`. `TestScanner_Renovate44ImageDigests`
  is the golden test.
- [x] 14.2 Migration `0013_images.sql`: the four columns of 14.1;
  `image_refs` keyed by repository, reference and platform; `images`;
  `image_matches` with counts by severity and package type; `subject`, `count`, `remains` and `unknown_reason`
  on `update_effects`.
  Note (2026-12-06): the migration is `0014_images.sql`, since 0013 is
  Phase 13's `update_values`; it adds only the two digest columns. It
  also adds `dep_type` to `dependencies`, which DESIGN-0012 § From an
  update to two digests assumed boopd stored and it did not. An image
  row of `update_effects` has no advisory, so the primary key gains
  `subject`, `effect` and `severity`; it carries `count`, `base_count`
  (the OS-package share, for 14.10) and, on a fixes row, `remains`.
  `unknown_reason` is a per-update fact, so it sits on `effect_updates`
  with `subject` and the two platform digests the effect was computed
  from, which `/images/{digest}` scopes by and retention keeps. The
  three image tables are projections of `image.resolved`,
  `image.scanned` and `image.matched`, rebuilt with the rest.
- [x] 14.3 `internal/config`: `security.images` (platforms,
  `max_image_size`, `max_concurrent`, `tag_ttl`, `retention`, `allow`,
  `registry` blocks with a credential, a `mirror` or both, for private
  and public hosts) with its validation, and a warning when
  `docker.io` is allowed with neither.
  Note (2026-12-06): `images` capability is effects plus
  `images { enabled = true }`. A host or mirror that is an IP address
  or a cluster-local name, a duplicate registry and a platform that is
  not `os/arch` are errors. The credential is `username:password` or a
  Docker config JSON, read by `ReadImageSecrets`, which only boopd-scan
  calls.
- [x] 14.4 `ResolveImages`, per side: the reported digest, else a
  `HEAD` on `<repository>:<value>`; then the platform manifest, always;
  the allowlist; equal digests as "no change"; and every `unknown`
  reason, with `not-an-image` by the dependency's `dep_type`
  (`HelmChart`) where Renovate gives one and by the manifest's config
  media type otherwise,
  `no-reference`, and `rate-limited` with a retry time on a `429`.
  Rows without a pull request are included; `dashboard_items` is not
  read.
  Note (2026-12-06): the registry client is `internal/scan/registry`
  on go-containerregistry v0.22.1, which was already in the module
  graph (v0.20.6, indirect) and is now required; boopd's imports test
  keeps it out of boopd. The allowlist is checked before any
  connection, and the transport refuses private, loopback, link-local
  and shared addresses on dial, so an allowlisted name that resolves
  inside the cluster gets nothing. A `429` is an answer, not retried:
  the registry is asked nothing more in that pass and its other
  references are `rate-limited` until the stated time (an hour when
  none). A network error is not an answer: the reference keeps what it
  had and the next pass asks again. A tag is asked again after
  `tag_ttl`, a digest never. A single manifest (no index) is taken as
  the platform image; its config's os and architecture are not read.
  Each pass also runs the image retention (`DeleteUnreferredImages`).
- [x] 14.5 The image Job: `boopd-scan fetch-image` pulls to an OCI
  layout under a size limit; Syft reads `oci-dir:` with no network;
  upload. Golden YAML.
  Note (2026-12-06): `jobspec.BuildImageJob`, golden
  `testdata/image.yaml`. The pull credential is a Secret the Job owns,
  created by `RunImageScan` from the scan worker's copy (the worker
  needs it to resolve), and mounted in `fetch` only. Every `emptyDir`
  has a size limit and syft an `ephemeral-storage` limit, both from
  `max_image_size` (four times it for unpacking). Kubernetes has no
  per-container network, so "no network" for syft is no credential, no
  service-account token, `SYFT_CHECK_FOR_APP_UPDATE=false` and the
  pod's images egress policy (14.11). The SBOM is stored at
  `sbom/image/<digest, colon as underscore>/syft.cyclonedx-json.json`,
  and SBOM retention keeps the images' current SBOMs as it keeps the
  repositories'.
- [x] 14.6 `ImageScanWorkflow` (ID `image/<digest>`), `RunImageScan`
  and `RecordImage`.
  Note (2026-12-06): the image branch sits in `EffectWorkflow` behind
  `GetVersion("image-effects")` and runs only when `CollectPurls` says
  images are on; `effects.json` still replays, and
  `effects-images.json` and `image-scan.json` are the new baselines.
  An `ImageScanWorkflow` takes a `capacity/scans` lease; at most
  `max_concurrent` run at once. The Job runs up to four times (three
  retries, backoff from a minute), then the image is recorded
  `failed` and tried again after `tag_ttl`; `too-large`,
  `rate-limited` and a fetch that finds no image are answers, not
  retries.
- [x] 14.7 `MatchImages`, and `MatchWorkflow` re-matching only the
  digests still referred to.
  Note (2026-12-06): `MatchWorkflow` is unchanged. A new database
  already asks `EffectWorkflow` for a pass over every repository
  (12.5); that pass's `ResolveImages` returns the referred digests with
  an SBOM and no match at the new build, and `MatchImages` matches only
  those. A digest nobody refers to is matched when it is next needed.
- [x] 14.8 The keyed difference in `internal/effects`; one
  `update_effects` row per severity for an image.
  Note (2026-12-06): `effects.ImageDiff` and `CountImage`, keyed by
  advisory and component; `Compute` takes the image branch for an
  update in `Input.Images` and leaves the rest as before, so with images
  off the effects and their digest are unchanged. Per severity there is
  a fixes row (count, base count, what remains) and an introduces row
  when something is introduced. Image rows set no rank (`sort=severity`,
  `fixes_rank`) and are never urgent.
- [x] 14.9 API: `subject`, `remains` and `unknown_reason` on the effect
  fields; `/images/{digest}` and its SBOM.
  Note (2026-12-06): `UpdateEffect` gains optional `subject`,
  `remains`, `fixes_base`, `unknown_reason` and `summary`, and an image
  update's counts add to its pull request's `fixes` and `introduces`.
  `PullRequestDetail.image_effects` lists each image update with its
  digests, database build and matches by component (fixes, introduces,
  remains, each marked base or not); the advisory list stays the
  packages'. `GET /images/{digest}` shows an image a repository in the
  caller's scope refers to, with its references and its newest match's
  counts; `GET /images/{digest}/sbom` streams the SBOM, checked against
  its SHA-256, rather than redirecting, since the artifacts client has
  no presigning. Both are 404 with image effects off. The event kinds
  `image.resolved`, `image.scanned` and `image.matched` are in the
  contract. `TestAPI_Images`, `TestAPI_ImagesOff`; the UI's
  `schema.gen.ts` is regenerated (the pages are 19.8).
- [x] 14.10 The effect summary by package type: "N fixes, M in the
  base image" in the API and the pull-request note. Image effects set
  no tier; a test proves `PlanRun` ignores them.
  Note (2026-12-06): `effects.ImageSummary`; the API sets `summary` on
  an image update's effect and on each `image_effects` entry. Under
  `annotate = "full"` an image-only update's note reads "this image
  update removes N fixes, M in the base image from the image", with
  what remains, and carries no severity label. Phase 15's tiers do not
  exist yet, so `TestPlanRun_ImageEffectsSetNoPriority` proves image
  effects add no severity label and no urgency, and leave the plan as
  with no effects apart from the note.
- [x] 14.11 Chart: the fetch step's egress policy, pull Secrets
  (private registries and Docker Hub) mounted in the fetch container
  only, the ephemeral-storage limit.
  Note (2026-12-06): `boopd.security.images` renders the `images` block,
  with `registries` keyed by host as the `registry` blocks. With
  `images.enabled` the chart renders a third scan egress policy, for
  pods labelled `boopd.dev/scan-egress=images`: no ingress, DNS, and
  `security.networkPolicy.images`, by default 443 to every IPv4 address
  outside the private, loopback, link-local and CGNAT ranges (an object
  store or mirror at a private address needs a rule added). Each
  registry's Secret is mounted in the scan worker, which resolves tags
  with it, and never in the Renovate worker; the image Job's `fetch`
  container alone mounts the Job-owned copy (14.5). The
  ephemeral-storage and `emptyDir` limits are in the Job spec, from
  `max_image_size`, not chart values. Security off, or images off,
  renders as before. `tests/scan_test.yaml`, and
  `just helm-config-validate` checks `values/images.yaml`.
- [x] 14.12 Tests: the in-process registry for resolution, including
  an index digest, a chart artifact and a `429` with `Retry-After`;
  the allowlist cases; a layer that expands past the limit; the e2e with
  two fixture images in an in-cluster registry.
  Note (2026-12-06): done but for the last two. `internal/scan/registry`
  runs an in-process registry: an index resolved to its platform
  digest, a digest with no matching platform, a Helm chart (not an
  image, no blob fetched), a `429` with `Retry-After` (not retried,
  the wait kept), `401` with basic and Docker config credentials, a
  mirror, a host outside the allowlist with no request made, the
  private-address dialer, and `Fetch` refusing an image over the cap
  before any layer. `TestImages_ResolveScanMatchEffect`
  (`internal/scan/scanrun`, integration) runs resolution, recording,
  matching and the effect over Postgres and that registry, and a newer
  database re-matching both digests with no registry request and no
  image Job.
  Note (2026-12-08): the last two are done, unblocked by a shipped
  setting rather than a test-only escape: DESIGN-0012 § Which hosts
  boopd will fetch from was amended to let a `registry` block say
  `private = true` (that host name alone may be dialled at a private
  address, by a fetch from it alone, redirects checked per name; IP
  addresses stay refused). `TestPrivateRegistry*` and
  `TestPrivateTransport_NeverLoopback` (`internal/scan/registry`) cover
  the dialer, the mirror rule and redirects from a public registry to a
  declared name and from a private one to an undeclared name;
  `TestImages_Private` and the validation cases the config;
  `testdata/image-private.yaml` the Job. `TestImages` (`test/e2e`) runs
  against the chart with the stub GitHub serving an in-memory registry
  at `stub-github.<ns>.svc:8443`, declared private.
  `Effect_OneFixOnePullPerDigest`: two repositories' runs propose
  `team/app` 1 to 2; each digest is scanned in exactly one image Job,
  given `--private`, each blob is fetched once, both images are
  `scanned`, and each repository's update fixes one high, in the base
  image, and introduces nothing. `Eviction_LayerPastTheLimit`: an
  image whose one layer is 320Mi of zeros (about 320Ki compressed,
  under a 2Mi `max_image_size`) passes the size check, and its image
  Job pod is evicted as the stub Syft unpacks it under `TMPDIR` past
  the 264Mi limit; the node stays Ready with no disk pressure, and the
  image is not recorded scanned. The workflow's later attempts (about
  seven minutes of backoff) are not waited for, so its ending
  `failed` is the workflow test's, not the e2e's. On the way: an
  effect pass has no database version until a repository SBOM has been
  matched (`LastDBVersion` reads `scans`), so image effects wait for
  the first repository match even when the database is present.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The image-digests fixture resolves the right tag on each side:
  `debian:12-slim`, not `debian:12`.
- An OCI Helm chart update ends as `not-an-image` with no layer
  pulled.
- A Dockerfile update between the two fixture images shows one fix,
  with one pull per digest across two repositories.
- A purl for a host outside the allowlist ends as `registry-denied`
  with no connection attempted.

Note (2026-12-06): the four hold, against an in-process registry and
Postgres rather than in the cluster (14.12).
`TestImages_ResolveScanMatchEffect` (`internal/scan/scanrun`,
integration) resolves the fixture's `debian:12-slim` on each side, not
`debian:12`; ends an OCI Helm chart update as `not-an-image` with no
blob requested; scans each of the two digests once across repositories
601 and 602, and shows one fix (a high in `libssl3`, in the base image)
with one medium remaining; and ends a reference on `evil.example.com`
as `registry-denied`. `TestResolve_Denied` (`internal/scan/registry`)
shows the registry received no request.

Note (2026-12-08): the third criterion also holds in the cluster:
`TestImages` (`test/e2e`) shows one fix for a Dockerfile update
between two fixture images in an in-cluster registry declared
private, across two repositories, with one image Job and one fetch of
each blob per digest (14.12).
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 15: Security policy

The code is written in order with the rest. Turning a policy on waits
for DESIGN-0009's rollout step 2: two weeks of comparing effects in
the homelab.

<!--docz:tasks:start-->
#### Tasks

- [x] 15.1 `internal/config`: `security_policy`, `policy_rule` and
  `default_security_policy`; validation (`reserved_routine` below
  `slots`, known tiers, rules naming a policy); the most specific rule
  wins.
  Note (2026-12-06): a rule matches on `owners` and `repos` (globs);
  every list it sets must match, and an exact repository beats a glob,
  which beats an owner alone, the first rule winning a tie. Selection by
  repository custom property (DESIGN-0010 § Policy scope) is not built:
  boopd reads no custom properties today. A policy without a mode is
  `off`; one in any other mode needs `security.effects`. The `policy`
  capability is effects with a policy in `prioritize` or `gate`.
- [x] 15.2 `internal/policy`: tiers from effects, `epss_promote`,
  `introduces_demote`, order inside a tier, and the slot arithmetic
  (slots, reserve, overflow, `min_tier`, cascade). Pure code with
  table tests for every combination.
  Note (2026-12-06): `policy.Decide` and `policy.Prioritize`.
  `TestDecide` names the cases (cascade, starvation, overflow and its
  bound, `min_tier`, open pull requests and Renovate's alert pull
  requests counted as security); `TestDecide_Combinations` checks the
  invariants over 153,600 combinations of slots, reserve, overflow,
  `min_tier`, open pull requests and candidate tiers.
  `introduces_demote` applies to security tiers only: a routine update
  fixes no tier to compare with.
- [x] 15.3 `PlanRun` computes the release set from effects and open
  pull requests, as a set of branches, and returns it in `RunPlan`,
  behind a version gate.
  Note (2026-12-06): `RepoWorkflow` gates it with
  `GetVersion("security-policy")` (replay history
  `repo-security-policy.json`); `PlanRun` reads the facts through
  `PolicyReader` (the store, as `boopd_worker`) and returns
  `RunPlan.Policy`, carried to `RunInput.Policy`. A branch whose newest
  pull request closed unmerged is not a candidate. Every plan is
  recorded as `policy.planned`.
- [x] 15.4 `jobinput.go` (INV-0007): the approval gate and the release
  rules in the run's global config, with rules for every upgrade of a
  released branch and `prPriority`; only `prConcurrentLimit`, set to
  slots plus overflow, in `force`; one shared cap with Phase 13's
  rules.
  Note (2026-12-06): `config.PolicyRules` and `config.PolicyOptions`
  (golden `testdata/policy/*.json`); `jobspec` sets the gate in the
  global config and merges the forced options beside the floor
  managers. The release rules come first; Phase 13's rules take what is
  left of `max_rules`. Release rules above `max_rules` on their own fall
  back to annotate with the reason `rule-cap`. Branches with an open
  pull request stay in the release set and need no rule.
- [x] 15.4a `CheckRepo` reports a repository whose own config sets
  `dependencyDashboardApproval`, at the top level or in a package
  rule. `PlanRun` marks it policy not enforced with the reason, plans
  it as `prioritize`, and a metric counts such repositories. A release
  the plan did not contain is reported from the next run's result.
  Note (2026-12-06): the config probe (discovery and `CheckRepo`)
  reports `top-level` or `package-rule`; `RepoState.OwnApproval` carries
  it to `PlanRun`, which records `not_enforced` and counts
  `boopd_policy_not_enforced_total`. An unplanned release is found by
  the next `PlanRun`: an open pull request opened since the previous
  gate plan with `released_by = none`, recorded in `unplanned` and
  counted by `boopd_policy_unplanned_total`.
- [x] 15.5 Mode `prioritize`: `prPriority` only.
  Note (2026-12-06): security branches only, at `Tier.Priority()`
  (ten per tier above routine).
- [x] 15.6 `renovate_alerts`: `keep` counts alert pull requests against
  slots; `disable` forces both alert options off.
  Note (2026-12-06): an open `*-vulnerability` branch counts as an
  open security pull request; `disable` forces
  `vulnerabilityAlerts.enabled` and `osvVulnerabilityAlerts` false, and
  is the default in gate mode.
- [x] 15.7 Failing open: the four fallback conditions, each recorded
  with its reason, none sending the base rule.
  Note (2026-12-06): `store-unreachable`, `findings-stale` (no finding
  set within `max_findings_age`), `db-stale` (effects not computed
  against a database within `max_db_age`) and `rule-cap`; each runs as
  annotate with no gate, no forced option and no policy rule, and is
  recorded and counted (`TestPlanRun_PolicyFallbacks`).
- [x] 15.8 Migration `0014_policy.sql`: `policy_plans`; `tier` and
  `released_by` on `pull_requests`. The event `policy.planned`.
  Note (2026-12-06): the migration is `0015_policy.sql`; 0014 was
  taken by Phase 14. A pull request takes its tier and `released_by`
  (`policy`, `tick`, `renovate-alert`, `none`) from the plan in force
  when it opened, and a plan applied late recomputes the ones opened
  since, so a rebuild matches. Plans are kept 30 days per repository.
  Note (2026-12-08): decided: `released_by` is `none`, not null, for a
  pull request no plan covered, so the column holds the design's four
  values; `tier` stays null when no plan names the branch. The apply
  writes `none`, and migration `0018_released_by_none.sql` sets the rows
  recorded before, which is what a rebuild gives. The API carries
  `released_by: none` for such a pull request, and
  `TestPolicy_FactsPlansAndReleases` and `TestAPI_Policy` check `none`
  where they checked null.
- [x] 15.9 API: `/repositories/{id}/policy`, `/policies`, `tier` and
  `released_by` as fields and filters.
  Note (2026-12-06): `/repositories/{id}/policy` is the policy
  `boopd.hcl` resolves (null for none) and the newest plan (null until
  one), held entries with `ahead`. `/policies` lists every policy with
  the onboarded repositories in scope it covers, and a page of
  repositories with their newest plan (slots in use under gate). A pull
  request no plan covered has neither field. `schema.gen.ts`
  regenerated for the UI.
- [x] 15.10 Metrics: releases by tier and policy, held updates, time
  from finding to pull request and to merge, fallback runs, slots in
  use.
  Note (2026-12-06): `boopd_policy_releases_total`,
  `boopd_policy_held_updates`, `boopd_policy_slots_in_use`,
  `boopd_policy_fallback_total`, `boopd_policy_not_enforced_total`,
  `boopd_policy_unplanned_total` and
  `boopd_policy_finding_to_pr_seconds{tier,stage}`.
- [ ] 15.11 Tests: replay; golden rules; the e2e with more candidates
  than slots (the release set gets pull requests, the rest are under
  Pending Approval, a tick releases one, a repository's own
  `prConcurrentLimit: 1` does not block a release, a repository's own
  package rule still applies, and a repository that sets approval
  itself is reported as not enforced).
  Note (2026-12-06): done but for the run against GitHub. Replay
  history `repo-security-policy.json`;
  golden rules in `internal/config/testdata/policy`.
  `TestRenovate_PolicyGateDryRun` (`just e2e-renovate`) runs the pinned
  Renovate in dry run on its local platform with three candidates and
  two slots: the two released branches resolve without approval and the
  held one needs it, the forced limit (3) beats the repository's own
  `prConcurrentLimit: 1`, and the repository's own package rule labels
  every branch. The local platform opens no pull requests and has no
  dashboard, so pull requests for the release set, Pending Approval and
  a tick are shown on boopd's side instead: `released_by = tick` in
  `TestPolicy_FactsPlansAndReleases` (store, integration), and not
  enforced in `TestPlanRun_PolicyNotEnforced` and the probe's
  `TestParseConfig_OwnApproval`.
  Blocked: the run against GitHub (pull requests for exactly the
  release set, the rest under Pending Approval, a tick releasing one)
  needs a real App and a scratch repository: Renovate's local platform
  has neither pull requests nor a dashboard, and `test/fakegithub` does
  not serve what Renovate needs to run against it. It belongs with a
  person's check like 7.9.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- In the e2e, exactly the release set gets pull requests.
- Each fallback condition yields ordinary Renovate behaviour and a
  recorded reason.
- A policy set to `off` produces a run config byte-identical to
  today's.

Note (2026-12-06): the second and third hold; the first holds as far
as Renovate's local platform goes. `TestRenovate_PolicyGateDryRun`
shows Renovate resolving exactly the release set without approval and
the rest needing it; that Renovate then opens pull requests only for
those is its documented approval behaviour, not exercised against
GitHub here (15.11, Blocked). `TestPlanRun_PolicyFallbacks` runs each
of the four fallbacks (and a missing database version) as annotate with
no gate, no forced option and no policy rule, and records and counts
the reason; `TestRunRenovate_PolicyConfig` shows a fallback's run
config byte-identical to one without a policy. `TestPlanRun_PolicyOff`
shows `off` and `annotate` asking for nothing and planning nothing, and
`TestRunRenovate_PolicyConfig` and `TestBuildEnv_Policy` that a run
without a policy builds today's config byte for byte.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 16: Signals and outcomes

DESIGN-0011 without a model.

<!--docz:tasks:start-->
#### Tasks

- [x] 16.1 `internal/ingest/payload.go`: `pull_request` keeps
  `additions`, `deletions`, `changed_files` and the release-notes
  section of the body in its decoded subset.
  Note (2026-12-06): the subset is built in `store_sink.go`, beside
  the other kinds' subsets, not in `payload.go`. `ReleaseNotes`
  (`notes.go`) cuts the body from the "Release Notes" heading to the
  "Configuration" one, capped at 32 KiB on a UTF-8 boundary. The sizes
  and the author also go into `pull_requests`; boopd_scan reads the
  notes through a column-level grant on `webhook_deliveries`
  (`store.ReleaseNotes`, for Phase 17).
- [x] 16.2 The pull-request reconcile reads the combined check
  conclusion (DESIGN-0011 OQ3).
  Note (2026-12-06): the search asks for
  `commits(last: 1) { statusCheckRollup { state } }` and the sizes;
  `pr.synced` carries `checks` (success, failure, pending, none) and the
  dedupe key includes it, so a change of state is a new event. The
  reconcile then asks `AssessWorkflow` for a pass over the repositories
  it synced.
- [x] 16.3 Migration `0015_assessment.sql`: `pr_signals`,
  `update_outcomes`, `update_classifications`.
  Note (2026-12-06): `0016_assessment.sql`; 0015 is Phase 15's policy.
  `pull_requests` gains `additions`, `deletions`, `changed_files`,
  `checks` and `author`. `pr_signals` stores `fleet_open_since` (the
  median opened_at) rather than `fleet_open_days`, so signals do not
  change every day; readers turn it into days. `update_classifications`
  has the design's columns and is not a projection: a rebuild keeps it.
  `grant_scan_roles()` is redefined for the three tables.
- [x] 16.4 `internal/assess`: `version_distance` per ecosystem,
  `diff_shape`, and the fleet signals (`fleet_merged`,
  `fleet_reverted`, `fleet_closed`, `fleet_open_days`).
  Note (2026-12-06): `VersionDistance` handles `v` prefixes, PEP 440
  epochs (an epoch change has no distance), four-part and qualified
  versions; a difference past the numbers sets `other`. `DiffShape`
  adds `manifest-only` and `unknown` to the design's shapes and is a
  count, since webhooks name no files. An update's fleet identity is
  (datasource, package, from, to), as purls may be missing. Fleet counts
  of a pull request assessed before its siblings settle on the next
  pass.
- [x] 16.5 Outcomes from events: `clean`, `fixed-up`, `reverted` and
  `abandoned`; a human commit is a `synchronize` whose pusher is not
  the bot.
  Note (2026-12-06): `assess.DecideOutcome`. A revert is a run started
  after the merge, within 14 days, that finds the dependency at the old
  version (or older than the new) or proposes the same update again.
  Outcomes inside the 14 days, and `abandoned` for a pull request open
  past 60 days, are recorded with `final = false` and decided again.
  Note (2026-12-08): decided: the 6-hour sweep and the provisional
  outcomes (`final = false` inside the 14 days, and `abandoned` past 60
  days, decided again) are accepted as built. No change.
- [x] 16.6 `AssessWorkflow` on the `boopd-scan` queue with
  `ComputeSignals` and `RecordAssessment`; the events `update.assessed`
  and `update.outcome`.
  Note (2026-12-06): one execution, `assess`, built like
  `EffectWorkflow` (settle a minute, merge requests, continue as new);
  ingest asks after a bot pull request's delivery, the reconcile after
  it synced, both best effort. A sweep over every pull request every 6
  hours decides the outcomes no event announces. Registered through
  `worker.ScanOptions.Extra` (`internal/assess/assessrun`, in the
  `scanOnly` list); on with the `assessment { enabled }` block and the
  scans capability. Replay history `assess.json`.
  Note (2026-12-08): decided: the sweep every 6 hours stays as built
  (see 16.5).
- [x] 16.7 API: the compact assessment on `/pull-requests` and
  `/updates`; the detail on a pull request.
  Note (2026-12-06): `assessment` (AssessmentCompact) on `PullRequest`
  and `Update` (an update's own distance and fleet with its pull
  request's size, shape, CI and outcome), and `assessment_detail` on
  `PullRequestDetail` with each update and the outcome's evidence;
  `classification` stays absent until Phase 17. Only with the
  `assessment` capability.
- [x] 16.8 Tests: table tests for distance and shape; fixtures for each
  outcome, with a revert and a human fix-up commit.
  Note (2026-12-06): `internal/assess` table tests;
  `TestAssess_SeededStore` and `TestAssess_ProvisionalThenReverted`
  (`assessrun`) run both activities against Postgres with a revert, a
  human push and each outcome; the every-kind apply test and the
  rebuild log cover both events.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- Every open pull request in the seeded store has signals, and every
  closed one an outcome.
- No request leaves the cluster in this phase.

Note (2026-12-06): both hold. `TestAssess_SeededStore` seeds open,
merged (clean and fixed-up), reverted and closed pull requests across
four repositories, runs a sweep, and checks that every open one has a
`pr_signals` row and every merged or closed one an `update_outcomes`
row (and the provisional `abandoned` for one open 70 days); a second
pass records nothing and a rebuild matches. `ComputeSignals` and
`RecordAssessment` read and write the store only: `assessrun.Deps`
holds no GitHub client, HTTP client or Temporal client, and the CI
state comes from the boopd worker's existing reconcile.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 17: The classifier

Gated on task 1.7.

<!--docz:tasks:start-->
#### Tasks

- [x] 17.1 `internal/classify`: the `Classifier` interface, `Input`,
  `Output` and `Usage`; strict validation of the output against the
  schema; length caps.
  Note (2026-12-06): `classify.Parse` rejects unknown or missing
  fields, anything after the JSON, code fences, invalid
  UTF-8, values outside the enums, a confidence outside 0 to 1, more
  than 3 statements, and a statement over 200 runes or with control,
  format (bidi, zero-width) or private-use characters; whitespace is
  collapsed; the answer is capped at 4 KiB. The interface gains
  `Local()` and `CanPrivate()` beside the design's methods, so the set
  can pick classifiers without knowing providers. `Input` has no
  repository field. Fuzzed (`FuzzParse`).
- [x] 17.2 The OpenAI-compatible client with named endpoints and a
  `use` order. The next endpoint is tried after a connection failure,
  a timeout, a `429` or a `5xx`, and never after an off-schema answer.
  Note (2026-12-06): `classify.Client`, plain `net/http`. A strict
  `json_schema` response format, temperature 0, a 60 s timeout per
  endpoint (not configurable), redirects not followed, a 1 MiB response
  cap. Any other status ends the attempt (`StatusError`); the endpoints
  passed over are on `Usage.Skipped`. A server that rejects
  `response_format` answers 400 and is not retried elsewhere.
- [x] 17.3 The Anthropic Messages client.
  Note (2026-12-06): the same client with the `anthropic` provider:
  `POST {url}/v1/messages`, `x-api-key`, `anthropic-version:
  2026-10-21`, `output_config` with a JSON schema format and `effort:
  low`, no sampling parameters; only `end_turn` with text blocks is
  read, thinking blocks are ignored, and `529` moves to the next
  endpoint. Raw HTTP rather than the Anthropic Go SDK, which is not in
  `go.mod`; one request shape did not justify the dependency.
- [x] 17.4 `internal/config`: `assessment`, `classifier` and `endpoint`
  blocks, `use_public`, `use_private`, `shadow`, `public_registries`,
  `max_per_day`, `max_input_bytes`.
  Note (2026-12-06): a classifier's own `url`, `local` and
  `api_key_secret_ref` are shorthand for one endpoint; `anthropic`
  defaults its URL. Validated: providers, unknown and duplicate names,
  `use_private` needs a local endpoint, a classifier cannot be shown
  and in shadow, `https` unless local, no user, query or fragment, the
  bounds (1 to 100000 calls, 4096 to 262144 bytes). `use_public` and
  `use_private` default to empty, so the block alone runs nothing.
  Keys are read only by boopd-scan (`Config.ReadClassifierSecrets`).
- [x] 17.5 The prompt as a versioned file in the repository, its
  version in the cache key.
  Note (2026-12-06): `internal/classify/prompts/v1.txt`, embedded;
  `PromptVersion = "v1"` is in the `update_classifications` key and
  the pointer. A test pins each version's hash, so editing a prompt
  without a new version fails. The notes go in a JSON object the prompt
  calls data, cut on a character boundary to `max_input_bytes`.
- [x] 17.6 The activity `ClassifyUpdate`. The name avoids
  `internal/activities/classify.go`, which classifies run outcomes.
  Note (2026-12-06): in `internal/assess/assessrun`, registered only
  when the file names classifiers. `ComputeSignals` decides each open
  pull request's pointer (`update.assessed` gains `classification`:
  the shown classifier's row, or `pending`, or `skipped` with a reason)
  and returns requests for the lead update's missing rows;
  `AssessWorkflow` holds up to 500 per pass, ordered, asks in batches of
  10 and passes again over the repositories whose pointers moved.
  Behind `workflow.GetVersion("assess-classify")`; `assess.json`
  replays and `assess-classify.json` is recorded. Only an open pull
  request's lead update is classified, with the whole body's notes.
  `depguard` keeps `internal/classify` out of workflows and the store
  out of `internal/classify`.
- [x] 17.7 Privacy: a package is public only by the allowlist; anything
  else goes to a `local` endpoint or is not classified; the request
  never carries a repository name.
  Note (2026-12-06): public means the purl type is in
  `public_registries`, the purl has no `repository_url`, and its
  namespace is not a fleet owner's (`github.com/<owner>` in Go,
  `@<owner>` in npm). The store records no registry URL, so a private
  registry that mirrors a public type under another namespace is not
  detected; that is a gap. A private package skips non-local endpoints
  in the client as well as in the set, and a shadow classifier with no
  local endpoint is not asked. The model gets the purl without version,
  the versions, the update type and the notes.
- [x] 17.8 The budget: a daily cap that holds under concurrency, and
  the order when it is short.
  Note (2026-12-06): `classifier_budget` (migration
  `0017_classifier.sql`), one conditional upsert per call, per
  classifier and UTC day; a call that reaches no endpoint is given back.
  Requests are ordered by findings fixed, then repositories affected.
  With the cap spent the pointer is `skipped` (`budget`) and the next
  day's pass asks again.
- [x] 17.9 Shadow classifiers: run, stored, not shown.
  Note (2026-12-06): the pointer names only the shown classifier, and
  the API joins only the pointer's row, so a shadow answer reaches no
  pull request read and no `risk` filter; the eval marks rows `shown`
  or `shadow`.
- [x] 17.10 `GET /assessments/eval`: per classifier, endpoint and
  prompt version, against the `update_type` baseline.
  Note (2026-12-06): `assess.Eval` over the decided pull requests with
  a final outcome whose lead update has a classification: precision and
  recall of `high` and of `major`, `beats_baseline` on precision, the
  `unknown` rate, failed answers apart, and calibration in four
  confidence buckets. Operators only (403), 404 with assessment off.
  The API also gains `classification` on the compact assessment (with
  `conflict`: `low` on a major update, `high` on a lockfile-only patch
  or digest; the design's "large diff" part is not used) and the
  detail, and the `risk` filter on `/pull-requests`. A failed answer's
  error text is not exposed, since it can quote the model.
- [x] 17.11 Chart: the classifier Secret; the scan worker's egress to
  each configured endpoint host.
  Note (2026-12-06): `boopd.assessment.classifiers`, `usePublic`,
  `usePrivate`, `shadow`, `publicRegistries`, `maxPerDay`,
  `maxInputBytes`; keys mount on the scan worker only. The scan worker
  had no NetworkPolicy, so `security.networkPolicy.worker` (off by
  default) renders one: DNS, the operator's `egress` rules, and a rule
  per endpoint host and port (an in-cluster Service's namespace, an IP,
  else public addresses, since a NetworkPolicy cannot name a host).
  Defaults render as before.
- [x] 17.12 Tests: fake OpenAI-compatible servers for the endpoint
  order; injection fixtures; malformed, oversized and off-schema
  responses; the golden set of hand-labelled updates.
  Note (2026-12-06): `internal/classify` (endpoint order, statuses,
  private routing, no redirect, request shapes for both providers, 16
  injection fixtures, `FuzzParse`); `TestClassify_*` in `assessrun`
  against Postgres and fake servers; `TestAPI_Classification`; chart
  unit tests. The golden set is 30 synthetic hand-labelled updates
  (`testdata/golden.json`); `TestGolden_Endpoint` runs it against an
  endpoint only when `BOOPD_GOLDEN_URL` is set, so it has not run
  against Jev.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- An injection fixture cannot produce a stored value outside the
  schema, and no code path other than display reads the output.
- A private-registry package never reaches an endpoint with
  `local = false`.
- With the budget spent, updates are assessed with signals only and
  marked skipped.

Note (2026-12-06): all three hold against stub servers; turning the
classifier on still waits on task 1.7.
Note (2026-12-08): task 1.7 is answered and the `systemone` provider
is built (`internal/classify/systemone.go`). The three criteria hold
for it too: its answers are probabilities, and the classification it
stores is decided in code and parsed like any other;
`TestSystemOne_AnswersOffSchema` discards an answer set that is not
exactly the questions asked; a `systemone` endpoint is never `local`,
so `use_private` cannot name one; and `TestClassify_SystemOneVersion`
keys its rows by `systemone-v1`. Live against `jev-1.14.0`, the 44
golden updates agree on risk 43 times and on notes quality 42 times,
with none off schema, for 58,131 input tokens ($0.0024). `TestClassify_Pass` sends notes
that tell the model to answer outside the schema to two fake models
that obey; both answers are recorded `failed` with no risk, and a
query over `update_classifications` finds no stored value outside the
schema. The 16 injection fixtures in `internal/classify` either fail
`Parse` or parse into the schema. The output is read only by the API
for display (`internal/api/assessment.go`); no workflow, activity,
policy or rule reads it. In the same test the fleet owner's own
`@acme/widgets` reaches only the `local = true` endpoint and no shadow
classifier, and no request carries the repository or branch.
`TestClassify_Budget` spends a cap of one: the second update's pointer
is `skipped` (`budget`), every pull request still has signals, and a
call to a down endpoint is given back; `TestClassify_ReserveConcurrent`
takes exactly the cap from 40 concurrent reservations.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 18: UI foundation, findings and scans

DESIGN-0013 phases 0 and 1. Ships with M1 and M2.

<!--docz:tasks:start-->
#### Tasks

- [x] 18.1 `SeverityCounts`, `SlotMeter` and `ModelOutput` are built
  here first, under `ui/web/src/components/proposed/`, on the current
  design-system release, each with its tests. One GitHub issue per
  component is opened on the design-system repository with the mock,
  its props and screenshots. When a release carries a component,
  boop's pin moves and the local copy is deleted, in its own pull
  request. Nothing in this document waits for that release.
  Note (2026-12-06): the components are built. The issues are
  donaldgifford/design-system#39 (`SeverityCounts`), #40 (`SlotMeter`)
  and #41 (`ModelOutput`). Their screenshots follow once the k3d
  visual run renders the components on a page.
- [x] 18.2 `ui/web/src/api`: the capabilities query; `gen:api` after
  each backend phase.
- [x] 18.3 `nav.ts`: the `SECURITY` group and capability-aware entries;
  the command palette's advisory and package lookups.
- [x] 18.4 `badges.tsx`: the severity, bucket, tier, finding-state,
  source, policy-mode, risk and outcome maps, each with a `muted`
  fallback.
- [x] 18.5 `views/findings.tsx`: the kind control, grouped rows, chips
  and the detail panel.
  Note (2026-12-05): `GET /findings` has no bucket yet, so the bucket
  column and chip and the panel's "fixed by" links come with effects
  (M4); a source's stale label comes with the source status rows
  (19.1).
- [x] 18.6 `views/advisory.tsx`.
  Note (2026-12-05): each affected repository's bucket and fixing pull
  request come with effects (M4), as for 18.5.
- [x] 18.7 `views/repository.tsx`: scan state and **Rescan** in the
  header; the Scans tab; the "All components" view and
  **Download SBOM** in Dependencies.
  Note (2026-12-05): the repository read has no scan fields, so the
  header's scan state and the "Last scan" figure are the newest row of
  `GET /repositories/{id}/scans`, polled every 5 s while it runs.
- [x] 18.8 `ui/server/proxy.ts`: the rescan POST in `actionPaths`.
- [x] 18.9 The untrusted-text rules: text nodes only; `https` links
  with `rel="noopener noreferrer"`; the ESLint ban list gains a
  Markdown renderer and `dangerouslySetInnerHTML`, with its test.
- [x] 18.10 Fixtures in `ui/web/testing/data.ts`; view tests; proxy
  tests; a pinned screenshot per new page; axe.
  Note (2026-12-05): `/findings`, and an advisory when
  `BOOP_E2E_ADVISORY` names a seeded one (21.4), joined `PAGES` in
  `ui/e2e/stack.ts`, so the visual spec pins their screenshots and the
  flows run axe on them. The images render only in the pinned
  Playwright image against the k3d stack (`just ui-visual`), which did
  not run here. Axe passed on every new page and tab in a local run
  against the BFF and a stub API over the fixtures.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just ui-lint`, `ui-test` and `ui-build` pass; `check:tokens` finds
  no colour outside the package's tokens.
- With every capability off, the UI is today's UI.
- An operator's rescan reaches the API, and a non-operator sees no
  button.

Note (2026-12-05): the first holds: `just ui-lint` (with
`check:tokens`), `just ui-test` and `just ui-build` pass. The second is
`ui/web/src/views/security.test.tsx` § "every capability off": with the
capabilities seeded off and with them unanswered, the sidebar is
exactly the nine entries of before, the repository page has today's
tabs, figures and buttons, and no security endpoint is called; the nav
test holds `navFor` to the same list, and a local run showed the page
unchanged. The third is the same file's rescan tests (the operator's
POST reaches the API client, a viewer has no button), the proxy test
that forwards the rescan POST from the UI's origin only, a local run
through the BFF to a stub API answering 202, and the Playwright flows
(`ui/e2e/flows.spec.ts`), whose rescan flow runs once 21.4 seeds a stack
with scans on (`BOOP_E2E_SCANS=1`).
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 19: UI for sources, effects and images

DESIGN-0013 phases 2 to 4. Ships with M3 and M4.

<!--docz:tasks:start-->
#### Tasks

- [x] 19.1 `views/sources.tsx` and `views/imports.tsx`, with stale
  labels and the scanner rows from `GET /scanners`.
  Note (2026-12-06): Sources shows with imports or scans on (scans
  alone gives the scanner rows only). `GET /sources` is 403 without an
  every-owner view, so an owner sees a note there and their imports on
  `/imports` (OQ12 as the API has it). A finding's report from an
  import source is labelled stale once unseen past the source's
  `stale_after`.
  Note (2026-12-08): decided, OQ12 as the design has it. `GET /sources`
  no longer answers 403: an operator or an every-owner view sees every
  count, and an owner sees every source with its documents, findings,
  rejects and open and stale findings counted over their own
  repositories, and as its last error the newest rejection of one of
  their own documents (an unattached reject stays an operator's). The
  page drops the note that sent an owner to `/imports`.
  `TestAPI_Imports` now checks the owner's scoped row where it checked
  the 403.
- [x] 19.2 `views/pulls.tsx`: the Fixes and Introduces columns, the
  chips and the sort control.
  Note (2026-12-06): the effect has no reason field, so the reason an
  effect is unknown is read from its updates (no updates known, an
  image, a side with no purl, or not matched yet; DESIGN-0009 §
  Limits). Fixes links to the pull request's Security tab.
- [x] 19.3 `views/pull.tsx` at `/pulls/$repo/$number` with the
  Overview, Security and Timeline tabs; the panel's "Open" link.
  Note (2026-12-06): `AdvisoryEffect` gained `kev` and `epss` for the
  Security tab; the database and its age are the repository's
  `GET /repositories/{id}/security`. Each advisory's sources are on its
  advisory page, one click away, not in the tab.
- [x] 19.4 `views/waiting.tsx`: the Fixes column and its chip.
  Note (2026-12-06): `/dashboard-items` gained `fixes_severity` for the
  chip.
- [x] 19.5 The repository's Security tab: the four buckets and their
  top items.
- [x] 19.6 `views/estate.tsx`: three KPIs, the bucket list and the
  `fix-not-proposed` trend, each linking to `/findings`.
- [x] 19.7 `views/packages.tsx`: the Findings card.
- [x] 19.8 Image effects: the image mark, `remains`, the reason for
  `unknown`, and the Image card (after Phase 14).
  Note (2026-12-06): an image update's counts carry the image mark and
  what remains wherever Fixes shows (pull requests, waiting, an update
  row with its summary). The reason for `unknown` is the API's
  `unknown_reason` where it gives one, in words; the derivation from the
  updates stays as the fallback for package updates and for images with
  image effects off. The Security tab gains a card per image update
  (fixes, the base-image share, introduces, remains, the database, both
  images from `GET /images/{digest}`, the matches by component). The
  package page's Image card is partial: the API has no read from a purl
  to its digests, so it shows the images of the first pending update
  with a pull request, read from that pull request's `image_effects`,
  and says so for an image no pull request updates. Tests in
  `views/effects.test.tsx` ("image effects (19.8)"); axe passed on the
  pull requests list and panel, the Overview and Security tabs (known
  and unknown image effects), waiting and an image package, against the
  BFF and a stub API over the fixtures. `just e2e-ui` passed on the
  local k3d stack, which runs no image effects, so it saw their off
  state. The pinned screenshots did not run.
  Note (2026-12-08): decided: `GET /images?purl=` reads from an image
  purl to its digests. It takes a `pkg:docker` or `pkg:oci` purl
  (`images.FromPurl`) and lists the images resolved for the repository
  it names, newest referred to first, at most 50, with their references,
  visible as `/images/{digest}` is; a digest version narrows it, a tag
  version does not (INV-0006: Renovate's version is not always the
  tag). The package page keeps the pull request's two images and adds
  Known images, the newest shown as an image card until another row is
  picked, so every image has its card (`TestAPI_Images`, `TestFromPurl`,
  `views/effects.test.tsx`). The UI test that checked the "no digest to
  show" note now checks the known images.
- [x] 19.9 Tests, screenshots and axe for each.
  Note (2026-12-06): `views/effects.test.tsx` covers 19.1 to 19.7, each
  with its capability on and off. `/imports`, `/sources` and the seeded
  pull request's page (`BOOP_E2E_PULL`) joined `PAGES` in
  `ui/e2e/stack.ts`; `just e2e-ui` passed on the local k3d stack, with
  axe on those pages and the panel's Open link, but that stack runs no
  effects or imports, so it saw their off states. The two one-click
  flows and the Security tab's axe run once 21.4 seeds effects
  (`BOOP_E2E_EFFECTS=1`). Axe passed on every new page and tab with
  effects and imports on in a local run against the BFF and a stub API
  over the fixtures. The pinned screenshots (`just ui-visual`, in the
  pinned Playwright image) did not run here; no snapshot is committed
  for any page yet. The advisory page's affected repositories still
  carry no bucket or fixing pull request: `AffectedRepository` has
  neither.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- From the pull requests list, one click reaches the advisory a pull
  request fixes; from a finding, one click reaches its fixing pull
  request.
- An `unknown` effect shows its reason and never a zero.

Note (2026-12-06): the first holds in `views/effects.test.tsx`. From the
list, one click on a pull request's Fixes reaches its Security tab, where
each advisory it fixes is named, with severity, KEV and EPSS; the
advisory's own page is the second click (the row's panel lists the same
advisories). From a finding, **fixed by #N** in the Bucket column or the
panel reaches the fixing pull request in one click; the repository's
Security tab and the package's Findings card carry the same link. The
Playwright flows for both (`ui/e2e/flows.spec.ts`) run once 21.4 seeds
effects. The second is the same file's "an update's effect" and pull
request tests: an unknown effect is "?" with its reason as a title and
to a screen reader, an empty count beside it is never rendered, the
Security tab says why it is unknown instead of "nothing known", and a
waiting item without a known effect shows "?" with its reason.

Note (2026-12-08): decided: when a pull request fixes exactly one
advisory, one click on its Fixes reaches that advisory's page. The list
item gains `fixes_advisory` (the one advisory its package updates fix,
when no image update adds fixes; `TestAPI_Effects`), and the cell links
to `/advisories/<id>`; any other pull request's Fixes still opens its
Security tab, where the advisory is the second click
(`views/effects.test.tsx`, "one click on Fixes reaches the advisory").
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 20: UI for policy and assessment

DESIGN-0013 phases 5 and 6. Ships with M5 and M6.

<!--docz:tasks:start-->
#### Tasks

- [x] 20.1 `views/policy.tsx`.
  Note (2026-12-06): the policies with their settings and what each
  covers, and the repositories in scope with mode, slots in use
  (`SlotMeter`), held and any fallback or not-enforced reason; a row
  opens the repository's Security tab. The route's `policy` and `mode`
  search parameters (DESIGN-0013 § Routes) are not built: `/policies`
  filters by `owner` only, and a policy is resolved in Go, not SQL, so
  a server-side `policy` filter needs more than a query change.
- [x] 20.2 The policy card on the repository's Security tab:
  `SlotMeter`, the release set, the held queue and any fallback
  reason.
  Note (2026-12-06): `components/policy.tsx`; also the not-enforced
  reason, the branches opened without a release (`unplanned`) and a
  count of held entries past the plan's first 100.
- [x] 20.3 Tier and `released_by` on pull requests; held positions on
  waiting items.
  Note (2026-12-06): a Tier column, `tier` and `released_by` chips, and
  the tier in words on the panel and the Overview. Held positions
  needed the API: `DashboardItem.held` (tier, reason, `ahead`, the
  plan's `free`, advisories, `planned_at`) from the repository's newest
  plan under gate, read for a page in one query (`LatestGatePlans`),
  with the policy capability on only (`TestAPI_Policy`,
  `TestAPI_PolicyHeldCapabilityOff`). An item past the plan's first 100
  held entries has no position.
  Note (2026-12-08): decided: `DashboardItem.held` (`HeldPosition`) is
  recorded as an amendment to DESIGN-0010 (§ Endpoints) and DESIGN-0013
  (§ Waiting, § API gaps).
- [x] 20.4 The Assessment column on the pull requests list, and the
  Assessment tab on the pull request page with `ModelOutput`, the
  conflict notice and the outcome.
  Note (2026-12-06): `components/assessment.tsx`. The column shows the
  size, the fleet line and the classification as schema values only:
  the risk badge from its enum (anything else reads `other`), a
  confidence in [0, 1], or the state; the conflict is a mark whose
  tooltip is boopd's fixed words, and its own text is on the tab. The
  panel and the Overview carry the same summary. A `risk` chip with
  presets; `filtersOf` checks the enum again, since the router keeps a
  value `parsePullsSearch` dropped. The tab lists every signal with its
  source, the outcome with its evidence, the classification (state or
  skip reason, risk, confidence, classifier, endpoint) with its two
  statement lists in `ModelOutput`, and each update's own signals.
  `ModelOutput` now wraps an unbroken statement (`wrap-anywhere`). No
  `classifier` capability was added: the UI reads a classification's
  presence from the data, and the `risk` chip and the eval say plainly
  when no classifier is shown.
  Note (2026-12-08): decided: `/capabilities` gains `classifier`, on
  with assessment and a classifier in `use_public` or `use_private`
  (shadow classifiers alone leave it off). The pull requests list offers
  the `risk` presets and chip, sends `risk`, and shows the risk part of
  the Assessment column, the panel and the Overview only with it on
  (`TestAssessment_ClassifierCapability`, `views/assessment.test.tsx`).
  The `bun test` crash (exit 133) seen while this task was built, with
  the list loaded from an off-enum `risk` and the API answering 404, did
  not reproduce on Bun 1.3.14: not with today's code, not with
  `filtersOf` sending the off-enum value as it did then, not with the
  panel open, and not in three runs of the whole suite (304 passed).
  Exit 133 is SIGTRAP, how Bun aborts on an internal panic; nothing in
  boop sends it, so it is taken as Bun's; if it returns, keep the
  crash report Bun prints and file it upstream.
- [x] 20.5 `views/assessment.tsx`, operators only.
  Note (2026-12-06): per classifier, endpoint and prompt version,
  shown or shadow, outcomes and not clean, high and the `major`
  baseline as precision and recall, beats baseline, unknown rate and
  failed; a `BarBuckets` per row of the observed rate by stated
  confidence, with its table. `NavItem.operator` keeps the entry from
  a viewer (`navFor(caps, operator)`, the sidebar and the palette), and
  a viewer who follows a link gets "Operators only" with no request.
- [x] 20.6 Tests: the injection fixtures render inert; model output
  appears only inside `ModelOutput`.
  Note (2026-12-06): the policy half is done: `views/policy.test.tsx`
  covers 20.1 to 20.3 with the policy capability on and off, and
  `/policy` joined `PAGES` in `ui/e2e/stack.ts`. The assessment half:
  `views/assessment.test.tsx` over fixtures in `testing/data.ts` that
  mirror `internal/classify/testdata/injection.json` (markup, a
  `javascript:` link in Markdown, a direct instruction, a bidi
  override, a layout of newlines, an over-long statement) plus a
  homoglyph risk and a confidence of 100. `/assessment` joined `PAGES`,
  and a viewer flow checks for no eval. The seeded e2e store has no
  assessment, so the k3d run sees assessment off.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A held update shows why it waits and how many are ahead of it.
- Model text never appears in a table cell, a tooltip or a page title.

Note (2026-12-06): the first holds. In `views/policy.test.tsx` a held
waiting item reads "held · waits for a free slot · 3 ahead in tier
high, 0 slots free", on `/waiting` and the repository's Waiting tab,
and the policy card lists each held entry in rank order with its reason
and position; `TestAPI_Policy` shows the API giving the position from
the newest gate plan. Axe passed on `/policy`, the Security tab (gate,
fallback), the Waiting tab, `/waiting`, `/pulls`, its panel and a pull
request page, light and dark, in a local run of the built UI against a
stub API over the fixtures. `just e2e-ui` passed on the local k3d stack
(`/policy` with axe), which runs no policy, so it saw the off state; a
first run failed once on the unrelated recheck flow and passed on the
rerun. The pinned screenshots (`just ui-visual`) did not run. The
second criterion is M6's (20.4 to 20.6).

Note (2026-12-06): the second holds. In `views/assessment.test.tsx`
the pull requests list, its panel, the Overview and the Assessment tab
render the injection fixtures, and a walk over the whole document finds
every piece of model text inside a `ModelOutput` frame and none in a
table cell, a heading, an attribute (so no tooltip) or
`document.title`; no script, image or non-https link appears. The list
cell shows only the risk enum (an off-enum value reads `other`), a
confidence in [0, 1] or the state, and the conflict mark's tooltip is
boopd's fixed words. Axe passed on `/pulls`, its panel, a pull request's
Overview and Assessment tab (classified and skipped) and `/assessment`
(operator and viewer), light and dark, in a local run of the built UI
against a stub API over the fixtures. `just e2e` passed on the local
k3d cluster, and `just e2e-ui` passed (26 passed, 4 skipped for want of
scanners or effects in the seeded store), with `/assessment` under axe
and the viewer flow; the stack runs no assessment, so it saw the off
state. The pinned screenshots (`just ui-visual`) did not run.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 21: End to end, CI and documentation

<!--docz:tasks:start-->
#### Tasks

- [x] 21.1 `test/e2e/scan_test.go`: a fixture repository with one
  known-vulnerable dependency, one planted fake secret and one
  misconfigured Terraform file gives three findings, and the secret's
  text is nowhere.
  Note (2026-12-06): `TestSecurity` installs the chart with security
  on, Garage in the namespace as the bucket, and the stub scanner as
  syft, trivy and grype. The fixture is the new `mixed` tree in
  `internal/scan/testdata/trees.txtar` (minimist 1.2.5, an SSH rule
  open to the world, and a `prod.env` with a token planted fresh each
  run), recorded from the real scanners. The stub puts the scanned
  file's secret line back into Trivy's redacted recording, so the test
  shows boopd's own redaction. `Scan_FindingOfEachKind`: one scan Job,
  no runner reading a Secret, an SBOM object and `sbom.stored`, and
  after the match pass exactly one open vulnerability
  (CVE-2021-44906, the canonical id of GHSA-xvch-5gv4-984h), one secret
  and one misconfiguration. `Scan_SecretNowhere` searches every table
  in the store and every object in the bucket for the token. On the
  way: the scan worker crashlooped on the Redis secret, which its role
  never mounts (`ForRole(RoleScan)` now drops the Redis settings, with
  `TestScans_ForRoleRedis`); and the stub GitHub panicked on the
  tarball redirect, which assumed an httptest server (it now uses the
  request's host).
- [x] 21.2 `test/e2e/effects_test.go` and `policy_test.go`: the
  scenarios of phases 12, 13 and 15 against the chart.
  Note (2026-12-06): the stub Renovate's new `security` fixture
  proposes minimist 1.2.5 to 1.2.6 (PR 12) and a pending
  actions/checkout major. `Effects_FixedByOpenPR`: the effect pass
  records `fixes` critical for minimist only, the finding is in
  `fixed-by-open-pr`, and `/pull-requests` shows PR 12 with
  `fixes.critical` 1. `Annotation_And_PolicyPlan`: an operator recheck
  runs with a rule for minimist alone, carrying `security` and
  `security:critical` and a note naming the advisory, and no rule for
  the checkout major. The plan is `gate` with no fallback, releases
  minimist (as open, so no release rule) and holds the checkout major.
  `Effects_ClosedUnmerged`: after the pull request closes unmerged,
  the finding is in `fix-not-proposed` at the next effect pass, here
  started by an operator rescan. Closing the pull request does not ask
  for a pass, and the stub Renovate's next run reports the same
  updates, so that run does not ask for one either. Whether a pull
  request's closing should ask for a pass is still open.
  Note (2026-12-08): 14.12's e2e and the layer that expands past the
  limit are done in `TestImages`, with the registry declared
  `private = true` (DESIGN-0012, amended 2026-12-08).
  Blocked: 15.11's run against GitHub stays a person's check, like 7.9.
  Note (2026-12-08): decided: closing or merging one of the bot's pull
  requests asks for an effect pass. Ingest signal-starts
  `EffectWorkflow` for the repository after a delivery closing one,
  merged or not (`internal/ingest/effects.go`, with the effects
  capability), and the worker's pull-request reconcile does the same
  for those it finds closed past the open search, so a missed webhook
  is covered. Both are best effort, like the assess request, and never
  change a delivery's outcome (`TestHandler_Effects`,
  `TestHandler_EffectsBestEffort`,
  `TestReconcilePullRequests_MatchesGitHub`). `Effects_ClosedUnmerged`
  no longer starts a rescan before checking `fix-not-proposed`; the
  assertion stays. Reopening a pull request does not ask for a pass.
- [x] 21.3 `test/e2e/import_test.go`: a pushed SARIF document.
  Note (2026-12-06): `Import_PushedSARIF` posts a two-result SARIF
  document to the `boopd-import-api` Service as the `ci` writer, whose
  mock-OIDC token carries `repository_owner` for the repository's owner.
  The answer is 202, the import is `applied`, and the repository has
  two open findings from the `ci` source. Another owner's push is 403
  and records no import. The mock issuer gained per-user claims for it
  (`ui/server/testing/mock-issuer.ts`).
- [x] 21.4 `TestUI_Playwright`: the seeded store gains findings,
  effects, a policy plan and an assessment; the four flows of
  DESIGN-0013 § Testing Strategy.
  Note (2026-12-06): `TestUI` installs the security stack
  (`installSecurity`) and seeds it. The scan and match give the three
  findings, PR 12 puts minimist in `fixed-by-open-pr`, a recheck
  records a gate plan, and the assessment pass records PR 12's signals.
  `BOOP_E2E_ADVISORY` names CVE-2021-44906. The flows no longer skip
  without scans or effects. They cover findings by kind, finding to
  fixing pull request, pull request to the advisory it fixes, the
  Security tab with axe, the rescan, and the new Assessment tab. The
  pages list adds `/findings` and the advisory. `just e2e-ui`: 32
  passed, none skipped.
- [x] 21.5 `.github/workflows/ci.yml`: the stub scanner image in the
  e2e jobs; a job that runs the real scanner images against the
  fixture trees and does not gate merges (OQ5).
  Note (2026-12-06): "E2E Tests" and "UI E2E Tests" bake and import
  `boopd-scan` and `stub-scanner`. "Real Scanners (non-gating)",
  `continue-on-error` and filtered to scanner paths, bakes `boop-trivy`
  and runs `TestRealScanners` (`internal/scan`, build tag `scanners`;
  `just test-scanners`). That test runs the pinned syft and grype
  images and boop-trivy over every fixture tree with boopd's own
  arguments, sanitizes and parses the output, and checks the mixed
  tree's answer and that no parsed result holds the planted token. It
  passes locally; CI has not run, since nothing was pushed.
- [x] 21.6 `release.yml` and `docker-bake.hcl`: the `boopd-scan` and
  `boop-trivy` images, signed and attested as `boopd` is, at the same
  version.
  Note (2026-12-06): bake gains `boopd-scan-release` and
  `boop-trivy-release` (linux/amd64 and arm64, tags from
  `docker-metadata-action-scan` / `-trivy`), outside the `release`
  group, whose digest key the `image` job reads. `release.yml` gains
  `image-scan` and `image-trivy` in the `image-ui` shape: the tag's
  `{{version}}`, `{{major}}.{{minor}}` and `latest`, VERSION/COMMIT/DATE
  (build args for boopd-scan, labels for boop-trivy, whose binary is
  upstream's), the digest from bake's metadata, `cosign sign`, and
  `image-scan-slsa` / `image-trivy-slsa`. These are the chart's
  defaults, `security.image.repository` and `security.trivyImage` at
  the appVersion; `scripts/check-release-refs.sh` now checks both SLSA
  references and both defaults. boop-trivy's bundle stage runs on the
  build platform, so the arm64 build does not run Trivy under QEMU.
  goreleaser already had the `boopd-scan` build (5.2), so its binary is
  in every release archive; the release notes' header lists the two
  images. `actionlint`, `yamllint`, `goreleaser check`,
  `bake --print` and a cache-only multi-arch build of
  `boop-trivy-release` pass; nothing was pushed. The first release
  creates both GHCR packages; their visibility must let clusters pull
  them, as `boopd`'s does.
- [x] 21.7 `docs/config.md` for every new block; its completeness test
  passes.
  Note (2026-12-06): the blocks were documented phase by phase, and
  `TestReferenceCoversSchema` passes; there is one `## security`
  section. This task added what the phases left: the chart-values row
  for `assessment` (the classifier keys), the scan worker's and push
  API's DSNs (`scan-dsn`, `import-dsn`) in "One DSN per role" and the
  RDS section with their roles, a "Security" entry in what the chart
  adds, links to the two new guides, and a duplicated `policy` in the
  capabilities paragraph.
- [x] 21.8 New `docs/scanning.md` (the scan App, the bucket, the
  database role, enabling, rollback) and `docs/policy.md`; updates to
  `docs/api.md`, `docs/ui.md` and `docs/webhooks.md`.
  Note (2026-12-06): `scanning.md` goes App, bucket and credential (in
  the scan namespace too), the two roles (setup Job or by hand, then the
  DSN keys), values, upgrade, and checks with `temporal` and the API;
  then the grype database, network policies, the features on top,
  metrics, known issues and rollback (Schedules and workflows left on
  the `boopd-scan` queue, and how to remove them). Commands are
  zsh-safe. Known issues it records: the grype PVC stays Pending on a
  `WaitForFirstConsumer` class until the hourly database Job mounts it,
  so `helm --wait` hangs (upgrade without it, or use an `Immediate`
  class, or trigger `match/grype`); the runs ResourceQuota does not
  count scan pods that share its namespace (a chart gap, see below);
  the runners share the scan Job's network (6.4); and the Blocked items
  (14.12, 15.11, the real-scanner CI job, 1.7). `policy.md` covers
  modes, tiers and `prPriority`, slots, held reasons, what a run is
  sent and where, alerts, not enforced, failing open, rules, the API
  and UI views, rollout, metrics and rollback. It records that a new
  urgent fix asks for a sooner run only with the annotation on
  (`scanExtras` wires `RepoSignaler` only then), where DESIGN-0010 §
  Getting a run when it matters has no such condition. `api.md`: the
  rescan as a second action, the bucket mount and its egress.
  `ui.md`: links to both guides. `webhooks.md`: the scan App's webhook
  set up step by step, and the pull-request fields the assessment
  reads and when a delivery asks for a pass; a broken DESIGN-0003 link
  fixed.
  Gap (2026-12-06): the runs ResourceQuota's `pods` counts no scan
  worker, push API or scan, match, database or image Job; when they
  share the runs namespace (the default) the quota can refuse their
  pods or the runs'. `scanning.md` says to add them to
  `resourceQuota.extraPods` or split the namespaces; the chart should
  count them.
  Closed (2026-12-08): the quota's `pods` counts the scan worker and
  the push API (replicas plus a surge pod) when they share the runs
  namespace, and when scans share it, `scans.maxConcurrent` (10 when
  unset) scan and image Jobs, a database or match Job per runner with a
  database, an effects match Job with effects on, and the bind Jobs
  (9.4). `scanning.md` drops the `extraPods` workaround, and its grype
  `--wait` item and the runners' network (6.4) leave the known issues.
- [x] 21.9 `CLAUDE.md`: the layout table, the roles and the
  configuration contract.
  Note (2026-12-06): the layout gains `internal/artifacts`,
  `internal/findings`, `internal/scan` (and its runners, `scanrun`,
  `registry`), `internal/imports` (and `decode`, `osv`, `dependabot`,
  `importrun`, `api`), `internal/effects`, `internal/images`,
  `internal/policy`, `internal/assess` (and `assessrun`),
  `internal/classify`, `images/boop-trivy`, `test/stub-scanner`,
  `docs/scanning.md` and `docs/policy.md`, each checked with `ls`, and
  the boopd-scan subcommands and workflows. The contract gains the scan
  worker (its queue, `BOOPD_SCAN_IMAGE`, `scan-dsn`, the scan Apps'
  keys, the artifacts credential and its copy in the scan namespace,
  the pull credentials, the classifier keys), the push API and
  `security.trivyImage`; Releases the two images and the archives'
  second binary; Workflows `just e2e-renovate` and `just
  test-scanners`. In "Decisions already made", only "not built yet"
  became built through Phase 21, with Phase 22's rollouts a person's.
- [ ] 21.10 Design statuses moved to Implemented as each milestone's
  rollout completes.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just e2e` and `just e2e-ui` pass locally and in CI.
- A reader can enable scanning from `docs/scanning.md` alone.

Note (2026-12-06): the second holds as far as it can be checked
without a reader on a cluster. `scanning.md` names every Secret, role,
DSN key, value and command the install needs, in order; only the API
token for the checks comes from `api.md`, and the other guides are
linked for the features on top. Its values, with the two Apps and the store, render
and `boopd config validate` accepts the rendered file. A person
following it on the homelab (22.2 to 22.4) is the real test.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 22: Pull requests, releases and the homelab

The tasks marked (human) are done by a person on the homelab.

<!--docz:tasks:start-->
#### Tasks

- [x] 22.1 Pull requests, one per milestone, each `minor` (OQ2):
  - A: M1 (phases 1 to 4);
  - B: M2 (phases 5 to 9) with Phase 18;
  - C: M3 (phases 10 and 11);
  - D: M4 (phases 12 and 13) with Phase 19;
  - E: image effects (Phase 14);
  - F: M5 (Phase 15) with its part of Phase 20;
  - G: M6 (phases 16 and 17) with the rest of Phase 20.
  Note (2026-12-06): opened as a stack, each based on the one before:
  A #65, B #66, C #67, D #68, E #69, F #70, G #71. G also carries
  Phase 21. `just e2e` and `just e2e-ui` passed locally on G's tree.
  Note (2026-12-07): merged top-down, G into F's branch and so on to A,
  then A into main as one `minor` release instead of seven. The rollout
  of Phase 22 is by setting, not by release: everything ships off, and
  each milestone is still turned on in order. A draft probe (#72) ran
  the full CI on G's tree into main first; all 22 checks passed.
- [ ] 22.2 (human) The bucket on Garage and its credential; the
  database roles `boopd_scan` and `boopd_import`, by hand or with the
  setup Job of task 9.10.
- [ ] 22.3 (human) The `boop-scan` GitHub App with `contents: read` and
  `metadata: read`, installed where scanning is wanted.
- [ ] 22.4 Homelab, M2: Syft only, then Grype, then Trivy, each a
  setting. Two weeks before any larger estate.
- [ ] 22.5 Homelab, M3: the `osv` source beside Grype; differences
  reviewed.
- [ ] 22.6 Homelab, M4: effects in boopd's UI only, then two weeks of
  comparing with Renovate's own security pull requests and a hand
  review; then `annotate = "labels"` for one owner; then `full` for
  private repositories.
- [ ] 22.7 Homelab, M5: `prioritize` as the default policy; `gate` for
  two repositories in dry run for a week, then for real; a review
  after a month.
- [ ] 22.8 Homelab, M6: signals only; Jev in shadow for four weeks or
  200 outcomes, whichever is later; the eval reviewed against the
  baseline before anything is shown.
- [ ] 22.9 Record each milestone's result in a new investigation.
<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- Each milestone runs in the homelab for its stated period before the
  next one starts.
- Turning a milestone's setting off returns boopd to the behaviour of
  the milestone before it.
<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:file-changes:start-->
## File Changes

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| File | Action | Description |
| - | - | - |
| `go.mod`, `mise.toml`, `justfile`, `Dockerfile`, `docker-bake.hcl`, `.goreleaser.yml` | Modify | Phases 1, 5, 8, 21: modules, recipes, the `boopd-scan`, stub and Trivy images |
| `internal/purl/*` | Modify | Phases 2, 14: canonical form, `Base`, `pkg:oci` from a digest |
| `internal/findings/*` | Create | Phase 2: record types, severity, fingerprint |
| `internal/store/migrations/0008` to `0015` | Modify | Phases 2, 6, 10, 12, 14, 15, 16: schema and grants |
| `internal/store/{event,apply_scan,apply_import,apply_effects,rebuild,maintain,api}.go`, `queries/*.sql`, `db/*` | Modify | Phases 2, 3, 4, 10, 12, 14, 15, 16: events, applies, reads, retention |
| `internal/store/storetest/*` | Modify | Phase 1: two more roles |
| `internal/artifacts/*` | Create | Phases 1, 3: object store client and test container |
| `internal/config/*`, `docs/config.md`, `examples/boopd.hcl` | Modify | Phases 3, 5, 10, 13, 14, 15, 17: every new block |
| `internal/scan/{syft,grype,trivy}/*` | Create | Phases 6, 7, 8: runners and parsers |
| `internal/jobspec/*` | Modify | Phases 6, 7, 14: scan, match and image Jobs |
| `internal/kube/*` | Modify | Phase 6: multi-container Jobs |
| `internal/workflows/{scan,match,import,effect,image,assess,discovery,capacity,names}.go` | Modify | Phases 5 to 7, 10, 12, 14, 16: workflows and gates |
| `internal/activities/{scan,match,imports,effects,images,assess,plan}.go` | Modify | Phases 6, 7, 10, 12 to 17: activities |
| `cmd/boopd-scan/*` | Create | Phases 5, 6, 10, 11, 14: the second binary: `worker`, `fetch`, `upload`, `fetch-image`, `import`, `import-api` |
| `internal/worker/*` | Modify | Phases 5, 6, 10, 11: roles and commands |
| `internal/imports/**` | Create | Phases 10, 11: importer, decoders, push API |
| `internal/effects/*`, `internal/policy/*`, `internal/assess/*`, `internal/classify/*` | Create | Phases 12, 14 to 17: pure logic and clients |
| `internal/renovate/report.go` | Modify | Phases 12, 14: pending upgrades, digests |
| `internal/ingest/{payload,route}.go` | Modify | Phases 5, 16: the scan App, `push`, pull-request fields |
| `api/openapi.yaml`, `internal/api/**` | Modify | Phases 4, 6, 10, 12, 14, 15, 17: endpoints |
| `test/fakegithub/*`, `test/stub-scanner/*`, `test/e2e/*` | Modify | Phases 1, 5, 11, 21: fakes, stubs, scenarios |
| `ui/**` | Modify | Phases 18 to 20: pages, components, proxy |
| `charts/boopd/**` | Modify | Phases 9, 11, 14, 17: scan worker, import API, policies, PVC |
| `.github/workflows/{ci,release}.yml` | Modify | Phase 21: jobs, image |
| `docs/{scanning,policy,api,ui,webhooks}.md`, `CLAUDE.md` | Modify | Phase 21: documentation |
<!-- markdownlint-restore -->
<!--docz:file-changes:end-->

<!--docz:testing:start-->
## Testing Plan

- **k3d e2e is the main gate**, as for every earlier IMPL: a scan from
  a `push` delivery to findings, an import, effects on a pull request,
  a gated release set, against the real chart, Postgres, an object
  store and the stubs.
- **Integration tests on a real Postgres and a real object store**
  cover migrations, grants, every apply, rebuild equality and
  retention. Store behaviour is never mocked.
- **Golden tests against recorded real output** pin each scanner's
  schema to its image tag, and pin generated Renovate rules and Job
  specs.
- **Real Renovate in dry run** proves the generated rules select the
  intended update (phases 13 and 15).
- **Replay tests** cover every change to `RepoWorkflow`,
  `DiscoveryWorkflow`, `CapacityWorkflow` and `RunPlan`.
- **Hostile-input fixtures** for imported documents, images and model
  input.
- **Unit tests** for pure code: purl, effects, policy, signals, the
  endpoint order.
- **The UI**: `bun test`, Playwright flows, pinned screenshots and axe.
<!--docz:testing:end-->

<!--docz:dependencies:start-->
## Dependencies

- **PR #60 merged** (the designs, ADR-0010 and INV-0006).
- **INV-0006** (done) before Phase 14; INV-0007 (done) before phases
  12, 13 and 15; Jev's endpoints (task 1.7) before the classifier is
  turned on.
- **New Go modules:** `packageurl-go`, `aws-sdk-go-v2`,
  `go-containerregistry` (direct).
- **Scanner images**, pinned by digest: Syft, Grype, Trivy.
- **`@donaldgifford/design-system`**: issues for `SeverityCounts`,
  `SlotMeter` and `ModelOutput`, opened from the mocks of task 18.1. A
  release is consumed when it exists. *Done 2026-12-28:* boop's pin is
  0.7.0, which carries all three; the copies in `proposed/` are deleted.
- **Homelab:** a Garage bucket, two CNPG roles, the `boop-scan` App,
  an in-cluster registry for the image e2e, and a model endpoint.
- **Waiting periods** between milestones (Phase 22) apply to turning
  things on in the homelab, not to writing the code. Every feature is
  behind a setting that is off by default, so all phases can be built
  in one pass on stacked branches, one pull request per milestone.
<!--docz:dependencies:end-->

<!--docz:open-questions:start-->
## Open Questions

None open. All eleven are answered below.

## Resolved Questions

Answered 2026-12-02.

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
| OQ | Question | Decision |
| - | - | - |
| 1 | One implementation document or several? | **a**: this one document for all eight designs, with a milestone table |
| 2 | How is the work split into pull requests? | **a**: one pull request per milestone, with the UI phase that belongs to it, each `minor` (task 22.1) |
| 3 | Which object store client? | **b**, amended: `aws-sdk-go-v2`, with the client settings a store may need (`path_style`, `request_checksum`, `response_checksum`) exposed in `store.artifacts` and left at the SDK's defaults unless set. `minio-go` was the recommendation; MinIO's community edition is no longer distributed or maintained |
| 4 | Which object store do the tests run against? | **other**: two, Floci (`floci/floci`, an MIT-licensed AWS emulator) with the SDK's defaults and Garage with the settings Garage needs. The same suite runs against each. Both start with `testcontainers-go`, which becomes a test dependency of the repository: Keycloak and the other services later tests need have modules for it. `internal/store/storetest` keeps the docker CLI until someone moves it |
| 5 | Do the e2e tests run the real scanners? | **a**: no, for now. A stub scanner image in the gating e2e and a job that does not gate merges for the real images. Real images in the gate may come later; it is not a requirement |
| 6 | Where do the fetch and upload steps live? | **a**, amended by OQ11: subcommands of the `boopd-scan` binary, run from its image |
| 7 | Who decodes CycloneDX, SPDX, SARIF and OSV? | **other**: the upstream libraries decode (`cyclonedx-go`, `tools-golang`, `go-sarif`, and the OSV schema's Go bindings if they cover what is read), each behind a boopd type that embeds the library's document and returns boopd's own `imports.Document`. Library types stop at `internal/imports/decode` and never reach the store |
| 8 | Does image effects stay in this document? | **a**: yes, as Phase 14, gated on INV-0006 and revised when it concludes |
| 9 | When do the designs leave Draft? | **a**: DESIGN-0006 to DESIGN-0011 and DESIGN-0013 become Approved when this document is accepted; DESIGN-0012 when INV-0006 concludes |
| 10 | Can more than one scan App be configured? | **b**: any number of Apps of either role, each with its own discovery Schedule, installations and budgets. A repository reached through several scan Apps is scanned with the one that has the most budget left (task 5.12). Pooling several Renovate Apps over the same repositories is not in this document; see Out of Scope |
| 11 | Is the security work its own binary and image, and is it on by default? (raised 2026-12-02) | A second binary and image, `boopd-scan`, from this repository, chart and release. Off by default behind the chart value `security.enabled`. ADR-0010 is amended to say so |
<!-- markdownlint-restore -->
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [DESIGN-0006](../design/0006-findings-and-sbom-model-purl-identity-storage-and-events.md) (the model)
- [DESIGN-0007](../design/0007-scanner-workflows-syft-grype-and-trivy-as-runners.md) (scanners)
- [DESIGN-0008](../design/0008-external-finding-sources-importing-sboms-and-findings.md) (imports)
- [DESIGN-0009](../design/0009-security-aware-pull-requests-which-findings-an-update-fixes.md) (effects)
- [DESIGN-0010](../design/0010-security-prioritized-pull-request-creation-tiers-slots-and-policy.md) (policy)
- [DESIGN-0011](../design/0011-update-assessment-computed-signals-and-a-classifier-model.md) (assessment)
- [DESIGN-0012](../design/0012-image-update-effects-sboms-of-both-images-decide-what-an-update.md) (image effects)
- [DESIGN-0013](../design/0013-boop-ui-security-policy-and-assessment-views.md) (the UI)
- [ADR-0010](../adr/0010-run-scanners-inside-boopd-as-a-separate-role.md) (scanners inside boopd)
- [INV-0006](../investigation/0006-image-update-effects-digests-in-renovates-report-and-image.md) (the spike before Phase 14)
- [IMPL-0005](0005-event-store-api-and-management-ui.md) (the store, API and UI this builds on)
- [IMPL-0004](0004-webhook-ingest-ingest-role-repoworkflow-event-and-changed.md) (ingest and the replay histories)
<!-- markdownlint-restore -->
<!--docz:references:end-->
