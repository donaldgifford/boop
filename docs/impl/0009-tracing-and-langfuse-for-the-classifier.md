---
id: IMPL-0009
title: "Tracing and Langfuse for the classifier"
status: Draft
author: Donald Gifford
created: 2026-12-15
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0009: Tracing and Langfuse for the classifier

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Findings (2026-12-15)](#findings-2026-12-15)
  - [Processes and shutdown](#processes-and-shutdown)
  - [Temporal](#temporal)
  - [Configuration](#configuration)
  - [Clients and servers](#clients-and-servers)
  - [Workflows](#workflows)
  - [Jobs](#jobs)
  - [Classifier](#classifier)
  - [Chart, UI and e2e](#chart-ui-and-e2e)
- [Findings (Phase 1)](#findings-phase-1)
- [Findings (Phase 2)](#findings-phase-2)
- [Findings (Phase 3)](#findings-phase-3)
- [Findings (Phase 4)](#findings-phase-4)
- [Findings (Phase 5)](#findings-phase-5)
- [Findings (Phase 6)](#findings-phase-6)
- [Findings (Phase 7)](#findings-phase-7)
- [Findings (Phase 8)](#findings-phase-8)
- [Findings (Phase 9)](#findings-phase-9)
- [Findings (Phase 10)](#findings-phase-10)
- [Phase order](#phase-order)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: Settings, providers and log correlation](#phase-1-settings-providers-and-log-correlation)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: Temporal tracing and one trace per unit of work](#phase-2-temporal-tracing-and-one-trace-per-unit-of-work)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: Servers, clients and boopd's own spans](#phase-3-servers-clients-and-boopds-own-spans)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: Renovate and scan Jobs](#phase-4-renovate-and-scan-jobs)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
  - [Phase 5: Chart and the tracing e2e](#phase-5-chart-and-the-tracing-e2e)
    - [Tasks](#tasks-4)
    - [Success Criteria](#success-criteria-4)
  - [Phase 6: The UI's BFF](#phase-6-the-uis-bff)
    - [Tasks](#tasks-5)
    - [Success Criteria](#success-criteria-5)
  - [Phase 7: Langfuse recorder](#phase-7-langfuse-recorder)
    - [Tasks](#tasks-6)
    - [Success Criteria](#success-criteria-6)
  - [Phase 8: The golden set as a Langfuse dataset](#phase-8-the-golden-set-as-a-langfuse-dataset)
    - [Tasks](#tasks-7)
    - [Success Criteria](#success-criteria-7)
  - [Phase 9: Outcomes as scores](#phase-9-outcomes-as-scores)
    - [Tasks](#tasks-8)
    - [Success Criteria](#success-criteria-8)
  - [Phase 10: Documentation, release and rollout hand-off](#phase-10-documentation-release-and-rollout-hand-off)
    - [Tasks](#tasks-9)
    - [Success Criteria](#success-criteria-9)
- [File Changes](#file-changes)
- [Testing Plan](#testing-plan)
- [Dependencies](#dependencies)
- [Open Questions](#open-questions)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:objective:start-->
## Objective

Build DESIGN-0014: two optional, independent pipelines. Pipeline 1 sends
OpenTelemetry traces from every boopd process, one trace per unit of
work, with Renovate and scan Jobs joined to their runs. Pipeline 2
records every classifier call in Langfuse with its content. Later phases
run the golden set as a Langfuse dataset and push pull request outcomes
as scores. Both pipelines are configured in `boopd.hcl`, and the
environment overrides the file.

**Implements:** DESIGN-0014 (all fourteen questions decided). Amends
DESIGN-0011 OQ8 for Langfuse once DESIGN-0014 is approved
([Phase 10](#phase-10-documentation-release-and-rollout-hand-off)).
Baseline: `main` at `76b58fc` (v0.20.0).

<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- `telemetry { tracing }` and `assessment { langfuse }` in `boopd.hcl`,
  with `OTEL_*`, `LANGFUSE_*` and `BOOPD_LANGFUSE_*` overrides, in
  `internal/config`, `docs/config.md` and `examples/boopd.hcl`.
- A tracer provider, export metrics and `trace_id` in logs for every
  process: the boopd roles (worker, ingest, API), the boopd-scan roles
  (worker, import-api) and the boopd-scan Job steps.
- Temporal's tracing interceptor and the one-trace-per-unit helper, with
  a spike first.
- Server and client instrumentation: ingest, API and import-api servers;
  GitHub, classifier, registry, S3 and Kubernetes clients; the
  `classify` span and the `RunRenovate` update keys; `traceparent` in
  signal payloads.
- Renovate Job tracing when a run is sampled; scan Job steps as child
  spans.
- The chart: values, schema, rendering, egress, the Langfuse key mount,
  the UI's environment; a `stub-otlp` image and the tracing e2e.
- The UI's BFF.
- The Langfuse recorder, the golden dataset recipe and `PushScores`.
- Documentation, the release, and the homelab hand-off issue.

<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- Store query spans (DESIGN-0014 OQ10).
- Tracing inside Syft, Grype or Trivy.
- Langfuse prompt management.
- Running anything in the homelab. The hand-off is an issue with the
  values and commands to run; a person runs them.
- Upstream Renovate changes (reading `TRACEPARENT`); noted, not planned.

<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Findings (2026-12-15)

What the code looks like today, from reading it before planning.

### Processes and shutdown

- `cmd/boopd/main.go:53` and `cmd/boopd-scan/main.go:73` dispatch roles
  from a map of functions. Every long-running role does the same:
  `signal.NotifyContext`, `observability.NewLogger(stdout, LOG_LEVEL)`,
  `observability.NewMeterProvider` with a deferred `Shutdown`, then
  `temporal.Dial` with `DialOptions{Logger, MeterProvider, Lazy}`. A
  tracer provider fits beside the meter provider, shut down after the
  role stops.
- Graceful stop: the worker in `internal/worker/worker.go:165-171`, the
  scan worker in `internal/worker/scan.go:150-153`, the servers with
  `srv.Shutdown` in `internal/ingest/run.go:125`, `internal/api/run.go:116`
  and `internal/imports/api/run.go:182`.
- The boopd-scan Job steps (`fetch`, `exec`, `upload`, `fetch-image`,
  `match-fetch`, `match`, `match-upload`) build no meter or tracer
  provider today.
- `observability.NewLogger` (`log.go:28`) has no hook for span context.

### Temporal

- `temporal.Dial` (`internal/temporal/temporal.go:217`) builds
  `client.Options` at :232 and sets the metrics handler at :253; there
  are no interceptors anywhere outside tests. `temporal.NewWorker`
  (`worker.go:117`) builds `worker.Options` with none either. A client
  interceptor is inherited by workers built from that client, so `Dial`
  is the one place to add it.
- `go.temporal.io/sdk/contrib/opentelemetry v0.8.1` is already direct.
  `TracerOptions.SpanContextKey` lets boopd own the workflow context
  key the outbound spans read their parent from.

### Configuration

- The raw HCL schema is `fileSchema` (`internal/config/schema.go:27`),
  `assessmentBlock` at :55; the built `Config` at `config.go:123`,
  `Assessment` at `assessment.go:73` (`buildAssessment` :175,
  `validateAssessment` :259). `Parse` decodes, builds, then validates
  (`config.go:515-543`).
- Secret refs: `secretRefBlock` (`schema.go:296`), `SecretRef.Path`
  (`secrets.go:69`), read lazily per role; classifier keys by
  `ReadClassifierSecrets` (`assessment.go:157`) on the scan worker only.
- `WithGetenv` (`config.go:494`) already injects the environment lookup
  for HCL's `env()` function; the override step reuses it, so tests set
  the environment without touching the process's.
- `boopd config validate` exists (`cmd/boopd/main.go:84`).
  `TestReferenceCoversSchema` (`internal/config/reference_test.go:16`)
  fails unless every HCL name appears in `docs/config.md`.

### Clients and servers

- GitHub: the shared transport in `internal/platform/github/client.go:75`;
  the App transport wraps it (`app.go:88-100`).
- Classifier: `classify.Options.HTTP` (`client.go:112`), defaulted at
  :144; `cmd/boopd-scan/worker.go:235` passes `nil`.
- Registry: `registry.Options.Transport` (`registry.go:95`).
- S3: `awsconfig.LoadDefaultConfig` at `internal/artifacts/artifacts.go:142`.
- Kubernetes: `kube.Instrument` (`internal/kube/metrics.go:35`) already
  chains `WrapTransport`; tracing chains another.
- Servers: ingest (`internal/ingest/run.go:85-94`), API
  (`internal/api/run.go:73-82`) and import-api
  (`internal/imports/api/run.go:141-150`) put health and the app on one
  mux, so only the app handler is wrapped. Metrics servers are separate.
- `go.opentelemetry.io/otel/trace` and `otelhttp v0.72.0` are indirect;
  no OTLP trace exporter and no `otelaws` are in `go.mod`.

### Workflows

- A run is `(*repo).runOnce` (`internal/workflows/repo.go:457-526`):
  plan, then acquire, `RunRenovate`, report, decide, record, looping on
  rate-limit and backoff waits until an outcome.
- A pass is `assessPass` (`assess.go:273`), ending with `classifyPass`
  (:314); continue-as-new after `AssessContinueAfter` passes (:246).
- Signal payloads: `Event` (`run_types.go:241`), `Changed` (:271),
  `Recheck` (`record_types.go:49`), `AssessRequest` (`assess.go:67`).
  Each is JSON; an added `omitempty` field decodes in old histories.
- Replay: `TestReplay_Histories` (`replay_test.go:18`) over 25 histories
  in `testdata/replay/`; recorded by `TestRecordReplayHistories`
  (`-tags integration`, `BOOPD_RECORD_HISTORIES=1`). Dev server:
  `temporaltest.Start` (`internal/temporal/temporaltest/temporaltest.go:82`).

### Jobs

- Renovate's environment is `jobspec.BuildEnv` (`internal/jobspec/env.go:97`).
  `BuildInput` already has `WorkflowID` and `RunID` (`job.go:207-208`),
  used today only as annotations.
- The report's `UpdateTuple` (`internal/renovate/scanner.go:70`) has the
  datasource, package and versions but no purl; purls are made at store
  write (`purl.FromRenovate`, used in `internal/store/apply_repo.go:254`).
  `RunRenovate` must compute `boop.update.key` the same way.
- Scan Job containers get a minimal environment (`jobspec/scan.go:228`,
  `match.go:184`, `image.go:187`).

### Classifier

- `(*Activities).ask` (`internal/assess/assessrun/classify.go:288`)
  calls `c.Classify` at :301; `Classifying{Set, Store}` at :49. `Usage`
  (`internal/classify/classify.go:139`) has `InputSHA256` with
  `json:"-"`, the precedent for an unexported content field.
- `TestGolden_Endpoint` (`internal/classify/golden_test.go:103`) has no
  build tag, skips without `BOOPD_GOLDEN_URL`, and reads
  `BOOPD_GOLDEN_PROVIDER`, `BOOPD_GOLDEN_MODEL` and
  `BOOPD_GOLDEN_KEY_FILE`. No recipe runs it.

### Chart, UI and e2e

- `boopd.hcl` is rendered by `boopd.configFile` (`charts/boopd/templates/_config.tpl:103`)
  with the `boopd.hclAttrs` and `boopd.hclSecretRef` helpers; the
  assessment block is at :283-320.
- Classifier egress is `boopd.scan.classifierEgress` (`_helpers.tpl:1170`),
  from `boopd.scan.classifierEndpoints` (:1142). Its URL-to-rule logic
  is what the tracing and Langfuse rules need, so it is factored into a
  generic helper first.
- NetworkPolicies: Renovate Jobs, ingest, API, import-api, UI, migrate
  and store setup in `templates/networkpolicy.yaml`; the scan worker in
  `scan-worker.yaml:198-232`; scan Jobs in `scan-resources.yaml:26-60`.
  The boopd worker has none.
- `boopd.reservedEnvVars` (`_helpers.tpl:101`) holds no `OTEL_*` names
  and need not. The scan worker's Secrets are
  `boopd.scan.configSecrets` (:1093).
- The UI: `ui/server/app.ts:26` `createApp` takes an injectable
  `upstreamFetch`; the proxy call is `ui/server/proxy.ts:114`. Tests are
  `bun test`, not Vitest. Its chart environment is `templates/ui.yaml:58-96`.
- e2e: `installChart` and `chartOption` (`test/e2e/chart_test.go:136-140`),
  `installSecurity` (`scan_test.go:122`). Stub images are bake targets
  (`docker-bake.hcl:255-305`), loaded by `just e2e` (`justfile:126-139`)
  and by CI (`ci.yml:303-312`); a new stub goes in all three.
  `test/stub-github` is the pattern.

## Findings (Phase 1)

- The OTLP exporters at v1.48.0 moved the otel SDK from v1.47.0 to
  v1.48.0; `otelhttp` stays indirect until Phase 3 imports it.
- The SDK's batch processor keeps its drop count internal (only a debug
  log), so `NewBatchProcessor` bounds pending spans at 2,048 itself and
  counts what it drops; the SDK's own queue never fills.
- `config` cannot be imported by `observability` (it depends on
  `workflows` and `jobspec`), so `observability.TracingConfig` is a
  plain struct and `config.Tracing.Observability` maps one into the
  other. The commands share `startTelemetry`, which builds the meter and
  tracer providers and stops them in order.
- Success criteria: `just check` passes; the example validates with its
  `telemetry` block uncommented, with and without `OTEL_SDK_DISABLED`;
  off is the no-op provider (`TestNewTracerProvider_Off`). The k3d e2e
  was not run locally; CI's E2E Tests job runs it on the pull request.

## Findings (Phase 2)

- The spike passed (`TestTracing_UnitSpike`, build tag `integration`):
  a toy entity workflow ran three units separated by signals, with
  `worker.SetStickyWorkflowCacheSize(0)` so every workflow task replays
  from the start. Each unit was its own trace, its `StartActivity` span
  a child of the unit root, the trace IDs the workflow returned matched
  the emitted roots, and each root was emitted once. DESIGN-0014 OQ13 a
  stands.
- The contrib interceptor's `StartSpan` only accepts its own unexported
  span types as a parent, so a bare `trace.SpanContext` under the key
  is ignored. The contrib tracer's `SpanFromContext`, given a context
  holding the computed span context, returns one of those types, and
  that is what goes under boopd's `SpanContextKey`.
- The root span is started with `trace.WithNewRoot` on a context from
  `observability.ContextWithIDs`; the provider's `IDGenerator` hands
  back the computed IDs for it, so the root's IDs are the ones the
  activities already parented to. A provider without that generator
  would give the root random IDs.
- Units: `RepoWorkflow` runs, `ScanWorkflow` scans, `AssessWorkflow`
  and `EffectWorkflow` passes and `ImportPushWorkflow` documents. Their
  `UnitState` and `TraceLinks` are `omitzero` fields, so old histories
  and payloads decode unchanged; none of it adds a command, so no
  version gate was needed. All 27 histories replay with the tracing
  interceptors and without.
- `TestTracing_RepoRuns` found that a recheck taken by `wait`'s
  selector skipped `drainRecheck`, so its link was lost; `noteRecheck`
  adds it now, on both paths.
- The dev-server tests (`TestTracing_UnitSpike`, `TestTracing_RepoRuns`)
  carry the `integration` build tag like every other dev-server test,
  so they run under `just test-integration` and CI's integration job,
  not `just check`. `just check` runs the replay tests in both modes
  and the `testsuite` unit tests (`TestStartUnit_*`).
- `Changed` and `AssessRequest` grew past gocritic's `hugeParam`
  threshold; ingest's `changed` and the assessrun tests' `pass` take
  pointers.
- Senders do not set `TraceParent` yet: ingest and the API's recheck
  get their request spans in Phase 3.

## Findings (Phase 3)

- `otelaws` v0.72.0 is deprecated upstream ("no longer supported") and
  fails staticcheck SA1019; S3 is traced with the AWS SDK's own
  tracing instead (`s3.Options.TracerProvider` set to
  `smithyoteltracing.Adapt`), OQ3 other, decided with Donald. smithy-go
  moved from v1.28.11 to v1.31.0 with the adapter.
- `observability.HTTPHandler` and `HTTPTransport` turn otelhttp's own
  metrics off (a no-op meter provider), so boopd's Prometheus set is
  unchanged. Server spans are renamed to `r.Pattern` after the mux
  routes, so the API's span is the inner route, not `/api/v1/`.
- The GitHub client's shared `defaultTransport` is the one place
  traced: production builds every App, installation and token client
  on it. The Kubernetes spans are named `kube <verb> <resource>` from
  the metric's classifier.
- `boop.run_id` is the store's run ID, `<Temporal run ID>:<attempt>`,
  and `boop.update.key` is `purl.UpdateKey(from, to)`, the two purls
  joined by ` -> `.
- The trace test (`TestTrace_DeliveryToRun`) lives in `internal/worker`:
  depguard keeps the GitHub and Kubernetes clients out of
  `internal/ingest`, tests included. Its `RunRenovate` is a stub making
  one GitHub and one Kubernetes call through the traced clients; the
  real activity's Job, in a cluster, is Phase 5's e2e. contrib's
  `RunActivity` and `Handle*` spans are server spans too, so tests find
  the delivery's span by its route name.
- `just check` passes. The dev-server and Postgres tests
  (`TestTrace_DeliveryToRun`, `TestClassify_SpanContent`) carry the
  `integration` tag and pass under `just test-integration`.

## Findings (Phase 4)

- 4.3, OQ5: the pinned `renovate:44-full` (Renovate 44.149.2) honours
  every variable `jobspec` sets. `TestRenovate_TracingDryRun` (in
  `just e2e-renovate`) ran it in dry run over the rules fixture against
  an OTLP/HTTP receiver in the test: 1029 spans in 3 export batches,
  over http/protobuf to `<endpoint>/v1/traces`. Every batch's resource
  had `service.name=renovate`, `boop.run_id`, `boop.repo_id` and
  `boop.workflow_id` as set, plus Renovate's own `service.namespace`
  (`renovatebot.com`) and `service.version`. Spans seen: `run`, `init`,
  `repository`, `discover`, `extract`, `lookup`, `getReleases`,
  `checkoutBranch`, `rawExec: git …`, the HTTP client's `GET`, and one
  `filter packageFiles for manager=<m>` per manager (about a hundred).
  Renovate starts its own root trace; it reads no `TRACEPARENT`, so a
  run's Renovate spans join its activity span by the resource
  attributes, as DESIGN-0014 planned.
- The decision lives in `config.JobTracing(sampled, attrs,
  traceParent)`, shared by `RunRenovate` and scanrun's `jobTracing`:
  nil unless tracing and `jobs` are on, the activity span is sampled and
  no headers are set. A Job's sampler is `always_on`; the activity
  already sampled.
- Every container running boopd-scan carries the settings, the runner
  containers too: their entrypoint is the `exec` (or `match`) wrapper,
  a step of its own. The scanner the wrapper starts inherits the
  variables; none of the pinned scanners exports OTLP.
- A step has no `boopd.hcl`: `config.TracingFromEnv` reads the variables
  jobspec set through the same parser as the roles' environment, on
  when an endpoint is set. The steps moved from `roles` to a `steps`
  map whose functions take the context carrying `boopd-scan <step>`, so
  the step's own HTTP and S3 spans nest under it. The span records
  `boop.step.exit_code` and is an error on a non-zero exit; tracing
  never fails a step.
- Scan Jobs' resources carry `boop.workflow_id`; they are joined by
  `TRACEPARENT`, not by a run ID.
- `just check` passes; `TestRenovate_TracingDryRun` passes under
  `just e2e-renovate`.

## Findings (Phase 5)

- `TestChart_Tracing` found that no role passed `DialOptions.Tracing`:
  the tracer provider was built and the HTTP spans exported, but the
  Temporal clients had no interceptors, so no unit root, no activity
  span and no traced Job. Each role now dials with `withTracing(cfg,
  opts)` (`cmd/boopd`, `cmd/boopd-scan`), the global provider and the
  configured sampler. Phase 2's dev-server tests set the option
  themselves, which is why they passed.
- `boopd.egressForURL` is the one URL-to-rule helper; the classifier,
  tracing and Langfuse rules all go through it, and the classifier
  rules render as before (every existing suite unchanged).
- `samplerArg` is a string in values, as DESIGN-0014 has it, and is
  rendered as a number (`| float64`); the schema takes a string or a
  number from 0 to 1.
- The Job egress rule goes on the Renovate classes
  (`networkPolicies.egress`) and the scan Job classes except `vulndb`:
  the database Job runs `boopd-scan tools` and the runner's update,
  neither traced. Sandboxed Renovate Jobs get none, since the sandbox's
  policy must be all they get, so a sandboxed run's spans do not reach
  the endpoint; not checked against a real sandbox.
- `test/stub-otlp` takes OTLP/JSON's hex IDs by rewriting them to
  base64 before `protojson`; `GET /records` gives IDs in hex either way.
- `just helm-test` passes (343 tests, every existing suite unchanged),
  with `boopd config validate` on a file with both blocks.
  `TestChart_Tracing` and `TestChart_WorkerRunsUnderChartRBAC` (tracing
  off) pass locally against k3d; CI's E2E Tests job runs both on the
  push.

## Findings (Phase 6)

- 6.1, OQ7: Bun 1.3.14 runs OpenTelemetry's JavaScript SDK as the BFF
  needs it, so OQ7's fallback is not taken. A spike under Bun built a
  `TracerProvider` (`@opentelemetry/sdk-trace` 3.1.2) with a
  `BatchSpanProcessor` and the OTLP/protobuf exporter
  (`@opentelemetry/exporter-trace-otlp-proto` 0.302.0), set the
  `AsyncLocalStorageContextManager` (`@opentelemetry/context-async-hooks`)
  and the W3C propagator: the active span survived `await`s on
  `Bun.sleep` and `setTimeout`, `propagation.inject` gave a
  `traceparent`, and the flush posted `application/x-protobuf` to
  `/v1/traces`. API 1.10.0 throughout.
- SDK 3.x renamed `sdk-trace-base` to `sdk-trace`, and
  `BatchSpanProcessor` takes `{exporter}`, not the exporter; passing the
  exporter alone fails at the first flush.
- 6.2: the 3.x SDK no longer reads `OTEL_TRACES_SAMPLER`;
  `samplerFromEnv` builds the sampler from the names `boopd.hcl`
  accepts, with its default (`parentbased_traceidratio` at 0.1). The
  exporter still reads its endpoint, headers and certificates from the
  environment, and `envDetector` the resource attributes.
- 6.2/6.5: the BFF ships the OTLP/HTTP protobuf exporter only. Under
  `grpc` it logs a warning and serves untraced rather than failing to
  start, since tracing is optional.
- 6.3: `@hono/otel` puts the full request URL in `url.full` by default,
  and the sign-in callback's query carries the authorization code;
  `getUrlFull` keeps the origin and path. It captures no headers unless
  asked.
- 6.4: the proxy drops the caller's `traceparent`, `tracestate` and
  `baggage` and injects the BFF span's context, so the API's parent is
  always the BFF's span.
- 6.5: `ui.extraEnv` overrides by name: the chart leaves out any
  `OTEL_*` variable `extraEnv` sets, so the container never defines one
  twice. `OTEL_RESOURCE_ATTRIBUTES` carries `service.version`, the
  UI's image tag, since the BFF has no build version of its own.
- Success criteria: `TestUI_Tracing` (BOOPD_E2E_UI=1, beside
  `TestUI_Playwright` in `just e2e-ui` and CI's UI E2E job) installs the
  store, the API and the UI with tracing on and checks the API's span
  for `/api/v1/status` through the BFF has the BFF's span as its parent.
  Locally `just e2e-ui` passed both: `TestUI_Tracing` and, with tracing
  off, `TestUI_Playwright`'s 32 flows unchanged. CI's runs come with the
  push.

## Findings (Phase 7)

- 7.1: the recorder's provider runs boopd's bounded batch processor
  under `pipeline="langfuse"`, so its drops and failures are counted
  beside pipeline 1's. Its ID generator reads the trace ID from the
  context; a generation is started with `WithNewRoot`, since a parent
  on the context (the classify span) would otherwise hand down its
  trace ID and the generator would not be asked. The key is hashed as
  the four fields each followed by a NUL, so no two keys collide by
  concatenation.
- 7.2: `Usage.Request` is the body the provider built, read back
  through the request's `GetBody`, so it is exact for every provider
  and holds no header; `Usage.Response` is the raw body as read (capped
  at the client's response limit). An unavailable call keeps the last
  endpoint's request and error body.
- 7.3: a generation is timed by the call (`WithTimestamp` at start and
  end), so it is created after the call returns and a call that sent
  nothing is simply not recorded. The pipeline 1 link is added only for
  a sampled classify span, since an unsampled one is never exported and
  the link would dangle.
- 7.4: a private package reaches Langfuse only through a call that was
  made, and a call is made only by a classifier that may take it (its
  local endpoints, or `allow_private`); `classify.Set` does not even
  target a classifier that cannot. The output is the raw response as
  JSON when it parses, else as a string, with the classification when
  there is one.
- 7.5: the recorder is built only when the worker classifies; it is
  stopped after the worker, ahead of pipeline 1 and the meter provider,
  with a ten-second bound.
- 7.6: with both endpoints refusing connections the pass records all
  three classifications; the OTLP exporter retries until its ten-second
  timeout, then the generations count as `failed`.
- 7.7: stub-otlp also answers `POST /v1/chat/completions` with a
  canned classification, so `TestSecurity` has an in-cluster classifier
  whose calls Langfuse (stub-otlp again) records. `openPR` now sends
  Renovate's release-notes section in the body, which is what ingest
  keeps for the classifier.

## Findings (Phase 8)

- 8.2: the `langfuse` package imports `classify`, so a test in package
  `classify` cannot use the recorder. `TestGolden_Endpoint` moved to
  `golden_endpoint_test.go` in `classify_test`, with `export_test.go`
  exposing the golden set (`Golden`, `LoadGolden`, `Input`, `Name`).
  Its behaviour without `LANGFUSE_BASE_URL` is unchanged.
- 8.2: a case's name, its item ID, is `<package>@<from>..<to>`; the
  golden set has no name field, and this is unique and stable. A
  golden call's key has `golden` as the classifier and the run's name
  as the version, so each run's traces are its own: a key with the
  real version would give every run of one version the same trace IDs,
  and the runs would share their traces and scores. Running one commit
  again reuses its traces, and its scores are updated in place.
- 8.2: the recorder is flushed before the run items and scores are
  posted, so each points at a trace Langfuse has been sent. Content is
  captured: the golden set is synthetic, and its content is what the
  dataset view compares. The run's commit is `BOOPD_GOLDEN_COMMIT`, or
  the checkout's short hash.
- 8.3: `docs/tracing.md` is task 10.1, so the `op run --env-file`
  example sits in the recipe's comment until then. The recipe checks
  `BOOPD_GOLDEN_URL` and the four Langfuse variables before it runs.

## Findings (Phase 9)

- 9.1: `breaking_risk_correct` is the eval's calibration rule, now
  `assess.RiskCorrect`: a high or medium risk predicts an outcome other
  than clean, a low one a clean one; an unknown risk is not scored. The
  lead update's classifications come from `pr_signals.classification`
  joined to `update_classifications` (`LeadClassifications`), every
  classifier's and version's, shadows included, so each trace the
  recorder wrote can be scored. `outcome` goes on every one, failed
  ones too, since their calls were recorded as well.
- 9.1: PushScores fails on the first refused post and Temporal retries
  it (three attempts); the IDs make the scores already posted an
  upsert. It is registered only while Langfuse and its scores are on.
- 9.2: the workflow cannot read the configuration, so "when Langfuse
  and `scores` are on" is carried by `RecordAssessmentResult.Decided`,
  which RecordAssessment fills only then. The pass collects the
  PushScores futures and waits for them only at its end, after the
  classification stage, to log what was pushed; a failure is logged and
  nothing else.
- 9.3: an outcome is decided (`PRAssessment.Decided`) when it is final
  and the recorded one was not, or names another outcome. New evidence
  on an outcome already final changes the recorded row but is not
  pushed again.
- 9.4: the counter is `boopd_langfuse_scores_total{outcome="ok|failed"}`
  in boopd's metric set.
- 9.5: `assess-scores.json` was recorded with
  `TestRecordAssessScoresHistories`; the older assess histories replay
  unchanged, since their RecordAssessment results report nothing
  decided and the change ID is never asked.

## Findings (Phase 10)

- 10.1: `docs/tracing.md` documents both pipelines from the code as
  built, including what the Phase 4 and 5 findings changed from the
  design: Renovate reads no `TRACEPARENT`, so a run's Renovate trace is
  found by `resource.boop.run_id`; the vulnerability database Job does
  not trace; a sandboxed Renovate Job gets no egress rule to the
  endpoint.
- 10.2: the chart does not expose `assessment.langfuse.scores`, so
  scores follow `boopd.hcl`'s default (on) whenever Langfuse is;
  `docs/tracing.md` says so. The chart README's values table already
  carried the tracing and Langfuse keys from Phase 5's comments; the
  template gained a paragraph pointing at the guide.
- 10.3: Donald approved DESIGN-0014 on 2026-12-16; the amendment note
  is on DESIGN-0011's OQ8 row and its data model's storage paragraph.
- 10.4 and 10.5 are a person's: the release PR, and the homelab issue
  and rollout.

## Phase order

```mermaid
flowchart LR
  P1["1 Settings, providers, logs"] --> P2["2 Temporal + unit traces"]
  P1 --> P3["3 Servers, clients, spans"]
  P2 --> P4["4 Renovate and scan Jobs"]
  P3 --> P4
  P4 --> P5["5 Chart + tracing e2e"]
  P5 --> P6["6 UI BFF"]
  P1 --> P7["7 Langfuse recorder"]
  P3 --> P7
  P7 --> P8["8 Golden dataset"]
  P7 --> P9["9 Outcome scores"]
  P6 --> P10["10 Docs, release, hand-off"]
  P8 --> P10
  P9 --> P10
```

Phases 1 to 5 make pipeline 1 shippable; 7 to 9 make pipeline 2. Each
phase is one pull request (OQ1), merged with `dont-release` except
Phases 5 and 9, which carry `minor`.

## Implementation Phases

Each phase builds on the previous one. A phase is complete when all its tasks
are checked off and its success criteria are met.

---

<!--docz:phase:start-->
### Phase 1: Settings, providers and log correlation

Both pipelines' settings exist, resolve with the right precedence and
validate; every process builds a tracer provider that is a no-op until
turned on.

<!--docz:tasks:start-->
#### Tasks

- [x] 1.1 Answer this plan's open questions; amend the phases where an
      answer is not option a (all a, 2026-12-15).
- [x] 1.2 Add `telemetryBlock { tracing }` to `fileSchema` and the
      `langfuseBlock` to `assessmentBlock`, with the settings and
      defaults in DESIGN-0014 § boopd.hcl.
- [x] 1.3 Build `config.Telemetry` and `Assessment.Langfuse`, then
      apply the environment over them in one `applyTelemetryEnv` step
      between build and validate, using the `WithGetenv` lookup: the
      `OTEL_*` table, `OTEL_SDK_DISABLED`, the `_TRACES_` variants
      winning over the general ones, `OTEL_RESOURCE_ATTRIBUTES` merged
      per key, `LANGFUSE_*` and `BOOPD_LANGFUSE_*`.
- [x] 1.4 Secrets: `headers_secret_ref` and `secret_key_secret_ref` as
      `SecretRef`s; `LANGFUSE_SECRET_KEY` and `OTEL_EXPORTER_OTLP_HEADERS`
      as values that win over the files. The Langfuse key is read only by
      boopd-scan's worker, beside `ReadClassifierSecrets`.
- [x] 1.5 Validation: endpoint required when on; protocol `grpc` or
      `http/protobuf`; known sampler names and a ratio in [0, 1];
      Langfuse needs `assessment.enabled` and a classifier, its URL
      follows the classifier endpoint rules (`https` unless
      `<svc>.<ns>.svc`).
- [x] 1.6 Table tests over `config.Load` for each setting: default,
      file, environment, both; `OTEL_SDK_DISABLED` over an enabled file;
      the validation errors.
- [x] 1.7 `docs/config.md`: a `telemetry` section and the `langfuse`
      block under Assessment, so `TestReferenceCoversSchema` passes;
      `examples/boopd.hcl` gains both, commented.
- [x] 1.8 `go get` the OTLP trace exporters (`otlptracehttp`,
      `otlptracegrpc`) and promote `otel/trace` and `otelhttp` to direct.
- [x] 1.9 `observability.NewTracerProvider(ctx, cfg, service)`: no-op
      and a no-op shutdown when off; otherwise the exporter by protocol
      with explicit options, a batch processor (queue 2,048, export
      timeout 10 s), the sampler, the resource (`service.name`,
      `service.version`, attributes), and the global W3C propagator.
- [x] 1.10 `boopd_trace_spans_exported_total{pipeline,outcome}`: an
      exporter wrapper counting `ok` and `failed`, and the processor's
      drop count as `dropped`; failures logged at most once a minute.
- [x] 1.11 The logger: wrap `NewLogger`'s handler so a record with a
      recording span in its context gains `trace_id` and `span_id`.
- [x] 1.12 Wire the provider into every role (boopd worker, ingest, API;
      boopd-scan worker, import-api) with `service.name` per role, set
      it global, and shut it down after the role stops, bounded below
      the grace period.
- [x] 1.13 Unit tests: off builds no exporter and starts no goroutine;
      on exports to an in-memory exporter; the logger adds the fields
      only inside a recording span.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just check` passes; `TestReferenceCoversSchema` passes.
- `boopd config validate examples/boopd.hcl` passes, and with the
  example's `telemetry` block uncommented and `OTEL_SDK_DISABLED=true`
  in the environment, the resolved config has tracing off.
- With no settings, every role starts with the no-op provider (a test
  asserts `trace.SpanFromContext` is non-recording) and its behaviour
  is unchanged; the existing e2e passes untouched.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 2: Temporal tracing and one trace per unit of work

Starts with the spike DESIGN-0014 asks for; the rest of the phase
depends on what it shows.

<!--docz:tasks:start-->
#### Tasks

- [x] 2.1 Spike: on a branch, with `temporaltest.Start` and an
      in-memory exporter, a toy entity workflow that signals itself
      through three units. Prove that setting a span context under the
      interceptor's `SpanContextKey` with `workflow.WithValue` re-parents
      `StartActivity`; that IDs from SHA-256 over workflow ID, run ID,
      kind and sequence are identical after a forced cache eviction
      (`worker.SetStickyWorkflowCacheSize(0)`); and that a root span
      emitted when `!workflow.IsReplaying` is emitted once. Record the
      result in a Findings section. If it fails, take DESIGN-0014 OQ13 b
      and drop 2.4 to 2.6.
- [x] 2.2 `temporal.Dial`: when tracing is on, add
      `contrib/opentelemetry.NewTracingInterceptor` with boopd's
      `SpanContextKey`, to `client.Options.Interceptors`; workers inherit
      it. No interceptor when off.
- [x] 2.3 `TestReplay_Histories` replays every history twice: with no
      interceptor and with the tracing interceptor (and the unit helper).
- [x] 2.4 `internal/workflows.startUnit(ctx, kind, seq, links)` and its
      end: deterministic span context, the workflow context value, the
      root span emitted outside replay with the start time from state,
      and the links. The sampled flag from the trace ID with the
      configured ratio, passed to the worker by a `WorkflowInterceptor`
      field, not read in workflow code.
- [x] 2.5 Units: `RepoWorkflow`'s `runOnce`, `AssessWorkflow`'s
      `assessPass`, `ScanWorkflow`'s scan, `EffectWorkflow`'s effect and
      `ImportPushWorkflow`'s document. The sequence number and start
      time go in each workflow's state (`RepoState`,
      `AssessWorkflowInput`, ...) as `omitempty` fields, carried across
      continue-as-new.
- [x] 2.6 Links: an optional `TraceParent` on `Event`, `Changed`,
      `Recheck` and `AssessRequest`; `AssessRequest.Merge` and the
      repository's settle keep every distinct one up to a cap (OQ2), and
      the unit links each.
- [x] 2.7 Record new replay histories with tracing on
      (`BOOPD_RECORD_HISTORIES=1`) for `repo` and `assess`, and keep the
      old ones, so both payload shapes replay.
- [x] 2.8 Dev-server tests: two runs of one `RepoWorkflow` are two
      traces; each `RunActivity` in a run is a descendant of its unit
      root; a forced eviction mid-run keeps the trace ID; a signal's
      `TraceParent` appears as a link.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The spike's result is recorded, and OQ13's option is confirmed or
  changed in DESIGN-0014.
- Every replay history replays with tracing on and off.
- The dev-server tests in 2.8 pass under `just check`.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 3: Servers, clients and boopd's own spans

<!--docz:tasks:start-->
#### Tasks

- [x] 3.1 Servers: wrap only the app handler of ingest, API and
      import-api in `otelhttp.NewHandler`, with the route pattern as the
      span name (`r.Pattern`), not the path.
- [x] 3.2 GitHub: `otelhttp.NewTransport` around the shared transport
      in `internal/platform/github`, so App and token clients are both
      traced. Check that the span's URL never carries a token (the
      installation token is a header).
- [x] 3.3 Classifier: `cmd/boopd-scan/worker.go` passes an HTTP client
      with `otelhttp.NewTransport` (keeping `noRedirect`).
- [x] 3.4 Registry: the same on `registry.Options.Transport` for both
      the public and private transports.
- [x] 3.5 S3: `otelaws` middleware on the AWS config in
      `internal/artifacts` (OQ3; built with the SDK's own tracing
      instead, OQ3 other).
- [x] 3.6 Kubernetes: chain an `otelhttp` `WrapTransport` in
      `kube.Instrument`, after the metrics wrapper.
- [x] 3.7 ingest and the API put their request span's `traceparent` in
      the signal payloads from 2.6.
- [x] 3.8 The `classify` span in `ask`: classifier, provider, endpoint,
      model, version, role (`shown`, `shadow`), status, tokens, cost,
      `boop.update.key`; never content.
- [x] 3.9 `RunRenovate`: `boop.run_id` on the activity span, and a span
      event per update with `boop.update.key` from `purl.FromRenovate`
      over the report's tuples (OQ4).
- [x] 3.10 Move activity logging to the context form (`InfoContext`, or
      the activity logger) so log lines carry the trace fields.
- [x] 3.11 The content test: a classify pass over the injection
      fixtures with an in-memory exporter; no attribute of any span holds
      notes, a prompt, an answer, an API key, a token or a repository
      name.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- With tracing on against the dev server and `test/fakegithub`, a
  request to ingest produces a trace containing the server span, the
  signal, and (by link) the run with its GitHub and Kubernetes client
  spans; a test asserts the span names and parents.
- The content test passes.
- `just check` passes.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 4: Renovate and scan Jobs

<!--docz:tasks:start-->
#### Tasks

- [x] 4.1 `jobspec.BuildInput` gains an optional `Tracing` (endpoint,
      protocol, resource attributes), set by `RunRenovate` only when
      `telemetry.tracing.jobs` is on, the activity span is sampled, and
      no `headers_secret_ref` is set (DESIGN-0014 OQ14).
- [x] 4.2 `BuildEnv` adds `OTEL_EXPORTER_OTLP_ENDPOINT`,
      `OTEL_EXPORTER_OTLP_PROTOCOL` (always explicit),
      `OTEL_TRACES_SAMPLER=always_on`, `OTEL_SERVICE_NAME=renovate` and
      `OTEL_RESOURCE_ATTRIBUTES` (`boop.run_id`, `boop.repo_id`,
      `boop.workflow_id`). The env-table tests cover with and without.
- [x] 4.3 Check the pinned Renovate image (`44-full`) honours those
      variables: run it in `just e2e-renovate`'s dry run against a local
      OTLP receiver and record what arrives (OQ5).
- [x] 4.4 Scan Jobs: the scan, match and image Job builders add the same
      settings and `TRACEPARENT` of the activity span to each boopd-scan
      step container, under the same conditions.
- [x] 4.5 The boopd-scan step commands build a tracer provider from the
      environment (no `boopd.hcl` in a Job), start their span as a child
      of `TRACEPARENT`, and flush before exit.
- [x] 4.6 Unit tests: no `OTEL_*` on any Job when tracing is off, the
      run is unsampled, `jobs` is false, or headers are set; the step's
      span has the activity span as parent.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The env-table and Job builder tests pass for every case in 4.6.
- 4.3's result is recorded; Renovate's spans arrive with
  `boop.run_id` as a resource attribute.
- `just check` passes.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 5: Chart and the tracing e2e

<!--docz:tasks:start-->
#### Tasks

- [x] 5.1 Factor the URL-to-egress-rule logic of
      `boopd.scan.classifierEgress` into `boopd.egressForURL`; the
      classifier rules render identically (existing tests unchanged).
- [x] 5.2 Values and `values.schema.json`: `boopd.telemetry.tracing.*`
      and `boopd.assessment.langfuse.*` as in DESIGN-0014 § Chart values.
- [x] 5.3 `_config.tpl` renders the `telemetry` block, and the
      `langfuse` block inside `assessment`, with `hclAttrs` and
      `hclSecretRef`.
- [x] 5.4 Mounts: `headersSecretRef` on every role that traces;
      `secretKeySecretRef` added to `boopd.scan.configSecrets` only.
- [x] 5.5 Egress from the endpoint: the ingest, API, import-api and UI
      policies, the scan worker's, the Renovate Job classes and the scan
      Job classes (the Job rules only while `jobs` is on and no headers
      are set). The Langfuse URL on the scan worker's.
- [x] 5.6 The optional `BoopdTraceExportFailing` rule under
      `prometheusRule.enabled`.
- [x] 5.7 helm-unittest: the rendered blocks in `config_test.yaml`; the
      mounts and egress in `scan_test.yaml` and the role suites; nothing
      added when both pipelines are off. `just helm-test` runs
      `boopd config validate` on the rendered file.
- [x] 5.8 `test/stub-otlp`: a Go stub after `test/stub-github` that
      accepts OTLP over HTTP (protobuf and JSON) on any path, records
      each request's path, headers and decoded spans, and serves them on
      `GET /records` (OQ6). Bake target `stub-otlp`, added to `just e2e`
      and to `ci.yml`'s list.
- [x] 5.9 `TestChart_Tracing`: install with tracing pointed at the stub
      at 100%, run a repository through the stub Renovate, and assert a
      run's unit root with its `RunRenovate` span and the stub Job's
      `OTEL_*` environment.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just helm-test` passes, with every existing suite unchanged.
- `TestChart_Tracing` passes locally and in CI's E2E Tests job, and the
  existing chart e2e still passes with tracing off.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 6: The UI's BFF

<!--docz:tasks:start-->
#### Tasks

- [x] 6.1 Check what Bun runs of OpenTelemetry's JavaScript SDK: the
      trace SDK, the OTLP HTTP exporter, and `AsyncLocalStorage` context;
      record it (OQ7).
- [x] 6.2 `ui/server/telemetry.ts`: a tracer provider from `OTEL_*`
      (no-op without `OTEL_EXPORTER_OTLP_ENDPOINT`), `service.name`
      `boopd-ui`, flushed on shutdown.
- [x] 6.3 Server spans with Hono's OpenTelemetry middleware in
      `createApp`; route patterns as names; no cookie, header or body
      attributes.
- [x] 6.4 The proxy: the injected `upstreamFetch` injects `traceparent`
      into the upstream request.
- [x] 6.5 The chart renders the UI's `OTEL_*` from
      `boopd.telemetry.tracing` in `templates/ui.yaml`, and `ui.extraEnv`
      can override them; `ui_test.yaml` covers both.
- [x] 6.6 `bun test`: a proxied `/api` call carries the BFF span's
      `traceparent`; with no endpoint, no exporter is built.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- CI's UI job (typecheck, lint, `bun test`) passes.
- `TestUI_Playwright` passes with tracing off, unchanged.
- With tracing on in the chart e2e, a page load's `/api` request in the
  API shows the BFF span as its parent in the stub's records.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 7: Langfuse recorder

<!--docz:tasks:start-->
#### Tasks

- [x] 7.1 `internal/classify/langfuse` (OQ8): a tracer provider of its
      own, always on, with an `IDGenerator` that takes the trace ID
      from the classification key on the context; `otlptracehttp` to
      `<url>/api/public/otel/v1/traces` with the three headers.
- [x] 7.2 `Classify` returns the request and raw response in an
      unexported `Usage` field (`json:"-"`), for every provider.
- [x] 7.3 The recorder in `ask`: a root `generation` per call with the
      attributes in DESIGN-0014 § What a Langfuse trace holds; level by
      status; the pipeline 1 link and `boopd_trace_id` when tracing is
      on; nothing for `ErrNoEndpoint`.
- [x] 7.4 Content: input and output when `capture_content` is on, and
      only for a call that was made; a test proves a private package a
      classifier skipped has no trace, and one with `allow_private` has
      its content.
- [x] 7.5 `Classifying` gains the recorder; boopd-scan's worker builds
      it when Langfuse is on and shuts it down after the worker stops.
- [x] 7.6 Fake Langfuse (`httptest` decoding OTLP protobuf): the path,
      the three headers, the root `generation`, the attributes, the
      deterministic trace ID, the link; and with both endpoints refusing
      connections, a pass still records every classification and the
      `langfuse` drop count rises.
- [x] 7.7 Chart e2e: `TestSecurity` with Langfuse pointed at
      `stub-otlp` asserts a classify trace with the three headers.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The tests in 7.4 and 7.6 pass under `just check`; 7.7 passes in CI's
  E2E Tests job.
- With Langfuse off, `assessrun` behaves as before: the classify
  integration tests (`TestClassify_*`) pass unchanged.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 8: The golden set as a Langfuse dataset

<!--docz:tasks:start-->
#### Tasks

- [x] 8.1 A small Langfuse API client in `internal/classify/langfuse`:
      datasets, dataset items, dataset run items and scores, basic auth
      with the public and secret keys (OQ9).
- [x] 8.2 `TestGolden_Endpoint`: when `LANGFUSE_BASE_URL` is set,
      upsert `boopd-golden` with an item per case (the case name as ID,
      the classify input, the label as expected output), record each
      call with the recorder, link it as a run item of
      `<classifier>-<version>-<commit>`, and score
      `breaking_risk_match`, `notes_quality_match` and `on_schema`.
      Without it, the test is unchanged.
- [x] 8.3 `just golden-langfuse`: runs the test with `-count=1 -v` and
      the `BOOPD_GOLDEN_*` and `LANGFUSE_*` variables from the caller's
      environment; documented with a 1Password `op run` example
      (OQ10).
- [x] 8.4 Tests against the fake Langfuse: the upserts, the run items
      and scores, and that a second run adds a run, not items.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The fake-Langfuse tests pass under `just check`.
- A person runs `just golden-langfuse` against the homelab Langfuse
  with Jev and sees one dataset and one run with scores (recorded in
  Phase 10).

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 9: Outcomes as scores

<!--docz:tasks:start-->
#### Tasks

- [x] 9.1 `PushScores` activity (boopd-scan): for a decided pull
      request's lead update, `outcome` and `breaking_risk_correct` for
      each of its classifications, with the IDs DESIGN-0014 derives.
- [x] 9.2 `AssessWorkflow` schedules it after `RecordAssessment` when
      Langfuse and `scores` are on, behind a new `workflow.GetVersion`
      change ID (`assess-scores`), not waited on by anything else.
- [x] 9.3 Which outcomes are newly final comes from `RecordAssessment`'s
      result, so a pass never pushes the same score twice in the normal
      path; the deterministic IDs make a retry an upsert.
- [x] 9.4 `boopd_langfuse_scores_total{outcome}`.
- [x] 9.5 Tests: workflow tests with the activity mocked (scheduled only
      when on; not on replay of an old history); the activity against
      the fake Langfuse; a replay history recorded with the change.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `TestReplay_Histories` passes with the old and new histories.
- The workflow and activity tests pass under `just check`.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 10: Documentation, release and rollout hand-off

<!--docz:tasks:start-->
#### Tasks

- [x] 10.1 `docs/tracing.md`: enabling each pipeline, the settings and
      overrides, what is and is not recorded, Job tracing and its
      conditions, joining a run to its Renovate trace and its
      classification in Tempo, the golden recipe, the metrics and the
      alert, and rolling back.
- [x] 10.2 `docs/scanning.md` (Langfuse under the classifier sections,
      the egress), `docs/ui.md` (tracing), the chart README via
      `just helm-docs`, and `CLAUDE.md`'s layout and configuration
      contract.
- [x] 10.3 DESIGN-0014 to Approved with a person, then the amendment
      note on DESIGN-0011 OQ8 pointing to it. Approved by Donald on
      2026-12-16; DESIGN-0011's OQ8 row and data model carry the note.
- [ ] 10.4 Release with a `minor` label. `deferred - human required`:
      the PR, its label and the merge are a person's.
- [ ] 10.5 A homelab issue for the rollout in DESIGN-0014's order:
      tracing with Jobs at 100% to Alloy; Langfuse with content beside
      Jev in shadow (a project, keys in OpenBao, an ExternalSecret);
      the golden run; scores. Values and zsh-safe commands, with
      done-when checks that read the traces back. `deferred - human
      required`: opening the issue and the homelab rollout are a
      person's; `docs/tracing.md` holds the values, the golden command
      and the Tempo queries it draws on.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `markdownlint-cli2`, `docz validate` and `just helm-test` pass.
- The release publishes the binaries, images and chart.
- The homelab issue is open; checking it off is a person's.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:file-changes:start-->
## File Changes

| File | Action | Description |
| ---- | ------ | ----------- |
| `internal/config/{schema,config,assessment,validate}.go`, `telemetry.go` | Modify, Create | The two blocks, the environment step, validation |
| `docs/config.md`, `examples/boopd.hcl` | Modify | The settings |
| `internal/observability/{trace,log,metrics}.go` | Create, Modify | The tracer provider, export metrics, log fields |
| `cmd/boopd/*.go`, `cmd/boopd-scan/*.go` | Modify | Providers per role and per Job step |
| `internal/temporal/temporal.go` | Modify | The interceptor |
| `internal/workflows/unit.go`, `repo.go`, `assess.go`, `scan.go`, `effect.go`, `import_push.go`, `run_types.go`, `record_types.go` | Create, Modify | Units, state, `TraceParent` |
| `internal/workflows/testdata/replay/*.json`, `replay_test.go` | Create, Modify | New histories; replay with and without tracing |
| `internal/{ingest,api,imports/api}/run.go`, `internal/ingest/assess.go` | Modify | Server spans, `traceparent` in signals |
| `internal/platform/github/client.go`, `internal/scan/registry/registry.go`, `internal/artifacts/artifacts.go`, `internal/kube/metrics.go` | Modify | Client spans |
| `internal/activities/run.go`, `internal/jobspec/{env,job,scan,match,image}.go` | Modify | Run attributes, Job environment |
| `internal/classify/{classify,client}.go`, `internal/classify/langfuse/` | Modify, Create | Content for the recorder; recorder and API client |
| `internal/assess/assessrun/{classify,scores}.go`, `internal/workflows/assess.go` | Modify, Create | The `classify` span, the recorder, `PushScores` |
| `internal/classify/golden_test.go`, `justfile` | Modify | Langfuse mode, `golden-langfuse` |
| `charts/boopd/templates/{_helpers.tpl,_config.tpl,networkpolicy.yaml,scan-worker.yaml,scan-resources.yaml,ui.yaml,prometheusrule.yaml}`, `values.yaml`, `values.schema.json`, `tests/*` | Modify | Values, rendering, mounts, egress, rule, tests |
| `test/stub-otlp/`, `docker-bake.hcl`, `justfile`, `.github/workflows/ci.yml`, `test/e2e/tracing_test.go` | Create, Modify | The stub and the e2e |
| `ui/server/{telemetry,app,proxy}.ts`, `ui/package.json` | Create, Modify | BFF tracing |
| `docs/tracing.md`, `docs/scanning.md`, `docs/ui.md`, `CLAUDE.md`, `docs/design/0011-*.md` | Create, Modify | Documentation and the amendment |

<!--docz:file-changes:end-->

<!--docz:testing:start-->
## Testing Plan

End to end first, as the repository prefers; unit tests where e2e is
costly.

- [x] Configuration precedence table tests (Phase 1).
- [x] Off is free: no exporter, no goroutine, no interceptor, no Job
      variables (Phases 1, 2, 4).
- [x] Replay of every history with and without tracing (Phase 2).
- [x] Dev-server unit traces and links (Phase 2); ingest to run with
      fake GitHub (Phase 3).
- [x] The content test over the injection fixtures (Phases 3, 7).
- [x] Job environment tables (Phase 4) and the Renovate image check.
- [x] helm-unittest for values, rendering, mounts and egress (Phases 5,
      6).
- [x] `TestChart_Tracing` and the Langfuse assertion in `TestSecurity`
      against `stub-otlp` (Phases 5, 7).
- [x] `bun test` for the BFF (Phase 6).
- [x] Fake-Langfuse tests for traces, datasets and scores (Phases 7, 8,
      9).
- [ ] By hand in the homelab, read back in Tempo and Langfuse (Phase
      10's issue). `deferred - human required`.

<!--docz:testing:end-->

<!--docz:dependencies:start-->
## Dependencies

- New Go modules: `go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp`
  and `otlptracegrpc`; `otelaws` (OQ3). `otel/trace` and `otelhttp`
  become direct.
- New UI packages: OpenTelemetry's JavaScript trace SDK, OTLP HTTP
  exporter and Hono's OpenTelemetry middleware (Phase 6).
- The homelab's Alloy gateway and Langfuse (a project and its keys) for
  the hand-off only; no phase blocks on them.
- DESIGN-0014 approved before Phase 10's amendment to DESIGN-0011.

<!--docz:dependencies:end-->

## Open Questions

All ten are decided: option **a**, which the phases are written to.

**OQ1. How is the work split into pull requests?**

- **a.** One pull request per phase, each merged with `dont-release`
  until Phase 5 (pipeline 1 complete) and Phase 9 (pipeline 2
  complete), which carry `minor`.
- **b.** Two pull requests: pipeline 1 (Phases 1 to 6), pipeline 2
  (Phases 7 to 10).
- **c.** One pull request for everything.
- other:

Decision: a (2026-12-15).

**OQ2. How many request links does a unit keep?**

A run can settle many webhook deliveries, and a pass many assess
requests; each carries a `traceparent` to link.

- **a.** Up to 32 distinct, the oldest dropped, so state stays small;
  the count of dropped links is an attribute on the unit root.
- **b.** Only the first.
- **c.** All of them.
- other:

Decision: a (2026-12-15).

**OQ3. How are S3 calls traced?**

- **a.** `otelaws` middleware, which names spans by operation
  (`S3.PutObject`) and adds a dependency.
- **b.** `otelhttp` on the AWS SDK's HTTP client: no new dependency,
  spans named by method and host only.
- other: the AWS SDK's own tracing, `s3.Options.TracerProvider` set
  to `smithyoteltracing.Adapt` over the global provider: spans named
  by operation, as a wanted, from the SDK itself.

Decision: a (2026-12-15), changed to other (2026-12-15): `otelaws`
v0.72.0 is deprecated ("This module is no longer supported"), fails
staticcheck SA1019, and pulls in the DynamoDB, SNS, SQS and Route 53
SDK modules.

**OQ4. Where does `RunRenovate` get `boop.update.key`?**

- **a.** Computed in the activity with `purl.FromRenovate` over the
  report's tuples, the same function the store uses, so the key matches
  the classification's.
- **b.** Carry the tuple's datasource, package and versions as
  attributes and join on those instead.
- other:

Decision: a (2026-12-15).

**OQ5. What if the pinned Renovate image ignores part of the OTEL
environment (4.3)?**

- **a.** Record it and keep what works; Job tracing still ships if the
  endpoint and resource attributes are honoured, since those are what
  join the traces.
- **b.** Hold Phase 4's Renovate half until it works fully.
- other:

Decision: a (2026-12-15).

**OQ6. What receives OTLP in the e2e?**

- **a.** A Go stub, `test/stub-otlp`, recording requests for the test to
  read, like the other stubs.
- **b.** The upstream OpenTelemetry Collector with a file exporter, read
  with `kubectl cp`.
- **c.** Jaeger all-in-one, queried by its API.
- other:

Decision: a (2026-12-15).

**OQ7. What if Bun cannot run OpenTelemetry's JavaScript SDK (6.1)?**

- **a.** Propagate only: the BFF forwards an incoming `traceparent` (or
  starts one) to the API without exporting spans of its own, and the
  UI's tracing waits for SDK support.
- **b.** Write a minimal exporter in the BFF.
- **c.** Drop the BFF from this plan.
- other:

Decision: a (2026-12-15).

**OQ8. Where does the Langfuse code live?**

- **a.** `internal/classify/langfuse`: only the classifier uses it, and
  only boopd-scan links it.
- **b.** `internal/observability/langfuse`, beside the other telemetry.
- other:

Decision: a (2026-12-15).

**OQ9. How is the Langfuse API called for datasets and scores?**

- **a.** A small hand-written client for the four endpoints used.
- **b.** A client generated from Langfuse's OpenAPI specification.
- other:

Decision: a (2026-12-15).

**OQ10. How does `just golden-langfuse` get its keys?**

- **a.** From the caller's environment only; `docs/tracing.md` shows an
  `op run --env-file` example. The recipe reads no file itself.
- **b.** The recipe calls `op run` with a fixed env file path.
- other:

Decision: a (2026-12-15).

<!--docz:references:start-->
## References

- [DESIGN-0014: OpenTelemetry tracing and Langfuse for the
  classifier](../design/0014-opentelemetry-tracing-and-langfuse-for-the-classifier.md)
- [DESIGN-0011: Update assessment: computed signals and a classifier
  model](../design/0011-update-assessment-computed-signals-and-a-classifier-model.md)
- [ADR-0009: Run each Renovate run as a Kubernetes
  Job](../adr/0009-run-each-renovate-run-as-a-kubernetes-job.md)
- [IMPL-0007](0007-security-data-findings-scanners-imports-update-effects-policy.md)
  (the classifier's phases)
- [homelab issue #561](https://github.com/donaldgifford/homelab/issues/561)
- [Temporal Go SDK: OpenTelemetry interceptor](https://pkg.go.dev/go.temporal.io/sdk/contrib/opentelemetry)
- [Langfuse: OpenTelemetry](https://langfuse.com/integrations/native/opentelemetry)

<!--docz:references:end-->
