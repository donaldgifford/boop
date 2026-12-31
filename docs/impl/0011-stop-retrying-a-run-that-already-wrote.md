---
id: IMPL-0011
title: "Stop retrying a run that already wrote"
status: In Progress
author: Donald Gifford
created: 2026-12-30
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0011: Stop retrying a run that already wrote

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Findings (2026-12-30)](#findings-2026-12-30)
  - [What happened](#what-happened)
  - [Why boopd repeats it](#why-boopd-repeats-it)
  - [What boopd reports](#what-boopd-reports)
  - [The real lines (2026-12-31)](#the-real-lines-2026-12-31)
  - [What the fix does to this case](#what-the-fix-does-to-this-case)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: The failing request](#phase-1-the-failing-request)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: A run that wrote is not retried](#phase-2-a-run-that-wrote-is-not-retried)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: The repeat signal](#phase-3-the-repeat-signal)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: End to end, documents, release](#phase-4-end-to-end-documents-release)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
- [File Changes](#file-changes)
- [Testing Plan](#testing-plan)
- [Open Questions](#open-questions)
  - [OQ1: What counts as "the run wrote"?](#oq1-what-counts-as-the-run-wrote)
  - [OQ2: Should a run with no progress also get a limit on attempts?](#oq2-should-a-run-with-no-progress-also-get-a-limit-on-attempts)
  - [OQ3: How long until the next run?](#oq3-how-long-until-the-next-run)
  - [OQ4: When does it count and alert?](#oq4-when-does-it-count-and-alert)
  - [OQ5: Which release label?](#oq5-which-release-label)
- [Dependencies](#dependencies)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:objective:start-->
## Objective

Stop boopd from repeating a Renovate run that has already pushed, and
make the failure say which request failed (issue #92).

Today a run that ends with an infrastructure result, such as
`external-host-error`, is run again after a back-off, with no limit on
the number of attempts. That is right when the run did nothing. It is
wrong when Renovate had already pushed a branch and then failed on a
later request: every retry pushes again.

The fix, written on option a of every open question below:

- **Say what failed.** The run's reason carries the failing request:
  its method, host, path and error code.
- **Do not retry a run that wrote.** An infrastructure result from a run
  that changed a branch or a pull request is recorded, and the
  repository waits for its next `cadence`.
- **Report a repeat.** A repository that ends this way on two cadences
  in a row is counted and alerted on.

**Implements:** issue #92. It amends DESIGN-0001 § Convergence and
stall, whose infrastructure-error row retries without asking whether the
run had side effects.

<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- `internal/renovate`: read the failing request from Renovate's
  `Host error` line.
- `internal/activities`: put it in the run's reason.
- `internal/workflows`: the rule for a run that wrote, behind a version
  gate; the counter.
- The chart's alert, the documents, a worker e2e.

<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- **Why the request fails.** The `PATCH` returns in 1.6 seconds from a
  laptop and is reset within milliseconds from the run pod, on a
  connection that had been idle (Findings § The real lines). Finding
  what closes that connection is a homelab investigation, not part of
  this plan.
- **Clearing the dashboard checkbox.** Renovate clears it when it
  rewrites the dashboard at the end of a run. boopd does not edit the
  dashboard.
- **Retries of a run that did nothing.** They keep today's back-off.

<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Findings (2026-12-30)

### What happened

From issue #92, on boopd 0.23.0, one repository, four times in a row:

1. A rebase was asked for from the Dependency Dashboard checkbox of a
   grouped pull request (41 packages, a description of about 58 kB).
2. Renovate rebuilt the branch and force-pushed it.
3. About 36 seconds later the description update failed:
   `socket hang up`, `ECONNRESET`, on
   `PATCH https://api.github.com/repos/<owner>/<repo>/pulls/<n>`.
4. Renovate ended the repository with `external-host-error`.

Attempts 6 to 9 of one workflow run started about 11, 11 and 24 minutes
apart. Each one force-pushed again, which started a new CI build and
would have discarded a commit a person had added in between.

### Why boopd repeats it

- `external-host-error` is one of `infraResults`
  (`internal/activities/classify.go`), "not the repository's fault".
- `RepoWorkflow.runOnce` (`internal/workflows/repo.go`) handles those in
  its default branch: sleep `min(5 min × 2^n, cadence)`, acquire a
  lease, start a new Job. Nothing counts the attempts.
- DESIGN-0001's convergence table has the same row. It treats an
  infrastructure error as a run that did not happen. It never asks
  whether the run made progress, though the activity already counts
  branch and pull request events (`Progress`) and returns them with the
  error.
- The dashboard is rewritten last, so after a failure the checkbox is
  still ticked and the next attempt rebases again.

### What boopd reports

Only `outcome=infrastructure result=external-host-error`. The request
that failed is in Renovate's `Host error` line, which the log scanner
does not read. Finding it meant reading the forwarded Renovate lines out
of the worker's log.

### The real lines (2026-12-31)

Attempts 8 and 9 of the same workflow run, 25 minutes apart, from the
worker's forwarded log:

- **Where the request is.** `err.options.method` (`PATCH`),
  `err.options.url`, `err.code` (`ECONNRESET`) and `err.message`
  (`socket hang up`). Renovate masks the `authorization` header itself.
  The same object is in the report, under the repository's `problems`.
- **The request did not hang.** `err.timings` puts the error 12 to 14 ms
  after the request started, on a socket that was already open (no
  lookup, connect or TLS time). The 36 seconds in the issue is the gap
  between the push and this request, not the request's duration.
- **What that points to (not proven).** A kept-alive connection to
  `api.github.com` sat idle while Renovate pushed, something closed it
  in that time, and the next request on it was reset. The request was a
  `PATCH`, which the HTTP client does not retry on its own. It would
  explain why the same request from a laptop, on a new connection,
  works. What closes the connection, GitHub or something on the pod's
  path out, is the homelab question.
- **The report has no branches.** `branches` is empty in both reports,
  so progress has to come from the log's branch and pull request
  events, as OQ1's option a has it.

### What the fix does to this case

| Attempt | Today | With this plan |
| - | - | - |
| 1: pushed, then failed | back off 5 min, run again | recorded with the request; next run a `cadence` later |
| 2 (next cadence): pushed, failed again | back off, run again | recorded; counted as a repeat; the alert fires |
| A run that failed before writing anything | back off, run again | unchanged |

One push a `cadence` remains while the checkbox stays ticked and the
request keeps failing. That is the floor without editing the dashboard,
and the alert is what tells a person to untick it.

## Implementation Phases

Each phase builds on the previous one. A phase is complete when all its tasks
are checked off and its success criteria are met.

---

<!--docz:phase:start-->
### Phase 1: The failing request

<!--docz:tasks:start-->
#### Tasks

- [x] 1.1 Get the real lines (a person's): from the homelab worker's
      log, the forwarded Renovate `Host error` and `External host error
      causing abort` lines of one failed attempt, with the repository
      slug replaced. Keep them as a fixture in
      `internal/renovate/testdata` with a note in its README.
  - **Done 2026-12-31:** `renovate-44-host-error.log`, from attempt 9
    of the run in issue #92.
- [x] 1.2 `internal/renovate`: the scanner keeps the last `Host error`
      line of the repository as `Result.HostError`: method, host, path
      and error code, and nothing else from the line (no headers, no
      body, no query string).
- [x] 1.3 `internal/activities`: when the result is
      `external-host-error` and a host error was read, the reason is
      `external-host-error: PATCH api.github.com/repos/o/r/pulls/7
      (ECONNRESET)`. `RunResult` carries the same fields.
  - **As built:** the request is also read from the report's `Host
    error` problem, whose stored message gains it ("Host error: PATCH
    …"). That is how it reaches the run record and the UI with no
    change to the store's schema.
- [x] 1.4 Scanner and classification tests over the fixture; a line
      with no request in it leaves the reason as it is today.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The fixture's run is reported with its method, host, path and code in
  the run's reason, the `run_complete` log line and the run record.
- No token or header from the line is kept.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 2: A run that wrote is not retried

<!--docz:tasks:start-->
#### Tasks

- [x] 2.1 A version gate in `RepoWorkflow`, read once per execution, as
      the others are.
- [x] 2.2 In `runOnce`, at the gate's version: an infrastructure error
      whose result made progress (OQ1) is not retried. Set
      `NextDue = start + cadence`, record the run, and return. Use the
      App's `cadence` here, never `schedule_cadence` (OQ3).
  - **As built:** the run is recorded with outcome `Failed` and
    Renovate's result, since the store and the API have no
    infrastructure outcome. The activity's own metric and
    `run_complete` line still say `infrastructure`.
- [x] 2.3 Rate-limited, pending and needs-sandbox errors keep their own
      handling. An infrastructure error with no progress keeps today's
      back-off (OQ2).
- [x] 2.4 `RepoState.WriteFailures`: how many runs in a row ended this
      way. A `Succeeded` run clears it. It survives ContinueAsNew.
- [x] 2.5 Workflow tests: progress then an infrastructure error gives
      one attempt and a `cadence` wait; no progress still retries; the
      default version unchanged; the count across runs and its reset.
- [x] 2.6 The replay test over histories from before the change still
      passes.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A run that pushed and then failed is followed by exactly one Job per
  `cadence`.
- A workflow started before the change replays without a
  non-determinism error.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 3: The repeat signal

<!--docz:tasks:start-->
#### Tasks

- [x] 3.1 Each such run logs a `repository_event` line with
      `event=write-failed`, the result and the failing request.
- [x] 3.2 When `WriteFailures` reaches two (OQ4), and on every one
      after it, count `boopd_repos_write_failed`.
- [x] 3.3 An alert `BoopdRepoWriteFailed` in the chart's
      `PrometheusRule` on an increase of the counter, added last in the
      list. Its description says to read the run's reason and, for a
      dashboard rebase, to untick the checkbox.
- [x] 3.4 The metric name in `TestMetricNames`; a helm-unittest case;
      `just helm-docs`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The second consecutive run of this kind produces one count, and
  `just helm-test` passes with the rule rendered.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 4: End to end, documents, release

<!--docz:tasks:start-->
#### Tasks

- [x] 4.1 `test/stub-renovate`: a fixture that creates a branch, logs
      the host error and finishes with `external-host-error`, exit code
      as Renovate's.
  - **As built:** the fixture exits 0. The real run's exit code was not
    in the lines kept, and the classification of this result does not
    read it.
- [x] 4.2 Worker e2e in k3d: a repository on that fixture gets one Job,
      then waits a `cadence`; its state shows the reason with the
      request.
- [x] 4.3 Amend DESIGN-0001 § Convergence and stall with a dated note:
      the infrastructure row applies to a run with no progress, and a
      new row for one with progress.
- [x] 4.4 Documents: the alert and the metric where the others are
      listed; a short "a run fails after pushing" entry in the
      operations text of `docs/config.md`.
- [x] 4.5 `CHANGELOG.md` last, as `chore: update changelog`; pull
      request labelled per OQ5.
- [ ] 4.6 After the release (a person's): upgrade the homelab and
      confirm, on the repository from issue #92 or the next one to hit
      it, one attempt and a reason naming the request. Close #92.
  - A workflow that is already running keeps the old behaviour until it
    continues as new, which is every 100 runs. The repository from the
    issue has to be unstuck by hand first: untick the dashboard's
    rebase checkbox so a run can finish.
  - **2026-12-31:** done by hand. With the checkbox unticked the next
    run, in a new workflow execution, ended `Succeeded` with nothing
    changed, so the description update went through without a push
    before it.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just check`, `just helm-test` and `just e2e` pass locally, and CI's
  "E2E Tests" job passes.
- `docz validate` passes on this document.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:file-changes:start-->
## File Changes

| File | Action | Description |
| ---- | ------ | ----------- |
| `internal/renovate/scanner.go`, `testdata/` | Modify, create | `Result.HostError` and the fixture |
| `internal/activities/classify.go`, `run.go` | Modify | the request in the reason and the result |
| `internal/workflows/run_types.go` | Modify | the host error on `RunResult`, `RepoState.WriteFailures` |
| `internal/workflows/repo.go` | Modify | the gate and the rule in `runOnce` |
| `internal/workflows/names.go` | Modify | the metric name |
| `charts/boopd/templates/prometheusrule.yaml`, `tests/`, `values.yaml` | Modify | the alert |
| `test/stub-renovate/fixtures/`, `test/e2e/` | Create, modify | the fixture and the worker case |
| `docs/design/0001-…md`, `docs/config.md` | Modify | the amendment and the operations entry |

<!--docz:file-changes:end-->

<!--docz:testing:start-->
## Testing Plan

- [x] A fixture from the real failed run pins the `Host error` line's
      shape.
- [x] The worker e2e in k3d proves one Job and a `cadence` wait after a
      run that pushed and failed.
- [x] Workflow tests cover what e2e cannot reach cheaply: no progress,
      the count across runs, ContinueAsNew, the default version.
- [x] A replay test covers histories from before the change.

<!--docz:testing:end-->

## Open Questions

The body is written on option a of each.

### OQ1: What counts as "the run wrote"?

**Decision (2026-12-31): a.** Taken as the default; none of these decides
whether issue #92 is fixed.

- **a (recommended): the activity's `Progress` is above zero**: at
  least one branch or pull request event (created, updated, rebased) in
  the log. It exists today, costs nothing, and is exactly "a retry would
  push again".
- **b: only a branch push.** Narrower. A failed run that only edited a
  pull request would still be retried, and would edit it again.
- **c: any infrastructure result, progress or not.** Simplest. It gives
  up the quick retry for a run that failed before doing anything, which
  is the common, harmless case.
- **other:**

### OQ2: Should a run with no progress also get a limit on attempts?

**Decision (2026-12-31): a.**

- **a (recommended): no, leave it.** The back-off doubles to `cadence`,
  so it already settles at one attempt a `cadence`, and such a run
  changes nothing in the repository.
- **b: stop after five attempts and wait a `cadence`.** A firmer bound
  on pod starts for a repository that fails early every time.
- **other:**

### OQ3: How long until the next run?

**Decision (2026-12-31): a.**

- **a (recommended): the App's `cadence`,** even when updates are held
  by a schedule and `schedule_cadence` would apply. A push every two
  hours is the thing this plan stops.
- **b: whichever cadence applies.** Consistent with every other row of
  the table, and wrong for a held repository as above.
- **c: do not run again until a person asks** (a recheck). No repeated
  pushes at all. A transient failure then needs a person, which is too
  much for the usual one-off.
- **other:**

### OQ4: When does it count and alert?

**Decision (2026-12-31): a.**

- **a (recommended): from the second consecutive run.** One failure is
  usually a blip and the next cadence fixes it. Two in a row is the
  pattern in issue #92.
- **b: every time.** Nothing is missed. It also alerts on every blip.
- **c: log only, no alert.** Leaves it as hard to see as it is now.
- **other:**

### OQ5: Which release label?

**Decision (2026-12-31): a.**

- **a (recommended): `patch`.** A fix with no new setting.
- **b: `minor`,** for the new alert and metric.
- **other:**

<!--docz:dependencies:start-->
## Dependencies

- Task 1.1 needs lines from the homelab's worker log, which a person
  reads. The rest of Phase 1 waits for it; Phases 2 and 3 do not.
- IMPL-0010 (merged): `schedule_cadence`, which OQ3 sets aside for this
  case.

<!--docz:dependencies:end-->

<!--docz:references:start-->
## References

- [Issue #92](https://github.com/donaldgifford/boop/issues/92)
- [DESIGN-0001 § Convergence and stall](../design/0001-boopd-spike-workflows-runrenovate-activity-and-worker.md#convergence-and-stall)
- [IMPL-0010](0010-faster-cadence-while-updates-wait-on-a-schedule.md)

<!--docz:references:end-->
