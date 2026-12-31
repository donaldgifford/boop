---
id: IMPL-0010
title: "Faster cadence while updates wait on a schedule"
status: In Progress
author: Donald Gifford
created: 2026-12-30
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0010: Faster cadence while updates wait on a schedule

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Findings (2026-12-30)](#findings-2026-12-30)
  - [The signal, proven (2026-12-30)](#the-signal-proven-2026-12-30)
  - [The Grype database update (confirmed on a real install, v0.22.1)](#the-grype-database-update-confirmed-on-a-real-install-v0221)
  - [What it costs](#what-it-costs)
  - [Until this ships](#until-this-ships)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: Prove the signal](#phase-1-prove-the-signal)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: Configuration and the plan](#phase-2-configuration-and-the-plan)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: The workflow](#phase-3-the-workflow)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: The stale signal](#phase-4-the-stale-signal)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
  - [Phase 5: End to end, documents](#phase-5-end-to-end-documents)
    - [Tasks](#tasks-4)
    - [Success Criteria](#success-criteria-4)
  - [Phase 6: The Grype database update](#phase-6-the-grype-database-update)
    - [Tasks](#tasks-5)
    - [Success Criteria](#success-criteria-5)
  - [Phase 7: The expected 404 after a Job delete](#phase-7-the-expected-404-after-a-job-delete)
    - [Tasks](#tasks-6)
    - [Success Criteria](#success-criteria-6)
  - [Phase 8: PR, release and the homelab check](#phase-8-pr-release-and-the-homelab-check)
    - [Tasks](#tasks-7)
    - [Success Criteria](#success-criteria-7)
- [File Changes](#file-changes)
- [Testing Plan](#testing-plan)
- [Dependencies](#dependencies)
- [Open Questions](#open-questions)
  - [OQ1: What is the default schedule_cadence?](#oq1-what-is-the-default-schedule_cadence)
  - [OQ2: Where is it configured?](#oq2-where-is-it-configured)
  - [OQ3: What priority does a schedule run have?](#oq3-what-priority-does-a-schedule-run-have)
  - [OQ4: When is a held repository stale?](#oq4-when-is-a-held-repository-stale)
  - [OQ5: Does the 24h default for cadence change?](#oq5-does-the-24h-default-for-cadence-change)
  - [OQ6: Which release label?](#oq6-which-release-label)
  - [OQ7: What if the report does not list held branches?](#oq7-what-if-the-report-does-not-list-held-branches)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:objective:start-->
## Objective

Make a Renovate `schedule` work under boopd. Today a repository runs
once per `cadence` (24h by default) at the same time every day, so a
schedule window that does not contain that time never opens, and every
scheduled update waits forever with nothing reporting it (issue #80).

The fix, written on option a of every open question below:

- **A second cadence.** While a repository's last run reported an update
  held by a schedule, its next run is due after `schedule_cadence`
  (default `2h`) instead of `cadence`. When nothing is held, it goes back
  to `cadence`.
- **A signal for the silent case.** A repository whose updates have been
  held by a schedule for more than eight days is counted, logged and
  recorded, whatever the reason.

This plan also carries an unrelated fix, tracked here so it ships in the
same work: the Grype vulnerability database update fails once its volume
fills, and the failure is reported with no reason (Phase 6). A second
rider stops the expected 404 after a Job delete from marking its span as
an error (Phase 7).

**Implements:** issue #80. It amends DESIGN-0001 OQ4 (fixed per-repository
cadence, decided 2026-10-10), which rejected "run often and let
Renovate's `schedule` decide" on cost without checking a fixed daily run
against a schedule window.

<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- `internal/config`: `schedule_cadence` on an `app` block, its default
  and validation.
- `internal/activities`: `PlanRun` returns it in the `RunPlan`.
- `internal/workflows`: `RepoWorkflow` picks the next due time from the
  last run's branch results, behind a version gate; the waiting state in
  `RepoState`; the reason on the recorded schedule; the stale counter,
  log line and recorded state.
- `internal/observability` and the chart's `PrometheusRule`: the metric
  and an alert on it.
- `charts/boopd`: `boopd.apps.<name>.scheduleCadence`, schema and unit
  tests.
- `test/stub-renovate`: a fixture whose report holds a branch for its
  schedule.
- Tests at every layer, e2e first; `docs/config.md`; the DESIGN-0001
  amendment.
- The Grype database update (Phase 6, `boopd-scan` only): the default
  volume size, `status` running after a failed update, Grype's error
  kept, and the tests and docs for both.
- The trace status of the expected 404 after a Job delete (Phase 7,
  `internal/kube`).

<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- **Reading the schedule itself.** boopd does not learn when a window
  opens (see Findings), so it does not plan a run for the window's start.
- **Operator-declared windows in `boopd.hcl`.** One extra run per window
  is cheaper, but the schedule would live in two places. Considered only
  if the run count from this plan is a problem.
- **Changing `cadence` or its 24h default** (OQ5).
- **The shared presets.** `donaldgifford/renovate-config` keeps its
  schedule. Moving it to cron syntax, which Renovate recommends, is that
  repository's change.
- **`boopd-scan`'s cadence.** Scans have no schedule to miss. Phase 6
  touches `boopd-scan`'s database update only.

<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Findings (2026-12-30)

From issue #80 and reading the code and Renovate 44.149.2 for this plan:

- **The run time is fixed.** A new repository's first run is offset by a
  hash of its id modulo `cadence` (`firstDueJitter`). After every run,
  `NextDue = start + cadence` (`RepoWorkflow.decide`). With 24h that is
  the same minute every day: 14:18 UTC for `nix-config`.
- **The shared schedule is six hours a week.** `before 6am on monday` in
  `America/Detroit`. A repository meets it only if its fixed time falls
  inside, about one repository in four, and then only on Mondays.
- **Events do not help.** A webhook run happens when a push or a
  checkbox arrives, not when a window opens.
- **Renovate expects to be run often.** Its scheduling docs leave run
  frequency to the administrator and say the hosted app runs "usually
  hourly". A schedule's granularity is one hour.
- **boopd already knows an update is held.** `RunResult.Tuples` carries
  each upgrade's `BranchResult` from the report. Renovate's results
  include `not-scheduled` (no branch yet, outside the schedule) and
  `update-not-scheduled` (the branch exists, its update is outside the
  schedule). Phase 1 proved the report lists such branches at the pinned
  version (below).
- **boopd cannot know when the window opens.** The report's branches are
  Renovate's branch cache (`Partial<BranchCache>`): results, not the
  `schedule` or `timezone` that produced them. Those come from the
  resolved config (presets, package rules), which boopd does not
  resolve. Renovate also accepts two schedule syntaxes, cron and the
  deprecated `later` text.
- **The workflow change is small.** `decide` sets the next due time in
  one closure. Workflow logic changes, so it needs a version gate, as
  `sandboxChange` and the others in `RepoWorkflow` have.

### The signal, proven (2026-12-30)

A dry run of the pinned Renovate 44.149.2 on the GitHub platform, with a
schedule forced to an hour twelve hours away (task 1.1):

- The report lists every held update's branch, never created, with the
  result `not-scheduled`. Three branches, three results.
- The run finishes `done` with exit code 0, so it is a `Succeeded` run
  to boopd and reaches `decide` like any other.
- `internal/renovate` returns the result as each tuple's `BranchResult`
  with no change to the parser.
- `update-not-scheduled` was not produced (task 1.3).

### The Grype database update (confirmed on a real install, v0.22.1)

The hourly `CheckVulnDB` fails with
`vulnerability database update failed: exit 1:` and no reason. Grype's
own log says
`write /db/grype-db-download…/vulnerability.db: no space left on device`.

- **The volume is too small for an update.** Grype v0.122.1 unpacks the
  new database onto the same volume before it deletes the old one. The
  database is 4.2 GB (3.9 GiB) unpacked, plus a 244 MB download, so an
  update needs over 8 GiB. The default volume is 5Gi: a first install
  fits, a later update does not.
- **The error is lost.** The `update` init container sets no
  `TerminationMessagePolicy`, and boopd deletes the Job afterwards.
- **A failed update cannot report the old database as stale.**
  `CheckVulnDB` is meant to, but `update` is an init container, so when
  it fails, `status` never runs. `TestCheckVulnDB/update failed` passes
  only because its fake pod has `status` finishing after a failed
  `update`.
- **The stale alert cannot fire.** `boopd_vulndb_age_seconds` is recorded
  only when `CheckVulnDB` succeeds, so failed updates do not advance the
  age `BoopdVulnDBStale` relies on.
- **The homelab at 15Gi (2026-12-30, on 0.23.0):** the
  `boopd-scan-grype-db` claim is 15Gi on `iscsi-ssd-r740a`, and neither
  scan worker's log has a failed-update warning since the upgrade. Not
  yet read: the database's version after an hourly check, which is what
  proves an update ran over the existing database. Read it under
  **System → Sources** and record it here.

### What it costs

| Repository state | Runs a day today | With `schedule_cadence = "2h"` |
| - | - | - |
| Nothing held by a schedule | 1 | 1 |
| Something held | 1 | 12 |

A repository on a weekly schedule holds something from the first new
release after its window until the next window, so an active repository
spends most of the week at 12 runs a day. A held run does lookups, mostly
from the cache, and writes nothing. Admission is unchanged: the
installation's budget and `runs.max_concurrent` still cap what runs at
once, so the cost is queueing, never overspend.

### Until this ships

Set the App's `cadence` to `4h` in the deployment
(`boopd.apps.<name>.cadence`). Every repository then gets at least one
run inside a six-hour window. It can go back to `24h` once this is
released.

## Implementation Phases

Each phase builds on the previous one. A phase is complete when all its tasks
are checked off and its success criteria are met.

---

<!--docz:phase:start-->
### Phase 1: Prove the signal

The plan rests on the report listing a held update with a result boopd
can match. Check that against the real Renovate before building on it.
Done 2026-12-30; the result is under Findings § The signal, proven.

<!--docz:tasks:start-->
#### Tasks

- [x] 1.1 Run the chart's pinned Renovate over a repository with
      outdated dependencies and a schedule that is never now, and read
      the report's branches. Done as a dry run on the GitHub platform
      (`dryRun: full`, the npm manager only, nothing written), not in
      the `e2e-renovate` suite: that suite runs Renovate's local
      platform, which never processes branches, so its report has none.
- [x] 1.2 Record that run's log as a parser fixture,
      `internal/renovate/testdata/renovate-44-not-scheduled.log`, with
      the command in the fixtures' README, and add the parser test
      (`TestScanner_Renovate44NotScheduled`).
- [x] 1.3 `update-not-scheduled` (an existing branch whose update is
      held) is not recorded: it needs a branch of the run's own prefix
      on the repository, which a dry run cannot make. `ScheduleHeld`
      matches it from Renovate's `BranchResult` type, and its table test
      covers it.
- [x] 1.4 Add `ScheduleHeld(tuples)` to `internal/workflows`: true when
      any tuple's result is one of the two. Pure, with a table test.
- [x] 1.5 Write what was found under Findings: which results appear, and
      whether a run with everything held still ends `done`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- The parser test passes on a fixture recorded from the pinned
  Renovate, not written by hand.
- If the report does not list held branches, stop: OQ7 decides the
  fallback before any later phase starts. It does list them, so OQ7's
  fallback is not needed.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 2: Configuration and the plan

<!--docz:tasks:start-->
#### Tasks

- [x] 2.1 `internal/config`: `schedule_cadence` on `app` (OQ2), default
      `2h` (OQ1). `"0s"` turns it off. A value above `cadence` is a load
      error; equal to `cadence` is allowed and has no effect.
- [x] 2.2 `RunPlan.ScheduleCadence`, set by `PlanRun` from the app. Zero
      in a plan from an older worker means off.
- [x] 2.3 Chart: `boopd.apps.<name>.scheduleCadence` rendered into
      `boopd.hcl`, `values.schema.json`, a helm-unittest case, and the
      rendered file through `boopd config validate`.
- [x] 2.4 `docs/config.md`: the setting, its default and chart key, and a
      short section on schedules: what `cadence` and `schedule_cadence`
      mean for a Renovate `schedule`, and the smallest window that is
      sure to be met.
- [x] 2.5 `examples/boopd.hcl` and the config golden.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just check` and `just helm-test` pass.
- The `docs/config.md` completeness test passes with the new setting.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 3: The workflow

<!--docz:tasks:start-->
#### Tasks

- [x] 3.1 `scheduleChange` version gate in `RepoWorkflow`, read once per
      execution like `sandboxChange`. At the default version nothing
      below applies.
- [x] 3.2 `RepoState.HeldSince`: the start of the first run in the
      current streak that reported a held update; zero when the last
      successful run held nothing.
- [x] 3.3 In `decide`, after a `Succeeded` run: set or clear `HeldSince`
      from `ScheduleHeld`. Every path that sets the cadence's next due
      time then uses `schedule_cadence` while `HeldSince` is set and
      `schedule_cadence > 0`, and `cadence` otherwise. A failed, skipped
      or timed-out run leaves `HeldSince` as it was.
- [x] 3.4 Record the reason: the `repo.run-scheduled` event for such a
      run carries reason `schedule` (OQ3: normal priority), so the store
      and the UI show why the run is early.
- [x] 3.5 Workflow tests in the Temporal test environment: held then
      not held; held across a failed run; `schedule_cadence` off; the
      default version unchanged; the state surviving ContinueAsNew.
- [x] 3.6 A replay test over a recorded history from before the change.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A history recorded before the change replays without a
  non-determinism error.
- With a held update, the second run starts one `schedule_cadence` after
  the first; with none, one `cadence` after.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 4: The stale signal

Issue #80 went unseen for two months. This is the part that would have
caught it, and it catches other causes too: a window shorter than
`schedule_cadence`, a schedule that can never match, runs that never get
admitted in time.

<!--docz:tasks:start-->
#### Tasks

- [x] 4.1 When a run ends with `HeldSince` more than eight days old
      (OQ4), once per streak: count `boopd_repos_schedule_stale`,
      log a `repository_event` line with `event=schedule-stale`, and
      record a state event beside `stalled`.
  - **As built (2026-12-30):** the count and the log line, and no new
    state event. A new event kind means a store apply, an API schema
    change and a UI change for a signal the alert already carries; the
    `repo.run-scheduled` events with reason `schedule` (3.4) already
    show the streak in the store. `RepoState.HeldStale` holds the
    once-per-streak mark and is in the state query.
- [x] 4.2 The metric in `internal/observability`'s set and in the docs'
      metric list.
  - **As built:** workflow counters go through Temporal's metrics
    handler, as `boopd_repos_stalled` does, so there is nothing to add
    in `internal/observability`. The name is in `internal/workflows`
    (`MetricReposScheduleStale`, pinned by `TestMetricNames`),
    DESIGN-0001's metric list and `docs/config.md`.
- [x] 4.3 An alert in the chart's `PrometheusRule` on an increase of the
      counter, with the runbook text in its annotation: check the
      repository's schedule against `schedule_cadence`.
- [x] 4.4 Workflow tests: fires once at the threshold, not again in the
      same streak, again after the streak clears and returns.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A repository held for eight days produces one count, one log line and
  one recorded event.
- `just helm-test` passes with the rule rendered.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 5: End to end, documents

<!--docz:tasks:start-->
#### Tasks

- [x] 5.1 `test/stub-renovate`: a fixture whose report holds one branch
      with `not-scheduled`, selected the way the other fixtures are.
- [x] 5.2 Worker e2e in k3d: a repository on that fixture with a short
      `cadence` and a shorter `schedule_cadence` runs again after
      `schedule_cadence`; switched to a fixture with nothing held, its
      next run is a `cadence` away.
  - **As built:** two worker tests, not one switched mid-run (a
    profile's fixture is fixed for a worker). `TestWorker_ScheduleCadence`
    runs the held fixture twice, a schedule cadence apart inside a 30
    minute cadence; `TestWorker_DiscoveryRunRecheck` now sets a
    `schedule_cadence` and still finds the next run a `cadence` away
    with nothing held. Going from held to clear inside one workflow is
    `TestRepoWorkflow_ScheduleCadence`.
- [x] 5.3 Chart e2e: the value reaches the worker's config.
  - **As built:** the chart e2e's App sets `scheduleCadence`, so the
    worker loads a rendered file with it; the rendered value itself is
    pinned by the chart's config snapshot and `boopd config validate`.
- [x] 5.4 Amend DESIGN-0001: OQ4 gets a dated note pointing here, and the
      convergence table's `NextDue = start + cadence` rows say which
      cadence.
- [x] 5.5 `docs/config.md` cross-links; `CHANGELOG.md` last, as
      `chore: update changelog`.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- `just e2e` passes locally and CI's "E2E Tests" job passes.
- `docz validate` passes on this document and DESIGN-0001.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 6: The Grype database update

Unrelated to the cadence; `boopd-scan` only. See Findings § The Grype
database update.

<!--docz:tasks:start-->
#### Tasks

- [x] 6.1 Raise the default volume size from 5Gi to 15Gi.
  - Code and chart: `internal/config/scans.go`
    (`DefaultRunnerDBVolumeSize`), `internal/config/scans_test.go`,
    `charts/boopd/values.yaml`,
    `charts/boopd/templates/scan-resources.yaml` (the fallback default),
    `charts/boopd/tests/scan_test.yaml`.
  - Docs: `examples/boopd.hcl`, `docs/config.md` (two places),
    `docs/scanning.md`, DESIGN-0007. In `docs/scanning.md`, say why the
    volume must hold two copies plus the download.
- [x] 6.2 Run `status` after a failed update, and keep Grype's error. In
      `internal/jobspec/vulndb.go`, `cmd/boopd-scan/exec.go` and
      `internal/scan/scanrun/vulndb.go`.
  - Suggested approach: run `update` under `boopd-scan exec` (mount
    `/tools` read-only in it), so the container exits 0 and `status`
    runs.
  - `exec` always exits 0 and only writes the code to a file. So the
    container's exit code no longer shows the failure, and
    `FallbackToLogsOnError` will not capture the log. Add an `exec`
    option that writes the command's exit code and the end of its stderr
    to the termination message (Kubernetes caps it at 4096 bytes), and
    have `CheckVulnDB` read the failure from there.
  - Still treat a non-zero or unfinished `update` container as a
    failure, for example when it is OOM-killed.
  - Include Grype's error in both `ErrDBUpdate` and the "matching
    against the last one" warning.
  - Update the comments that say a failed update fails the Job.
  - **As built:** `boopd-scan exec --report <file>` writes
    `scan.ExecReport` (the exit code on the first line, then the last
    2048 bytes of standard error when the code is not 0). `update` runs
    under it with the termination message as the file. `CheckVulnDB`
    counts as failed: a reported code other than 0, a container exit
    other than 0 (its reason and message kept, `OOMKilled` say), a
    container that never ran, and a container that left no report.
- [x] 6.3 Tests.
  - `exec`: a failing command's code and stderr reach the termination
    message.
  - `CheckVulnDB`: a failed update with an old database returns it with
    `Stale` and `UpdateFailed`, and records its age; a failed update with
    no database returns `ErrDBUpdate` including Grype's error.
  - Check `grype db status -o json` against a database older than five
    days, which Grype itself calls invalid: `ParseDBStatus` must still
    get its build time.
  - Regenerate `internal/jobspec/testdata/vulndb.yaml` with `-update`;
    keep `TestBuildVulnDBJob_Posture` passing (only `update` writes the
    database).
  - e2e: make `test/stub-scanner` able to fail `db update`, and check
    that the pass continues with the old database.
  - **As built:** the old-database check is a recording, not a live
    test: `internal/scan/testdata/grype/db-status-old.json` is Grype
    v0.122.1 over a database three weeks old (exit 1, `built` present,
    `"valid": false`), read by `TestParseDBStatus` and by
    `TestCheckVulnDB`. The e2e is `TestSecurity/VulnDB_FailedUpdate`:
    the stub's `db stub-fail-update` leaves a marker on the volume,
    after which `db update` fails with Grype's full-volume error.
- [ ] 6.4 _(deferred - human required: the database version after an update is still to be read)_ Record the homelab's 15Gi result under Findings (a person's
      deploy, started 2026-12-30).

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A failed update shows Grype's own error in the Temporal failure and
  the trace.
- With an old database on the volume, a failed update still reports its
  age and marks it stale.
- Updating over an existing database succeeds at the default size.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 7: The expected 404 after a Job delete

Unrelated to the cadence; added 2026-12-30. `Runner.Delete`
(`internal/kube/kube.go`) polls `get jobs` until it returns 404, so every
successful delete leaves a red `kube get jobs` span in the trace, and
healthy traces look broken.

<!--docz:tasks:start-->
#### Tasks

- [x] 7.1 Leave that span's status unset when the 404 is the expected
      result. Keep `http.response.status_code` on it.
- [x] 7.2 Keep marking every other failure as an error, a 404 outside
      the delete poll included.
- [x] 7.3 Test both cases: the delete poll's 404 has no error status and
      still carries the status code; another failing call is an error.
  - **As built:** `Runner.Delete` marks its context, and the
    instrumented transport's spans drop the error status that follows a
    404 on a marked request (`internal/kube/metrics.go`; otelhttp has no
    option for it, so the span is wrapped). The mark covers the whole
    of `Delete`, so the delete of a Job already gone, which `Delete`
    also treats as success, is not an error either.
    `TestInstrument_ExpectedNotFound` has the poll's 500 and an
    unmarked 404 still as errors.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- A successful Job delete leaves no span with an error status.
- A failing kube call is still an error in the trace.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:phase:start-->
### Phase 8: PR, release and the homelab check

<!--docz:tasks:start-->
#### Tasks

- [x] 8.1 Pull request from `fix/scheduled-updates-never-open`, labelled
      per OQ6.
- [x] 8.2 Put the upgrade note in the pull request's Release impact: the
      new default resizes the existing `boopd-scan-grype-db` claim. If
      its StorageClass does not have `allowVolumeExpansion: true`,
      Kubernetes rejects the change and the upgrade fails. Those installs
      should set `boopd.runners.grype.db.volumeSize: 5Gi` before
      upgrading, or recreate the volume; it only holds the downloaded
      database. Staying on 5Gi leaves updates failing.
- [x] 8.3 After the release (a person's): upgrade the homelab, leave
      `schedule_cadence` at its default, set `cadence` back to `24h`, and
      drop the 15Gi override now that it is the default.
  - **Done 2026-12-30:** the worker, API, ingest, scan worker and UI
    run 0.23.0; both Apps have `cadence = "24h"` and no
    `schedule_cadence`, so the 2h default applies.
- [ ] 8.4 _(deferred - human required: needs the Monday window on the homelab)_ After the next Monday window (a person's): the issue's check.
      A scheduled update in `nix-config` opened on its own, and
      `boopd_repos_schedule_stale` did not move.
- [ ] 8.5 _(deferred - human required: needs a week of homelab run counts)_ Record the run counts for one week before and after under
      Findings, and close issue #80.

<!--docz:tasks:end-->

<!--docz:criteria:start-->
#### Success Criteria

- Issue #80's "Done when": a scheduled update in `nix-config` opens
  without a dashboard checkbox being ticked.
- The hourly `CheckVulnDB` succeeds on the upgraded homelab.

<!--docz:criteria:end-->
<!--docz:phase:end-->

---

<!--docz:file-changes:start-->
## File Changes

| File | Action | Description |
| ---- | ------ | ----------- |
| `internal/config/schema.go`, `config.go`, `validate.go` | Modify | `schedule_cadence`, default, validation |
| `internal/activities/plan.go` | Modify | `RunPlan.ScheduleCadence` |
| `internal/workflows/run_types.go` | Modify | `RunPlan.ScheduleCadence`, `RepoState.HeldSince`, `HeldStale` |
| `internal/workflows/repo.go` | Modify | version gate, next due time, stale signal |
| `internal/workflows/names.go` | Modify | the change id, the metric name |
| `internal/workflows/schedule.go` | Create | `ScheduleHeld` and the threshold |
| `internal/renovate/testdata/renovate-44-not-scheduled.log` | Create | a real run with every update held |
| `test/stub-renovate/fixtures/` | Create | the held fixture |
| `test/e2e/` | Modify | the worker and chart cases |
| `charts/boopd/` | Modify | value, schema, `PrometheusRule`, unit tests |
| `docs/config.md`, `examples/boopd.hcl` | Modify | the setting and the schedules section |
| `docs/design/0001-…md` | Modify | the OQ4 amendment |
| `internal/config/scans.go`, `scans_test.go` | Modify | `DefaultRunnerDBVolumeSize` to 15Gi |
| `internal/jobspec/vulndb.go`, `testdata/vulndb.yaml` | Modify | `update` under `boopd-scan exec`, `/tools` mounted |
| `cmd/boopd-scan/exec.go`, `internal/scan/execreport.go` | Modify, create | exit code and stderr tail to the termination message |
| `internal/scan/scanrun/vulndb.go` | Modify | read the failure, keep Grype's error, record the age |
| `test/stub-scanner/` | Modify | a failing `db update` |
| `charts/boopd/values.yaml`, `templates/scan-resources.yaml`, `tests/scan_test.yaml` | Modify | the 15Gi default |
| `docs/scanning.md`, `docs/design/0007-…md` | Modify | the size and why, a failed update, upgrading from 5Gi |
| `internal/kube/kube.go`, `metrics.go` | Modify | no error status on the delete poll's 404 |

<!--docz:file-changes:end-->

<!--docz:testing:start-->
## Testing Plan

- [x] The real Renovate in a GitHub dry run proves the report's shape,
      kept as a parser fixture.
- [x] The worker e2e in k3d proves a held repository runs early and a
      clear one does not.
- [x] Workflow tests cover the edges e2e cannot reach cheaply: failed
      runs inside a streak, ContinueAsNew, the eight-day threshold, the
      default version.
- [x] A replay test covers histories from before the change.
- [x] Config table tests cover the default, `"0s"`, and a value above
      `cadence`.
- [x] Phase 6: the `exec` and `CheckVulnDB` tests in 6.3, the scan e2e
      with a failing `db update`, and the regenerated Job golden.
- [x] Phase 7: the delete poll's 404 and another failure, in
      `internal/kube`'s tests.

<!--docz:testing:end-->

<!--docz:dependencies:start-->
## Dependencies

- Docker for `just e2e`.
- No new module, image or chart dependency.
- Phase 8 needs a release and the homelab, both a person's.
- Phase 6's default needs a StorageClass that allows volume expansion on
  an install that already has the claim (the upgrade note in 8.2).

<!--docz:dependencies:end-->

## Open Questions

The plan above is written on option a of each. All seven were decided
on 2026-12-30.

### OQ1: What is the default `schedule_cadence`?

**Decision (2026-12-30): a.** Taken with a reservation: twelve runs a day for
a repository that is holding something looks heavy. The setting is per
App, so it can be raised without a release, and task 8.5's run counts
decide whether the default stays.

- **a (recommended): `2h`.** A six-hour window gets about three
  attempts, so one failed or late run does not lose a week. Twelve runs
  a day for a repository that is holding something.
- **b: `1h`.** Renovate's own granularity and what the hosted app does.
  Meets any valid window; 24 runs a day.
- **c: `4h`.** Six runs a day. One attempt, sometimes two, in a six-hour
  window; misses windows under four hours.
- **other:**

### OQ2: Where is it configured?

**Decision (2026-12-30): a.**

- **a (recommended): on the `app` block, beside `cadence`.** It is the
  same kind of setting, and the App already decides the shared preset
  whose schedule it serves.
- **b: once, in the `runs` block.** One value for every App. Simpler, and
  wrong the day two Apps have presets with different windows.
- **other:**

### OQ3: What priority does a schedule run have?

**Decision (2026-12-30): a.**

- **a (recommended): normal, like the cadence's run.** It queues with
  everything else for the budget.
- **b: low.** It never delays a cadence or event run, but on a busy
  installation it may be admitted after the window has closed, which is
  the failure this plan removes.
- **other:**

### OQ4: When is a held repository stale?

**Decision (2026-12-30): a.**

- **a (recommended): a constant, eight days.** One day past the longest
  common schedule, a week. A monthly schedule trips it, and the alert's
  text says so.
- **b: a setting.** `schedule_stale_after` on the app. One more knob for
  a signal that is only a hint.
- **c: no stale signal in this plan.** Ships the fix sooner and leaves
  the next silent case silent.
- **other:**

### OQ5: Does the 24h default for `cadence` change?

**Decision (2026-12-30): a.**

- **a (recommended): no.** With this plan a repository with nothing held
  has no reason to run more than daily.
- **b: lower it, for example to `12h`.** Halves the delay before a new
  release is first seen, and doubles the runs of every quiet repository.
- **other:**

### OQ6: Which release label?

**Decision (2026-12-30): a.**

- **a (recommended): `minor`.** A new setting with a default that
  changes behaviour: held repositories run more often after the upgrade.
  Phase 6's new default resizes a volume, which also wants more than a
  patch.
- **b: `patch`.** It fixes a bug, issue #80.
- **other:**

### OQ7: What if the report does not list held branches?

**Decision (2026-12-30): a.**

Only if Phase 1 finds that.

- **a (recommended): read it from the Dependency Dashboard.**
  `internal/renovate/dashboard` already parses the "Awaiting Schedule"
  section. It costs a read of the issue after the run and works only
  where the dashboard is on.
- **b: lower `cadence`'s default instead** and drop the second cadence.
- **other:**

<!--docz:references:start-->
## References

- [Issue #80](https://github.com/donaldgifford/boop/issues/80): scheduled
  updates never open.
- [DESIGN-0001](../design/0001-boopd-spike-workflows-runrenovate-activity-and-worker.md)
  § RepoWorkflow and OQ4: the cadence model this amends.
- [INV-0011 in `donaldgifford/nix-config`](https://github.com/donaldgifford/nix-config/tree/docs/inv-flake-lock-drift/docs/investigation):
  the investigation behind the issue.
- [Renovate's scheduling docs](https://github.com/renovatebot/renovate/blob/44.149.2/docs/usage/key-concepts/scheduling.md)
  at 44.149.2.
- [DESIGN-0007](../design/0007-scanner-workflows-syft-grype-and-trivy-as-runners.md)
  and [`docs/scanning.md`](../scanning.md): the Grype database volume
  (Phase 6).
- [Renovate's `BranchResult`](https://github.com/renovatebot/renovate/blob/44.149.2/lib/workers/types.ts)
  at 44.149.2.

<!--docz:references:end-->
