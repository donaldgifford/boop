# Tracing and Langfuse

boopd has two telemetry pipelines, both off by default and independent
of each other ([DESIGN-0014](design/0014-opentelemetry-tracing-and-langfuse-for-the-classifier.md)):

| Pipeline | What it is for | Where it goes | Sampled | Content |
| - | - | - | - | - |
| 1, tracing (`telemetry.tracing`) | Following a run, a delivery, a scan or a pass across the roles, Temporal and the Jobs | Any OTLP endpoint (the homelab's Alloy gateway, then Tempo) | By the configured sampler, 10% by default | Never: metadata only |
| 2, Langfuse (`assessment.langfuse`) | Judging the classifier: each call, its cost, its answer and, later, what happened to the pull request | A Langfuse project | Always: every classifier call | The request and the response, unless `capture_content = false` |

Nothing changes until a setting turns a pipeline on. The two can be
turned on in either order; with both on, each Langfuse trace links to
its pipeline 1 span.

## Enabling tracing

In the chart's values:

```yaml
boopd:
  telemetry:
    tracing:
      enabled: true
      endpoint: http://alloy-external.alloy.svc.cluster.local:4318
      protocol: http/protobuf      # or grpc
      sampler: parentbased_traceidratio
      samplerArg: "1.0"            # 100% while starting out; 0.1 is the default
      resourceAttributes:
        deployment.environment: prod
      jobs: true
```

The chart renders this into the `telemetry` block of `boopd.hcl`, which
every role reads (`boopd worker`, `ingest`, `api`, `boopd-scan worker`,
`import-api`), passes it to the UI's BFF as `OTEL_*` variables, and
adds egress rules to the endpoint for each role, the UI and, while Job
tracing is on, the Renovate and scan Job classes. With
`prometheusRule.enabled` it adds the
[`BoopdTraceExportFailing`](#metrics-and-the-alert) alert.

For a gateway that wants a token, `headersSecretRef: {name, key}`
names a Secret holding `key=value` headers
(`OTEL_EXPORTER_OTLP_HEADERS`' format). Every role mounts it; Jobs do
not trace while it is set ([Job tracing](#job-tracing)).

## Enabling Langfuse

Langfuse needs `security.enabled` and `boopd.assessment.enabled` with
at least one classifier: it records the calls boopd-scan's
`AssessWorkflow` makes.

```yaml
boopd:
  assessment:
    langfuse:
      enabled: true
      url: https://langfuse.example.com
      projectId: cm4example
      publicKey: pk-lf-example
      secretKeySecretRef:
        name: boopd-langfuse
        key: secret-key
      captureContent: true
      environment: prod
```

Create the Secret in the release namespace first; only the scan worker
mounts it, and only the scan worker's NetworkPolicy reaches Langfuse.
The URL must be `https` unless the host is a Service in the cluster
(`<svc>.<ns>.svc`). Traces go to `<url>/api/public/otel/v1/traces`
with basic auth from the two keys and the `langfuse-project-id`
header; scores go to `<url>/api/public/scores`.

Outcome scores (`scores` in `boopd.hcl`) are on by default with
Langfuse; the chart does not set the key, so they follow the default.
They need the public key.

## Settings and overrides

Every setting lives in `boopd.hcl`; an environment variable, when set,
wins over the file. The full reference is in
[docs/config.md](config.md) (`telemetry` and `assessment.langfuse`).

### Tracing

| Setting | Default | Variable |
| - | - | - |
| `enabled` | `false` | `OTEL_TRACES_EXPORTER` (`otlp` on, `none` off); `OTEL_SDK_DISABLED=true` forces it off |
| `endpoint` | required when on | `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` (the second wins) |
| `protocol` | `http/protobuf` | `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` |
| `sampler`, `sampler_arg` | `parentbased_traceidratio`, `0.1` | `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG` |
| `resource_attributes` | `{}` | `OTEL_RESOURCE_ATTRIBUTES`, merged per key, the variable winning |
| `jobs` | `true` | none |
| `headers_secret_ref` | none | `OTEL_EXPORTER_OTLP_HEADERS` |

`service.name` is the process: `boopd`, `boopd-ingest`, `boopd-api`,
`boopd-scan`, `boopd-scan-import-api` and `boopd-ui`
(`OTEL_SERVICE_NAME` overrides it). `service.version` is the build's.

The chart's `extraEnv` may set `OTEL_*` variables on any role; on the
UI, `ui.extraEnv` replaces the chart's variable of the same name.

### Langfuse

| Setting | Default | Variable |
| - | - | - |
| `enabled` | `false` | `BOOPD_LANGFUSE_ENABLED` |
| `url` | required when on | `LANGFUSE_BASE_URL` |
| `project_id` | required when on | `BOOPD_LANGFUSE_PROJECT_ID` |
| `public_key` | required for scores | `LANGFUSE_PUBLIC_KEY` |
| `secret_key_secret_ref` | required when on | `LANGFUSE_SECRET_KEY` |
| `capture_content` | `true` | `BOOPD_LANGFUSE_CAPTURE_CONTENT` |
| `environment` | `""` | `BOOPD_LANGFUSE_ENVIRONMENT` |
| `scores` | `true` | none |

A malformed endpoint or an unreadable Langfuse key is a configuration
error, reported by `boopd config validate` and at start-up.

## What is recorded

### Pipeline 1

| Where | Spans |
| - | - |
| Temporal client and workers | Workflow starts and signals, the unit roots, `StartActivity`, `RunActivity`, child workflows |
| ingest, the API and import-api | One server span per request, named by route; health and metrics are not traced |
| GitHub, the classifier endpoints, the registry client | One client span per request |
| The object store (S3) | One span per call, named by operation |
| The Kubernetes client | `kube <verb> <resource>` for Job, Secret and Pod calls |
| `ClassifyUpdate` | A `classify` span per classifier call: classifier, endpoint, model, version, status, tokens, cost, `boop.update.key` |
| `RunRenovate` | `boop.run_id`, and an event per proposed update with its `boop.update.key` |
| The UI's BFF | A server span per request and a client span for each `/api` call, whose `traceparent` the API continues |

Each unit of work is its own trace, not each workflow execution:

| Workflow | One trace per |
| - | - |
| `RepoWorkflow` | Run, from `AcquireBudget` to its result |
| `ScanWorkflow` | Scan |
| `AssessWorkflow` | Pass |
| `EffectWorkflow`, `ImportPushWorkflow` | Effect, pushed document |
| `InstallationWorkflow`, `CapacityWorkflow` | None: each activity is its own root |
| The rest (`DiscoveryWorkflow`, `ImportWorkflow`, `MatchWorkflow`, ...) | Execution |

A unit's trace ID is computed from the workflow's state, so a worker
restart or a replay keeps it. A webhook delivery or an API recheck that
asked for a run or pass is a span link on the unit's root, since one
run often serves several deliveries.

Log lines written inside a recording span carry `trace_id` and
`span_id`.

**Never recorded** in pipeline 1: a credential, a token, a header, a
release note, a prompt, a model answer, a session cookie, a request
body or a file from a repository. Workflow IDs, repository names, pull
request numbers and package URLs are recorded, as in boopd's logs.

### Pipeline 2

One Langfuse trace per classifier call, shown or shadow, classified,
failed (off schema) or unavailable (no endpoint answered), rooted at a
`generation`:

- **Name and grouping:** trace `classify`; the session is the package's
  purl without its version, so a package's classifications group
  together; tags are the classifier, its provider, `shown` or `shadow`
  and its version.
- **Model, usage and cost:** the endpoint's model, input and output
  tokens, and the cost the spend cap counts.
- **Level:** `DEFAULT` classified, `ERROR` failed, `WARNING`
  unavailable, with the reason.
- **Metadata:** classifier, endpoint, version, `purl_from`, `purl_to`,
  update type, public or private, status, the decision
  (`breaking_risk`, `confidence`, `notes_quality`), `input_sha256`,
  skipped endpoints, and `boopd_trace_id` (pipeline 1's, when on).
- **Input and output**, with `capture_content`: the request the
  classifier was sent (the prompt, or the System One state and
  questions) and its raw response, with the classification decided
  from it.

A trace names no repository, owner, branch or pull request: a
classification is fleet-wide, keyed on the update alone. Content
capture never sends more than the classifier saw: a private package
reaches Langfuse only through a call that was made (a local endpoint,
or a classifier with `allow_private = true`); a skipped one has no call
and no trace. A call that made no request (no endpoint to send to) is
not recorded. With `capture_content = false` only the metadata goes.

Content capture amends DESIGN-0011 OQ8 for this destination: the store
still keeps only the hash.

## Job tracing

With `jobs` on (the default), a Renovate or scan Job traces when all of
these hold:

1. tracing is on;
2. the activity that creates the Job (`RunRenovate`, or the scan,
   match and image activities) is sampled, so a Job never traces when
   its run does not;
3. `headers_secret_ref` is not set: a Job pod holds one
   repository-scoped token and nothing else (ADR-0009), and a header
   credential would be a second one.

The egress rule to the endpoint goes on the Renovate Job classes and
the scan Job classes except the vulnerability database's. A sandboxed
Renovate Job gets none, since the sandbox's NetworkPolicy must be all
it gets, so its spans do not reach the endpoint.

A traced Renovate Job gets `OTEL_EXPORTER_OTLP_ENDPOINT`,
`OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_TRACES_SAMPLER=always_on`,
`OTEL_SERVICE_NAME=renovate` and `OTEL_RESOURCE_ATTRIBUTES` with
`boop.run_id`, `boop.repo_id` and `boop.workflow_id`. Renovate starts a
trace of its own (it reads no `TRACEPARENT`), many spans per run, one
per HTTP call and per manager. A scan Job's steps run boopd-scan and
also get `TRACEPARENT`, so `boopd-scan <step>` (`fetch`, `exec`,
`upload`, the match and image steps) nests under the activity's span.
The vulnerability database Job does not trace.

A Job whose exporter fails still runs.

## From a run to its Renovate trace and its classification

A run, its Renovate trace and the classification of the update it
proposed are separate traces, joined by attributes. In Tempo (TraceQL):

- **A run's Renovate trace:** take `boop.run_id` from the run's
  `RunRenovate` span (the store's run ID, `<Temporal run ID>:<attempt>`),
  then

  ```text
  { resource.service.name = "renovate" && resource.boop.run_id = "<run id>" }
  ```

- **Every run that proposed an update, and its classification:** the
  key is the two purls joined by ` -> `:

  ```text
  { span.boop.update.key = "pkg:npm/react@17.0.2 -> pkg:npm/react@18.3.1" }
  ```

  `RunRenovate` spans carry it on an event; the `classify` span in an
  `AssessWorkflow` pass carries it as an attribute.

- **Why a pass ran:** its root's span links lead to the `pull_request`
  webhooks (ingest) and rechecks (API) that asked for it.

- **From Langfuse back to Tempo:** a generation's `boopd_trace_id`
  metadata is the pass's trace ID, and the generation links to the
  `classify` span.

## Outcome scores

A classification predicts; weeks later boopd knows what happened to
the pull request (DESIGN-0011's outcomes). With Langfuse and `scores`
on, each `AssessWorkflow` page that makes an outcome final schedules a
`PushScores` activity (boopd-scan, low priority, three attempts). For
each newly decided pull request it scores every classification of the
lead update, shown and shadow:

- `outcome` (categorical): `clean`, `fixed-up`, `reverted`, `abandoned`,
  on every trace, failed calls included;
- `breaking_risk_correct` (boolean), for a classified call with a known
  risk: a high or medium risk is right when the outcome is not clean, a
  low one when it is.

Trace and score IDs are computed from the classification's key, so
nothing is stored and a retry or a second push updates the same score.
A failed push is retried by Temporal, then logged at the end of the
pass; it holds up nothing. An outcome is pushed once, when it first
becomes final or changes.

## The golden set in Langfuse

`just golden-langfuse` runs `TestGolden_Endpoint` against a real
classifier and records it as a run of the `boopd-golden` dataset, so
each classifier version can be compared with the last:

- the dataset is upserted, an item per case (`<package>@<from>..<to>`),
  the label as the expected output;
- the run is named for the provider, the classifier's version and the
  commit (`systemone-v1-76b58fc`);
- each case's call is a trace linked to its item, scored
  `on_schema`, `breaking_risk_match` and `notes_quality_match`.

The test's pass and fail thresholds are unchanged; Langfuse adds the
side-by-side view. Every setting comes from the environment:

| Variable | Meaning |
| - | - |
| `BOOPD_GOLDEN_URL` | The classifier endpoint |
| `BOOPD_GOLDEN_PROVIDER`, `BOOPD_GOLDEN_MODEL` | Its provider and model |
| `BOOPD_GOLDEN_KEY_FILE` | A file holding its API key |
| `BOOPD_GOLDEN_COMMIT` | The run's commit; the checkout's short hash by default |
| `LANGFUSE_BASE_URL`, `LANGFUSE_PUBLIC_KEY`, `LANGFUSE_SECRET_KEY`, `BOOPD_LANGFUSE_PROJECT_ID` | The Langfuse project |

With the keys in 1Password, keep them out of the shell with an env file
of `op://` references (`golden.env`, never committed):

```sh
op run --env-file=golden.env -- just golden-langfuse
```

Without `LANGFUSE_BASE_URL`, `TestGolden_Endpoint` runs as before and
records nothing.

## Metrics and the alert

| Metric | Labels | Meaning |
| - | - | - |
| `boopd_trace_spans_exported_total` | `pipeline` (`tracing`, `langfuse`), `outcome` (`ok`, `failed`, `dropped`) | Spans each pipeline exported, failed to export, or dropped on a full queue |
| `boopd_langfuse_scores_total` | `outcome` (`ok`, `failed`) | Outcome scores pushed |

Exporters run off the request path behind a bounded queue (2,048
spans) with a ten-second export timeout. A full queue drops spans and
never blocks; a failing exporter is logged at most once a minute per
pipeline. A Langfuse or tracing fault never fails a run, a scan or a
classification.

`BoopdTraceExportFailing` (with `prometheusRule.enabled` and either
pipeline on) fires when a pipeline's `failed` or `dropped` rate has been
above zero for 15 minutes:

```text
sum by (pipeline) (rate(boopd_trace_spans_exported_total{outcome=~"failed|dropped"}[15m])) > 0
```

Check the endpoint's reachability from the role (the NetworkPolicy, the
Service), the headers or Langfuse keys, and the role's logs for the
exporter's error.

## Rolling back

Each pipeline turns off on its own, with no data to migrate: no store
column holds a trace or score ID.

- **Tracing:** `boopd.telemetry.tracing.enabled: false` and upgrade, or
  `OTEL_SDK_DISABLED=true` in a role's `extraEnv` for that role alone.
  The roles fall back to the no-op provider; Temporal histories replay
  with tracing on or off.
- **Job tracing only:** `jobs: false`.
- **Content only:** `captureContent: false` keeps the Langfuse metadata
  without requests and responses. What Langfuse already holds stays
  under its own retention; delete it there.
- **Langfuse:** `boopd.assessment.langfuse.enabled: false` and upgrade.
  Classification is unaffected; `PushScores` is no longer registered or
  scheduled.
