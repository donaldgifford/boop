# boopd.hcl reference

<!--toc:start-->
- [How the file is used](#how-the-file-is-used)
- [Syntax](#syntax)
- [Layout](#layout)
- [Top level](#top-level)
- [renovate](#renovate)
  - [global](#global)
  - [redis\_secret\_ref](#redis_secret_ref)
  - [redis\_url and redis\_password\_secret\_ref](#redis_url-and-redis_password_secret_ref)
  - [What a run's RENOVATE\_CONFIG holds](#what-a-runs-renovate_config-holds)
- [runs](#runs)
- [profile](#profile)
  - [pod](#pod)
  - [Inheritance](#inheritance)
- [Choosing a profile](#choosing-a-profile)
  - [profile\_rule](#profile_rule)
- [app](#app)
  - [private\_key\_secret\_ref](#private_key_secret_ref)
  - [discovery](#discovery)
  - [budget](#budget)
  - [webhook](#webhook)
- [ingest](#ingest)
- [Secrets](#secrets)
- [Chart values](#chart-values)
- [Validation](#validation)
<!--toc:end-->

`boopd.hcl` is the worker's only configuration (ADR-0004): which Renovate
image runs, where its Jobs go, the ecosystem profiles and how a repository
is matched to one, the GitHub Apps whose installations are discovered, and
webhook ingest. `boopd ingest` reads the same file for the `ingest` block
and each App's `webhook` block.
Limits are never configured. The installation budget is read from
`/rate_limit` (ADR-0008).

[examples/boopd.hcl](../examples/boopd.hcl) is a complete file. This page
describes every setting in it. `TestReferenceCoversSchema` in
`internal/config` fails if a setting is missing here.

## How the file is used

- The chart renders it from `.Values.boopd` into the `<release>-config`
  ConfigMap and mounts it at `/etc/boopd/boopd.hcl`. The worker starts with
  `boopd worker --config /etc/boopd/boopd.hcl`. See [Chart values](#chart-values)
  for how the keys map.
- `boopd config validate <file>` loads and validates a file without
  reading secrets or contacting anything, and exits 1 on any error. CI runs
  it on the chart's rendered files (`just helm-config-validate`).
- The file is read once, at worker start. A change takes a restart, which
  the chart does by rolling the Deployment when the ConfigMap changes.

## Syntax

- HCL native syntax. Unknown attributes and blocks are errors, not ignored.
- Every error is reported at once, each with file, line and column.
- Durations are strings in Go form: `"90s"`, `"10m"`, `"6h"`, `"24h"`. A
  set duration must be positive; omit the attribute to get its default.
  `ingest.settle` and `ingest.min_interval` may be `"0s"`.
- `env("NAME")` returns an environment variable of the worker, or `""`.
  Secrets do not go through it; see [Secrets](#secrets).
- Optional attributes may be omitted; the defaults below apply.

## Layout

```hcl
secrets_dir = "/etc/boopd/secrets"

renovate {
  image = "ghcr.io/renovatebot/renovate:44-full@sha256:…"
  # config_paths, shared_preset, log_level, dry_run, git_author
  global { … }
  redis_secret_ref { … } # or redis_url with redis_password_secret_ref { … }
}

runs {
  namespace = "boopd"
  # pending_timeout, max_concurrent, host_users
}

profile "baseline" { … } # one or more
profile "python" { inherit = "baseline" … }

order           = ["baseline", "python"]
default_profile = "baseline"
unknown_profile = "python"
profile_rule { … } # zero or more

sandbox { … } # optional: the sandboxed tier (DESIGN-0005)

ingest { … } # optional: webhook ingest timings

store { … } # optional: the Postgres product store (DESIGN-0004)

api { … } # optional: the API role's authentication and authorisation

security { … } # optional: findings and SBOMs (ADR-0010); off by default

scans { … } # optional: boopd-scan's scan Jobs (DESIGN-0007); needs security

runner "syft" { … } # zero or more: the scanners; need security

source "osv" { … } # zero or more: where imported findings and SBOMs come from; need security

app "boop-bot" { … } # one or more; webhook { … } inside enables ingest for it
```

## Top level

| Setting | Type | Default | Description |
| - | - | - | - |
| `secrets_dir` | string | `/etc/boopd/secrets` | Where the Secrets named by `*_secret_ref` blocks are mounted, as `<secrets_dir>/<name>/<key>`. |
| `renovate` | block | required | What every run shares. |
| `runs` | block | required | Where and how Jobs run. |
| `profile` | block, labelled | at least one | An ecosystem profile. |
| `order` | list of strings | required | Every profile, from least to most strict. |
| `default_profile` | string | required | The profile for a repository whose config extends presets no rule matches. |
| `unknown_profile` | string | required | The profile for a repository whose config has no `extends`. |
| `profile_rule` | block | none | Maps presets and managers to a profile. |
| `sandbox` | block | none | The sandboxed tier: where runs of repository code execute (DESIGN-0005). |
| `ingest` | block | defaults | Webhook ingest's path and the timings webhook events run by. |
| `store` | block | disabled | The Postgres product store and the DSN each role reads (DESIGN-0004). |
| `api` | block | defaults | The API role's authentication and authorisation (DESIGN-0004). |
| `security` | block | off | Findings, SBOMs and the features built on them (ADR-0010, DESIGN-0006). |
| `scans` | block | none | Where scan Jobs run and which repositories are scanned (DESIGN-0007). |
| `runner` | block, labelled | none | A scanner: `syft`, `trivy` or `grype`. |
| `source` | block, labelled | none | An import source: findings and SBOMs from outside boopd (DESIGN-0008). |
| `app` | block, labelled | at least one | A GitHub App whose installations are discovered. |
| `security_policy` | block, labelled | none | A security policy: which updates become pull requests (DESIGN-0010). |
| `policy_rule` | block | none | Selects a `security_policy` by owner and repository. |
| `default_security_policy` | string | none | The policy for a repository no `policy_rule` matches. |
| `assessment` | block | off | Update assessment: each proposed update's signals and outcome (DESIGN-0011). |
| `telemetry` | block | off | OpenTelemetry tracing from every process (DESIGN-0014). |

## renovate

| Setting | Type | Default | Description |
| - | - | - | - |
| `image` | string | required | The Renovate image every Job runs, pinned by digest (`name:tag@sha256:<64 hex>`). Renovate keeps the tag and digest current. |
| `config_paths` | list of strings | Renovate's GitHub names | The files a repository is onboarded by, in precedence order (ADR-0005, DESIGN-0001 OQ3). The default is `renovate.json`, `renovate.jsonc`, `renovate.json5`, `.github/renovate.json`, `.github/renovate.jsonc`, `.github/renovate.json5`, `.renovaterc`, `.renovaterc.json`, `.renovaterc.jsonc`, `.renovaterc.json5`: the order Renovate reads them in, so the first one present is the file Renovate uses and the one discovery parses for `extends`. At most 16 distinct, clean paths relative to the repository root. An empty list means the default. Each path is one GraphQL lookup per repository during discovery, so a shorter list means fewer probe queries: `["renovate.json5"]`, the file repo-guardian writes, probes 100 repositories per query instead of 10. |
| `shared_preset` | string | none | Prepended to `extends` of every run. Its repository is added to each run token's scope (DESIGN-0001 OQ2), so it must be in every installation. A GitHub-hosted preset must name a `.json` file: Renovate only fetches `.json` from GitHub, and `.json5` is rejected here rather than failing at run time. |
| `log_level` | string | `info` | Renovate's `LOG_LEVEL` in the Job: `trace`, `debug`, `info`, `warn`, `error` or `fatal`. The worker's own level is the chart's `config.logLevel`. |
| `dry_run` | string | none | Renovate's `dryRun` for every run: `extract`, `lookup` or `full`. Overrides any `dryRun` in `global`. Unset, runs push branches and open PRs. |
| `git_author` | string | none | `RENOVATE_GIT_AUTHOR`, e.g. `boop-bot <boop-bot[bot]@users.noreply.github.com>`. |
| `global` | block | none | Renovate options for every run. |
| `redis_secret_ref` | block | none | The Secret holding Renovate's Redis URL. |
| `redis_url` | string | none | A Redis URL without a password (`redis://` or `rediss://`), the alternative to `redis_secret_ref`. |
| `redis_password_secret_ref` | block | none | The Secret holding `redis_url`'s password. |

### global

Any Renovate repository or global option, one attribute per option, with
nested config written as HCL objects and tuples:

```hcl
global {
  prHourlyLimit = 2
  automerge     = false # an explicit false is kept
  labels        = ["dependencies"]
  packageRules  = [{ matchManagers = ["gomod"], groupName = "go" }]
}
```

Values become JSON. `null` is an error. These options are rejected, because
boopd owns them through the Job's environment or they are Renovate's script
and environment controls (DESIGN-0001 § Process builder):

`exposeAllEnv`, `allowScripts`, `allowedCommands`,
`allowedUnsafeExecutions`, `logLevel`, `platform`, `endpoint`, `token`,
`autodiscover`, `repositories`, `requireConfig`, `onboarding`, `baseDir`,
`cacheDir`, `binarySource`, `redisUrl`, `reportType`, `reportPath`,
`exitCodeForErrors`, `gitAuthor`.

`allowedUnsafeExecutions` stays at Renovate's empty default, so the
Gradle wrapper, `go generate`, Bazel module deps, mise and pixi never
run repository code in a Job.

`customEnvVariables`, if set, must be a map of strings.

The example and chart `python` profiles set no `PIP_ONLY_BINARY` or
`UV_NO_BUILD` (removed 2026-10-26, IMPL-0006 OQ12). In the homelab
they did not stop pip-compile building a `git+` requirement, so its
`setup.py` still ran, and pip-compile wrote `--only-binary :all:` into
the generated `requirements.txt`. DESIGN-0005's sandbox is what
contains repository code.

### redis_secret_ref

| Setting | Type | Default | Description |
| - | - | - | - |
| `name` | string | required | The Secret's name (a DNS subdomain). |
| `key` | string | required | The key holding the URL. Surrounding whitespace is trimmed. |

The URL reaches the Job as `RENOVATE_REDIS_URL`, Renovate's datasource
lookup cache. Without it every run starts with a cold cache.

### redis_url and redis_password_secret_ref

For a Secret that holds only the password, as the chart's
`redis.auth.existingSecret` does:

```hcl
redis_url = "redis://renovate@boopd-redis.boopd.svc:6379"

redis_password_secret_ref {
  name = "boopd-redis-password"
  key  = "password"
}
```

The worker reads the password at start and sets it in the URL, escaped,
so any password works. A user in `redis_url` is kept. `redis_url` must not
carry a password itself, cannot be combined with `redis_secret_ref`, and
can be set alone for a Redis without auth. The password ref has the same
`name` and `key` rules as `redis_secret_ref`.

### What a run's RENOVATE_CONFIG holds

Merged in this order, later entries winning:

1. `renovate.global`.
2. The run's profile `renovate` block, after inheritance.
3. `renovate.dry_run`, if set.
4. `renovate.shared_preset`, prepended to `extends`.
5. With `security.annotate` on, the package rules generated from the
   repository's update effects, appended to `packageRules` (see
   [security](#security)). Never in `force`.

The repository's own config file then applies on top, as Renovate always
does, so its own package rules still apply beside the generated ones.
With annotations off, or no effect to annotate, the config is exactly
what the first four make.

## runs

| Setting | Type | Default | Description |
| - | - | - | - |
| `namespace` | string | required | Where Jobs and their token Secrets are created (a DNS label). The worker's Role must cover it; the chart's does for the namespace it renders. |
| `pending_timeout` | duration | `10m` | How long a run's pod may take to reach `Running`. Past it the Job is deleted and the attempt counts as pending (`boopd_run_pending_timeouts_total`); the repository tries again later. |
| `max_concurrent` | number | `0` (no cap) | The cluster-wide cap on concurrent runs across installations (DESIGN-0001 OQ12). A run takes a lease from the `CapacityWorkflow` after its installation's budget lease and before a token is minted or a Job created. When the cap is full it gives the installation lease back and waits, 1m doubling to 30m. The chart also renders a ResourceQuota on `pods` from it as a backstop. A pod past the quota is refused, and its Job waits `pending_timeout`. |
| `host_users` | bool | `true` | `false` runs ordinary Jobs in a user namespace (`hostUsers: false`, IMPL-0006 OQ8): root in the pod is an unprivileged user on the node. runc only, and the nodes need a kernel and runtime that support it (Kubernetes 1.33+). Sandboxed runs never get one: Kata rejects it, and the VM already separates them. |

## profile

```hcl
profile "python" {
  inherit = "baseline"
  pod { … }
  renovate { … }
}
```

The label is the profile's name, unique across the file. Every profile
must appear in `order`.

| Setting | Type | Default | Description |
| - | - | - | - |
| `inherit` | string | none | A profile whose `pod` and `renovate` this one starts from. |
| `sandboxed` | bool | `false` | Runs this profile's repositories in the [sandbox](#sandbox). Its `pod` may not set `runtime_class_name`, `node_selector` or `toleration`: the sandbox owns placement. |
| `unsafe_executions` | list of strings | none | Renovate's `allowedUnsafeExecutions` for this profile's runs: `bazelModDeps`, `goGenerate`, `gradleWrapper`, `mise`, `pixi`. Only on a sandboxed profile; the option stays forbidden in every `renovate` block. |
| `egress_allow` | list of strings | none | Host names this profile's sandboxed runs may reach, in addition to `sandbox.egress_allow`. |
| `pod` | block | none | Overrides for the run's pod. |
| `renovate` | block | none | Renovate options for runs on this profile, with the same rules as [`global`](#global). |

### pod

| Setting | Type | Default | Description |
| - | - | - | - |
| `runtime_class_name` | string | none | The pod's RuntimeClass. Not on a sandboxed profile, whose runtime class is `sandbox.runtime_class`. |
| `labels` | map of strings | none | Pod labels, e.g. `boopd.dev/egress` to select one of the chart's NetworkPolicies. |
| `annotations` | map of strings | none | Pod annotations. |
| `node_selector` | map of strings | none | The pod's node selector. |
| `termination_grace_period_seconds` | number | Kubernetes' | Grace period on cancellation; not negative. |
| `work_size_limit` | quantity | none | Size limit of the run's work `emptyDir`, which holds Renovate's base and cache directories. |
| `resources` | block | none | `requests` and `limits`, each a map of quantities: `{ cpu = "1", memory = "2Gi" }`. |
| `toleration` | block, repeated | none | One toleration each: `key`, `operator`, `value`, `effect`, `toleration_seconds`, as in the pod spec. |

### Inheritance

A child's settings lay over its parent's, which may itself inherit:

- `labels`, `annotations`, `node_selector` and each of `resources.requests`
  and `resources.limits` merge key by key.
- `runtime_class_name`, `termination_grace_period_seconds` and
  `work_size_limit`: the child's value replaces the parent's.
- `toleration`: the child's list, if it has any, replaces the parent's.
- `sandboxed`: the child's value, if set, replaces the parent's.
- `unsafe_executions` and `egress_allow`: the child's list, if set (even
  `[]`), replaces the parent's.
- `renovate` options merge deeply. Nested objects merge; any other value in
  the child replaces the parent's.

A cycle is an error.

## Choosing a profile

The profile is chosen before each run's Job exists (DESIGN-0001 OQ1), from
two sources:

1. **`extends`** from the repository's config file, read at discovery. If
   `extends` is empty, the profile is `unknown_profile`. If no rule
   matches, it is `default_profile`. Otherwise it is the strictest
   matching rule's profile.
2. **Managers** from the repository's last Renovate report. The strictest
   rule naming one of them applies.

The run uses the stricter of the two, so managers only ever tighten a
profile. "Strictest" means latest in `order`.

| Setting | Type | Default | Description |
| - | - | - | - |
| `order` | list of strings | required | Every profile exactly once, least strict first. |
| `default_profile` | string | required | A declared profile. |
| `unknown_profile` | string | required | A declared profile; usually the strictest, since nothing is known yet. |

### profile_rule

```hcl
profile_rule {
  extends  = ["github>boop-bot/renovate-config:python"]
  managers = ["pip_requirements", "poetry", "pep621"]
  profile  = "python"
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `extends` | list of strings | none | Matches when any entry is a substring of any of the repository's `extends`. |
| `managers` | list of strings | none | Matches when the last report used any of these Renovate managers, by exact name. |
| `profile` | string | required | The profile this rule selects. |

A rule needs `extends`, `managers` or both. Every matching rule counts.

## sandbox

```hcl
sandbox {
  runtime_class = "kata"
  egress_allow  = ["github.com", "api.github.com", "codeload.github.com"]
  floor_mode    = "report"
}
```

The sandboxed tier (DESIGN-0005). A run executes there when its profile
is `sandboxed`, or when the repository uses a floor manager: one that
runs repository code with no Renovate gate (`bundler`, `cocoapods`,
`conan`, `maven-wrapper`, `mix`, `nuget`, `pep621`, `pip-compile`,
`pipenv`, `poetry`; `internal/renovate/unsafe`). Without the block a
sandboxed run fails closed with `NeedsSandbox`; a sandboxed profile with
no `sandbox` block is a warning.

| Setting | Type | Default | Description |
| - | - | - | - |
| `runtime_class` | string | required | The RuntimeClass sandboxed pods run under (Kata). Placement comes from it. |
| `service_account` | string | `boopd-sandbox` | The sandboxed Job's ServiceAccount; the chart creates it with no bindings. |
| `node_selector` | map of strings | none | Optional dedicated nodes for sandboxed Jobs, on top of the RuntimeClass's scheduling. |
| `toleration` | block, repeated | none | Tolerations for those nodes, as in [`pod`](#pod). |
| `egress_allow` | list of strings | none | Host names every sandboxed run may reach; a profile's `egress_allow` adds to them. `*.` wildcards allowed. The chart turns them into the egress policy. |
| `floor_mode` | string | `report` | `report`: a repository the floor would sandbox runs as an ordinary Job and is logged with `would_sandbox=true`. `enforce`: it runs sandboxed, and ordinary runs force the floor managers off (DESIGN-0005 OQ13). |
| `floor_add` | list of strings | none | Renovate managers to sandbox in addition to the floor. Each must be a manager of the pinned Renovate. |
| `token_permissions` | map of strings | see below | The sandboxed run's token, by GitHub App permission, each `read` or `write`. `workflows`, `administration` and `secrets` are refused. The App must hold every permission named. |
| `pending_timeout` | duration | `runs.pending_timeout` + `60s` | How long a sandboxed pod may take to reach `Running`, VM boot included. |
| `check_runtime_class` | bool | `true` | Look the RuntimeClass up before each sandboxed run, and every minute for `boopd_sandbox_ready`. It needs `get` on that RuntimeClass, cluster-wide (the chart's ClusterRole). `false`: no lookup and no gauge; a missing class shows as the Job creating no pod, which is `NeedsSandbox` once `pending_timeout` passes. |

The default `token_permissions` (IMPL-0006 OQ5):

```hcl
token_permissions = {
  contents             = "write"
  pull_requests        = "write"
  issues               = "write"
  checks               = "write"
  statuses             = "write"
  metadata             = "read"
  vulnerability_alerts = "read"
}
```

## app

```hcl
app "boop-bot" {
  app_id = 123456
  private_key_secret_ref { … }
  discovery { … }
  budget { … }
  webhook { … } # optional
}
```

The label names the App in logs, metrics and the discovery Schedule
(`discovery/<name>`). Names and App ids are unique across the file.

| Setting | Type | Default | Description |
| - | - | - | - |
| `endpoint` | string | `https://api.github.com` | The API base URL; must be https. |
| `app_id` | number | required | The GitHub App's id. |
| `installations` | list of numbers | every installation | An allowlist of installation ids. An empty list means every installation. |
| `cadence` | duration | `24h` | How often each repository runs. |
| `schedule_cadence` | duration | `2h`, or `cadence` when that is shorter | How often a repository runs while its last run reported an update held by a Renovate `schedule`, so the schedule's window is met; see [Renovate schedules](#renovate-schedules). At most `cadence`; `"0s"` turns it off. |
| `private_key_secret_ref` | block | required | The Secret holding the App's PEM private key. |
| `discovery` | block | defaults | How repositories are found. |
| `budget` | block | defaults | How runs are admitted against the installation's rate limits. |
| `webhook` | block | none | The App delivers webhooks to `boopd ingest` (DESIGN-0003). Without it, ingest rejects the App's deliveries and no delivery audit runs for it. |
| `role` | string | `renovate` | `renovate`: the `boopd` worker runs Renovate with it. `scan`: a read-only App `boopd-scan` discovers and scans with (DESIGN-0007 § The scan App); it needs `security` on and a `scans` block. Each binary reads only its own role's keys. Any number of Apps of either role. |
| `permissions` | map of strings | `{contents = "read", metadata = "read"}` | For `role = "scan"` only: what its installation tokens ask for. Every value must be `read`; a scan App never asks for write access. Add `vulnerability_alerts = "read"` (GitHub's name for "Dependabot alerts: read") for a `github-dependabot` source. |

### Renovate schedules

A repository's Renovate `schedule` only opens a branch when a run
happens inside its window, and boopd decides when runs happen:

- With nothing held, a repository runs once per `cadence`, at the same
  time each day with the default `24h`. A window that does not contain
  that time would never be met.
- When a run's report lists an update held by its schedule (branch
  result `not-scheduled` or `update-not-scheduled`), the next run is due
  after `schedule_cadence` instead. It stays there until a run holds
  nothing, then goes back to `cadence`.

So a window at least as long as `schedule_cadence` is always met, and a
shorter one may be missed. Renovate's own granularity is one hour. With
the default `2h`, a repository that is holding something runs twelve
times a day; those runs are admitted against the installation's budget
like any other, and write nothing while the window is closed.

boopd does not read the schedule, so it cannot run at a window's start.
A repository whose updates have been held for more than eight days is
counted in `boopd_repos_schedule_stale` and logged as a
`repository_event` with `event=schedule-stale`, once: its window is not
being met. A monthly schedule does this by design. The chart's
`BoopdScheduleStale` alert fires on the counter.

### A run that fails after it pushed

Nothing to configure. A run that ends in an infrastructure error, such
as Renovate's `external-host-error`, is run again after a back-off when
it changed nothing. When it had already changed a branch or a pull
request it is not: every retry would push again. That run is recorded
as failed, and the repository's next run is a whole `cadence` later,
whatever `schedule_cadence` says.

- For `external-host-error` the run's reason names the failed request,
  say `external-host-error: PATCH
  api.github.com/repos/o/r/pulls/7 (ECONNRESET)`. The worker also logs
  a `repository_event` with `event=write-failed`.
- From the second such run in a row the repository is counted in
  `boopd_repos_write_failed`, and the chart's `BoopdRepoWriteFailed`
  alert fires.
- If a rebase was asked for on the Dependency Dashboard, its checkbox
  stays ticked until a run finishes, so each run rebases and pushes
  again. Untick it to stop that.
- A workflow already running when boopd is upgraded keeps the old
  behaviour until it next continues as new.

### private_key_secret_ref

`name` (a DNS subdomain) and `key`, both required. Only the worker mounts
this Secret; Job pods never see it (ADR-0009).

### discovery

| Setting | Type | Default | Description |
| - | - | - | - |
| `every` | duration | `6h` | The discovery Schedule's interval. A repository unseen for 3 × `every` is checked and, if it is gone or has no config file, offboarded. |
| `probe` | string | `graphql` | How config files are found. `graphql` asks for every `config_paths` entry in one query per 100 / paths repositories (about 100 lookups, at most 100 repositories), which stays well inside GitHub's 10-second query limit. A query that still times out is split in half, down to single repositories, which are checked over REST (INV-0002). `rest` lists the root and `.github` per repository, at most three calls each. |
| `skip_forks` | bool | `true` | Skip forked repositories. |
| `skip_archived` | bool | `true` | Skip archived repositories. |

Each probed repository counts in
`boopd_discovery_repos_total{installation,config}` as `present`, `absent`
or `unparsed`. A GraphQL probe that timed out and was halved counts in
`boopd_discovery_probe_splits_total{installation}`, and each repository it
then checked over REST in `boopd_discovery_probe_fallbacks_total{installation}`.
Splits at the default `config_paths` mean GitHub is slower than INV-0002
measured. A config file that does not parse is still onboarded,
without its `extends`, and logged at warn.

### budget

| Setting | Type | Default | Description |
| - | - | - | - |
| `reserve_fraction` | number | `0.10` | Share of each rate-limit resource held back from runs, so discovery and other API use always have budget. 0 to 0.5. |
| `max_concurrent_runs` | number | `10` | Concurrent runs per installation, a guard against GitHub's secondary limits, which `/rate_limit` does not show (DESIGN-0001 OQ5). 0 means the budget alone decides. |
| `default_estimate` | map of numbers | `{ core = 300, graphql = 150 }` | Requests per run assumed for each resource until measured runs replace the estimate (DESIGN-0001 OQ6). Keys are `core` and `graphql`; values are positive. Keys you omit keep their defaults. |

### webhook

```hcl
webhook {
  bot = "boop-bot[bot]"
  secret_ref {
    name = "boop-bot-webhook"
    key  = "secret"
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `bot` | string | `<label>[bot]` | The App's bot login. An event whose `sender` is the bot is recorded but never routed, so Renovate's own dashboard edits and PR changes do not cause runs. Not empty. |
| `secret_ref` | block | required | The Secret holding the webhook secret set in the App's settings: `name` (a DNS subdomain) and `key`. Surrounding whitespace is trimmed. Only the ingest pods mount it. |

Ingest picks the App by `X-GitHub-Hook-Installation-Target-ID` (its
`app_id`) and verifies `X-Hub-Signature-256` with this secret. Each App
with a `webhook` block also gets a `delivery-audit/<label>` Schedule every
`ingest.audit_every`.

## ingest

```hcl
ingest {
  path         = "/webhooks/github"
  settle       = "30s"
  min_interval = "5m"
  audit_every  = "15m"
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `path` | string | `/webhooks/github` | Where `boopd ingest` serves deliveries, and the only path the chart's Ingress or `HTTPRoute` routes. A clean absolute URL path. |
| `settle` | duration | `30s` | How long a webhook event waits before its run, so a burst (several boxes ticked, a merge that closes and pushes) gives one run. At least `0s`. |
| `min_interval` | duration | `5m` | The least time from the last run's start to a run a normal-priority event asks for. Dashboard and PR checkbox clicks skip it. At least `0s`. |
| `audit_every` | duration | `15m` | How often the delivery audit reads GitHub's recent deliveries and counts failed ones. At least `1m`. |

The worker reads `settle` and `min_interval` through `PlanRun` before each
run, so a change applies to running RepoWorkflows from their next run.

## store

The Postgres product store (DESIGN-0004): an event log and the
projections the API reads. Off unless `enabled = true`.

```hcl
store {
  enabled = true

  owner_dsn_secret_ref {  # migrate, rebuild
    name = "boopd-store"
    key  = "owner-dsn"
  }
  dsn_secret_ref {  # worker
    name = "boopd-store"
    key  = "worker-dsn"
  }
  ingest_dsn_secret_ref {  # ingest
    name = "boopd-store"
    key  = "ingest-dsn"
  }
  ro_dsn_secret_ref {  # api
    name = "boopd-store"
    key  = "ro-dsn"
  }
  scan_dsn_secret_ref {  # boopd-scan worker
    name = "boopd-store"
    key  = "scan-dsn"
  }
  import_dsn_secret_ref {  # boopd-scan import-api
    name = "boopd-store"
    key  = "import-dsn"
  }

  retention {
    events            = "9600h" # 400 days
    delivery_payloads = "720h"  # 30 days
    offboarded        = "2160h" # 90 days
    findings_resolved = "9600h" # 400 days
    scans             = "9600h" # 400 days
    sbom_objects      = "2160h" # 90 days
    scan_objects      = "2160h" # 90 days
  }

  artifacts {
    endpoint = "https://garage.example.internal"
    bucket   = "boopd-artifacts"
    region   = "garage"
    credentials_secret_ref {
      name = "boopd-artifacts"
    }
    path_style        = true
    request_checksum  = "when_required"
    response_checksum = "when_required"
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `enabled` | bool | `false` | Records runs, decisions, deliveries and pull requests in the store from the worker and ingest. |
| `owner_dsn_secret_ref` | block | none | The DSN of `boopd_owner`, which owns the schema. Read by `boopd migrate` and `boopd store rebuild` only. |
| `dsn_secret_ref` | block | none | The worker's DSN, as `boopd_worker`. Required when `enabled`. |
| `ingest_dsn_secret_ref` | block | none | Ingest's DSN, as `boopd_ingest`. |
| `ro_dsn_secret_ref` | block | none | The API's read-only DSN, as `boopd_ro`. |
| `scan_dsn_secret_ref` | block | none | `boopd-scan`'s DSN, as `boopd_scan`. Required by `boopd-scan worker` when it has a scan App. |
| `import_dsn_secret_ref` | block | none | The push API's DSN, as `boopd_import`, which may only append `import.received` and count a source's recent imports. Required by `boopd-scan import-api`. |
| `retention` | block | see below | How long the store keeps what. |
| `artifacts` | block | none | The object store for SBOMs, raw scanner output and imported documents (DESIGN-0006). `boopd-scan` writes it; `boopd api` reads SBOMs from it for downloads. |

Each ref is a `name` and `key` like the App's `private_key_secret_ref`.
Each role reads only its own DSN; one that needs a DSN the file does not
name stops at start.

### retention

| Setting | Type | Default | Description |
| - | - | - | - |
| `events` | duration | `9600h` (400 days) | How long events and runs are kept. Events are dropped a month partition at a time. |
| `delivery_payloads` | duration | `720h` (30 days) | How long a delivery's decoded payload subset is kept. The delivery row and its events stay. |
| `offboarded` | duration | `2160h` (90 days) | How long an offboarded repository's projections stay after `repo.offboarded`. |
| `findings_resolved` | duration | `9600h` (400 days) | How long a resolved finding stays after `resolved_at`. Open findings stay until resolved. |
| `scans` | duration | `9600h` (400 days) | How long a `scans` row stays. |
| `sbom_objects` | duration | `2160h` (90 days) | How long an SBOM object stays once it is no longer the current one for its repository and source. The current one always stays. |
| `scan_objects` | duration | `2160h` (90 days) | How long raw scanner output stays in the object store. |

With `enabled`, the worker starts a daily `store-maintenance` Schedule
that applies these rules. It also keeps the `events` partitions two
months ahead. A duration of `0` keeps everything for that rule.

### artifacts

One S3-compatible bucket for raw artifacts (DESIGN-0006 § Object
storage): SBOMs under `sbom/`, raw scanner output under `scan/` and
imported documents under `import/`. Objects are immutable, and each
carries its SHA-256, checked on every read.

| Setting | Type | Default | Description |
| - | - | - | - |
| `bucket` | string | required | The bucket. |
| `endpoint` | string | AWS S3 | The store's `http` or `https` URL. |
| `region` | string | `us-east-1` | The region the client signs for. Garage's is its `s3_region`, `garage` by default. |
| `credentials_secret_ref` | block | the SDK's chain | A Secret `name` holding the access key pair under the keys `access_key_id` and `secret_access_key`. Without it the AWS SDK's default chain is used (environment, IRSA, instance role). |
| `path_style` | bool | `false` | Path-style addressing (`<endpoint>/<bucket>/<key>`). `false` is the SDK's default, virtual-hosted (`<bucket>.<endpoint>/<key>`). |
| `request_checksum` | string | SDK default | `when_supported` or `when_required`: when the client adds a checksum to an upload. Unset is the SDK's default, `when_supported`. |
| `response_checksum` | string | SDK default | `when_supported` or `when_required`: when the client validates a download's checksum. Unset is the SDK's default, `when_supported`. |

The client sets only what the block sets; everything else is the AWS
SDK's default, which is right for AWS S3. Other stores need some of the
three client settings:

| Store | `path_style` | `request_checksum` | `response_checksum` |
| - | - | - | - |
| AWS S3 | unset | unset | unset |
| Garage | `true` | `when_required` | `when_required` |
| Backblaze B2 | unset | `when_required` | `when_required` |

Garage serves buckets by path, so virtual-hosted requests fail; an
integration test runs the SDK's defaults against Garage and expects
them to fail. Since its 2025-01-15 release the SDK adds CRC32 checksums
to uploads by default, which Garage and B2 do not accept on every
request, so both modes are `when_required` there.

## api

The `api` block configures the API role, `boopd api` (DESIGN-0004 §
The API). The file may omit the block; `boopd api` then refuses to
start, since it needs `auth`.

```hcl
api {
  auth {
    issuer       = "https://keycloak.example/realms/fartlab"
    audience     = "boopd-api"
    name_claim   = "preferred_username"
    groups_claim = "groups"
  }
  authz_file    = "/etc/boopd/authz.yaml"
  status_public = true
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `auth` | block | none | OIDC access-token verification. Required by `boopd api`. |
| `authz_file` | string | `/etc/boopd/authz.yaml` | The YAML mapping groups to visible owners (`owners`), groups allowed to POST actions (`operators`) and machine clients' `azp` to groups (`clients`). Read once at start. An absolute path. |
| `status_public` | bool | `true` | Serves `/api/v1/status` without a token. With `false` it needs a valid token, though no visible owner. |

### auth

| Setting | Type | Default | Description |
| - | - | - | - |
| `issuer` | string | required | The OIDC issuer; an https URL (http only on a loopback host, for local work). Discovery runs in the background and `/readyz` fails until it succeeds. |
| `audience` | string | required | The `aud` an access token must carry. ID tokens are refused. |
| `name_claim` | string | `preferred_username` | The claim `/me` shows as the caller's name; the subject when absent. |
| `groups_claim` | string | `groups` | The claim holding the caller's groups, matched against the authz file. |

## security

The `security` block turns on the security data (ADR-0010): findings,
advisories, components and SBOMs (DESIGN-0006), and the features later
designs build on them. It is off by default, behind the chart's
`security.enabled`. An enabled block needs an enabled `store` with an
`artifacts` block, since findings are recorded in the store and SBOMs
kept in the bucket. [scanning.md](scanning.md) walks through turning it
on, and [policy.md](policy.md) through security policies.

```hcl
security {
  enabled = true

  effects {
    enabled   = true
    max_rules = 100
  }

  annotate {
    private = "full"
    public  = "labels"
    label   = "security"
  }

  images {
    enabled = true
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `enabled` | bool | `false` | Findings, SBOMs and `boopd-scan`. Needs an enabled `store` with an `artifacts` block. `/api/v1/capabilities` reports `findings` on only with it. |
| `effects` | block | off | Which findings each proposed update fixes (DESIGN-0009). |
| `annotate` | block | off | What the pull request says about it. |
| `images` | block | off | What each image update fixes inside the image (DESIGN-0012). |

`/api/v1/capabilities` reports each feature on only when the
configuration that runs it is present: `findings` with this block on;
`scans` with it, an App of role `scan`, the `scans` block and a tree
runner; `imports` with it and a `source` block; `effects` with scans
and a match `runner` (DESIGN-0009: boopd-scan matches the proposed
updates' purls against that runner's database, and the boopd worker
asks for a pass after a run that changed them; ingest, or the worker's
pull-request reconcile when a webhook was missed, asks for one when
one of the bot's pull requests closes or merges, so its findings change
bucket without waiting for a run); `images` with
`effects` and `security.images` on (DESIGN-0012: boopd-scan resolves,
scans and matches the images the updates name); `policy` with
`effects` and a `security_policy` in mode `prioritize` or `gate`
(DESIGN-0010); `assessment` with scans and the top-level `assessment`
block on (DESIGN-0011, below); `classifier` with `assessment` and a
classifier named in `use_public` or `use_private`, whose answers are
shown (shadow classifiers alone leave it off).

The effect cache in `purl_matches` is pruned by the `effects`
maintenance rule a day after its database is superseded, and the
per-repository effect history after `store.retention.scans`. An image
no update refers to goes `images.retention` after it was last referred
to, with its matches and SBOM; an image's matches at an older database
go a day after a newer one.

### effects

| Setting | Type | Default | Description |
| - | - | - | - |
| `enabled` | bool | `false` | Runs the effect pass: each proposed update's purls matched by the match runner, its fixes and introductions, and the bucket of every open finding, in the API and UI. Needs `security` on, a `scans` block and a runner of phase `match`. |
| `max_rules` | number | `100` | The most package rules one run is sent, 1 to 500. The most severe are kept: a known-exploited fix first, then by severity. A cap that drops rules is logged and recorded as `effects.capped`. |

### annotate

With an `annotate` block, the `boopd` worker sends each run a Renovate
package rule per proposed update that fixes something, in the run's
global config (`RENOVATE_CONFIG`), never in `force`: there it would
replace the repository's own rules (INV-0007). Renovate adds the labels
and the note to the update's pull request, or to the one it opens; a
rule that is no longer generated takes its labels and note with it. A
rule matches its update by package name, current version and new value,
or for a digest or pin update by current value and update type, and by
file name only to tell one package at one version in two files apart.
A new critical or known-exploited fix asks the repository's next run
sooner with `effects` on, with or without this block; the run then
carries the annotation. Needs `effects` on.

| Setting | Type | Default | Description |
| - | - | - | - |
| `private` | string | `full` | For private and internal repositories: `off`, `labels` or `full`. |
| `public` | string | `labels` | For public repositories, and for one whose visibility GitHub did not give. |
| `label` | string | `security` | The generic label, up to 41 characters with no comma. |

`labels` adds the generic label alone: no severity, no advisory
identifier, no note. `full` adds `<label>:<severity>` for the highest
severity fixed and a note naming the advisories (up to ten) and which
are known to be exploited. `off` sends no rule. Without the block both
are `off` and the run's config is unchanged.

An image update's rule (`images` on) adds the generic label and no
severity label, under either disclosure; `full` adds a note with the
counts: "this image update removes 3 critical and 12 high known
vulnerabilities from the image (14 in the base image); 143 remain".
Image effects never ask for a sooner run.

### images

`security.images` computes the effect of every update of Renovate's
`docker` datasource (DESIGN-0012): `boopd-scan` resolves both sides to
a platform digest, makes an SBOM of each image once for the fleet in an
image Job (a `fetch` step pulls it to an OCI layout, Syft reads that
with no network and no credential), matches both with the match runner
and counts the difference by advisory and component. Needs `effects`
on.

```hcl
images {
  enabled        = true
  platforms      = ["linux/amd64"]
  max_image_size = "4Gi"
  max_concurrent = 2
  tag_ttl        = "24h"
  retention      = "720h"

  allow = [
    "docker.io", "ghcr.io", "quay.io", "gcr.io",
    "registry.k8s.io", "mcr.microsoft.com", "public.ecr.aws",
  ]

  registry "registry.example.internal" {
    credentials_secret_ref {
      name = "boopd-image-pull"
      key  = "registry.example.internal"
    }
  }

  # A public host: a credential, a mirror, or both.
  registry "docker.io" {
    mirror = "registry.example.internal/dockerhub"
    credentials_secret_ref {
      name = "boopd-image-pull"
      key  = "docker.io"
    }
  }

  # A LAN registry at a private address: this name, and no other, may
  # be dialled there.
  registry "harbor.lan" {
    private = true
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `enabled` | bool | `false` | Image effects. Off, every image update's effect is `unknown` as before. |
| `platforms` | list of strings | `["linux/amd64"]` | `os/arch` platforms each image is resolved and scanned for; the effect is the first one's. |
| `max_image_size` | string | `4Gi` | The compressed size cap. A larger image is `unknown`, reason `too-large`, and is never pulled; the image Job's ephemeral storage is limited from it. |
| `max_concurrent` | number | `2` | Image Jobs at once; each also takes a `capacity/scans` lease. |
| `tag_ttl` | duration | `24h` | How long a tag's resolution is kept before it is asked again; a failed scan is retried after it too. |
| `retention` | duration | `720h` | How long an image, its SBOM and its matches are kept after no update refers to it. |
| `allow` | list of strings | the seven public registries above | Registry hosts `boopd-scan` may fetch from. A `registry` block's host is allowed too. Anything else is `unknown`, reason `registry-denied`, with no connection attempted. |
| `registry` | block | none | A host's pull credential, a `mirror` fetched from in its place, or both. Labelled with the host. |

In a `registry` block:

| Setting | Type | Default | Description |
| - | - | - | - |
| `mirror` | string | none | `host[/path]` of a pull-through cache, fetched from in place of the host. |
| `credentials_secret_ref` | block | none | `name` and `key` of a Secret holding the pull credential: `username:password`, or a Docker config JSON whose `auths` name the host. Mounted in the scan worker, which resolves tags, and in the image Job's `fetch` container only. |
| `private` | bool | `false` | The host may resolve to and be dialled at a private address (RFC 1918, `fc00::/7`, `100.64.0.0/10`): a LAN or in-cluster registry. Only this host name, compared without its port; see below. |

`boopd config validate` rejects a host or mirror that is an IP address
or a cluster-local name (`.svc`, `.cluster.local`, `.local`), and a
platform that is not `os/arch`. It warns when `docker.io` is allowed
with neither a credential nor a mirror: one pass over a small estate
ran out of anonymous Docker Hub pulls (INV-0006).

A registry at a private address needs `private = true` (DESIGN-0012
§ Which hosts boopd will fetch from, amended 2026-12-08). Every other
host is refused at a private address when it is dialled, whatever it
resolves to, because image names come from repository files. The
allowance is narrow:

- It is for the block's host only. A cluster-local name is allowed for
  a private block (`registry.boopd.svc:5000`); an IP address, a
  `localhost` name and an `allow` entry never are. Write a name, and
  give a LAN address one in DNS.
- A `mirror` is dialled at a private address only when the mirror's
  own host has a block with `private = true`. `private` on
  `registry "docker.io"` says nothing about its mirror.
- It applies to a fetch from a private registry only. A redirect from
  a public registry to a private name is refused, and so is a redirect
  from a private registry to a name not declared private. A registry
  that sends boopd to a token or storage host at a private address
  needs a `private` block for that host too.
- Loopback and link-local addresses (the cloud metadata address among
  them) are refused for every name.

The chart's image Job egress policy allows public addresses only: add
a rule for the registry in `security.networkPolicy.images`, and in
`security.networkPolicy.worker.egress` when the scan worker's own
policy is on ([scanning.md § Network policies](scanning.md#network-policies)).

### Security policy

A policy decides which proposed updates become pull requests
(DESIGN-0010). Policies are top-level `security_policy` blocks;
`policy_rule` blocks select one by owner and repository, and
`default_security_policy` names the one for every other repository.
A repository no rule matches and no default names has no policy, which
is mode `off`. The blocks sit at the top level of the file but need
`security.effects` on, since a policy reads what the effect pass
computes.

```hcl
security_policy "default" {
  mode = "prioritize"
}

security_policy "gated" {
  mode             = "gate"
  slots            = 5
  reserved_routine = 1
  overflow         = 2
  min_tier         = "high"
}

policy_rule {
  owners = ["donaldgifford"]
  repos  = ["donaldgifford/boop"]
  policy = "gated"
}

default_security_policy = "default"
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `mode` | string | `off` | `off`, `annotate`, `prioritize` or `gate`. |
| `slots` | number | `5` | Gate mode: the open pull requests the policy plans for, 1 to 100. |
| `reserved_routine` | number | `1` | Slots kept for routine updates; below `slots`. |
| `overflow` | number | `2` | How far `kev` and `critical` fixes may go past `slots`, 0 to 100. |
| `min_tier` | string | `low` | The lowest tier released as security: `low`, `medium`, `high`, `critical` or `kev`. Below it a fix competes as routine. |
| `epss_promote` | number | `0.5` | An update fixing an advisory with an EPSS score at or above this is promoted one tier; `0` turns promotion off. |
| `introduces_demote` | bool | `true` | An update that would introduce a finding at or above the tier it fixes is held for a person instead of released. |
| `renovate_alerts` | string | `keep`, `disable` in `gate` | `keep` leaves Renovate's `vulnerabilityAlerts` and `osvVulnerabilityAlerts` as the repository set them and counts their pull requests against the slots; `disable` forces both off. |
| `max_findings_age` | duration | `168h` | A repository with no successful scan or import this recent runs as `annotate`. |
| `max_db_age` | duration | `72h` | A repository whose effects were not computed against a database this recent runs as `annotate`. |

`policy_rule` takes `owners` (account logins), `repos` (`owner/name`,
with `*`, `?` and `[ ]` as a glob) and `policy`, the name of a declared
`security_policy`. A repository matches a rule when it matches every
list the rule sets; the most specific match wins: an exact repository,
then a glob, then an owner alone, and the first rule in the file on a
tie. `boopd config validate` refuses `reserved_routine` at or above
`slots`, an unknown tier, mode or alert setting, two policies with one
name, a rule with neither list, and a rule or default that names a
missing policy.

**What a run gets.** Each run's `PlanRun` resolves the repository's
policy and records the plan as `policy.planned`. Under `gate` the run's
global config gains `dependencyDashboardApproval: true` and, for every
upgrade of each released branch, a package rule with
`dependencyDashboardApproval: false` and the tier's `prPriority`; only
`prConcurrentLimit` (`slots` plus `overflow`) and, with
`renovate_alerts = "disable"`, `vulnerabilityAlerts` and
`osvVulnerabilityAlerts` go in `force`, so the repository's own package
rules still apply and its own `prConcurrentLimit` cannot block a
release (INV-0007). `prioritize` sends `prPriority` rules only. The
release rules come before the annotation rules and share
`security.effects.max_rules` with them.

**Not enforced.** A repository whose own config sets
`dependencyDashboardApproval`, at the top level or in a package rule,
would escape the gate, since its config applies after the global one.
Discovery and the config check report it, and the run takes the policy
as `prioritize`, recorded as `not_enforced` (`top-level` or
`package-rule`) and counted in `boopd_policy_not_enforced_total`.

**Failing open.** The run falls back to `annotate`, with no gate, no
forced option and no policy rule, and the reason recorded and counted
in `boopd_policy_fallback_total{policy,reason}`, when the store is
unreachable (`store-unreachable`), no scan or import succeeded within
`max_findings_age` (`findings-stale`), the effects were not computed
against a database within `max_db_age` (`db-stale`), or the release
rules alone would exceed `max_rules` (`rule-cap`).

**Metrics.** `boopd_policy_releases_total{policy,tier}` (branches newly
released), `boopd_policy_held_updates{policy,tier}` and
`boopd_policy_slots_in_use{policy}` (per gate plan),
`boopd_policy_unplanned_total{policy}` (pull requests opened since a
gate plan that nothing released), and
`boopd_policy_finding_to_pr_seconds{tier,stage}` (from the oldest open
finding a branch fixes to its pull request `opened` or `merged`).

### Assessment

Update assessment (DESIGN-0011) records, for each pull request boopd
opened, the signals a reviewer weighs and, once it is decided, what
became of it. The block sits at the top level of the file but needs
`security` on and boopd-scan running (an App of role `scan`, the
`scans` block and a tree runner), since `AssessWorkflow` runs on the
`boopd-scan` queue and reads only the store. GitHub is not asked, and
without a classifier (below) nothing leaves the cluster.

```hcl
assessment {
  enabled = true
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `enabled` | bool | `false` | Runs `AssessWorkflow` on boopd-scan and adds the assessment to the API's pull requests and updates. |

**Signals.** For each open pull request: the update type, the version
distance (majors, minors and patches between the versions, per
ecosystem's versioning), the size (additions, deletions and changed
files, from the webhook and the reconcile), the diff shape
(`lockfile-only`, `manifest-only`, `manifest-and-lockfile`, `other` or
`unknown`), CI (the head commit's combined check state, read by the
reconcile), the fleet (how many other repositories merged, reverted
or closed the same update, and how long it has been open elsewhere)
and, with `security.effects` on, the findings it fixes and introduces.

**Outcomes.** A merged pull request is `clean`, or `fixed-up` when a
person pushed to its branch; `reverted` when a run within 14 days of
the merge found the dependency back at the old version or proposed
the update again; a closed one, or one open for 60 days, is
`abandoned`. An outcome within its 14-day window, and an open
pull request's `abandoned`, are provisional until decided.

`AssessWorkflow` passes over a repository's pull requests a minute
after a delivery or reconcile names it, and over every one every six
hours.

### Classifier

A classifier reads an open pull request's release notes with a model
and answers in a closed shape: `breaking_risk` (`low`, `medium`,
`high`, `unknown`), `confidence`, up to three `breaking_changes` and
`requires_action` statements of up to 200 characters, and
`notes_quality` (DESIGN-0011 § Classification, IMPL-0007 Phase 17).
The answer is shown beside the signals, labelled as model output, and
nothing acts on it. The settings sit in the `assessment` block; with
`use_public`, `use_private` and `shadow` all empty, the default, no
classifier runs and nothing is sent anywhere.

```hcl
assessment {
  enabled = true

  use_public        = "jev"
  use_private       = "local"
  shadow            = ["haiku"]
  public_registries = ["npm", "pypi", "golang", "cargo", "gem", "maven", "nuget"]
  max_per_day       = 500
  max_input_bytes   = 16384

  classifier "jev" {
    provider          = "systemone"
    model             = "jev-1.14.0"
    max_spend_per_day = 1.00

    api_key_secret_ref {
      name = "boopd-classifiers"
      key  = "typesafe"
    }
  }

  classifier "local" {
    provider = "openai-compatible"
    model    = "small-local-model"
    use      = ["in-cluster", "fallback"]

    endpoint "in-cluster" {
      url   = "http://models.models.svc.cluster.local:8080/v1"
      local = true
    }

    endpoint "fallback" {
      url   = "http://models.lan.example:8080/v1"
      local = true
    }
  }

  classifier "haiku" {
    provider = "anthropic"
    model    = "claude-haiku-5-5"

    api_key_secret_ref {
      name = "boopd-classifiers"
      key  = "anthropic"
    }
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `use_public` | string | `""` | The classifier shown for a public package. Empty classifies none. |
| `use_private` | string | `""` | The classifier shown for any other package. It must have an endpoint with `local = true`, and only those are tried for it, unless it says `allow_private = true`. |
| `shadow` | list(string) | `[]` | Classifiers run beside the shown one, stored and reported by the eval, never shown. A classifier cannot be shown and in shadow. A shadow classifier with no local endpoint is not asked about private packages. |
| `public_registries` | list(string) | `["npm", "pypi", "golang", "cargo", "gem", "maven", "nuget"]` | The purl types a package may be public in. A package is public only when its type is listed, its purl names no `repository_url`, and its namespace is not one of the fleet's owners (`github.com/<owner>/...` in Go, `@<owner>/...` in npm). Empty warns: every package is private. |
| `max_per_day` | number | `500` | Calls each classifier may make in a UTC day, 1 to 100000. The cap holds across workers; a call that reaches no endpoint is given back. When it is spent, updates are assessed with signals only and marked skipped (budget). |
| `max_input_bytes` | number | `16384` | The largest prompt sent, 4096 to 262144. Release notes are cut, on a character boundary, to fit. For `systemone` it bounds the state and the fixed questions; notes are cut at a line, and the per-line questions come on top. |

Each `classifier` block, by name:

| Setting | Type | Default | Description |
| - | - | - | - |
| `provider` | string | required | `openai-compatible` (`POST {url}/chat/completions`, a strict JSON schema response format), `anthropic` (the Messages API, `POST {url}/v1/messages`, a JSON schema output format) or `systemone` (TypeSafe's System One API for Jev, `POST {url}/v1/systemone`; see below). |
| `model` | string | required | The model asked for; an endpoint's `model` overrides it. |
| `url` | string | none; `https://api.anthropic.com` for `anthropic`, `https://api.typesafe.ai` for `systemone` | Shorthand for one endpoint named after the classifier. Not with `endpoint` blocks. |
| `local` | bool | `false` | The shorthand endpoint's `local`. |
| `api_key_secret_ref` | block | none | The shorthand endpoint's key: `name` and `key` of a Secret, mounted at `<secrets_dir>/<name>/<key>`. Sent as a bearer token (`openai-compatible`, `systemone`) or `x-api-key` (`anthropic`). |
| `endpoint` | block | none | One place the model is served, by name: `url` (required), `model`, `local`, `api_key_secret_ref`. |
| `use` | list(string) | every `endpoint` in file order | The order endpoints are tried in. |
| `allow_private` | bool | `false` | Lets every endpoint of this classifier take private packages, `local` or not, so a hosted classifier can be `use_private` and a shadow one is asked about them. The release notes of the fleet's own and unlisted packages then leave the deployment. |
| `max_spend_per_day` | number | `0`, no cap | US dollars the classifier's calls may cost in a UTC day, beside `max_per_day`. Each answered call, an off-schema one included, is costed from its reported tokens at the prices below; a call is not started once the day's spend reaches the cap, and the day's last calls may pass it by their own cost. Needs `input_price_per_mtok` unless the provider is `systemone`. |
| `input_price_per_mtok` | number | `0.042` for `systemone` (Jev's list price on 2026-12-08), else `0` | US dollars a million input tokens. |
| `output_price_per_mtok` | number | `0` | US dollars a million output tokens. |

An endpoint's `url` is `http` or `https` with a host and a path, no
user, query or fragment, and `https` unless it is `local`, since the
key and the notes cross the network. `local = true` says the endpoint
runs where the package names may go: in the cluster or on the
operator's own network.

**Endpoint order.** The endpoints are tried in `use` order, each with
a 60 s timeout. The next is tried after a connection failure, a
timeout, a `429` or a `5xx`; any other status, or an answer outside
the schema, ends the attempt. An answer is parsed strictly: unknown
or missing fields, values outside the enums, a confidence outside 0 to
1, more than three statements, a statement over 200 characters or with
control or invisible characters, and anything after the JSON all
discard it, recorded as `failed`. Redirects are not followed.

**What the model is given.** The package's purl without its version,
the two versions, the update type and the release notes section of
the pull request body, as one JSON object the prompt says is data. It
is never given the repository, the branch, the pull request or its
author. The prompt is a versioned file in the image
(`internal/classify/prompts`); its version is part of the cache key, so
a classification is made once per update, classifier and prompt
version, fleet-wide, whichever endpoint answered.

**Jev (`systemone`).** Jev, through TypeSafe's System One API, does
not write an answer: it answers typed questions with probabilities,
and boopd decides the classification from them (DESIGN-0011 § A System
One classifier). The state is the same five fields; the questions are
ten fixed judgments (is something removed or renamed, is a runtime
dropped, does a default change, are the notes cut off, and so on) and
two for each release-notes line, up to 20: does it describe a breaking
change, and does it ask users to change something. A truth table in
`internal/classify` turns the answers into `breaking_risk`,
`confidence` and `notes_quality`, and the lines judged yes, quoted and
cleaned, become the statements of a `high` or `medium` answer. The
questions are a versioned file (`internal/classify/questions`); its
version, `systemone-v1`, keys these classifications in place of the
prompt version, so changing a `jev` classifier from
`openai-compatible` to `systemone` asks every update again. The
endpoint is hosted, so it classifies public packages only unless the
classifier says `allow_private = true`. Pin the
model (`jev-1.14.0`): `jev-latest` moves, and the thresholds were
measured on 1.14. Jev bills input tokens only, $0.042 a million; a
classification is 850 to 1,500 tokens, about $0.00005, so the default
`max_per_day` of 500 already bounds it to about $0.03 a day, and
`max_spend_per_day` caps it in dollars whatever the count. A `529` (overloaded) moves to the
next endpoint like a `5xx`.

**Where it runs.** `ClassifyUpdate`, an activity on boopd-scan, is the
only code with egress to a model; only the scan worker mounts the
keys. `AssessWorkflow` holds the pass's requests, orders them by
findings fixed and then by repositories affected, and asks in batches
of ten. The API shows the shown classifier's answer, with any conflict
with the signals (`low` on a major update, `high` on a lockfile-only
patch); `GET /assessments/eval` reports every classifier, shadow ones
included, against the `update_type` baseline, to operators.

In the chart these are `boopd.assessment.classifiers` (with
`allowPrivate`, `maxSpendPerDay`, `inputPricePerMtok` and `outputPricePerMtok`),
`usePublic`,
`usePrivate`, `shadow`, `publicRegistries`, `maxPerDay` and
`maxInputBytes`; `security.networkPolicy.worker` renders the scan
worker's egress policy, with a rule for each endpoint's host.

### Langfuse

The `langfuse` block in `assessment` records every classifier call, shown or shadow,
in a Langfuse project (DESIGN-0014 § Pipeline 2): one trace per call,
rooted at a `generation`, with the model, tokens, cost, decision and
status and, by default, the request and the response. It has its own
exporter, always sampled, and only boopd-scan's worker builds it and
mounts its key. A Langfuse fault never fails a classification.

```hcl
assessment {
  # ...classifiers...

  langfuse {
    enabled         = true
    url             = "https://langfuse.example.com"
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

| Setting | Type | Default | Environment | Description |
| - | - | - | - | - |
| `enabled` | bool | `false` | `BOOPD_LANGFUSE_ENABLED` | Records classifier calls. Needs `assessment.enabled` and a classifier. |
| `url` | string | required when on | `LANGFUSE_BASE_URL` | Langfuse's base URL; traces go to `<url>/api/public/otel/v1/traces`. `https` unless the host is a Service in the cluster (`<svc>.<ns>.svc`). |
| `project_id` | string | required when on | `BOOPD_LANGFUSE_PROJECT_ID` | Sent as `langfuse-project-id`. |
| `public_key` | string | required for scores | `LANGFUSE_PUBLIC_KEY` | The project's public key, for the scores and datasets API. |
| `secret_key_secret_ref` | block | required when on | `LANGFUSE_SECRET_KEY` | The project's secret key, `name` and `key` of a Secret mounted on the scan worker only. |
| `capture_content` | bool | `true` | `BOOPD_LANGFUSE_CAPTURE_CONTENT` | Records each call's request (the prompt, or the System One state and questions) and response. Never more than the classifier was sent: a private package a classifier may not take has no call and no trace. |
| `environment` | string | `""` | `BOOPD_LANGFUSE_ENVIRONMENT` | The trace's `langfuse.environment`. |
| `scores` | bool | `true` | none | Pushes pull request outcomes as scores on the classifications' traces. |

An environment variable, when set, wins over the file.

## scans

The `scans` block configures `boopd-scan`'s scan Jobs and which
repositories its scan Apps scan (DESIGN-0007). It needs `security` on.
Every repository a scan App is installed on is scanned unless it is
archived, a fork (without `include_forks`) or excluded.

```hcl
scans {
  namespace       = "boopd"
  max_concurrent  = 10
  cadence         = "168h"
  pending_timeout = "5m"
  max_tarball     = "2Gi"
  include_forks   = false

  exclude {
    owners = []
    repos  = ["donaldgifford/large-fixtures"]
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `namespace` | string | required | Where scan Jobs run; a DNS label. |
| `max_concurrent` | number | `10` | Scan Jobs at once across installations: a second cap in `CapacityWorkflow` (`capacity/scans`, on the `boopd-scan` queue), separate from `runs.max_concurrent`. At least 1. |
| `cadence` | duration | `168h` | How long a repository goes without a scan when nothing is pushed, so a new scanner version is picked up. |
| `pending_timeout` | duration | `5m` | How long a scan Job's pod may stay unscheduled. |
| `settle` | duration | `60s` | How long a push waits for more before the scan starts (DESIGN-0003). |
| `min_interval` | duration | `15m` | The least time between two scans of one repository. |
| `max_tarball` | quantity | `2Gi` | The repository tarball's size cap; a larger one is skipped as `too-large`. |
| `include_forks` | bool | `false` | Scans forks too. |
| `exclude` | block | none | `owners` and `repos` (`owner/name`) never scanned, case-insensitive. |

## runner

A `runner` block, labelled with the runner's name, turns a scanner on
(DESIGN-0007 § Runner interface). `boopd-scan` knows `syft` and `trivy`
(phase `tree`, run in the scan Job over the repository) and `grype`
(phase `match`, run over stored SBOMs). Each needs `security` on.

```hcl
runner "syft" {
  image  = "ghcr.io/anchore/syft:v1.57.2@sha256:…"
  format = "cyclonedx-json"
}

runner "trivy" {
  image    = "ghcr.io/donaldgifford/boop-trivy:<version>@sha256:…"
  scanners = ["misconfig", "secret", "license"]
}

runner "grype" {
  image = "ghcr.io/anchore/grype:v0.122.1@sha256:…"

  db {
    check_every = "1h"
    max_age     = "48h"
    volume_size = "15Gi"
  }
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `image` | string | required | The scanner image, pinned by digest. |
| `phase` | string | the runner's | `tree` or `match`; it must be the runner's own. |
| `format` | string | `cyclonedx-json` for syft | The SBOM format a tree runner writes. |
| `scanners` | list of strings | `misconfig`, `secret`, `license` for trivy | For trivy: which of its scanners run. It runs offline, so use `boop-trivy` (Trivy with its checks bundle baked in); a secret's matched text is stripped before upload and never stored. |
| `db` | block | defaults | A match runner's vulnerability database: `check_every` (`1h`, how often a new build is looked for), `max_age` (`48h`, the age past which matching stops and alerts) and `volume_size` (`15Gi`, its volume). Not allowed on a tree runner. |

## source

A `source` block, labelled with the source's name, names where outside
findings and SBOMs come from (DESIGN-0008): the adapter that reads them
and how they arrive. The name is written on every finding, component
and SBOM the source records, so it comes from this file and never from
a document. `boopd-scan` is the only binary that reads sources; each
has a Temporal Schedule (`import/<name>`) on the `boopd-scan` queue that
pulls, for a pull source, and checks the source for stale findings.
Each needs `security` on.

```hcl
source "osv" {
  adapter = "osv"
  mode    = "pull"
  every   = "6h"
}

source "ci-grype" {
  adapter     = "cyclonedx"
  mode        = "push"
  stale_after = "336h"

  writer {
    issuer   = "https://token.actions.githubusercontent.com"
    audience = "boopd"
    claim    = "repository_owner"
    owners   = ["acme"]
    formats  = ["cyclonedx", "sarif"]
  }

  limits {
    max_document   = "20Mi"
    max_components = 20000
    max_findings   = 5000
    per_hour       = 600
  }
}

source "dependabot" {
  adapter = "github-dependabot"
  mode    = "pull"
  app     = "boop-scan"
  every   = "6h"
}
```

| Setting | Type | Default | Description |
| - | - | - | - |
| `adapter` | string | required | The document reader: `cyclonedx`, `spdx`, `sarif`, `boopd` (the native format), `osv` or `github-dependabot`. Only `osv` and `github-dependabot` can pull. |
| `mode` | string | required | `pull` (boopd-scan polls the adapter's API on the Schedule) or `push` (a pipeline posts documents to the push API, `boopd-scan import-api`, or runs `boopd-scan import`). `drop` is designed and not built; it fails validation. |
| `app` | string | required for `github-dependabot` | The scan App whose installations the `github-dependabot` adapter reads alerts through, one complete document per repository. It must have `role = "scan"` and `permissions` with `vulnerability_alerts = "read"`. Not allowed on any other adapter. |
| `writer` | block, repeated | none | Who may push to a push source through the push API (DESIGN-0008 § Who may push). Without one, the API refuses the source. See below. |
| `every` | duration | `1h` | The Schedule's interval: a pull, then the stale check. |
| `stale_after` | duration | `336h` (14 days) | How long a finding from this source goes unseen before it is labelled stale; the next check after that resolves it. Only a full document (one that says it carries every finding for its repository) resolves what it omits; partial ones drain this way. |
| `endpoint` | string | the adapter's | A pull adapter's API, http or https (osv: `https://api.osv.dev`). |
| `limits` | block | defaults | One document's caps: `max_document` (`50Mi`, a quantity), `max_components` (`50000`) and `max_findings` (`20000`). A document over a cap is rejected whole and recorded as `import.rejected`. `per_hour` (`600`) caps the push API's accepted documents per source per rolling hour; past it the API answers 429 with `Retry-After`. |

### writer

A `writer` names an OIDC issuer whose tokens may push to the source,
and the owners each token may write for. The push API verifies the
bearer token against the issuer's discovery document and keys, checks
`aud` against `audience`, and reads the token's `claim`: its value must
be one of `owners`. The document's repository must then belong to that
owner. A pipeline's token can write findings for its own owner's
repositories and nothing else.

| Setting | Type | Default | Description |
| - | - | - | - |
| `issuer` | string | required | The token issuer's URL, https (http only on a loopback host, for tests). GitHub Actions: `https://token.actions.githubusercontent.com`. |
| `audience` | string | required | The `aud` the token must carry. A GitHub Actions job asks for it with `core.getIDToken("<audience>")`. |
| `claim` | string | required | The token claim that names the owner, such as `repository_owner`. |
| `owners` | list of strings | required | The owners the claim may name. Compared case-insensitively. |
| `formats` | list of strings | `[<adapter>]` | The document formats this writer may push. Each must be a known adapter. |

## telemetry

The `tracing` block (DESIGN-0014 § Pipeline 1) sends OpenTelemetry spans from every
boopd process to an OTLP endpoint, such as an OpenTelemetry Collector or
Grafana Alloy in front of Tempo. Off by default: with tracing off no
exporter is built and nothing leaves the process. Spans never carry a
credential, a prompt, release notes or a model's answer.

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

    # headers_secret_ref {
    #   name = "boopd-otlp"
    #   key  = "headers"
    # }
  }
}
```

| Setting | Type | Default | Environment | Description |
| - | - | - | - | - |
| `enabled` | bool | `false` | `OTEL_TRACES_EXPORTER` (`otlp` on, `none` off) | Turns tracing on. `OTEL_SDK_DISABLED=true` turns it off whatever else says. |
| `endpoint` | string | required when on | `OTEL_EXPORTER_OTLP_ENDPOINT`, or `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` (used as it is, winning) | The OTLP endpoint, an `http` or `https` URL. With `http/protobuf`, `/v1/traces` is appended to a base endpoint. |
| `protocol` | string | `http/protobuf` | `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL` | `http/protobuf` or `grpc`. |
| `sampler` | string | `parentbased_traceidratio` | `OTEL_TRACES_SAMPLER` | `always_on`, `always_off`, `traceidratio`, `parentbased_always_on`, `parentbased_always_off` or `parentbased_traceidratio`. |
| `sampler_arg` | number | `0.1` | `OTEL_TRACES_SAMPLER_ARG` | The ratio, 0 to 1, for the ratio samplers. |
| `resource_attributes` | map(string) | `{}` | `OTEL_RESOURCE_ATTRIBUTES` (merged per key, winning) | Added to every process's resource, such as `deployment.environment`. |
| `jobs` | bool | `true` | none | Renovate and scan Jobs trace when their run is sampled. Not while `headers_secret_ref` is set: a Job pod holds only its repository token. |
| `headers_secret_ref` | block | none | `OTEL_EXPORTER_OTLP_HEADERS`, `OTEL_EXPORTER_OTLP_TRACES_HEADERS` | Headers sent with every export (`key=value`, comma separated), from a Secret, for an endpoint that wants a token. |

`OTEL_SERVICE_NAME` overrides each process's `service.name` (`boopd`,
`boopd-ingest`, `boopd-api`, `boopd-scan`, `boopd-scan-import-api`).
An environment variable, when set, wins over the file; the chart sets
none, so `extraEnv` can.

A traced Job gets the worker's resolved `endpoint` and `protocol` as
`OTEL_*` variables, with `OTEL_TRACES_SAMPLER=always_on` (its activity
already sampled). Renovate's resource carries `boop.run_id`,
`boop.repo_id` and `boop.workflow_id`, and its spans start their own
trace; boopd-scan's steps (`fetch`, `exec`, `upload`, the match and
image steps) get `TRACEPARENT` too and nest under the scan activity's
span as `boopd-scan <step>`. The Job pods must reach the endpoint: the
runs egress policy has to allow it.

## Secrets

Secrets are files, never values in this file and never environment
variables:

- Each `*_secret_ref` names a Kubernetes Secret and key. The chart mounts
  it read-only at `<secrets_dir>/<name>/<key>`: a renovate App's key and
  Redis in the worker only, a scan App's key in the scan worker only,
  the artifacts credential in the scan worker and the API, a registry's
  pull credential (`security.images`) in the scan worker only, which
  copies it into a Secret each image Job owns for its `fetch` step, the
  webhook secrets in the ingest pods only.
- Each role reads its own once at start. A missing or empty file stops
  it, naming the path.
- `boopd config validate` does not read them.
- Read values print and log as `[redacted]`.

## Chart values

`.Values.boopd` mirrors the file in camelCase. Blocks become maps, and
labelled blocks become maps keyed by label:

| boopd.hcl | Chart value |
| - | - |
| `secrets_dir` | `boopd.secretsDir` |
| `renovate.*` | `boopd.renovate.*`: `image`, `configPaths`, `sharedPreset`, `logLevel`, `dryRun`, `gitAuthor`, `global`, `redisSecretRef` |
| `runs.*` | `boopd.runs.*`: `namespace`, `pendingTimeout`, `maxConcurrent`, `hostUsers` |
| `profile "<name>"` | `boopd.profiles.<name>`: `inherit`, `sandboxed`, `unsafeExecutions`, `egressAllow`, `pod`, `renovate`; pod keys in camelCase, `toleration` blocks as `pod.tolerations` |
| `order`, `default_profile`, `unknown_profile` | `boopd.order`, `boopd.defaultProfile`, `boopd.unknownProfile` |
| `profile_rule` | `boopd.profileRules`, a list |
| `ingest.*` | `boopd.ingest.*`: `path`, `settle`, `minInterval`, `auditEvery` |
| `store` | rendered when top-level `store.enabled`: the four `*_dsn_secret_ref` blocks from `store.existingSecret` and `store.keys` (`owner`, `worker`, `ingest`, `ro`), plus `scan_dsn_secret_ref` (`store.keys.scan`) and `import_dsn_secret_ref` (`store.keys.import`) with `security.enabled`; `retention` from `boopd.store.retention` (`events`, `deliveryPayloads`, `offboarded`, `findingsResolved`, `scans`, `sbomObjects`, `scanObjects`); `artifacts` from `boopd.store.artifacts` with `security.enabled` (`bucket`, `endpoint`, `region`, `credentialsSecretRef.name`, `pathStyle`, `requestChecksum`, `responseChecksum`) |
| `security` | rendered as `enabled = true` when top-level `security.enabled`, which also runs the `boopd-scan` worker (`security.image`, at the chart's version); `effects`, `annotate` and `images` from `boopd.security` (`images`: `enabled`, `platforms`, `maxImageSize`, `maxConcurrent`, `tagTTL`, `retention`, `allow`, and the `registry` blocks as `registries` keyed by host, each with `mirror`, `credentialsSecretRef` and `private`; a null value leaves a registry out). With `images.enabled` the scan worker mounts each registry's Secret, and the chart renders the image Jobs' egress policy from `security.networkPolicy.images` (443 to public addresses by default) |
| `scans` | `boopd.scans.*`, rendered with `security.enabled`: `namespace` (empty: the release namespace), `maxConcurrent`, `cadence`, `pendingTimeout`, `settle`, `minInterval`, `maxTarball`, `includeForks`, `exclude` (`owners`, `repos`) |
| `runner "<name>"` | `boopd.runners.<name>`, rendered with `security.enabled`: `image`, `phase`, `format`, `scanners`, `db` (`checkEvery`, `maxAge`, `volumeSize`). The chart ships `syft`, `trivy` and `grype`; `trivy`'s empty image is `security.trivyImage` (boop-trivy) at the chart's version; a null value leaves a runner out |
| `security_policy "<name>"`, `policy_rule`, `default_security_policy` | `boopd.securityPolicies.<name>` (`mode`, `slots`, `reservedRoutine`, `overflow`, `minTier`, `epssPromote`, `introducesDemote`, `renovateAlerts`, `maxFindingsAge`, `maxDBAge`; a null value leaves a policy out), `boopd.policyRules` (a list of `owners`, `repos`, `policy`) and `boopd.defaultSecurityPolicy`, rendered with `security.enabled` |
| `assessment` | `boopd.assessment.*`, rendered with `security.enabled`: `enabled`, `classifiers` (by name: `provider`, `model`, `url`, `local`, `apiKeySecretRef`, `endpoints` as a list of `name`, `url`, `model`, `local`, `apiKeySecretRef`, and `use`), `usePublic`, `usePrivate`, `shadow`, `publicRegistries`, `maxPerDay`, `maxInputBytes`, and `langfuse` (`enabled`, `url`, `projectId`, `publicKey`, `secretKeySecretRef`, `captureContent`, `environment`). Only the scan worker mounts the classifiers' keys and the Langfuse key, and only its policy reaches Langfuse |
| `telemetry.tracing` | `boopd.telemetry.tracing.*`, rendered when `enabled`: `endpoint` (required), `protocol`, `sampler`, `samplerArg`, `resourceAttributes`, `jobs`, `headersSecretRef`. The worker, ingest, the API, the scan worker and import-api mount the headers Secret; their policies and the UI's reach the endpoint, and the Renovate and scan Job classes' too while `jobs` is on with no `headersSecretRef`. With `prometheusRule.enabled`, `BoopdTraceExportFailing` fires on 15 minutes of failed or dropped spans |
| `source "<name>"` | `boopd.sources.<name>`, rendered with `security.enabled`: `adapter`, `mode`, `every`, `staleAfter`, `endpoint`, `app`, `writers` (a list of `issuer`, `audience`, `claim`, `owners`, `formats`), `limits` (`maxDocument`, `maxComponents`, `maxFindings`, `perHour`). A null value leaves a source out. Top-level `importApi.enabled` runs the push API, `boopd-scan import-api` ([api.md](api.md#the-push-api)) |
| `api` | rendered when top-level `api.enabled`: `auth` from `boopd.api.auth` (`issuer`, `audience`, `nameClaim`, `groupsClaim`), `status_public` from `boopd.api.statusPublic`; `authz_file` is always `/etc/boopd/authz.yaml`, mounted from `api.authz` |
| `sandbox` | top-level `sandbox.*`, rendered when `sandbox.enabled`: `runtimeClass`, `serviceAccount.name`, `nodeSelector`, `tolerations` (the `toleration` blocks), `egressAllow`, `floorMode`, `floorAdd`, `tokenPermissions`, `pendingTimeout`, `checkRuntimeClass` |
| `app "<name>"` | `boopd.apps.<name>`: `role` (a `scan` App's key is mounted in the scan worker only, a `renovate` App's in the worker only), `endpoint`, `appId`, `installations`, `cadence`, `scheduleCadence`, `permissions`, `privateKeySecretRef`, `discovery`, `budget`, `webhook` (`bot`, `secretRef`) |

What the chart adds:

- **Empty values:** a key that is absent, null, `""` or an empty list is
  left out of the file, so boopd's default applies.
- **`runs.namespace`:** empty means the release namespace.
- **The `redis` subchart (on by default):**
  - `redisSecretRef` defaults to the subchart's `<release>-redis-auth`
    Secret;
  - with `redis.auth.existingSecret`, the file gets `redis_url` for the
    subchart's Service and `redis_password_secret_ref` for that Secret
    instead (the chart README's "GitOps installs");
  - `global.redisPrefix` defaults to the prefix its ACL user is limited to.
- **Chart defaults that differ from the file's:** `runs.maxConcurrent` is
  20, and the chart ships the four example profiles (`baseline`, `node`,
  `python`, `strict`).
- **Removed values:** a removed value fails the render with what to use
  instead. `boopd.renovate.configPath` became `configPaths` after v0.1.0.
  `resourceQuota.enabled` went after v0.2.1: the runs quota renders
  whenever `runs.maxConcurrent > 0`.
- **The runs quota's `pods`:** `runs.maxConcurrent`, plus, when the runs
  share the release namespace, each Deployment's replicas with one
  rolling-update surge pod (worker, redis, ingest, api, ui), the migrate
  hook's pod with `store.enabled`, the setup Job's pod with
  `store.setup.enabled`, and `resourceQuota.extraPods` for pods
  the chart does not manage there, such as a CNPG instance. With
  `security.enabled` the scan worker and the push API count the same
  way, and when the scan namespace is the runs namespace (the default)
  so do boopd-scan's Jobs: `scans.maxConcurrent` (10 when unset) scan
  and image Jobs, a database or match Job per runner with a database,
  an effects match Job with effects on, and the volume bind Jobs
  (`security.vulnDB.bindJob`). A pod past the quota is refused, so an
  undercount stalls runs or a rollout.
- **The sandbox:** `sandbox.enabled` also renders the `boopd-sandbox`
  ServiceAccount (`sandbox.serviceAccount.create`), an egress policy per
  sandboxed profile for `networkPolicies.provider` (`cilium`,
  `kubernetes` or `vpc-cni`, with `sandbox.egress.*` for the last two),
  and the RuntimeClass check's RBAC (`sandbox.checkRuntimeClass`).
  `sandbox.overhead` is added per run to the runs quota's cpu and memory
  entries. None of these are in the file.
- **The ingest role:** the top-level `ingest.*` values (not in the file)
  run `boopd ingest` and expose `boopd.ingest.path`. `ingest.enabled`
  fails the render without an App `webhook` block, and only the ingest
  pods mount the webhook Secrets. [webhooks.md](webhooks.md) walks
  through it.
- **The store's migrate hook:** `store.enabled` runs `boopd migrate`
  before the roles roll. The hook carries its own copy of the file.
  `store.migrate.hook` picks how:
  - `helm` (the default): a pre-install and pre-upgrade hook;
  - `argocd`: an Argo CD `PreSync` hook;
  - `argocd-sync`: an Argo CD `Sync` hook at `store.migrate.syncWave`
    (default `-1`), with its copy of the file one wave earlier. Use it
    with the setup Job, which `PreSync` would run ahead of.
- **The store setup Job:** `store.setup.enabled` (off by default) creates
  the store's database and roles on an external Postgres, so nobody runs
  role SQL by hand. [External Postgres on RDS](#external-postgres-on-rds)
  walks through it. None of `store.setup.*` is in the file.
- **One DSN per role:** each pod mounts only its own key of
  `store.existingSecret`:
  - the worker: `worker-dsn`;
  - ingest: `ingest-dsn`;
  - the API: `ro-dsn`;
  - the hook: `owner-dsn`;
  - with `security.enabled`, the scan worker: `scan-dsn`, and the push
    API: `import-dsn`.

  The API's `ro-dsn` connects as `boopd_ro`, which is read-only at the
  role, so any instance serves it. With CNPG, point it at the `-ro`
  Service only when the cluster has replicas: `-ro` selects replicas and
  has no endpoints on a single instance. Use `-r` (any instance) or
  `-rw` there.
- **The API role:** the top-level `api.*` values run `boopd api`, and
  `api.authz` becomes the authz file. It fails the render without
  `store.enabled` and `boopd.api.auth`. [api.md](api.md) walks through
  it.
- **Security:** the top-level `security.*` values (not in the file)
  run the `boopd-scan` worker with its image, replicas and resources,
  render its Role in the scan namespace, the grype database volume and
  a Job that binds it at install (`security.vulnDB`), the scan Jobs'
  NetworkPolicies and the scan worker's own (`security.networkPolicy`),
  and with `security.artifactsSecret.create` the artifacts credential's
  Secret in the release and the scan namespace. It fails the render
  without `store.enabled` and `boopd.store.artifacts.bucket`. The scan worker
  mounts the scan Apps' keys, `scan-dsn`, the artifacts credential, the
  image-effects pull credentials and the classifiers' keys; the API
  mounts the artifacts credential too. `importApi.*` runs the push API
  and needs `security.enabled`. [scanning.md](scanning.md) walks
  through it.
- **The UI:** the top-level `ui.*` values run `boopd-ui`, which reads
  env, not this file. It fails the render without `api.enabled` and its
  sign-in settings (`publicURL`, `existingSecret`, `oidc.issuer`).
  [ui.md](ui.md) walks through it.

## External Postgres on RDS

The chart runs no database. With CloudNativePG the operator creates the
roles; on an external Postgres such as Amazon RDS, the chart's setup Job
does (`store.setup.*`, IMPL-0008). This section is the Argo CD and RDS
setup end to end; the same values work with plain Helm.

### The four DSNs

`store.existingSecret` holds one DSN per role, and each pod mounts only
its own key:

| Key | Role | Read by | Through RDS Proxy? |
| - | - | - | - |
| `owner-dsn` | `boopd_owner` | the migrate Job, `boopd store rebuild` | no: the instance endpoint |
| `worker-dsn` | `boopd_worker` | the worker | yes, with `default_query_exec_mode=exec` |
| `ingest-dsn` | `boopd_ingest` | ingest | yes, with `default_query_exec_mode=exec` |
| `ro-dsn` | `boopd_ro` | the API | no: the instance endpoint or a reader |
| `scan-dsn` | `boopd_scan` | the scan worker, with `security.enabled` | untested behind the proxy: the instance endpoint |
| `import-dsn` | `boopd_import` | the push API, with `security.enabled` | untested behind the proxy: the instance endpoint |

- **`sslmode=require`** on every DSN: RDS sets `rds.force_ssl=1`.
- **Owner and read-only connect directly.** `boopd migrate` holds a
  session advisory lock for the whole run, and the API sets
  `default_transaction_read_only` and `statement_timeout` when it
  connects. Both pin an RDS Proxy connection to one client, which
  defeats the proxy.
- **Worker and ingest may go through RDS Proxy** when the DSN carries
  `default_query_exec_mode=exec`. pgx's default mode prepares
  statements, which pins; `simple_protocol` interpolates parameters into
  the SQL text, so a large value passes the proxy's 16 KB statement
  limit and pins too. `exec` does neither.
- **Give proxied roles a `statement_timeout`.** RDS Proxy does not
  forward Postgres `CancelRequest`, so a client that gives up on a query
  cannot stop it; only a server-side timeout does. Set
  `store.setup.statementTimeout.worker` and `.ingest` (for example
  `30s`), which the setup Job applies with `ALTER ROLE … SET`.

A worker DSN through the proxy looks like:

```text
postgres://boopd_worker:<password>@<proxy endpoint>:5432/boopd?sslmode=require&default_query_exec_mode=exec
```

Percent-encode the password in a DSN; generated passwords contain
characters a URL reserves.

### The Secrets

All of them come from outside the chart, which generates no password
(Argo CD renders with `helm template`, where a generated value would
change on every sync). With External Secrets Operator and one Secrets
Manager secret per role, as JSON `{"username","password"}`:

| Secret | Keys | For |
| - | - | - |
| the admin's (`store.setup.admin.existingSecret`) | `username`, `password` | the setup Job: on RDS, the master user |
| one per role (`store.setup.roles.<role>.existingSecret`) | `username`, `password` | the setup Job |
| `store.existingSecret` | `owner-dsn`, `worker-dsn`, `ingest-dsn`, `ro-dsn`, and with security `scan-dsn`, `import-dsn` | migrate, the worker, ingest, the API, the scan worker, the push API |

The role names are fixed by the migrations: `boopd_owner`,
`boopd_worker`, `boopd_ingest` and `boopd_ro`, and with
`security.enabled` `boopd_scan` and `boopd_import`
(`store.setup.roles.scan` and `.import`; [scanning.md](scanning.md#3-create-the-database-roles)). Each role Secret's
`username` must be its role's name; the Job stops before any SQL when
one is not, which catches a Secret wired to the wrong role. The key
names are configurable (`usernameKey`, `passwordKey`).

All of these Secrets must exist before the setup Job's wave. Give the
ExternalSecrets an earlier sync wave than `store.setup.syncWave`.

### The values

```yaml
store:
  enabled: true
  existingSecret: boopd-store
  migrate:
    hook: argocd-sync   # a Sync hook, after the setup Job
    syncWave: -1        # its ConfigMap syncs at -2
  setup:
    enabled: true
    host: boopd.abc123.us-east-1.rds.amazonaws.com  # the instance, never the proxy
    port: 5432
    database: boopd
    sslmode: require
    admin:
      existingSecret: boopd-db-admin
    roles:
      owner: {existingSecret: boopd-db-owner}
      worker: {existingSecret: boopd-db-worker}
      ingest: {existingSecret: boopd-db-ingest}
      ro: {existingSecret: boopd-db-ro}
    statementTimeout:
      worker: 30s       # for roles behind RDS Proxy
      ingest: 30s
    rotation: ""        # change it after a password rotation
    syncWave: -3
```

`just helm-test` renders these values (`tests/values/store-setup.yaml`).

### What the Job does

It connects to `adminDatabase` (`postgres`) on the instance as the
admin and runs `files/store-setup.sql`. On RDS the master user is not a
superuser; it is a member of `rds_superuser` with CREATEROLE and
CREATEDB, and that is all the SQL needs. Every step is safe to repeat:

1. creates the four roles when missing, as `LOGIN NOCREATEROLE
   NOCREATEDB`, and refuses a role of one of those names that is a
   superuser;
2. sets each role's password from its Secret, on every run;
3. sets `default_transaction_read_only = on` and the `statement_timeout`
   on `boopd_ro` (migration 0003 only warns when it cannot), and the
   worker's and ingest's `statement_timeout` when set, resetting them
   when empty;
4. creates the database when missing. RDS may already have created it
   from the instance's `database_name`;
5. grants itself `boopd_owner` with SET and without INHERIT, which
   PostgreSQL 16 and later require before changing ownership, and gives
   the database to `boopd_owner`.

The pod runs as a non-root user on a read-only root filesystem with all
capabilities dropped, mounts no ServiceAccount token, and holds the
credentials only as env from the Secrets. With `networkPolicies.enabled`
it reaches only DNS and TCP `store.setup.port`, or the rules in
`store.setup.networkPolicy.egress` when that is set.

### When it runs

| `store.migrate.hook` | The setup Job is | Runs |
| - | - | - |
| `helm` | a pre-install and pre-upgrade hook, ahead of migrate | on every install and upgrade |
| `argocd-sync` | a plain Job at `store.setup.syncWave` | once per change |
| `argocd` | not rendered: the render fails | - |

Under `argocd-sync` the order of one sync is: the setup Job (wave
`-3`), the migrate ConfigMap (`-2`), the migrate Job (`-1`), then the
workloads (wave 0, with no annotation). Argo CD waits for each wave to
be healthy, and a Job is healthy when it completes, so a failed setup
stops the sync before migrate.

The Job's name ends in a hash of its own spec: the script and SQL, the
image, the host and database, the Secret names and keys, the timeouts,
the resources and `store.setup.rotation`. A sync that changes none of
them leaves the finished Job alone; one that changes any renders a new
Job, and pruning removes the old one. A chart release on its own does
not change the name. The Job sets no `ttlSecondsAfterFinished`: Argo CD
would see a deleted Job as missing and run it again.

`PreSync` (`hook: argocd`) cannot work with the setup Job, because
Argo CD finishes `PreSync` before it applies any plain resource; the
migration would run before the roles exist.

The release namespace must exist before wave `-3`: set
`CreateNamespace=true` on the Application, or create it yourself. The
chart's own `namespace.create` syncs at wave 0, after the Job.

### When the Job fails

A failed setup Job stops the sync before migrate, and its pod's log
says why: a role Secret with the wrong username, an input that is
missing, the instance not answering within `waitTimeoutSeconds`, or the
SQL error.

Under `argocd-sync` the fix decides what happens next:

- **A fix in the values** (the host, a Secret's name, a timeout) changes
  the Job's spec, so its name: the next sync runs a new Job.
- **A fix outside them** (a Secret's content, a security group, the
  ExternalSecret arriving late) changes nothing Argo CD can see. The
  failed Job keeps its name and is not run again. Change
  `store.setup.rotation`, or delete the failed Job, and sync.

With pruning off, each new name leaves the previous Job and ConfigMap
behind; delete them by hand.

### Rotating a password

1. Rotate the secret in Secrets Manager and let External Secrets update
   the role's Secret and the DSN Secret.
2. Change `store.setup.rotation` (a date works). The next sync runs a
   new setup Job, which sets the role's password.
3. Restart that role's pods so they read the new DSN.

Between steps 1 and 2 the DSN holds a password the role does not have
yet: running connections carry on, new ones fail until the Job has run.
Rotate in a quiet window, or run steps 1 and 2 in one sync.

### What it does not do

- **Passwords in the server log:** `ALTER ROLE … PASSWORD` carries the
  password in the statement. The SQL turns `log_statement` off for its
  session where the admin may; on stock PostgreSQL a non-superuser may
  not, and the run continues. If the instance logs DDL
  (`log_statement` at `ddl` or `all` in the parameter group), expect the
  statements in the log, and restrict who reads it.
- **Certificate verification:** `store.setup.sslmode` goes up to
  `require`, which encrypts without checking the server's certificate.
  `verify-ca` and `verify-full` need the RDS CA bundle in the pod, which
  the Job cannot mount yet, so the schema refuses them.
- **PostgreSQL before 16:** the SQL stops at its first statement with
  "the store setup needs PostgreSQL 16 or later".
- **Roles somebody else created:** changing a role's password or
  settings needs ADMIN OPTION on it. A role created by hand under
  another user fails the Job with a permission error; its creator can
  `GRANT <role> TO <admin> WITH ADMIN OPTION`.
- **An existing schema:** `ALTER DATABASE … OWNER` does not reassign
  tables. Moving an install whose tables another role owns is a manual
  `REASSIGN OWNED`.
- **`CONNECT`:** the database keeps `PUBLIC`'s default `CONNECT`.
- **The instance, RDS Proxy, Secrets Manager and ExternalSecrets:** the
  deploying repository owns them.

## Validation

Load fails, listing every problem, when:

- **renovate:**
  - `image` is not pinned by digest;
  - a `config_paths` entry is empty, absolute, unclean, outside the
    repository or repeated, or the list is longer than 16;
  - `shared_preset` names a `.json5` file, or a GitHub-hosted file that is
    not `.json`;
  - an option in `global` or a profile's `renovate` block is forbidden or
    null, or `customEnvVariables` is not a map of strings.
  - `redis_url` is not a `redis://` or `rediss://` URL with a host,
    carries a password, or is set with `redis_secret_ref`;
  - `redis_password_secret_ref` is set without `redis_url`.
- **Enum values:** `log_level`, `dry_run` or `discovery.probe` is outside
  its set.
- **Durations:** a duration does not parse or is not positive
  (`ingest.settle` and `ingest.min_interval` may be zero; `audit_every`
  is at least `1m`).
- **ingest:** `path` is not a clean absolute URL path.
- **webhook:** `bot` is set but empty.
- **Secret refs:** a name is not a DNS subdomain, or a key is not a valid
  Secret key.
- **runs:** `namespace` is not a DNS label, or `max_concurrent` is
  negative.
- **Profiles:**
  - a profile is declared twice or inherits in a cycle;
  - `order` misses a profile or repeats one;
  - any profile reference (`order`, `default_profile`, `unknown_profile`,
    `inherit`, `profile_rule.profile`) names a profile not declared;
  - a quantity does not parse, or `termination_grace_period_seconds` is
    negative;
  - a `profile_rule` has neither `extends` nor `managers`.
- **Apps:**
  - there is no `app`;
  - two apps share a name or an `app_id`;
  - an `app_id` or installation id is not a positive whole number;
  - `endpoint` is not https.
- **budget:** `reserve_fraction` is outside 0 to 0.5, `max_concurrent_runs`
  is negative, or `default_estimate` has an unknown resource or a value
  that is not positive.
- **Sources:**
  - a `source` is declared twice, without `security` on, with a name
    that is not a DNS label or that is a runner's (`syft`, `trivy`,
    `grype`);
  - `adapter` is unknown, `mode = "pull"` names an adapter that cannot
    pull, or `mode = "drop"`;
  - `endpoint` is not an http or https URL;
  - `max_document` is not a positive quantity, or `max_components`,
    `max_findings` or `per_hour` is below 1;
  - a `writer` is on a source that is not pushed, its `issuer` is not
    https (or http on loopback), its `audience`, `claim` or `owners` is
    empty, or a `formats` entry is not a known adapter;
  - `app` is on an adapter other than `github-dependabot`, or a
    `github-dependabot` source has none, or names an App that is not
    declared, is not `role = "scan"` or lacks `vulnerability_alerts =
    "read"`.
