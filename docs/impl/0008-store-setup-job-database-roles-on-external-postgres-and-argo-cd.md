---
id: IMPL-0008
title: "Store setup Job: database roles on external Postgres and Argo CD sync ordering"
status: In Progress
author: Donald Gifford
created: 2026-12-03
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0008: Store setup Job: database roles on external Postgres and Argo CD sync ordering

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Findings (2026-12-03)](#findings-2026-12-03)
  - [The chart today](#the-chart-today)
  - [The roles today](#the-roles-today)
  - [Postgres and psql behaviour the SQL must respect](#postgres-and-psql-behaviour-the-sql-must-respect)
  - [Argo CD behaviour the Job relies on](#argo-cd-behaviour-the-job-relies-on)
- [Findings (Phase 1)](#findings-phase-1)
- [Findings (Phases 2 and 3)](#findings-phases-2-and-3)
- [Findings (Phases 4 and 5)](#findings-phases-4-and-5)
- [Design summary](#design-summary)
  - [Values](#values)
  - [How it renders](#how-it-renders)
  - [What the Job runs](#what-the-job-runs)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: The setup SQL, proved against Postgres 18 as an RDS-like admin](#phase-1-the-setup-sql-proved-against-postgres-18-as-an-rds-like-admin)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: The setup Job in the chart](#phase-2-the-setup-job-in-the-chart)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: Migrate as an Argo CD Sync hook](#phase-3-migrate-as-an-argo-cd-sync-hook)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: Chart e2e in k3d](#phase-4-chart-e2e-in-k3d)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
  - [Phase 5: Documentation](#phase-5-documentation)
    - [Tasks](#tasks-4)
    - [Success Criteria](#success-criteria-4)
  - [Phase 6: PR, release and the first real sync](#phase-6-pr-release-and-the-first-real-sync)
    - [Tasks](#tasks-5)
    - [Success Criteria](#success-criteria-5)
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

Add an opt-in setup Job to `charts/boopd` that connects to an external
Postgres as the instance's admin and creates or updates the store's
database and its four roles, so nobody runs role SQL by hand. Add an
Argo CD mode that runs `boopd migrate` after that Job instead of in
`PreSync`.

The target is EKS with Argo CD against Amazon RDS for PostgreSQL 18, one
instance per app, with credentials from AWS Secrets Manager through
External Secrets Operator (ESO). Baseline: chart and binary `v0.14.4`.

**Implements:** no DESIGN of its own. It amends DESIGN-0004 § Chart and
§ Database roles, and IMPL-0005 OQ8 ("the operator creates the roles"):
that stays the default, and the Job is the opt-in alternative. The
repo-guardian half of the same request is done in that repository and is
not part of this plan.

<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- `store.setup.*` values, off by default, in `values.yaml` and
  `values.schema.json`.
- The setup SQL and its wrapper script as chart files, run with `psql`
  from a pinned `postgres` image.
- The setup Job, its ConfigMap and its NetworkPolicy; the runs quota's
  pod count.
- A new `store.migrate.hook` mode that makes migrate an Argo CD `Sync`
  hook at a wave after the setup Job. `helm` and `argocd` keep working.
- An integration test against `postgres:18` as a
  `NOSUPERUSER CREATEROLE CREATEDB` admin, and a k3d chart e2e.
- helm-unittest suites, `docs/config.md`, the chart README, an
  "external Postgres on RDS" section, DESIGN-0004 and CLAUDE.md notes.
- One PR labelled `minor`, with the operator's values in its
  description.

<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- repo-guardian's chart and docs.
- Running Postgres from the chart, CNPG resources, or creating the RDS
  instance, RDS Proxy, Secrets Manager secrets or ExternalSecrets. The
  deploying repository owns those.
- Generating passwords. Every password comes from an existing Secret;
  the chart uses neither `randAlphaNum` nor `lookup` here.
- Restarting pods after a rotation, or keeping the DSN Secret and the
  role's password in step. The docs describe the order of operations.
- Adopting a database whose objects are owned by another role.
  `ALTER DATABASE … OWNER` does not reassign tables; an install that
  already has roles keeps managing them as it does today.
- Changing migrations. `0003_grants.sql` keeps its warn-only
  `ALTER ROLE boopd_ro SET …` block.
- Running Argo CD in CI (OQ13).

<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Findings (2026-12-03)

Read from the worktree at `40626cf` before writing the phases.

### The chart today

- `templates/migrate-job.yaml` renders a ConfigMap (weight -10) and a
  Job (weight 0) with `store.enabled`. `boopd.migrate.hook` in
  `_helpers.tpl` turns `store.migrate.hook` into annotations: `helm`
  gives `pre-install,pre-upgrade`; `argocd` gives a `PreSync` hook with
  `BeforeHookCreation`. Argo CD also maps Helm's pre-install and
  pre-upgrade hooks to `PreSync`.
- `PreSync` finishes before any plain resource is applied. A setup Job
  that is a plain resource can therefore never run before a `PreSync`
  migrate, whatever its wave. This is why migrate needs a `Sync` mode.
- The migrate pod uses the chart's `podSecurityContext` and
  `securityContext` (uid 65532, read-only root filesystem, all
  capabilities dropped, RuntimeDefault seccomp) and
  `automountServiceAccountToken: false`. The setup pod can reuse both.
- `boopd.role.labels` includes `helm.sh/chart` and
  `app.kubernetes.io/version`. Both change on every release. A Job's pod
  template is immutable, so a plain Job that keeps its name across
  releases must not carry them in the pod template.
- `templates/networkpolicy.yaml` gives the migrate pod DNS plus
  `store.networkPolicy.rw` when `networkPolicies.enabled`.
- `templates/resourcequota.yaml` counts the migrate pod in the runs
  quota when the runs share the release namespace.
- `just helm-test` already fails on an unstable render
  (`helm-template-stable`), which is the GitOps guard this work relies
  on.

### The roles today

- The only role SQL is in `internal/store/storetest/storetest.go` and
  `test/e2e/store_test.go`: four `CREATE ROLE … LOGIN PASSWORD`
  statements and `ALTER DATABASE boopd OWNER TO boopd_owner`, run as the
  container's superuser.
- Both pin `postgres:17.12-alpine`, as do `justfile` and three jobs in
  `ci.yml`.
- Migrations grant by name to `boopd_worker`, `boopd_ingest` and
  `boopd_ro` (`0003`, `0004`, `0006`). `boopd_owner` is not named in
  any migration; it is whoever `owner-dsn` connects as.
- Inside the database the Job has nothing to grant. The migrations do
  `GRANT USAGE ON SCHEMA public` and the table grants, and `public` is
  owned by `pg_database_owner` since PG 15, so the database's owner can
  create in it. `CONNECT` comes from `PUBLIC` (OQ10).
- `internal/store/open.go` sets `default_transaction_read_only` and
  `statement_timeout` as connection runtime parameters for the API. That
  is why `ro-dsn` cannot go through RDS Proxy (it pins), and why 0003's
  warning has been harmless so far.

### Postgres and psql behaviour the SQL must respect

- psql does not expand `:'name'` inside a dollar-quoted body. A `DO`
  block can create a role whose name is a literal in the file, but it
  cannot take a password or a database name from a psql variable. So:
  - role creation: `DO` blocks with the fixed names;
  - passwords: top-level `ALTER ROLE <name> PASSWORD :'<var>'`;
  - the database: `SELECT format('CREATE DATABASE %I', :'db') WHERE NOT
    EXISTS (…) \gexec`, since `CREATE DATABASE` cannot run in a `DO`
    block or a transaction.
- On PG 16 and later a CREATEROLE user gets ADMIN OPTION on the roles it
  creates, without SET or INHERIT. `ALTER DATABASE … OWNER TO
  boopd_owner` needs the admin to own the database, hold CREATEDB, and
  be able to `SET ROLE boopd_owner`. So the Job runs `GRANT boopd_owner
  TO CURRENT_USER WITH SET TRUE, INHERIT FALSE` first.
- After the first run the admin no longer owns the database, so a
  second `ALTER DATABASE … OWNER` would fail. The statement runs only
  when the owner differs (`\gexec` on a `pg_database` lookup).
- `ALTER ROLE … PASSWORD` and `ALTER ROLE … SET` need ADMIN OPTION on
  the role. A role somebody else created by hand fails here with a clear
  error; the fix is for its creator to grant ADMIN to the admin.
- `ALTER ROLE … PASSWORD '<plain>'` puts the password in the statement
  text. An instance with `log_statement` at `ddl` or `all` logs it
  (OQ6).

### Argo CD behaviour the Job relies on

- A plain Job is healthy once it completes, and Argo CD waits for a
  wave to be healthy before applying the next. A failed setup Job stops
  the sync before migrate.
- An unchanged, completed Job is left alone on re-sync. A Job deleted by
  `ttlSecondsAfterFinished` is seen as missing and re-created, so the
  Job sets no TTL.
- A changed pod template under the same name fails to apply. The name
  therefore carries a hash of everything that can change in the Job
  (OQ5).

These three are asserted by unit tests on the rendered manifests only;
the behaviour itself is checked by a human in Phase 6.

## Findings (Phase 1)

From `internal/store/setup_integration_test.go` on `postgres:18.4`, as
an admin created `NOSUPERUSER CREATEROLE CREATEDB`.

- **OQ6, `log_statement`:** a non-superuser admin may not set it.
  `log_statement` is a superuser-only parameter, so the SQL's attempt
  ends in `NOTICE: log_statement not changed: permission denied to set
  parameter "log_statement"` and the run continues. On stock PostgreSQL
  the plain password therefore reaches the log whenever the instance
  logs DDL. Whether the RDS master user (through `rds_superuser`) may
  set it is recorded in 6.4. Until then, treat an instance with
  `log_statement` at `ddl` or `all` as logging these statements.
- **OQ12, the admin's membership:** after a run the admin holds two
  grants on `boopd_owner`: the one creation gives it (ADMIN OPTION, no
  SET, no INHERIT, granted by the bootstrap superuser) and the Job's own
  (SET, no INHERIT, granted by the admin). On the other three roles it
  holds only the first. A second run adds nothing.
- **Role attributes:** the SQL asserts `LOGIN NOCREATEROLE NOCREATEDB`
  and refuses a role that is already a superuser. It cannot write
  `NOSUPERUSER`, `NOREPLICATION` or `NOBYPASSRLS`: only a superuser may
  name those attributes in `ALTER ROLE`, even to turn them off.
- **Passwords:** the SQL reads them with psql's `\getenv` (psql 15 and
  later) rather than taking `-v` arguments, so they are in no argument
  list. Quotes, backslashes, `$`, `%`, backticks, spaces and SQL comment
  marks all survive.
- **The pod's constraints:** the script and psql run as uid 65532 on a
  read-only root filesystem with all capabilities dropped and a tmpfs
  at `/tmp` as `HOME`, so the chart's existing security contexts fit
  the `postgres` image unchanged.
- **Loopback is trusted in the image:** the `postgres` image's
  `pg_hba.conf` trusts 127.0.0.1, so the test reaches the server on its
  container address, where passwords are checked.

## Findings (Phases 2 and 3)

- **Renders against `v0.14.4` (2.9):** with `store.setup.enabled:
  false`, `helm template` of the branch is byte-identical to the chart
  at tag `v0.14.4` for the default values, `ci/ci-values.yaml` and
  every file under `tests/values/` that existed at the tag (`example`,
  `existing-secret`, `ingest`, `sandbox-enforce`, `sandbox-report`,
  `store-api-ui`), each with `store.migrate.hook` at `helm` and at
  `argocd`: 16 renders, no difference. The redis password was pinned
  with `tests/values/existing-secret.yaml`, since the chart generates it
  per render otherwise.
- **The hash covers the Job's whole `spec`:** `boopd.storeSetup.spec`
  renders the Job's `spec` once with an empty ConfigMap name for the
  hash and once with the real name. The two files enter as a
  `checksum/setup` pod annotation and `rotation` as
  `boopd.dev/rotation`, so nothing has to be listed by hand. The unit
  tests pin the baseline name and show it unchanged by a chart release,
  `replicaCount`, `config.logLevel` and `store.migrate.backoffLimit`,
  and changed by `rotation`, the image tag, a role's Secret, a
  statement timeout and the resources.
- **The release name is in the hash,** through the pod's selector
  labels. Two releases of the chart get different Job names.
- **Name length:** the base is `<fullname cut to 42>-store-setup`, so
  the hashed name is at most 63 characters.
- **The guards live in `boopd.storeSetup.validate`,** included by the
  setup template, not in `boopd.roles.validate`: they only matter when
  the Job renders.
- **The unit tests pin the baseline hash.** A change to
  `files/store-setup.sh` or `files/store-setup.sql` changes it, and the
  suite then fails until the new value is written into
  `tests/store_setup_test.yaml`. That is deliberate: it makes "this
  change re-runs the Job on every install" visible in review.

## Findings (Phases 4 and 5)

- **The e2e (Phase 4):** `TestChart_StoreSetup` passes in k3d in `helm`
  mode with `networkPolicies.enabled`. The first install runs the setup
  hook before the chart's NetworkPolicies exist (they are not hooks);
  the rotation's `helm upgrade` runs it again under its own policy,
  which k3s enforces. The test's Postgres starts with
  `--auth-host=scram-sha-256`, because a port-forward arrives on
  loopback, which the image trusts by default. The full `just e2e`
  suite passes with it (22 tests).
- **Chart review (the `helm:chart-reviewer` agent):** it confirmed by
  rendering that the feature is off by default, that no password is in a
  manifest, an argument or the Job's log, and that the name is stable
  across chart versions. Acted on:
  - the SQL now refuses PostgreSQL before 16 with a message, before
    anything changes (`GRANT … WITH SET` is 16 syntax). No test runs
    against an older server;
  - Secret names and keys are quoted in the Job's env;
  - the setup pod's default egress rule follows `store.setup.port`;
    `store.setup.networkPolicy.egress` is empty by default and replaces
    the rule when set;
  - the schema allows `sslmode` up to `require` only. `verify-ca` and
    `verify-full` need a CA bundle in the pod, which the Job cannot
    mount; that is a follow-up if the deploying repository wants it;
  - a failed Job is not re-run by Argo CD when the fix is outside its
    spec (a Secret's content, the network), because its name does not
    change. `docs/config.md` § "When the Job fails" gives the recovery:
    change `store.setup.rotation` or delete the Job.
- **Review points left as they are:**
  - the pod's hardening comes from the chart-wide `podSecurityContext`
    and `securityContext`, as the migrate Job's does. Loosening those
    values loosens this pod too;
  - with `namespace.create`, the Namespace syncs at wave 0, after the
    Job. The Application needs `CreateNamespace=true`, as it already
    did for the `PreSync` migrate hook;
  - the password in the server log (OQ6), as decided.

## Design summary

The open questions were answered on 2026-12-04; the decisions are under
[Resolved Questions](#resolved-questions).

### Values

```yaml
store:
  migrate:
    hook: helm            # helm | argocd | argocd-sync (new)
    syncWave: -1          # argocd-sync only; the ConfigMap is one lower
  setup:
    enabled: false
    image:
      repository: postgres
      tag: "18.4"         # pinned; digest optional
      digest: ""
      pullPolicy: IfNotPresent
    host: ""              # the instance endpoint, never RDS Proxy
    port: 5432
    database: boopd
    adminDatabase: postgres
    sslmode: require
    admin:
      existingSecret: ""
      usernameKey: username
      passwordKey: password
    roles:                # names are fixed; the Secret's username is checked
      owner: {existingSecret: "", usernameKey: username, passwordKey: password}
      worker: {existingSecret: "", usernameKey: username, passwordKey: password}
      ingest: {existingSecret: "", usernameKey: username, passwordKey: password}
      ro: {existingSecret: "", usernameKey: username, passwordKey: password}
    statementTimeout:     # role-level; empty leaves the role alone
      worker: ""
      ingest: ""
      ro: 5s
    rotation: ""          # bump to re-run after a password rotation
    syncWave: -3          # argocd-sync only
    backoffLimit: 3
    activeDeadlineSeconds: 300
    waitTimeoutSeconds: 120
    resources: {}
    networkPolicy:
      egress:
        - ports:
            - {port: 5432, protocol: TCP}
```

### How it renders

| `store.migrate.hook` | Setup Job | Migrate Job |
| --- | --- | --- |
| `helm` | Helm `pre-install,pre-upgrade` hook, weights -30 (ConfigMap) and -20 (Job), `before-hook-creation`, fixed name | unchanged: weights -10 and 0 |
| `argocd` | render fails with `store.setup.enabled` (OQ11) | unchanged: `PreSync` |
| `argocd-sync` | plain ConfigMap, NetworkPolicy and Job at `store.setup.syncWave`, name `<fullname>-store-setup-<hash>`, no TTL | `Sync` hook, `BeforeHookCreation`, ConfigMap at `syncWave - 1`, Job at `syncWave` |

The workloads keep no wave annotation, so they sync at wave 0, after
both Jobs. A default install renders exactly as before.

```mermaid
flowchart TD
    eso["ExternalSecrets (deploying repo)<br/>admin, four role Secrets, DSN Secret"] --> setupcm
    subgraph w3["wave -3: plain resources"]
        setupcm["ConfigMap boopd-store-setup-HASH<br/>setup.sql, setup.sh"] --> setupjob["Job boopd-store-setup-HASH<br/>psql as the admin"]
        setupnp["NetworkPolicy store-setup"] --> setupjob
    end
    subgraph w2["wave -2 and -1: Sync hooks"]
        migcm["ConfigMap boopd-migrate<br/>boopd.hcl copy"] --> migjob["Job boopd-migrate<br/>boopd migrate as boopd_owner"]
    end
    subgraph w0["wave 0: the release"]
        roles["worker, ingest, api, ui Deployments"]
    end
    setupjob -->|"Job healthy (Complete)"| migcm
    migjob -->|"hook succeeded"| roles
```

### What the Job runs

`setup.sh` waits with `pg_isready` up to `waitTimeoutSeconds`, then runs
`psql --no-psqlrc -v ON_ERROR_STOP=1` against `adminDatabase` with
`PGSSLMODE` from the values and `PGUSER`/`PGPASSWORD` from the admin
Secret. Each role password is an env var from its Secret, read by the
SQL itself with `\getenv` and used only as `:'<role>_password'`. That
keeps passwords out of psql's argument list as well as out of SQL and
shell strings, which `-v <role>_password="$VAR"` would not.
The script never uses `set -x` and never echoes a variable.

Before any SQL, the script compares each role Secret's `username` with
the role name the migrations require (`boopd_owner`, `boopd_worker`,
`boopd_ingest`, `boopd_ro`) and exits non-zero on a mismatch, naming
the role and printing nothing from the Secret (OQ7).

`setup.sql`, in order:

1. create `boopd_owner`, `boopd_worker`, `boopd_ingest` and `boopd_ro`
   if missing: `LOGIN NOSUPERUSER NOCREATEROLE NOCREATEDB`;
2. re-assert those attributes with `ALTER ROLE`, so a role that drifted
   is corrected;
3. `ALTER ROLE … PASSWORD` for all four, on every run;
4. role settings:
   - `boopd_ro`: `default_transaction_read_only = on` and
     `statement_timeout` from `statementTimeout.ro`;
   - `boopd_worker` and `boopd_ingest`: `statement_timeout` when their
     value is set, `RESET` when it is empty;
5. create the database if missing (`\gexec`);
6. `GRANT boopd_owner TO CURRENT_USER WITH SET TRUE, INHERIT FALSE`;
7. `ALTER DATABASE … OWNER TO boopd_owner` when the owner differs
   (`\gexec`).

Both files live under `charts/boopd/files/` and take every input as a
psql variable or env var, so the integration test runs the same bytes
the chart ships.

## Implementation Phases

Each phase builds on the previous one. A phase is complete when all its tasks
are checked off and its success criteria are met.

---

<!--docz:phase:start-->
### Phase 1: The setup SQL, proved against Postgres 18 as an RDS-like admin

The SQL and script exist as chart files and are tested outside the
chart, before any template depends on them.

<!--docz:tasks:start-->
#### Tasks

- [x] 1.1 Answer the open questions; move them to Resolved Questions and
      amend the phases where an answer is not option a (OQ7).
- [x] 1.2 Add `charts/boopd/files/store-setup.sql` with the seven steps
      under "What the Job runs". No value is interpolated by Helm; all
      inputs are psql variables, read from the environment with
      `\getenv`.
- [x] 1.3 Add `charts/boopd/files/store-setup.sh`: `set -eu`, the
      username check (OQ7), the `pg_isready` wait, then one `psql` call.
      The SQL reads the passwords with `\getenv`; none is an argument.
- [x] 1.4 Extend `internal/store/storetest`: an option for the image
      (default unchanged, OQ9) and for skipping `createRoles`, plus a
      helper that creates an admin role `NOSUPERUSER CREATEROLE CREATEDB
      LOGIN` and returns its DSN.
- [x] 1.5 Add a helper that runs the two chart files with the `psql` of
      the pinned setup image (`docker run` on the test container's
      network), taking the env the Job would have.
- [x] 1.6 Integration test (`-tags integration`), all as the admin role
      and never as the container's superuser:
  - the database does not exist: the run creates it, owned by
        `boopd_owner`;
  - the database exists and is owned by the admin (the RDS
        `database_name` case): the run transfers it;
  - a second run changes nothing and exits 0;
  - a rotated password: the old one is refused and the new one
        connects;
  - passwords with quotes, backslashes, `$`, spaces and `%` survive;
  - `store.Migrate` succeeds as `boopd_owner`;
  - each of the four roles connects, and `boopd_ro` shows
        `default_transaction_read_only = on` and the 5s timeout from
        `SHOW`, without the API's runtime parameters;
  - a worker `statementTimeout` is applied, and reset when emptied;
  - no role is superuser, CREATEROLE or CREATEDB afterwards;
  - a role Secret whose `username` is another role's fails before any
    SQL runs, and no role or password has changed;
  - the script's output contains none of the passwords.
- [x] 1.7 Record what the test shows about OQ6 (`log_statement`) and
      OQ12 (the admin's membership) in a Findings section.
- [x] 1.8 Pull the setup image in the Integration Tests job of `ci.yml`
      next to `postgres:17.12-alpine`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just test-integration` passes locally and in CI with the new test.
- The test connects only as the `NOSUPERUSER CREATEROLE CREATEDB` admin
  and the four roles.
- Two consecutive runs of the script leave identical `pg_roles`,
  `pg_db_role_setting` and `pg_database.datdba` rows.
- `just lint` passes.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 2: The setup Job in the chart

The Job, its ConfigMap, policy and guards, with the mode taken from
`store.migrate.hook`. `argocd-sync` is accepted by the schema here and
given its migrate behaviour in Phase 3.

<!--docz:tasks:start-->
#### Tasks

- [x] 2.1 Add `store.setup.*` to `values.yaml` with helm-docs comments,
      and to `values.schema.json` (`additionalProperties: false`,
      `sslmode` enum, wave integers, a duration pattern for
      `statementTimeout`).
- [x] 2.2 Helpers in `_helpers.tpl`:
  - `boopd.storeSetup.image` (tag, optional digest);
  - `boopd.storeSetup.hash`: the first 8 hex characters of the
        sha256 over the two files, the Job's pod spec inputs and
        `rotation` (OQ5);
  - `boopd.storeSetup.name`: fixed in `helm` mode, hashed in
        `argocd-sync`;
  - `boopd.storeSetup.annotations`: Helm hook annotations, or the
        sync wave alone.
- [x] 2.3 Render guards in `boopd.storeSetup.validate`, each with a message
      naming the value to set:
  - `store.setup.enabled` without `store.enabled`;
  - no `host`, no `admin.existingSecret`, or a role without
        `existingSecret`;
  - `store.setup.enabled` with `store.migrate.hook: argocd` (OQ11);
  - `store.setup.syncWave` not below the migrate ConfigMap's wave.
- [x] 2.4 `templates/store-setup-job.yaml`:
  - a ConfigMap with both files, named like the Job;
  - the Job: `backoffLimit`, `activeDeadlineSeconds`,
        `restartPolicy: Never`, no `ttlSecondsAfterFinished`;
  - pod: `automountServiceAccountToken: false`, the chart's
        `podSecurityContext` and `securityContext`, `imagePullSecrets`,
        `nodeSelector`, `tolerations`, an `emptyDir` at `/tmp` with
        `HOME=/tmp`;
  - pod template labels are the selector labels and component only,
        so a release does not change them;
  - env: `PGHOST`, `PGPORT`, `PGSSLMODE`, the database names and
        timeouts as plain values; `PGUSER`, `PGPASSWORD` and each
        role's username and password as `secretKeyRef`.
- [x] 2.5 `templates/networkpolicy.yaml`: a policy for the setup pod
      with no ingress, DNS and `store.setup.networkPolicy.egress`, when
      `networkPolicies.enabled`. It carries the Job's wave.
- [x] 2.6 `templates/resourcequota.yaml`: one more pod when setup is
      enabled and the runs share the namespace.
- [x] 2.7 `tests/store_setup_test.yaml` (helm-unittest):
  - off by default: no setup documents, with and without
        `store.enabled`;
  - `helm` mode: hook annotations and weights below migrate's;
  - `argocd-sync` mode: no hook annotation, the wave, the hashed
        name, no TTL, ConfigMap and policy at the same wave;
  - secrets wiring: each env var's Secret name and key, and no
        password in any rendered value;
  - pod security: non-root, read-only root filesystem, capabilities
        dropped, seccomp, no token;
  - the name changes when the SQL, the image, a role Secret or
        `rotation` changes, and stays the same when the chart version,
        `replicaCount` or an unrelated value changes;
  - each guard fails with its message;
  - the policy and the quota's pod count.
- [x] 2.8 Add `tests/values/store-setup.yaml` and render it twice in
      `helm-template-stable`.
- [x] 2.9 Confirm existing snapshots and suites are unchanged, and diff
      `helm template` at `v0.14.4` against the branch for the default
      values and every file under `tests/values/`; record the empty
      diff for the PR.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just helm-test` passes (helm lint, ct lint, unittest, config
  validate, stable render).
- With `store.setup.enabled: false` the render is byte-identical to
  `v0.14.4` for every values file the chart tests use.
- No rendered manifest contains a password, and the chart uses no
  `lookup` or random function for this feature.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 3: Migrate as an Argo CD Sync hook

`store.migrate.hook: argocd-sync` orders migrate after the setup Job and
before the workloads. It is usable without the setup Job.

<!--docz:tasks:start-->
#### Tasks

- [x] 3.1 Extend `boopd.migrate.hook`: `argocd-sync` gives
      `argocd.argoproj.io/hook: Sync`, `BeforeHookCreation` and a wave
      from `store.migrate.syncWave` (Job) or one below it (ConfigMap).
      `helm` and `argocd` output is unchanged.
- [x] 3.2 Add `store.migrate.syncWave` (default `-1`) and the new enum
      value to `values.yaml` and the schema; fail the render for a wave
      of 0 or above, since the workloads sync at 0.
- [x] 3.3 Give the migrate NetworkPolicy the ConfigMap's wave in
      `argocd-sync`, so it exists before the hook's pod.
- [x] 3.4 Extend `tests/store_test.yaml`:
  - `argocd-sync`: `Sync` hook, both waves, delete policy;
  - `helm` and `argocd`: the existing assertions still hold;
  - with setup enabled, the setup wave is below the migrate
        ConfigMap's wave;
  - no Deployment, Service or ConfigMap of the release gains a wave
        annotation.
- [x] 3.5 Update the comment on `store.migrate.hook` and `NOTES.txt` to
      describe the three modes.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just helm-test` passes.
- Rendering with `hook: helm` or `hook: argocd` is byte-identical to
  `v0.14.4`.
- With `argocd-sync` and setup enabled, the rendered waves are strictly
  ordered: setup, migrate ConfigMap, migrate Job, then wave 0.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 4: Chart e2e in k3d

The Job runs in a cluster from the chart, in `helm` mode, against
Postgres 18 with an RDS-like admin and no roles created beforehand.

<!--docz:tasks:start-->
#### Tasks

- [x] 4.1 In `test/e2e`, add a Postgres deployment variant: the setup
      image, an init script that creates only the admin role
      (`NOSUPERUSER CREATEROLE CREATEDB`), and no database for the
      store.
- [x] 4.2 Create the admin Secret (`username`, `password`), four role
      Secrets with generated passwords containing special characters,
      and the DSN Secret built from the same passwords.
- [x] 4.3 `TestChart_StoreSetup`: helm-install with `store.enabled`,
      `store.setup.enabled` and `networkPolicies.enabled`; assert that:
  - the setup Job completes before the migrate Job starts;
  - migrate completes and the worker becomes ready;
  - the setup pod's log contains no password;
  - the pod ran as non-root with a read-only root filesystem.
- [x] 4.4 In the same test, rotate one role's password in its Secret and
      the DSN Secret, `helm upgrade` with a new `rotation`, and assert
      the role connects with the new password.
- [x] 4.5 Import the setup image into k3d in `just e2e` and in the E2E
      Tests job of `ci.yml`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just e2e` passes locally, and CI's "E2E Tests" job passes with the
  new test.
- The existing store, API and UI e2e are unchanged and still pass on
  their operator-created roles.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 5: Documentation

The values, the RDS guidance and the amendments to earlier documents.

<!--docz:tasks:start-->
#### Tasks

- [x] 5.1 `docs/config.md`: the `store.setup.*` and
      `store.migrate.hook` chart keys in the chart section, and a new
      "External Postgres on RDS" section covering:
  - the four DSNs and which pod mounts which;
  - `sslmode=require` (`rds.force_ssl=1`);
  - RDS Proxy: `worker-dsn` and `ingest-dsn` may go through it with
        `default_query_exec_mode=exec`; `owner-dsn` and `ro-dsn` connect
        to the instance (goose's session advisory lock; the API's
        connection parameters);
  - a role-level `statement_timeout` for the proxied roles, since
        RDS Proxy does not support `CancelRequest`, set with
        `store.setup.statementTimeout`;
  - the setup Job connects to the instance endpoint, never the
        proxy;
  - the ESO shape: one Secret per role with `username` and
        `password`, the admin Secret, and the DSN Secret;
  - rotation: update the secret, let ESO sync, bump
        `store.setup.rotation`, restart the role's pods;
  - what the Job does not do (Out of Scope above).
- [x] 5.2 `charts/boopd/README.md.gotmpl`: an "External Postgres" part
      under "GitOps installs" with the Argo CD values and the wave
      table; regenerate with `just helm-docs`.
- [x] 5.3 Keep the test that checks `docs/config.md` for completeness
      passing.
- [x] 5.4 DESIGN-0004: a dated amendment in § Chart and § Database
      roles pointing here. IMPL-0005 OQ8: the same note.
- [x] 5.5 `CLAUDE.md`: the chart paragraph and the configuration
      contract mention the setup Job and the `argocd-sync` mode.
- [x] 5.6 Set this document's status with `docz status set` as the work
      proceeds, and run `docz update`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just check` and `just helm-test` pass, including markdownlint and the
  helm-docs drift check.
- `docz validate` passes.
- An operator can configure external mode from `docs/config.md` alone,
  without reading the templates.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 6: PR, release and the first real sync

One PR, the release train, and the checks only a real Argo CD and RDS
can make.

<!--docz:tasks:start-->
#### Tasks

- [x] 6.1 Conventional commits (`feat(chart): …`, `test: …`,
      `docs: …`); changelogs come from git-cliff after merge.
- [x] 6.2 Open one PR ([#63](https://github.com/donaldgifford/boop/pull/63)) from `feat/helm-chart-updates` with the `minor`
      label. The description lists, for the deploying repository:
  - every value an operator sets for external mode: the admin
        Secret and keys, the four role Secrets, `host`, `port`,
        `database`, `sslmode`, `store.migrate.hook: argocd-sync`, both
        waves and `rotation`;
  - the Secrets that must exist before wave -3;
  - the `v0.14.4` render diff result from 2.9.
- [x] 6.3 CI green: lint, unit, integration, e2e, UI e2e, chart gate.
- [ ] 6.4 Deferred to a human, after the release: sync the chart with
      Argo CD against RDS for PostgreSQL 18 and confirm that:
  - a first sync runs setup, then migrate, then the workloads;
  - a second sync with no change creates no new setup Job;
  - a `rotation` bump creates a new Job and prunes the old one;
  - the RDS master user (a member of `rds_superuser`) passes every
        statement, including the ownership transfer;
  - whether the instance logged the `ALTER ROLE … PASSWORD`
        statements (OQ6).
- [ ] 6.5 Record 6.4's results in a Findings section here and set the
      status to Completed.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The PR is merged and the release train publishes the image and chart
  at the next minor version.
- 6.4 is confirmed on a real Argo CD and RDS, or its failures are
  recorded with follow-up tasks.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:file-changes:start-->
## File Changes

| File | Action | Description |
| ---- | ------ | ----------- |
| `charts/boopd/files/store-setup.sql` | Create | The idempotent role and database SQL |
| `charts/boopd/files/store-setup.sh` | Create | `pg_isready` wait and the `psql` call |
| `charts/boopd/templates/store-setup-job.yaml` | Create | ConfigMap and Job |
| `charts/boopd/templates/_helpers.tpl` | Modify | Setup helpers, `argocd-sync` in `boopd.migrate.hook`, guards |
| `charts/boopd/templates/networkpolicy.yaml` | Modify | The setup pod's policy; migrate policy wave |
| `charts/boopd/templates/resourcequota.yaml` | Modify | Count the setup pod |
| `charts/boopd/templates/NOTES.txt` | Modify | The migrate modes |
| `charts/boopd/values.yaml` | Modify | `store.setup.*`, `store.migrate.syncWave`, the new hook value |
| `charts/boopd/values.schema.json` | Modify | The same |
| `charts/boopd/tests/store_setup_test.yaml` | Create | The setup suite |
| `charts/boopd/tests/store_test.yaml` | Modify | `argocd-sync` cases |
| `charts/boopd/tests/values/store-setup.yaml` | Create | Values for the suite and the stable render |
| `charts/boopd/README.md.gotmpl`, `README.md` | Modify | External Postgres section; regenerated table |
| `internal/store/storetest/storetest.go` | Modify | Image option, admin role helper, script runner |
| `internal/store/setup_integration_test.go` | Create | The Phase 1 test |
| `test/e2e/store_setup_test.go` | Create | `TestChart_StoreSetup` |
| `helm.just`, `justfile`, `.github/workflows/ci.yml` | Modify | Stable render of the new values file; pull and import the setup image |
| `docs/config.md` | Modify | Chart keys and "External Postgres on RDS" |
| `docs/design/0004-*.md`, `docs/impl/0005-*.md`, `CLAUDE.md` | Modify | Amendment notes |

<!--docz:file-changes:end-->

<!--docz:testing:start-->
## Testing Plan

- [ ] helm-unittest: off by default, both modes, name hashing, secrets
      wiring, pod security, guards, policy and quota (Phases 2 and 3).
- [ ] Render diff against `v0.14.4` for every tested values file (2.9).
- [ ] Integration against `postgres:18` as a non-superuser admin:
      idempotence, rotation, special characters, real migrations, each
      role's login and settings (Phase 1).
- [ ] k3d chart e2e in `helm` mode: ordering, rotation through
      `helm upgrade`, log hygiene (Phase 4).
- [ ] A human run on Argo CD and RDS for what CI cannot reach (6.4).

<!--docz:testing:end-->

<!--docz:dependencies:start-->
## Dependencies

- Docker on the CI runner for the `postgres:18` image (already used for
  17).
- The deploying repository: Secrets Manager secrets, ExternalSecrets
  synced before the setup wave, the RDS instance and its master
  credential, and Argo CD with pruning for the old hashed Jobs.
- repo-guardian's matching change is independent; neither blocks the
  other.

<!--docz:dependencies:end-->

## Open Questions

None open. The answered questions are listed under
[Resolved Questions](#resolved-questions).

## Resolved Questions

Answered 2026-12-04: option a for every question except OQ7 (b).

| OQ | Question | Decision |
| - | - | - |
| 1 | Where do the values live? | **a**: `store.setup.*`, beside `store.migrate` |
| 2 | How is the Job's mode chosen? | **a**: from `store.migrate.hook`; `helm` makes it a Helm hook, `argocd-sync` a plain resource |
| 3 | How does migrate run after the setup Job in Argo CD? | **a**: a third value, `store.migrate.hook: argocd-sync`, a `Sync` hook with `BeforeHookCreation`; `helm` and `argocd` are untouched |
| 4 | Which waves? | **a**: negative and configurable: setup `-3`, migrate ConfigMap `-2`, migrate Job `-1`; workloads stay unannotated at wave 0 |
| 5 | What goes into the name's hash? | **a**: the two files, everything in the Job's pod spec and `rotation`. This is wider than the request's "SQL plus rotation": a Job's pod template is immutable, so an image or resources change must also rename it. Chart and app version stay out of the pod template, so a release alone does not re-run it |
| 6 | Passwords in the server log? | **a**: send the plain password, try `SET log_statement = 'none'` first and continue if the admin may not set it, and document the parameter group setting; Phase 1 and 6.4 record what happens |
| 7 | Does the Job read `username` from the role Secrets? | **b**: yes; it reads `usernameKey` and fails before any SQL when the value is not the expected role name |
| 8 | Role-level `statement_timeout` for the worker and ingest? | **a**: a value per role, empty by default, with `ro` at `5s`; the docs recommend a value for roles behind RDS Proxy |
| 9 | Postgres 18 in the tests? | **a**: only the setup tests use the 18 image, through a `storetest` option; the store's tests stay on `postgres:17.12-alpine` |
| 10 | `CONNECT` on the database? | **a**: leave `PUBLIC`'s default |
| 11 | Setup with `store.migrate.hook: argocd` (PreSync)? | **a**: fail the render and name `argocd-sync` |
| 12 | The admin's membership in `boopd_owner`? | **a**: keep `GRANT boopd_owner TO <admin> WITH SET TRUE, INHERIT FALSE` after the run |
| 13 | Checking the Argo CD behaviour? | **a**: unit tests on the rendered annotations and names, plus a human sync on the real cluster (6.4) |
| 14 | The setup image? | **a**: `postgres:18.4`, the image repo-guardian's chart pins, by tag with an optional digest |

<!--docz:references:start-->
## References

- [DESIGN-0004](../design/0004-boopd-api-and-management-ui-event-store-pr-inventory-and-estate.md)
  § Chart, § Commands and roles, § Database roles;
  [IMPL-0005](0005-event-store-api-and-management-ui.md) OQ8 and
  Phase 13
- [`0003_grants.sql`](../../internal/store/migrations/0003_grants.sql),
  `0004_maintenance.sql` and `0006_worker_dashboards.sql` in
  `internal/store/migrations/`
- [`storetest.go`](../../internal/store/storetest/storetest.go) and
  `test/e2e/store_test.go`
- [repo-guardian](https://github.com/donaldgifford/repo-guardian):
  `templates/store-postgres-roles.yaml` and
  `docs/operations/v2-onboarding.md` (the example, not a dependency)
- [PostgreSQL 16 release notes](https://www.postgresql.org/docs/16/release-16.html)
  (CREATEROLE changes)
- [ALTER DATABASE](https://www.postgresql.org/docs/18/sql-alterdatabase.html),
  [psql](https://www.postgresql.org/docs/18/app-psql.html) (variables,
  `\gexec`)
- [Argo CD sync phases and waves](https://argo-cd.readthedocs.io/en/stable/user-guide/sync-waves/),
  [resource hooks](https://argo-cd.readthedocs.io/en/stable/user-guide/resource_hooks/)
- [RDS Proxy pinning](https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/rds-proxy-pinning.html)

<!--docz:references:end-->
