---
id: DESIGN-0014
title: "OpenTelemetry tracing and Langfuse for the classifier"
status: Approved
author: Donald Gifford
created: 2026-12-15
---

<!-- markdownlint-disable-file MD025 MD041 -->

# DESIGN-0014: OpenTelemetry tracing and Langfuse for the classifier

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Overview](#overview)
- [Goals and Non-Goals](#goals-and-non-goals)
  - [Goals](#goals)
  - [Non-Goals](#non-goals)
- [Background](#background)
  - [What boopd has today](#what-boopd-has-today)
  - [Where traces would go](#where-traces-would-go)
  - [What Langfuse accepts](#what-langfuse-accepts)
  - [What Renovate does](#what-renovate-does)
- [Detailed Design](#detailed-design)
  - [Two pipelines, each optional](#two-pipelines-each-optional)
  - [Settings and precedence](#settings-and-precedence)
  - [Pipeline 1: tracing](#pipeline-1-tracing)
  - [One trace per unit of work](#one-trace-per-unit-of-work)
  - [Renovate and scan Jobs](#renovate-and-scan-jobs)
  - [From a Renovate run to its classification](#from-a-renovate-run-to-its-classification)
  - [The UI's BFF](#the-uis-bff)
  - [Pipeline 2: Langfuse](#pipeline-2-langfuse)
  - [One classification, traced](#one-classification-traced)
  - [What a Langfuse trace holds](#what-a-langfuse-trace-holds)
  - [Content capture](#content-capture)
  - [The golden set as a Langfuse dataset](#the-golden-set-as-a-langfuse-dataset)
  - [Outcomes as scores](#outcomes-as-scores)
  - [Failure isolation](#failure-isolation)
  - [Log correlation](#log-correlation)
- [API / Interface Changes](#api--interface-changes)
  - [boopd.hcl](#boopdhcl)
  - [Environment](#environment)
  - [Chart values](#chart-values)
  - [Metrics](#metrics)
- [Data Model](#data-model)
- [Testing Strategy](#testing-strategy)
- [Migration / Rollout Plan](#migration--rollout-plan)
- [Open Questions](#open-questions)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:overview:start-->
## Overview

boopd emits metrics and logs but no traces. This design adds two
pipelines, each off unless turned on and each independent of the
other.

- **Tracing** sends OpenTelemetry spans from every boopd process (the Go
  roles, the UI's BFF, and optionally the Renovate and scan Jobs) to an
  OTLP endpoint such as the homelab's Alloy gateway in front of Tempo.
- **Langfuse** records every classifier call (DESIGN-0011) in a Langfuse
  project: the prompt or questions, the answer, model, tokens, cost and
  decision. Later phases add the pull request's outcome as a score and
  run the golden set as a Langfuse dataset, so the classifiers can be
  judged and compared where LLM work is reviewed.

Each pipeline is configured in `boopd.hcl`, and the usual environment
variables override the file. Every open question is decided; the
decisions are recorded in [Open Questions](#open-questions).
<!--docz:overview:end-->

## Goals and Non-Goals

<!--docz:goals:start-->
### Goals

- **Both pipelines optional, separately.** Tracing on or off and
  Langfuse on or off are two settings; any of the four combinations
  works, and with both off boopd does exactly what it does today, with
  no exporter, no goroutine and no egress.
- **Normal precedence.** Environment over `boopd.hcl` over defaults, with
  the OpenTelemetry and Langfuse variable names people already know.
- **A trace per unit of work.** A webhook, the run or pass it causes,
  and the activities of that run are readable as one trace (or as
  linked traces where one unit serves several requests), not as one
  trace per repository lasting days.
- **Every classifier call in Langfuse, with its content.** Every
  provider (`openai-compatible`, `anthropic`, `systemone`), shown or
  shadow, so calls can be judged and compared.
- **Never a credential, never more than a classifier was sent.**
  Langfuse sees what the classifier saw and nothing else; the tracing
  pipeline never carries content.
- **A telemetry fault never fails work.** Exporters are asynchronous
  and bounded; an unreachable endpoint drops spans and counts them.
- **Fit the homelab's tracing standard** (STRAT-0005): OTLP to the
  gateway, W3C propagation, `service.name` per process, `trace_id` in
  log lines.
<!--docz:goals:end-->

<!--docz:non-goals:start-->
### Non-Goals

- **Database spans** for pgx queries (OQ10).
- **Langfuse prompt management.** The prompt and the question set stay
  versioned files in the repository, pinned by hash.
- **Sending anything but classifier calls to Langfuse** (OQ3).
- **Changing metrics.** The Prometheus exporter, ServiceMonitor and
  rules are unchanged.
- **Tracing inside the scanners.** Syft, Grype and Trivy run inside the
  scan Job steps untraced; the step's span covers each.
<!--docz:non-goals:end-->

<!--docz:background:start-->
## Background

### What boopd has today

| Signal | In the app | In the chart |
| - | - | - |
| Metrics | Always on. Every role builds an OpenTelemetry meter provider with a Prometheus exporter (`internal/observability/provider.go`) and serves it on `METRICS_ADDR`; Temporal SDK metrics go through `go.temporal.io/sdk/contrib/opentelemetry`'s metrics handler | `serviceMonitor.enabled` and `prometheusRule.enabled`, both off by default, only decide whether Prometheus scrapes and alerts |
| Logs | Always on: JSON `slog` to stdout at `LOG_LEVEL` | `config.logLevel` |
| Traces | **None.** `go.opentelemetry.io/otel/trace` is only an indirect dependency; no tracer provider, exporter or span exists | Nothing |

So tracing is not optional today: there is none. The design adds it so
that it is.

`go.temporal.io/sdk/contrib/opentelemetry` is already a direct
dependency for metrics, and the same module provides
`NewTracingInterceptor`. It starts spans for workflow and activity
starts and runs, signals, queries and updates, carries the span context
in Temporal headers, and emits no workflow-side span while a workflow
is replaying. Its outbound spans (`StartActivity`,
`StartChildWorkflow`) take their parent from a value on the workflow
context, which `RunWorkflow` sets once when the execution starts.

That matters for boopd, because most of its workflows are entities that
live across many units of work until they continue as new:
`RepoWorkflow` (a run after a run), `AssessWorkflow` (a pass every few
minutes to six hours), `ScanWorkflow`, `EffectWorkflow`,
`ImportPushWorkflow`, `InstallationWorkflow` and `CapacityWorkflow`.
Left alone, the interceptor would put every activity of a repository's
runs, from one continue-as-new to the next, in one trace started by
whatever started the workflow, and a webhook's signal would be a
sibling of the run it caused, not its parent.

### Where traces would go

The homelab's tracing standard (homelab STRAT-0005) says in-house
services must trace, to the gateway
`alloy-external.alloy.svc.cluster.local` (4317 gRPC, 4318 HTTP), never
to Tempo directly; W3C `traceparent`; `service.name` equal to the
Kubernetes app name; `trace_id` and `span_id` in log lines. It places
Langfuse outside that scope: Langfuse is an application that stores LLM
traces, not the estate's trace backend. Langfuse runs self-hosted in
the homelab (ADR-0010, `langfuse.fartlab.dev`, v4).

### What Langfuse accepts

Langfuse ingests OTLP over HTTP only (JSON or protobuf; no gRPC) at
`/api/public/otel` (`/api/public/otel/v1/traces` for traces). Requests
carry `Authorization: Bearer <secret key>`,
`langfuse-project-id: <project id>` and
`x-langfuse-ingestion-version: 4`, without which v4 can take ten
minutes to show a trace. It maps span attributes, `langfuse.*` first,
then the GenAI semantic conventions (`gen_ai.request.model`,
`gen_ai.usage.*`). It needs a root span per trace. Filtering spans
before export can leave a trace with no root, which Langfuse does not
show. Its public API also holds scores, datasets, dataset items and
dataset runs.

### What Renovate does

Renovate has OpenTelemetry built in (`lib/instrumentation`). It turns
tracing on when `OTEL_EXPORTER_OTLP_ENDPOINT` is set, honours
`OTEL_EXPORTER_OTLP_PROTOCOL` (defaulting to `http/json`, not the
specification's `http/protobuf`), `OTEL_SERVICE_NAME` and the SDK's
sampler and resource variables, and propagates W3C trace context on
its own outbound requests. It does **not** read a parent context from
its environment: each Renovate process starts its own root trace. A
Renovate run can therefore be joined to boopd's trace by attributes
and links, not nested under it.
<!--docz:background:end-->

<!--docz:detailed-design:start-->
## Detailed Design

### Two pipelines, each optional

```mermaid
flowchart LR
  subgraph boopd["boopd release namespace"]
    ingest["boopd-ingest"]
    api["boopd-api"]
    worker["boopd worker"]
    scan["boopd-scan worker"]
    importapi["boopd-scan import-api"]
  end
  temporal[("Temporal")]
  gh["GitHub API"]
  typesafe["TypeSafe / LLM endpoints"]
  alloy["OTLP gateway (Alloy)"]
  tempo[("Tempo")]
  langfuse[("Langfuse")]

  ingest -- "signal + traceparent header" --> temporal
  api -- "signal + traceparent header" --> temporal
  temporal -- "tasks" --> worker
  temporal -- "tasks" --> scan
  worker --> gh
  scan -- "classify" --> typesafe

  ingest -. "pipeline 1: tracing (optional)" .-> alloy
  api -.-> alloy
  worker -.-> alloy
  scan -.-> alloy
  importapi -.-> alloy
  alloy --> tempo

  scan == "pipeline 2: langfuse (optional), classify only" ==> langfuse
```

The UI's BFF and, when enabled, the Renovate and scan Jobs also send to
the gateway; they are left out of the diagram for space.

Each pipeline has its own tracer provider, exporter, sampler and
settings, so neither can starve, sample away or leak into the other:

| Tracing | Langfuse | Behaviour |
| - | - | - |
| off | off | Today's behaviour. The global tracer provider is OpenTelemetry's no-op; no exporter is built. |
| on | off | Every process exports spans to the OTLP endpoint. Classifier calls are spans there, without content. |
| off | on | Only the scan worker exports, and only classifier calls, to Langfuse. Nothing else is traced. |
| on | on | Both. Each Langfuse trace links to its classify span in the tracing pipeline and records that trace's ID. |

### Settings and precedence

Both pipelines are settings in `boopd.hcl`: `telemetry { tracing }` for
pipeline 1 and `assessment { langfuse }` for pipeline 2, beside the
classifiers whose calls it records. The chart renders them from
`.Values.boopd` like the rest of the file. Each setting can be
overridden by an environment variable, and the order is the usual one
(OQ1, OQ2):

1. **The environment**, under the standard names: `OTEL_*` for
   tracing; the Langfuse SDKs' `LANGFUSE_BASE_URL`,
   `LANGFUSE_PUBLIC_KEY` and `LANGFUSE_SECRET_KEY` for Langfuse, and
   `BOOPD_LANGFUSE_*` for the settings no SDK names.
2. **`boopd.hcl`.**
3. **Defaults:** both pipelines off.

`config.Load` resolves the three into one `Telemetry` value after the
file is decoded and before validation, so `boopd config validate`
checks the result, and the processes never read `OTEL_*` themselves.
The exporters are built from that value with explicit options, which in
the Go SDK win over the SDK's own reading of the environment; the
precedence is therefore decided in one place. `OTEL_SDK_DISABLED=true`
turns tracing off whatever the file says, as the specification asks.

The `OTEL_*` names are left out of the chart's `validateEnvCollisions`:
the chart sets none of them on the Go roles, so `extraEnv` may set them
as overrides. Secrets keep the repository's pattern: the file names a
Secret by `*_secret_ref` and the chart mounts it under
`<secretsDir>/<name>/<key>`; the environment variable, where one
exists, is for running outside the chart.

### Pipeline 1: tracing

`internal/observability` gains `NewTracerProvider(ctx, cfg, service)`.
With tracing off it returns OpenTelemetry's no-op provider and a no-op
shutdown. With tracing on:

- **The exporter** is `otlptracehttp` or `otlptracegrpc` by protocol,
  with the endpoint, headers and timeout from the resolved settings, in
  front of a batch span processor with the SDK's bounded queue.
- **The sampler** is the resolved one. The default is
  `parentbased_traceidratio` at 10% (OQ9); the homelab sets 100% to
  begin with. A ratio sampler decides from the trace ID alone, which
  [one trace per unit of work](#one-trace-per-unit-of-work) relies on.
- **The resource** has `service.name` set to the process
  (`boopd`, `boopd-ingest`, `boopd-api`, `boopd-scan`,
  `boopd-scan-import-api`, `boopd-ui`), `service.version` from the
  build, and the resolved resource attributes
  (`deployment.environment=prod`).
- **Propagation** is W3C trace context and baggage, set globally.
- **Shutdown** flushes within the graceful stop the roles already
  have, bounded below the pod's grace period.

What is instrumented:

| Where | How | Spans |
| - | - | - |
| Temporal client and workers (`internal/temporal.Dial`, `internal/worker`) | `contrib/opentelemetry.NewTracingInterceptor` in `client.Options.Interceptors`, only when tracing is on, plus the unit helper below | Workflow starts and signals, the unit roots, `StartActivity`, `RunActivity`, child workflows |
| HTTP servers: ingest, API, import-api | `otelhttp.NewHandler` around the routers; health and metrics servers are not wrapped | One server span per request, named by route, not by path |
| Outbound HTTP: GitHub, the classifier endpoints, the registry client | `otelhttp.NewTransport` on the clients' transports | Client spans; `otelhttp` records no headers, so no token or key |
| The S3-compatible object store | The AWS SDK's own tracing (`smithyoteltracing`) on the S3 client; `otelaws` is deprecated (IMPL-0009 OQ3) | One span per call, named by operation |
| The Kubernetes client | `client-go`'s `WrapTransport` with `otelhttp` | Job, Secret and Pod calls |
| `ClassifyUpdate` | A `classify` span per classifier call; attributes are metadata only | The classifier, endpoint, model, version, status, tokens, cost, `boop.update.key` |
| `RunRenovate` | Span events per update the run proposed, the key computed with `purl.FromRenovate` (the report's tuples carry no purl) | `boop.run_id`, and each update's `boop.update.key` |

Span attributes never hold a credential, a token, a release note, a
prompt, a model answer or a file from a repository. Workflow IDs
(`repo/github/<id>`), repository names, pull request numbers and
package URLs are allowed, as they are in boopd's logs. `boop.update.key`
is the classification key: `purl_from` and `purl_to`.

### One trace per unit of work

The interceptor alone would make one trace per workflow execution
([What boopd has today](#what-boopd-has-today)). boopd gives each unit
of work its own trace instead (OQ13):

| Workflow | Unit |
| - | - |
| `RepoWorkflow` | One run, from `AcquireBudget` to its result |
| `ScanWorkflow` | One scan |
| `AssessWorkflow` | One pass |
| `EffectWorkflow`, `ImportPushWorkflow` | One effect, one pushed document |
| `InstallationWorkflow`, `CapacityWorkflow` | None: each of their activities is its own root, and a lease they grant is a signal handled in the asking run's trace |
| Short-lived workflows (`DiscoveryWorkflow`, `ImportWorkflow`, `MatchWorkflow`, ...) | The execution, as the interceptor already does |

A helper in `internal/workflows`, `startUnit(ctx, kind, seq, links)`:

- **Computes the unit's span context deterministically:** the trace ID
  from SHA-256 over the workflow ID, Temporal run ID, unit kind and the
  unit's sequence number in workflow state, the span ID from the same.
  Replaying the workflow yields the same IDs, as it must, and the ratio
  sampler's decision follows from the trace ID, so a replay agrees on
  sampling too.
- **Puts it on the workflow context** under the interceptor's span key
  (boopd sets `TracerOptions.SpanContextKey` so it owns the key). Every
  activity the unit schedules then parents to the unit, not to the
  execution.
- **Emits the unit's root span when the unit ends**, outside replay, as
  the interceptor emits its own spans, with the start time kept in
  workflow state. *Amended 2026-12-28:* that is at least once. A query
  for a workflow the worker has not cached runs the history again, and
  the SDK can run its newest workflow task as live, so the root is
  reported twice with the same trace and span IDs.
- **Links the requests that asked for the unit.** ingest and the API put
  their request span's `traceparent` in the signal payload
  (`RepoWorkflow`'s `event`, `changed` and `recheck`; `AssessWorkflow`'s
  `assess`), as an added JSON field that replays unchanged. A unit
  serving one request could be its child, but a run or pass usually
  serves several (a burst of deliveries settles into one run), so each
  is a span link.

The helper is the riskiest piece: it depends on the interceptor's
context key and on emitting a span from workflow code. The IMPL's first
phase is a spike on it against the dev server and replay tests; if it
cannot be made replay-safe, the fallback is OQ13 b, one trace per
execution, bounded by continue-as-new.

The spike passed (IMPL-0009 Phase 2 findings), so OQ13 a stands. The
contrib interceptor only accepts its own span types as a parent, so
the helper wraps the computed span context with the contrib tracer's
`SpanFromContext` before putting it on the workflow context.

### Renovate and scan Jobs

Job tracing is a setting, `telemetry.tracing.jobs`, on by default when
tracing is on (OQ6). It only applies to a Job whose activity span is
sampled, so a Job never traces when its run does not:

- **Renovate Jobs.** `RunRenovate` adds to the Job's environment
  `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL` (set
  explicitly, given Renovate's `http/json` default),
  `OTEL_TRACES_SAMPLER=always_on`, `OTEL_SERVICE_NAME=renovate` and
  `OTEL_RESOURCE_ATTRIBUTES` with `boop.run_id`, `boop.repo_id` and the
  workflow ID. Renovate starts its own trace (it reads no parent), so
  the two are joined by `boop.run_id`, which the `RunRenovate` span
  carries too. If Renovate later reads `TRACEPARENT` from its
  environment, which the OpenTelemetry specification describes as an
  environment carrier, `RunRenovate` passes it and Renovate's trace
  nests under the run.
- **Scan Job steps** run boopd-scan's own binary, so they read
  `TRACEPARENT` and the same settings and join the scan activity's
  trace as children: `fetch`, `exec`, `upload`, and the match and image
  steps.
- **Credentials.** A Job pod holds one repository-scoped token and
  nothing else (ADR-0009). A gateway that needs authentication headers
  would put a second credential in the pod, so with
  `headers_secret_ref` set, Jobs do not trace (OQ14).
- **Egress.** The Job NetworkPolicies gain a rule to the gateway only
  while Job tracing is on.

Renovate's spans are many (one per HTTP call), which is the reason the
default sampler is a ratio.

### From a Renovate run to its classification

A Renovate run and the Jev call about its update are not one trace,
and cannot be: the classification happens later, in an
`AssessWorkflow` pass started by the pull request's webhook, and it is
fleet-wide, asked once per update for every repository that gets the
same update. They are linked:

```mermaid
flowchart LR
  subgraph T1["Trace 1: one RepoWorkflow run (boopd)"]
    rr["run root"] --> ra["RunRenovate activity"]
  end
  subgraph T2["Trace 2: Renovate's own spans (Job pod)"]
    rv["renovate repository run"]
  end
  subgraph T3["Trace 3: pull_request webhook"]
    wh["ingest POST /webhook"] --> sig["SignalWithStart AssessWorkflow"]
  end
  subgraph T4["Trace 4: one AssessWorkflow pass"]
    ap["pass root"] --> cu["ClassifyUpdate activity"] --> cl["classify span"]
  end
  lf[("Langfuse: generation")]
  ra -.->|"same boop.run_id"| rv
  ra -->|"opens PR on GitHub"| wh
  sig -.->|"span link"| ap
  ra -.->|"same boop.update.key"| cl
  cl -.->|"span link, boopd_trace_id"| lf
```

In Tempo, `{ span.boop.update.key = "<key>" }` finds every run that
proposed an update and the classification of it; `boop.run_id` finds a
run's Renovate trace; a pass's links lead back to the webhooks that
asked for it. In Langfuse, the generation's `boopd_trace_id` leads to
the pass.

### The UI's BFF

`ui/server` (Bun and Hono) traces too (OQ5), under the same
`telemetry.tracing` values, which the chart passes to it as `OTEL_*`
environment variables because the BFF is configured by environment, not
by `boopd.hcl`. It uses OpenTelemetry's JavaScript SDK with Hono's
OpenTelemetry middleware for server spans and an instrumented `fetch`
for its `/api` proxy, so the `traceparent` reaches the API and a page
load is one trace from the BFF to the store reads. Node's automatic
instrumentation (module hooks) is not relied on, since Bun does not
run it; what Bun supports of the SDK is checked in the IMPL's first
phase. Session cookies, tokens and request bodies are never span
attributes.

### Pipeline 2: Langfuse

`internal/classify` gains a recorder, built by boopd-scan's worker when
Langfuse is enabled and handed to the `Classifying` dependency of
`assessrun`:

- **Its own tracer provider**, separate from pipeline 1's, with an
  always-on sampler and one exporter: `otlptracehttp` to
  `<url>/api/public/otel/v1/traces` with the three Langfuse headers.
  It is not subject to pipeline 1's sampling, and it exports nothing
  but classifier calls, each as a complete trace with its own root,
  which Langfuse needs (OQ3).
- **One trace per classifier call**, rooted at a `generation`
  observation, with a trace ID derived from the classification's key so
  the outcome can be scored later without storing anything
  ([Outcomes as scores](#outcomes-as-scores)).
- **A link to pipeline 1.** When tracing is on, the generation carries a
  span link to the `classify` span and its trace ID as metadata.
- **Every call**, classified, failed (off schema) or unavailable (no
  endpoint answered), shown or shadow. A call with no endpoint to send
  to (`ErrNoEndpoint`) makes no request and is not recorded.

Only boopd-scan builds the recorder, and only its worker mounts the
Langfuse key, as with the classifiers' keys. boopd links neither.

### One classification, traced

```mermaid
sequenceDiagram
  autonumber
  participant WF as AssessWorkflow
  participant ACT as ClassifyUpdate activity
  participant CL as classify.Client
  participant EP as Endpoint (TypeSafe)
  participant T1 as Tracing exporter
  participant LF as Langfuse exporter

  WF->>ACT: schedule (traceparent in Temporal header)
  Note over ACT: span RunActivity:ClassifyUpdate (pipeline 1)
  ACT->>ACT: reserve budget (count, spend)
  ACT->>CL: Classify(input)
  Note over CL: span classify (pipeline 1, no content)
  Note over CL: Langfuse root generation, trace id from key (pipeline 2)
  CL->>EP: POST /v1/systemone
  EP-->>CL: answers, usage
  CL-->>ACT: Output, Usage
  ACT->>ACT: record row, add spend
  CL--)T1: batch export (async)
  CL--)LF: batch export (async), link to pipeline-1 span
```

The recording sits in `ClassifyUpdate`'s `ask`, around the `Classify`
call, where the classifier name, the shown or shadow role, the cost
(`Set.Cost`) and the recorded status are all known. To give the
recorder the request and the raw response, `Classify` returns them in
an unexported field of `Usage` that is never stored
(`Usage.InputSHA256` is the precedent).

### What a Langfuse trace holds

| Langfuse field | Attribute | Value |
| - | - | - |
| Trace name | `langfuse.trace.name` | `classify` |
| Observation type | `langfuse.observation.type` | `generation` |
| Session | `langfuse.session.id` | The package's purl without version, so every classification of a package groups together |
| Tags | `langfuse.trace.tags` | The classifier name, its provider, `shown` or `shadow`, and its version (`systemone-v1`, `v1`) |
| Model | `langfuse.observation.model.name` | The endpoint's model (`jev-1.14.0`) |
| Usage | `langfuse.observation.usage_details` | `{"input": n, "output": m}` from the response |
| Cost | `langfuse.observation.cost_details` | `{"total": dollars}` from `Set.Cost`, the same figure the spend cap adds |
| Level | `langfuse.observation.level` | `DEFAULT` classified, `ERROR` failed (off schema), `WARNING` unavailable; the reason in `status_message` |
| Environment | `langfuse.environment` | The resolved Langfuse environment |
| Release | `langfuse.release` | boopd's version |
| Metadata | `langfuse.trace.metadata.*` | `classifier`, `endpoint`, `version`, `purl_from`, `purl_to`, `update_type`, `public`, `status`, `breaking_risk`, `confidence`, `notes_quality`, `input_sha256`, `skipped_endpoints`, `boopd_trace_id` (pipeline 1's, when on) |
| Input | `langfuse.observation.input` | With content capture: the prompt, or the System One state and questions |
| Output | `langfuse.observation.output` | With content capture: the raw answer (the model's JSON, or Jev's answers) and the classification decided from it |

No attribute names a repository, owner, branch or pull request: a
classification is fleet-wide and keyed on the update alone, as the
model request is (DESIGN-0011 § What the model is given).

### Content capture

`capture_content` is **on by default** when Langfuse is on (OQ4),
because judging a classification needs what it was asked and what it
answered:

- **It amends DESIGN-0011 OQ8** for this destination. The store keeps
  the hash, never the input; Langfuse, self-hosted inside the
  operator's boundary, keeps the content under its own retention.
  DESIGN-0011 is Approved, so it gets an amendment note pointing here
  when this design is approved.
- **It never sends more than the classifier saw.** A private package's
  notes reach Langfuse only when they reached the classifier: a local
  endpoint, or a classifier with `allow_private = true`. A skipped
  private package has no call and no trace.
- **It is what judging needs.** With the content, a wrong answer can be
  read with the exact questions and state that produced it, Langfuse's
  LLM-as-a-judge evaluators can run over production calls, and a
  production call can be copied into the golden dataset.
- **It can be turned off** (`capture_content = false`), leaving the
  metadata.
- Pipeline 1 never carries content, whatever this says.

### The golden set as a Langfuse dataset

The golden set (`internal/classify/testdata/golden.json`, run by
`TestGolden_Endpoint`) becomes a Langfuse dataset through a `just`
recipe, so each classifier version is an experiment run that can be
compared with the last (OQ12):

- **`just golden-langfuse`** runs `TestGolden_Endpoint` with the
  Langfuse settings from the environment (`LANGFUSE_*`, beside the
  `BOOPD_GOLDEN_*` variables the test already reads). Without them the
  test runs as it does today.
- **The dataset** is `boopd-golden`, upserted on each run. An item per
  case, with the case's name as the item ID, its classify input as the
  input, and its label as the expected output, so changing
  `golden.json` updates the dataset.
- **The run** is named for the classifier, its version and the commit
  (`systemone-v1-76b58fc`). Each case's call is recorded with the
  pipeline 2 recorder and linked to its item as a dataset run item.
- **Scores** on each run item: `breaking_risk_match` and
  `notes_quality_match` (booleans against the label) and `on_schema`.
  The test's pass or fail thresholds stay as they are; Langfuse adds
  the side-by-side view, not the gate.

### Outcomes as scores

```mermaid
flowchart TD
  A["update classified: key = purl_from, purl_to, classifier, version"] --> B["trace id = first 16 bytes of SHA-256(key)"]
  B --> C["Langfuse generation exported under that trace id"]
  D["pull request decided: update.outcome final"] --> E["AssessWorkflow: PushScores activity (boopd-scan)"]
  E --> F["score id = SHA-256(trace id, score name)"]
  F --> G["POST /api/public/scores (idempotent upsert)"]
  C -.-> H[("Langfuse: generation + outcome score")]
  G --> H
```

A classification is a prediction: "this update is high risk". Weeks
later boopd knows what happened to the pull request: merged clean,
fixed up by a person, reverted, or abandoned (DESIGN-0011's outcomes).
A score attaches that result to the Langfuse trace of the prediction,
so Langfuse can show which answers were right; for example, every
`high` that merged clean. The golden set judges against labels written
by hand; scores judge against what happened in the estate. This is the
design's last phase (OQ7):

- **Deterministic IDs.** The recorder makes the trace ID the first 16
  bytes of SHA-256 over the classification's key. A classification is
  asked once per key, so the ID is unique; an unavailable call asked
  again later lands in the same trace as a second generation.
- **Scores pushed when an outcome is final.** With Langfuse on,
  `AssessWorkflow` schedules a `PushScores` activity for the
  classifications of each newly decided pull request's lead update:
  `outcome` (categorical) and `breaking_risk_correct` (boolean, the
  eval's rule), each with an ID derived from the trace ID and the score
  name, so a retry is an upsert.
- **Nothing stored.** No column records a Langfuse ID. The scores API
  needs the public key as well as the secret key.

### Failure isolation

- Every exporter uses a batch processor with a bounded queue (2,048
  spans) and an export timeout (10 s). When the queue is full spans are
  dropped, never blocked on. Export runs off the request path.
- An exporter that fails is logged at most once a minute per pipeline,
  and counted ([Metrics](#metrics)).
- A malformed endpoint or an unreadable Langfuse key is a configuration
  error that `boopd config validate` and the start-up check report, as
  for any other secret; a reachable-but-down endpoint is a runtime
  drop.
- `PushScores` failures are retried by Temporal and hold up nothing: the
  activity runs after `RecordAssessment` and nothing waits on it.
- A Renovate or scan Job whose exporter fails still runs; Renovate and
  boopd-scan both export asynchronously.
- The interceptor and the unit helper add headers and emit spans; they
  do not change commands, so histories replay with tracing on or off.
  The workflow replay tests run both ways.

### Log correlation

STRAT-0005 asks for `trace_id` and `span_id` in every log line emitted
inside a span. `observability.NewLogger` wraps its handler so a record
logged with a context that holds a recording span gets both fields.
Logging calls that pass a context (`InfoContext` and the Temporal SDK
logger, which passes the activity's) gain them; the rest are moved to
the context form where one is at hand, starting with the activities.
With tracing off no span records, so no field is added (OQ8).
<!--docz:detailed-design:end-->

<!--docz:api-changes:start-->
## API / Interface Changes

### boopd.hcl

```hcl
telemetry {
  tracing {
    enabled             = true
    endpoint            = "http://alloy-external.alloy.svc.cluster.local:4318"
    protocol            = "http/protobuf"
    sampler             = "parentbased_traceidratio"
    sampler_arg         = 0.1
    resource_attributes = { "deployment.environment" = "prod" }
    jobs                = true

    # Optional: OTEL_EXPORTER_OTLP_HEADERS for a gateway that wants a
    # token. Jobs do not trace while it is set.
    # headers_secret_ref { name = "boopd-otlp", key = "headers" }
  }
}

assessment {
  # ...classifiers as today...

  langfuse {
    enabled         = true
    url             = "https://langfuse.fartlab.dev"
    project_id      = "cm4example"
    public_key      = "pk-lf-example"
    capture_content = true
    environment     = "prod"

    secret_key_secret_ref {
      name = "boopd-langfuse"
      key  = "secret-key"
    }
  }
}
```

| Setting | Default | Meaning |
| - | - | - |
| `telemetry.tracing.enabled` | `false` | Turns pipeline 1 on |
| `telemetry.tracing.endpoint` | required when on | The OTLP endpoint |
| `telemetry.tracing.protocol` | `http/protobuf` | Or `grpc` |
| `telemetry.tracing.sampler`, `sampler_arg` | `parentbased_traceidratio`, `0.1` | Any sampler the specification names |
| `telemetry.tracing.resource_attributes` | `{}` | Added to every process's resource |
| `telemetry.tracing.jobs` | `true` | Renovate and scan Jobs trace when their activity is sampled |
| `telemetry.tracing.headers_secret_ref` | none | OTLP headers from a Secret |
| `assessment.langfuse.enabled` | `false` | Turns pipeline 2 on |
| `assessment.langfuse.url` | required when on | Langfuse's base URL; `https` unless the host is in the cluster (`<svc>.<ns>.svc`) |
| `assessment.langfuse.project_id` | required when on | Sent as `langfuse-project-id` |
| `assessment.langfuse.public_key` | required for scores | For the scores and datasets API |
| `assessment.langfuse.secret_key_secret_ref` | required when on | Mounted on the scan worker only |
| `assessment.langfuse.capture_content` | `true` | Records requests and responses |
| `assessment.langfuse.environment` | `""` | `langfuse.environment` |
| `assessment.langfuse.scores` | `true` | Pushes outcomes as scores once that phase ships |

Validation: `langfuse` needs `assessment.enabled` and at least one
classifier; its URL follows the classifier endpoint rules.

### Environment

Each variable overrides its setting above.

| Variable | Setting |
| - | - |
| `OTEL_SDK_DISABLED=true` | Forces tracing off |
| `OTEL_TRACES_EXPORTER` | `otlp` turns tracing on, `none` turns it off |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` | `endpoint` (the second wins) |
| `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` | `protocol` |
| `OTEL_EXPORTER_OTLP_HEADERS` | `headers_secret_ref` |
| `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` | `sampler`, `sampler_arg` |
| `OTEL_SERVICE_NAME` | The process's name |
| `OTEL_RESOURCE_ATTRIBUTES` | Merged over `resource_attributes`, the variable winning per key |
| `LANGFUSE_BASE_URL` | `langfuse.url` |
| `LANGFUSE_PUBLIC_KEY` | `langfuse.public_key` |
| `LANGFUSE_SECRET_KEY` | `langfuse.secret_key_secret_ref` |
| `BOOPD_LANGFUSE_ENABLED`, `BOOPD_LANGFUSE_PROJECT_ID`, `BOOPD_LANGFUSE_CAPTURE_CONTENT`, `BOOPD_LANGFUSE_ENVIRONMENT` | The rest of `langfuse` |

### Chart values

```yaml
boopd:
  telemetry:
    tracing:
      enabled: false
      endpoint: ""               # http://alloy-external.alloy.svc.cluster.local:4318
      protocol: http/protobuf
      sampler: parentbased_traceidratio
      samplerArg: "0.1"
      resourceAttributes: {}     # {deployment.environment: prod}
      jobs: true
      headersSecretRef: {}       # {name, key}
  assessment:
    langfuse:
      enabled: false
      url: ""
      projectId: ""
      publicKey: ""
      secretKeySecretRef: {}     # {name, key}, scan worker only
      captureContent: true
      environment: ""
```

The chart renders both into `boopd.hcl`, passes `telemetry.tracing` to
the UI as `OTEL_*` variables, and adds egress rules from the URLs (OQ11),
the way it does for classifier endpoints (a `<svc>.<ns>.svc` host by
namespace, an IP address by itself, any other host at public
addresses): the tracing endpoint on every role, the UI, and the Job
NetworkPolicies while `jobs` is on; Langfuse on the scan worker.

### Metrics

| Metric | Labels | Meaning |
| - | - | - |
| `boopd_trace_spans_exported_total` | `pipeline` (`tracing`, `langfuse`), `outcome` (`ok`, `failed`, `dropped`) | Spans each pipeline exported, failed to export, or dropped on a full queue |
| `boopd_langfuse_scores_total` | `outcome` (`ok`, `failed`) | Scores pushed |

An optional rule, `BoopdTraceExportFailing`, fires when a pipeline's
`failed` and `dropped` rate is above zero for 15 minutes, under
`prometheusRule.enabled`.
<!--docz:api-changes:end-->

<!--docz:data-model:start-->
## Data Model

None in the store. Langfuse trace and score IDs are computed from the
classification's key, and unit trace IDs from workflow state, so no
column records either and no migration is needed. Workflow state gains
a unit sequence number and start time, and signal payloads an optional
`traceparent`; both are additive and replay unchanged.
<!--docz:data-model:end-->

<!--docz:testing:start-->
## Testing Strategy

Following the repository's lean towards end-to-end runs, with unit
tests for what e2e cannot reach cheaply:

- **Off is free.** With no settings and no variables, the tracer
  provider is the no-op one, no exporter goroutine runs, and the
  Temporal client has no interceptor.
- **Precedence.** Table tests over `config.Load`: default, file,
  environment, and `OTEL_SDK_DISABLED`, for each setting in both
  tables; `boopd config validate` on the result.
- **One trace per unit.** Against the dev-server helper with an
  in-memory exporter: two runs of one `RepoWorkflow` are two traces;
  a request to ingest's handler is linked from the run it caused;
  a worker restart mid-run keeps the run's trace ID.
- **Replay.** The workflow replay histories replay with the interceptor
  and the unit helper on and off.
- **No content in pipeline 1, ever; only what the classifier saw in
  pipeline 2.** An in-memory exporter records a classify pass over the
  injection fixtures; no pipeline 1 attribute contains notes, a prompt,
  an answer, a key or a repository name. The Langfuse spans hold the
  input and output, never for a private package the classifier was not
  sent, and none with `capture_content = false`.
- **Langfuse's wire format.** A fake Langfuse (`httptest`, decoding
  OTLP protobuf) receives a classify trace: the path, the three
  headers, a root `generation`, the attributes in the table, the
  deterministic trace ID, and the link to pipeline 1 when both are on.
  The scores and dataset calls against the same fake.
- **Jobs.** The Job spec gets the `OTEL_*` variables and egress only
  when the run is sampled and `jobs` is on, and never with
  `headers_secret_ref` set; scan steps get `TRACEPARENT`.
- **Failure isolation.** With every endpoint refusing connections, a
  classify pass records every classification and the drop counters
  rise.
- **Chart.** helm-unittest: the rendered `telemetry` and `langfuse`
  blocks; `OTEL_*` allowed in `extraEnv`; the UI's variables; the
  Langfuse key mounted on the scan worker only; the egress rules.
- **UI.** A `bun test` case: a proxied `/api` call carries the BFF span's
  `traceparent`.
- **e2e.** The k3d chart e2e installs with tracing and Langfuse pointed
  at a stub OTLP receiver image (`test/stub-otlp`, never pushed) that
  records what it is sent; the test asserts a run's trace with its
  unit root, a stub Renovate Job's environment, and a classify trace
  with Langfuse's headers.
- **Live, by hand.** Against the homelab's Alloy and Langfuse: read the
  traces back in Tempo and in Langfuse, not just the absence of errors
  (STRAT-0005's lesson), and run `just golden-langfuse` once.
<!--docz:testing:end-->

<!--docz:rollout:start-->
## Migration / Rollout Plan

Nothing changes until a setting turns a pipeline on.

1. **Tracing**, with Jobs, to the homelab's Alloy gateway at 100%
   (`samplerArg: "1.0"`). Check the traces in Tempo, the run-to-Renovate
   join, and that CPU and memory stay where they were. Lower the ratio
   if the volume is a problem.
2. **Langfuse, with content**, beside Jev in shadow (homelab issue
   #561). Check every classifier call appears, with tokens and cost
   matching the spend in `classifier_budget`.
3. **The golden dataset**: `just golden-langfuse` for each classifier,
   to have a baseline run per version.
4. **Scores**, once outcomes are being decided for Jev's
   classifications.

Each step turns off by reverting its setting; no data in boopd depends
on either pipeline.
<!--docz:rollout:end-->

<!--docz:open-questions:start-->
## Open Questions

Each question's **a** was the first recommendation. Each question
says what was chosen.

**OQ1. How is pipeline 1 (tracing) configured?**

- **a.** The standard `OTEL_*` environment variables, set by the chart.
- **b.** A `telemetry { tracing { ... } }` block in `boopd.hcl`.
- **c.** Both, the file overriding the environment.
- other: Both, in the normal order: environment over `boopd.hcl` over
  defaults.

Decision: other, as written (2026-12-15).

**OQ2. How is pipeline 2 (Langfuse) configured?**

- **a.** `assessment { langfuse { ... } }` in `boopd.hcl`, rendered by
  the chart.
- **b.** Environment variables on the scan worker.
- **c.** A top-level `telemetry { langfuse { ... } }` block.
- other: As OQ1: `assessment.langfuse` in `boopd.hcl`, with the
  environment (`LANGFUSE_*`, `BOOPD_LANGFUSE_*`) over it.

Decision: other, as written (2026-12-15).

**OQ3. What goes to Langfuse, and through which provider?**

- **a.** Classifier calls only, through a second tracer provider with
  its own exporter and an always-on sampler.
- **b.** The shared provider, with a filtering processor.
- **c.** Everything pipeline 1 exports.
- other:

Decision: a (2026-12-15).

**OQ4. Is content captured by default?**

- **a.** No; an opt-in.
- **b.** Yes, on by default when Langfuse is on, so calls can be judged
  and evaluated.
- **c.** Never.
- other:

Decision: b (2026-12-15). Still bounded by what the classifier was
sent, and amends DESIGN-0011 OQ8 for Langfuse.

**OQ5. Which processes trace?**

- **a.** The Go roles.
- **b.** The two workers only.
- **c.** The Go roles and the UI's BFF.
- other:

Decision: c (2026-12-15).

**OQ6. Do Renovate and scan Jobs trace?**

- **a.** No.
- **b.** Renovate Jobs, joined by `boop.run_id`.
- **c.** (b), plus the scan Job steps with `TRACEPARENT`.
- other: (c), as a setting on by default when tracing is on.

Decision: other, as written (2026-12-15). Renovate's trace is joined
to the run, not nested, until Renovate reads `TRACEPARENT`.

**OQ7. Are pull request outcomes pushed to Langfuse as scores?**

A score is a label on a Langfuse trace. Here it would record, on each
classification, what later happened to the pull request it was about
(merged clean, fixed up, reverted, abandoned), so Langfuse can show
which answers were right in the estate, beside the golden set's answers
against hand-written labels.

- **a.** Yes, as the last phase. The trace IDs are deterministic from
  the start, so it needs no stored state; a `PushScores` activity
  sends them when an outcome is final.
- **b.** No. Langfuse holds the calls and the golden runs; the outcome
  eval stays in boopd (`GET /assessments/eval`).
- **c.** Yes, in the first phase with everything else.
- other:

Decision: a (2026-12-15).

**OQ8. Do log lines carry `trace_id` and `span_id`?**

- **a.** Yes, through a wrapping `slog` handler.
- **b.** Not in this design.
- other:

Decision: a (2026-12-15).

**OQ9. Pipeline 1's default sampler?**

- **a.** `parentbased_always_on` (100%).
- **b.** `parentbased_traceidratio` at 10%.
- other:

Decision: b (2026-12-15); the homelab starts at 100% to test.
Langfuse is always 100%, whatever this says.

**OQ10. Are store queries traced?**

- **a.** Not in this design.
- **b.** Yes, with `otelpgx`.
- other:

Decision: a (2026-12-15).

**OQ11. Who writes the egress for the endpoints?**

- **a.** The chart, from the URLs.
- **b.** The operator, through extra rules.
- other:

Decision: a (2026-12-15).

**OQ12. Does the golden set become a Langfuse dataset?**

- **a.** No.
- **b.** Yes, through a `just` recipe that runs it as a Langfuse
  experiment per classifier version.
- other:

Decision: b (2026-12-15).

**OQ13. How are long-lived workflows traced?** (New: `RepoWorkflow`,
`AssessWorkflow` and the other entity workflows outlive their units of
work, and the interceptor alone gives one trace per execution.)

- **a.** One trace per unit of work (a run, a scan, a pass), with
  deterministic IDs from workflow state and span links to the requests
  that asked for it; spiked first, with b as the fallback.
- **b.** The interceptor's default: one trace per execution, bounded
  by continue-as-new; units found by attributes.
- **c.** No workflow spans: each activity is its own root, joined by
  workflow ID.
- other:

Decision: a (2026-12-15), confirmed by the IMPL-0009 spike.

**OQ14. Do Jobs trace when the gateway needs authentication headers?**
(New: a Job pod holds only its repository token, ADR-0009.)

- **a.** No: with `headers_secret_ref` set, Jobs do not trace, and the
  pod keeps one credential.
- **b.** Yes: the headers go in the Job's owned Secret beside the
  token.
- other:

Decision: a (2026-12-15).
<!--docz:open-questions:end-->

<!--docz:references:start-->
## References

- [DESIGN-0011: Update assessment: computed signals and a classifier
  model](0011-update-assessment-computed-signals-and-a-classifier-model.md)
  (§ A System One classifier, § Budget, OQ4, OQ8)
- [ADR-0009: Run each Renovate run as a Kubernetes
  Job](../adr/0009-run-each-renovate-run-as-a-kubernetes-job.md)
- [`internal/observability`](../../internal/observability),
  [`internal/temporal`](../../internal/temporal) (`Dial`),
  [`internal/workflows`](../../internal/workflows),
  [`internal/classify`](../../internal/classify),
  [`internal/assess/assessrun`](../../internal/assess/assessrun)
- [homelab](https://github.com/donaldgifford/homelab) STRAT-0005
  (Tracing) and ADR-0010 (Use Langfuse for LLM observability);
  [homelab issue #561](https://github.com/donaldgifford/homelab/issues/561)
  (Jev in shadow)
- [Langfuse: OpenTelemetry](https://langfuse.com/integrations/native/opentelemetry)
- [Temporal Go SDK: OpenTelemetry interceptor](https://pkg.go.dev/go.temporal.io/sdk/contrib/opentelemetry)
- [Renovate: OpenTelemetry](https://docs.renovatebot.com/opentelemetry/)
  and [`lib/instrumentation`](https://github.com/renovatebot/renovate/tree/main/lib/instrumentation)
- [OpenTelemetry: SDK environment variables](https://opentelemetry.io/docs/specs/otel/configuration/sdk-environment-variables/)
<!--docz:references:end-->
