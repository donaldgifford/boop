---
id: IMPL-0006
title: "Sandboxed execution of repository code in Renovate runs"
status: In Progress
author: Donald Gifford
created: 2026-10-25
---

<!-- markdownlint-disable-file MD024 MD025 MD041 -->

# IMPL-0006: Sandboxed execution of repository code in Renovate runs

<!--toc:start-->
<!-- markdownlint-capture -->
<!-- markdownlint-disable MD013 -->
- [Objective](#objective)
- [Scope](#scope)
  - [In Scope](#in-scope)
  - [Out of Scope](#out-of-scope)
- [Findings (2026-10-25)](#findings-2026-10-25)
- [Findings (2026-11-04/05, homelab)](#findings-2026-11-0405-homelab)
- [Implementation Phases](#implementation-phases)
  - [Phase 1: Verify the platform assumptions](#phase-1-verify-the-platform-assumptions)
    - [Tasks](#tasks)
    - [Success Criteria](#success-criteria)
  - [Phase 2: The floor list and the Renovate drift test](#phase-2-the-floor-list-and-the-renovate-drift-test)
    - [Tasks](#tasks-1)
    - [Success Criteria](#success-criteria-1)
  - [Phase 3: Configuration](#phase-3-configuration)
    - [Tasks](#tasks-2)
    - [Success Criteria](#success-criteria-2)
  - [Phase 4: The profile resolver](#phase-4-the-profile-resolver)
    - [Tasks](#tasks-3)
    - [Success Criteria](#success-criteria-3)
  - [Phase 5: The Job builder](#phase-5-the-job-builder)
    - [Tasks](#tasks-4)
    - [Success Criteria](#success-criteria-4)
  - [Phase 6: The narrowed token](#phase-6-the-narrowed-token)
    - [Tasks](#tasks-5)
    - [Success Criteria](#success-criteria-5)
  - [Phase 7: Floor detection in PlanRun](#phase-7-floor-detection-in-planrun)
    - [Tasks](#tasks-6)
    - [Success Criteria](#success-criteria-6)
  - [Phase 8: RunRenovate, RepoWorkflow and failing closed](#phase-8-runrenovate-repoworkflow-and-failing-closed)
    - [Tasks](#tasks-7)
    - [Success Criteria](#success-criteria-7)
  - [Phase 9: Observability](#phase-9-observability)
    - [Tasks](#tasks-8)
    - [Success Criteria](#success-criteria-8)
  - [Phase 10: Chart](#phase-10-chart)
    - [Tasks](#tasks-9)
    - [Success Criteria](#success-criteria-9)
  - [Phase 11: End to end](#phase-11-end-to-end)
    - [Tasks](#tasks-10)
    - [Success Criteria](#success-criteria-10)
  - [Phase 12: Documentation](#phase-12-documentation)
    - [Tasks](#tasks-11)
    - [Success Criteria](#success-criteria-11)
  - [Phase 13: Releases and the homelab](#phase-13-releases-and-the-homelab)
    - [Tasks](#tasks-12)
    - [Success Criteria](#success-criteria-12)
- [File Changes](#file-changes)
- [Testing Plan](#testing-plan)
- [Dependencies](#dependencies)
- [Open Questions](#open-questions)
  - [OQ1: How is the work split into PRs?](#oq1-how-is-the-work-split-into-prs)
  - [OQ2: How does the worker know the sandbox RuntimeClass exists?](#oq2-how-does-the-worker-know-the-sandbox-runtimeclass-exists)
  - [OQ3: Where does the Renovate drift test run?](#oq3-where-does-the-renovate-drift-test-run)
  - [OQ4: When does PlanRun look for floor files?](#oq4-when-does-planrun-look-for-floor-files)
  - [OQ5: Which permissions does the default sandbox token set carry?](#oq5-which-permissions-does-the-default-sandbox-token-set-carry)
  - [OQ6: Where does the needs-sandbox repository event go before the store exists?](#oq6-where-does-the-needs-sandbox-repository-event-go-before-the-store-exists)
  - [OQ7: What does report mode do to a floor repository?](#oq7-what-does-report-mode-do-to-a-floor-repository)
  - [OQ8: User namespaces for ordinary Jobs?](#oq8-user-namespaces-for-ordinary-jobs)
  - [OQ9: Pending timeout for sandboxed Jobs?](#oq9-pending-timeout-for-sandboxed-jobs)
  - [OQ10: How does e2e stand in for Kata?](#oq10-how-does-e2e-stand-in-for-kata)
  - [OQ11: Where do the floor managers' default patterns come from at build time?](#oq11-where-do-the-floor-managers-default-patterns-come-from-at-build-time)
  - [OQ12: What happens to the python profile's PIP_ONLY_BINARY and UV_NO_BUILD?](#oq12-what-happens-to-the-python-profiles-pip_only_binary-and-uv_no_build)
  - [OQ13: How do sandboxed runs reach an in-cluster registry?](#oq13-how-do-sandboxed-runs-reach-an-in-cluster-registry)
- [References](#references)
<!-- markdownlint-restore -->
<!--toc:end-->

<!--docz:objective:start-->
## Objective

Build DESIGN-0005's sandboxed tier, with every DESIGN-0005 open question
resolved as recorded there (2026-10-25):

- **A floor** of Renovate managers that execute repository code with no
  Renovate gate. A repository with one runs only in the sandbox.
  Ordinary runs force those managers off, so they never execute outside
  it.
- **A `sandbox` block and sandboxed profiles** in `boopd.hcl`. A
  sandboxed profile's `unsafe_executions` is the only path to Renovate's
  `allowedUnsafeExecutions`.
- **Sandboxed Jobs:** Kata's RuntimeClass, any Kata-capable worker by
  default (dedicated nodes optional), a no-RBAC ServiceAccount, no
  shared Redis, an egress policy for `cilium`, `kubernetes` or
  `vpc-cni`, and a token without `workflows`.
- **Fail closed:** a run that needs the sandbox and cannot have it does
  not happen, and says so (`needs-sandbox`).
- **A drift test** that ties the floor, the gated list and the floor
  managers' file patterns to the pinned Renovate image.
- **User namespaces for ordinary Jobs**, opt-in and off by default
  (OQ8): each runc Job gets its own host uid range.

**Implements:** DESIGN-0005. Re-scopes IMPL-0001 8.8, which runs against
this tier once Phase 13 is done.
<!--docz:objective:end-->

<!--docz:scope:start-->
## Scope

<!--docz:in-scope:start-->
### In Scope

- Go:
  - `internal/profiles`: the floor, raising to a sandboxed profile;
  - `internal/renovate/unsafe` (new): the floor list, the gated list and
    the floor managers' default `managerFilePatterns`, generated from
    the pinned image;
  - `internal/config`: the `sandbox` block, `sandboxed`,
    `unsafe_executions`, `egress_allow`, `floor_mode`, `floor_add`,
    `sandbox.token_permissions`, validation, `BuildInput`;
  - `internal/jobspec`: the sandboxed pod spec, the forced floor
    disable, `allowedUnsafeExecutions`, `force` added to the forbidden
    options;
  - `internal/platform` and `internal/platform/github`: `Mint` with
    permissions; a tree listing;
  - `internal/activities`: PlanRun's floor detection; RunRenovate's
    sandbox check and the `NeedsSandbox` error;
  - `internal/workflows`: `RunPlan.Sandboxed`, the `needs-sandbox`
    phase, the `Sandboxed` search attribute, `RunResult` fields, a
    versioned branch;
  - `internal/worker` and `internal/observability`: the sandbox
    readiness gauge and the new metrics.
- `test/fakegithub`: the tree endpoint, recorded mint permissions.
- `test/e2e`: sandbox scenarios in k3d.
- `charts/boopd`: values, schema, the ServiceAccount, the egress
  policies, RBAC for the RuntimeClass check, quota, alerts, NOTES.
- Docs: `docs/sandbox.md` (new), `docs/config.md`, `examples/boopd.hcl`,
  CLAUDE.md, DESIGN-0005 status.
<!--docz:in-scope:end-->

<!--docz:out-of-scope:start-->
### Out of Scope

- **A Kata VMM other than the RuntimeClass's default** (INV-0003).
- **Nix flake updates** (INV-0004).
- **Splitting the token from the execution** (DESIGN-0005 OQ4 b).
- **A sandbox cache** (DESIGN-0005 OQ7 b), until scale asks for it.
- **An egress proxy** for name-based filtering without Cilium.
- **The DESIGN-0004 store columns**: the fields land in `RunResult`;
  the store picks them up when IMPL-0005 runs.
<!--docz:out-of-scope:end-->
<!--docz:scope:end-->

## Findings (2026-10-25)

From reading the code and running the pinned image for this plan:

- **The chart pins `renovate:44-full` 44.149.2** (`charts/boopd/values.yaml`)
  and the builder sets `binarySource=global`. The tools are in the image
  (`pip-compile`, `uv`, `poetry`, `pdm`, `pipenv`, `bundler`, `pod`,
  `mix`, `dotnet`, `conan`, `gradle`, `java`, `bazel`, `mise`, `go`;
  `nix` as a shim; no `mvn`, no `pixi`). Its `allowedUnsafeExecutions`
  list matches 44.179.2's, and `maven-wrapper` is ungated in both.
- **Forcing a floor manager off works only with its default patterns.**
  `RENOVATE_FORCE='{"pip-compile":{"enabled":false}}'` failed the
  repository ("managerFilePatterns is not iterable"). Adding the
  manager's default `managerFilePatterns` to the forced object worked:
  `pip-compile` left the report of `boop-fixture-python-sdist` and the
  other managers stayed (`dryRun: extract`).
  The builder therefore needs each floor manager's defaults, which
  Phase 2 generates.
- **Kata rejects `hostUsers: false`.** Kubernetes documents user
  namespaces for runtimes that isolate with Linux namespaces, and Kata's
  handler reports "does not support user namespaces". DESIGN-0005 no
  longer sets it on sandboxed Jobs; Phase 1 confirms it in the homelab.
- **The pod posture is already restricted** (`internal/jobspec/job.go`
  `podTemplate`): non-root, read-only root, all capabilities dropped,
  `RuntimeDefault` seccomp, no ServiceAccount token, no service links,
  `emptyDir` work and `/tmp`, `activeDeadlineSeconds`. Profiles already
  carry `RuntimeClassName`, `NodeSelector` and `Tolerations`
  (`PodOverlay`).
- **`Minter.Mint` takes repository IDs only** (`internal/platform/platform.go`);
  the GitHub client sends `repository_ids` and no `permissions`, so the
  token has every permission the App has.
- **`RepoState.Managers` only grows** (`mergeManagers`), which suits the
  floor: a repository seen with a floor manager stays sandboxed.
- **RepoWorkflow is already versioned** (`GetVersion` for
  `capacity-lease-1`) and replay-tested
  (`internal/workflows/testdata/replay/`); the `needs-sandbox` branch
  follows the same pattern.
- **The worker's Role is namespaced** (`charts/boopd/templates/rbac.yaml`);
  checking that a RuntimeClass exists is a cluster-scoped read (OQ2).
- **The homelab** has Kata 3.32.0 on all five workers, RuntimeClass
  `kata` (overhead 250m and 250Mi, node selector
  `runtime.hoomlab.dev/kata: "true"`; corrected 2026-11-05, it changed
  in homelab #284), Cilium 1.20.1 and Kubernetes 1.36.5. Its `boopd.hcl` gained
  `profile_rule` blocks for the `:python` and `:node` presets on
  2026-10-26 (v0.5.4).
- **The python profile does not contain pip-compile** (2026-10-26).
  `boop-fixture-python-sdist` resolved to `python`; a rebase of its PR #1
  (run attempt 6, branch at `a600d2d`) regenerated `requirements.txt`
  with no artifact error. The `git+` dependency was therefore built and
  its `setup.py` ran: `--only-binary` covers index lookups, not direct
  references. The run also wrote `--only-binary :all:` into the
  generated `requirements.txt`, so the flag passes to whoever installs
  from it (OQ12). This is the case the floor and the sandbox exist for:
  `pip-compile` is a floor manager, so in `enforce` mode the repository
  runs only in the sandbox.

## Findings (2026-11-04/05, homelab)

Tasks 1.2 and 1.3 ran in the homelab as part of its IMPL-0018 Phase 1
(tasks 1.8, 1.9, 1.8b), on Talos v1.13.12, Kata 3.32.0. The manifests
are in the homelab repo under `docs/impl/assets/0018/`
(`10-boop-posture.yaml`, `09-net.yaml`, `11-guest-seccomp.yaml`).

- **The posture runs under Kata.** uid 12021, read-only root,
  `CapEff` 0, `emptyDir` `/work` and `/tmp`, no ServiceAccount token,
  with the chart's pinned `renovate:44-full` (44.149.2): Renovate
  starts, Python 3.14.8, Ruby 4.0.7, OpenJDK 25 and bundler 4.0.22 are
  present, and `pip-compile` writes a pinned `requirements.txt` from
  `/work`. Guest kernel `6.18.35`, node `6.18.57-talos`.
  Creation to started with the image cached: **4 s** on `work05`
  (2 s for a small image; runc 1 s). That is the number OQ9 needs.
- **`hostUsers: false` is rejected**, as the earlier Finding expected:
  `FailedCreatePodSandBox … RuntimeClass handler "kata" does not
  support user namespaces`.
- **The VMM is Cloud Hypervisor**, not QEMU (the extension's
  `configuration.toml` is `[hypervisor.clh]`). INV-0003's starting
  point is CLH.
- **The pod's seccomp profile is not applied in the guest by
  default.** The extension sets `disable_guest_seccomp = true`, so with
  `RuntimeDefault` the guest shows `Seccomp: 0` and `unshare -U`
  succeeds. The pod annotation
  `io.katacontainers.config.runtime.disable_guest_seccomp: "false"`
  turns it back on for that pod: `Seccomp: 2`, and `unshare -U` gets
  `Operation not permitted`. The homelab's CRI config allows
  `io.katacontainers.*` pod annotations; a cluster that doesn't would
  drop it. Without user namespaces this profile is one of the layers
  in front of the guest kernel, so sandboxed Jobs set the annotation
  (5.8).
- **`toFQDNs` egress policy holds for a Kata pod.** A
  `CiliumNetworkPolicy` with the DNS proxy and `toFQDNs` on 443:
  `api.github.com` allowed; `example.com`, the node's `:10250`, the
  Kubernetes API and `169.254.169.254` denied, and Hubble logs each
  as `Policy denied DROPPED`. The same holds for a container nested
  inside the pod (via dind), so traffic can't route around it.
- **Plain `emptyDir` volumes are virtio-fs in the guest**, not
  guest-local. That's fine for `/work` and `/tmp` (pip-compile ran on
  them). It only matters for overlay mounts, which Renovate doesn't
  make.
- **Metrics are pod-level only.** `container_memory_working_set_bytes`
  is reported for the pod's cgroup, not per container.

## Implementation Phases

Each phase ends with `just lint`, `just test` and its own checks green,
and one commit per numbered task. The PR split is OQ1.

### Phase 1: Verify the platform assumptions

#### Tasks

- [x] 1.1 Record the forced-disable result above in a test fixture:
  `internal/renovate/testdata/renovate-44-forced-floor.log`, the
  `dryRun: extract` run over `boop-fixture-python-sdist` with the forced
  object, sanitized like the 4.5 fixtures, with the command in the
  testdata README.
  Recorded on 2026-11-09 with the pinned 44.149.2 and the forced object
  built from `internal/renovate/unsafe` (the data `jobspec` uses), so the
  fixture and the builder's object come from one source; the report
  keeps `pip_requirements` and `renovate-config`, drops `pip-compile`,
  and has no problems (`TestScanner_Renovate44ForcedFloor`).
- [x] 1.2 **Deferred, human required.** In the homelab, run a pod with
  the boopd Job's exact posture (`internal/jobspec` output for a
  sandboxed profile, applied by hand) under `runtimeClassName: kata`:
  - it schedules on a Kata worker and `uname -r` differs from the node's;
  - Renovate 44-full starts with the read-only root filesystem and runs
    `pip-compile`, `bundler` and `./gradlew` from the fixtures;
  - the same pod with `hostUsers: false` is rejected (records the
    Finding);
  - the time from creation to Running, for the pending timeout (OQ9).

  Done 2026-11-04 (Findings, 2026-11-04/05). `pip-compile` ran and
  `bundle --version` answered; `./gradlew` was not run because the spike
  had no fixture checkout. It carries into 13.4's homelab checks over
  the fixtures. Also found: seccomp is off in the guest unless the pod
  carries an annotation (5.8).
- [x] 1.3 **Deferred, human required.** A `CiliumNetworkPolicy` with
  `toFQDNs` and the DNS proxy, selecting a Kata pod, allows
  `api.github.com` on 443 and denies `example.com`, the node address,
  the Kubernetes API and `169.254.169.254`; Hubble shows the denials.
  Done 2026-11-04: all as expected, nested containers included
  (Findings, 2026-11-04/05).
- [x] 1.4 Mint a token with the narrowed permissions (OQ5's set) for a
  fixture repository. Done 2026-11-09 with
  `scripts/sandbox-token-check.sh` against `boop-fixture-sandbox-token`
  (no Renovate config, so boopd never onboards it): GitHub granted
  exactly `{"checks":"write","contents":"write","issues":"write",
  "metadata":"read","pull_requests":"write","statuses":"write",
  "vulnerability_alerts":"read"}`. The live Renovate run with that token
  (branch, PR, dashboard, the refused workflow push,
  `renovate/stability-days`) moved to 13.4: it changes no code, and the
  homelab runs it through boopd's own mint with the image cached.
- [x] 1.5 **Deferred, human required.** (OQ13 b) Under 1.3's sandbox
  `CiliumNetworkPolicy` with `registry.fartlab.dev` in `toFQDNs`, a Kata
  pod pulls a manifest from `https://registry.fartlab.dev/v2/` by name.
  If the name resolves to one of the cluster's LoadBalancer addresses,
  kube-proxy replacement may hand the connection to the in-cluster
  backend before the FQDN rule sees it, and it is denied. Record the
  resolved address and the result; if it is denied, the choice is the
  registry's external route or OQ13 a, back to the user.

  First run 2026-11-09: the name resolves to 172.20.10.100,
  `gateway/cilium-gateway-internal`. The FQDN rule did match (the
  Gateway's Envoy, not zot, is the next hop), and `example.com` timed
  out as it should. But the pod got HTTP 403 on `/v2/` where the
  internet gets 200: the Gateway refuses in-cluster sources, most
  likely by enforcing zot's policy against the pod's identity.

  Resolved 2026-11-09: nothing on the zot side has a policy, and zot
  allows anonymous reads. For an in-cluster client, Cilium's Gateway
  also checks the client's own egress policy against the real backend
  (`zot` pods on 5000) and Envoy answers a denial with 403. That is why
  the homelab already has `boopd-runs-registry` (egress to `zot:5000`)
  for ordinary runs. So the answer to OQ13 is settled without a rerun:
  boopd's chart renders no in-cluster egress (b stands), and an
  operator whose registry sits behind an in-cluster Gateway adds one
  narrow policy from `boopd.dev/sandbox: "true"` pods to the registry's
  backend port (12.1 documents it; the homelab's is 13.2).

#### Success Criteria

- The forced-disable fixture is committed and its test passes.
- 1.2–1.5 results are written into this document's Findings, with any
  change they force to DESIGN-0005 made there first.

### Phase 2: The floor list and the Renovate drift test

#### Tasks

- [x] 2.1 `internal/renovate/unsafe`: `Floor` (the ungated managers:
  `maven-wrapper`, `pip-compile`, `pipenv`, `poetry`, `pep621`, `bundler`,
  `cocoapods`, `mix`, `nuget`, `conan`), `Gated` (Renovate's `allowedValues`), and
  `DefaultFilePatterns(manager)`; the data in a generated
  `zz_generated.go` with the image digest it came from. Also
  `IsGated`, `IsManager`, `ExecManagers`, and the managers whose
  defaults are built at run time (`flux`, `gradle`, `hermit`,
  `renovate-config`), which have no static patterns. `pip-compile`'s
  default list is empty, so the forced object carries `[]`.
- [x] 2.2 `cmd/renovate-unsafe-gen` (or a `go:generate` program):
  extracts `dist/config/options/index.js` and each floor manager's
  `index.js` from the image named in `charts/boopd/values.yaml`, and
  writes `zz_generated.go`. `just generate-unsafe` runs it. The reader
  is `internal/renovate/unsafe/distscan`, which reads the JavaScript as
  text and follows relative imports transitively (poetry, pep621 and
  conan reach `util/exec` only through helpers). The committed file was
  generated on 2026-11-09 from Renovate 44.149.2's published npm
  `dist`, the code the pinned image ships, because Docker was down; the
  drift test checks it against the image.
- [x] 2.3 The drift test (OQ3): under the `renovate` build tag, it
  re-reads the pinned image and fails when `allowedValues`, the set of
  managers whose artifact code imports `util/exec`, or any floor
  manager's default patterns differ from `zz_generated.go`. The message
  names the new or changed entries and the decision to make.
  `drift_test.go`, `just test-renovate`. CI's `renovate-drift` job ran
  it against the pinned image on PR #40 and passed: the file generated
  from the npm `dist` matches the image's.
- [x] 2.4 CI: a `renovate-drift` job running the tagged test, required
  when `charts/boopd/values.yaml` or `internal/renovate/unsafe` change.
  The job runs on those paths and passed on `main` after PR #40 merged.
  It is **not** a required check (decided 2026-11-10): `main` is
  user-owned, so a ruleset cannot let GitHub Actions bypass it, and
  Changelog Regen pushes to `main` with `GITHUB_TOKEN`. Requiring it
  would need Changelog Regen to push with a deploy key that bypasses
  the ruleset; until then a drift failure shows on the PR but does not
  block the merge.
- [x] 2.5 DESIGN-0005's upstream tracking table points at
  `internal/renovate/unsafe` as the source of truth.

#### Success Criteria

- `zz_generated.go` regenerates byte-for-byte from the pinned image.
- The drift test fails when an entry is removed from the generated
  file, and passes on the committed one.

### Phase 3: Configuration

#### Tasks

- [x] 3.1 `internal/config/schema.go`: a top-level `sandbox` block
  (`runtime_class`, `service_account`, optional `node_selector` and
  `toleration`, `egress_allow`, `floor_mode` = `report` | `enforce`,
  `floor_add`, `token_permissions`, `pending_timeout`); profile
  attributes `sandboxed`, `unsafe_executions`, `egress_allow`.
- [x] 3.2 Decoding into `config.Sandbox` and `config.Profile` fields,
  with defaults: `floor_mode = "report"` (DESIGN-0005 OQ13),
  `service_account = "boopd-sandbox"`, OQ5's permission set.
- [x] 3.3 Validation with HCL positions:
  - `unsafe_executions` only on a sandboxed profile, values from
    `unsafe.Gated`;
  - a sandboxed profile with `pod.runtime_class_name`, `node_selector`
    or `toleration` is an error (the sandbox owns placement);
  - `floor_add` names known Renovate managers;
  - `sandboxed = true` with no `sandbox` block is a warning in
    `report` mode and an error in `enforce` mode;
  - `token_permissions` may not include `workflows`, `administration`
    or `secrets`.

  Also: `runtime_class` and `service_account` are DNS names, egress
  hosts are DNS names with an optional `*.`, and token levels are `read`
  or `write`. Without a `sandbox` block `floor_mode` is `report`, so a
  sandboxed profile there is always the warning.
- [x] 3.4 `config.BuildInput` carries the sandbox and the profile's
  sandbox fields to `jobspec`. A sandboxed profile gets
  `BuildInput.Sandbox` when the file has a `sandbox` block, and
  `Profile.Sandboxed` and `Profile.UnsafeExecutions` always, so jobspec
  can refuse it without one (5.5). An ordinary profile gets
  `ForceDisable` (`Config.Floor`: the floor plus `floor_add`) in
  `enforce` mode and `HostUsers` (`*bool`) from `runs.host_users`.
  Egress stays in the config for the chart.
- [x] 3.5 Golden HCL (`internal/config/testdata/golden.hcl`) and one
  failing case per rule; `examples/boopd.hcl` gains a commented
  `sandbox` block and sandboxed `python` and `jvm` profiles;
  `docs/config.md` documents every key (the reference test keeps it
  complete).
  The example's `sandbox` block is commented out, so its three
  sandboxed profiles validate with a warning each.
- [x] 3.6 `runs.host_users` (bool, default `true`, OQ8): `false` asks
  for a user namespace in ordinary Jobs. A sandboxed profile is never
  given one, and the setting is documented as runc-only.
  Landed with 3.2 (decode, docs) and 3.4 (`BuildInput.HostUsers`).
- [x] 3.7 (OQ12) Remove `PIP_ONLY_BINARY` and `UV_NO_BUILD` from the
  python profile in `charts/boopd/values.yaml` and `examples/boopd.hcl`;
  `docs/config.md` says why (Findings, 2026-10-26).

#### Success Criteria

- `boopd config validate` accepts the example and rejects each failing
  case at the right position.
- The reference test passes with the new keys.

### Phase 4: The profile resolver

#### Tasks

- [x] 4.1 `profiles.New` takes the floor (`unsafe.Floor` plus
  `floor_add`) and which profiles are sandboxed.
- [x] 4.2 `Resolve` returns the profile and whether the floor raised it:
  with a floor manager, a profile below the least strict sandboxed
  profile in `order` is raised to it; rules can raise, never lower.
- [x] 4.3 Unknown managers (empty) with a sandbox configured resolve as
  if a floor manager were present (DESIGN-0005 § Learning the managers
  safely).
- [x] 4.4 Table tests: no floor manager; a floor manager under an
  ordinary profile; already sandboxed; no sandboxed profile defined (an
  error from `New`, caught by validation); empty managers with and
  without a sandbox; `floor_add`.

  Landed together: `profiles.New(..., floor *Floor)` with `Floor{Managers,
  Sandboxed, Configured}` (nil is no floor), and `Resolve` returns
  `(profile, raised)`. `Config.Resolver` passes the floor when the file
  has a `sandbox` block or a sandboxed profile, so a file with neither
  resolves exactly as before. An ordinary profile stricter than every
  sandboxed one is raised to the strictest sandboxed profile. A `sandbox`
  block with no sandboxed profile is a validation error.

#### Success Criteria

- The resolver table passes, including every row above.
- `PlanRun`'s existing tests pass unchanged for configurations without
  a `sandbox` block.

### Phase 5: The Job builder

#### Tasks

- [x] 5.1 `jobspec.BuildInput.Sandbox` (`*Sandbox`: runtime class,
  ServiceAccount, optional node selector and tolerations, unsafe
  executions). With it, `podTemplate` sets `runtimeClassName`, the
  placement when given, `serviceAccountName`, an ephemeral-storage
  request and limit, and the `boopd.dev/sandbox: "true"` label.
- [x] 5.2 Sandboxed: `RENOVATE_REDIS_URL` is not set;
  `allowedUnsafeExecutions` is written into `RENOVATE_CONFIG` from the
  profile, after `ValidateOptions` (it stays forbidden as raw input).
- [x] 5.3 Ordinary with `floor_mode = "enforce"`: `RENOVATE_CONFIG`
  gains `force` with `{ "<manager>": { enabled: false,
  managerFilePatterns: <default> } }` for every floor manager.
- [x] 5.4 `force` joins `forbiddenOptions`: the builder owns it, so
  neither global config nor a profile can set it.
- [x] 5.5 `ErrNeedsSandbox` when a profile has `unsafe_executions` and
  no `Sandbox` is given.
- [x] 5.6 Tests: the env table and golden Job for an ordinary run, an
  ordinary run in `enforce` mode, a sandboxed run with and without
  dedicated placement, `force` rejected in global and profile config.
- [x] 5.7 `BuildInput.HostUsers`: when `false` and the run is not
  sandboxed, `podTemplate` sets `hostUsers: false`; a sandboxed run
  never sets it (Kata rejects it). A golden Job for each case.
- [x] 5.8 Sandboxed: the pod template carries the annotation
  `io.katacontainers.config.runtime.disable_guest_seccomp: "false"`
  next to `RuntimeDefault`, so the profile applies inside the guest
  (Findings, 2026-11-04/05). The sandboxed golden Jobs include it;
  ordinary Jobs don't. `docs/sandbox.md` (12.1) says that the cluster's
  CRI config must allow `io.katacontainers.*` pod annotations.

  Landed together. The unsafe executions live on `jobspec.Profile`
  (with `Sandboxed`), not on `Sandbox`, so 5.5's check needs no Sandbox
  to read them. `ErrNeedsSandbox` covers a sandboxed profile as well as
  one with unsafe executions. Sandboxed pods default to 2Gi/10Gi
  ephemeral storage unless the profile sets it. A forced manager whose
  default patterns are built at run time is `ErrNoDefaultPatterns`, and
  config rejects it in `floor_add` under `enforce`. The golden Jobs are
  `internal/jobspec/testdata/*.yaml` (`-update` rewrites them); the
  comparison with the Phase 1.1 fixture waits on 1.1. The
  `docs/sandbox.md` note is 12.1's.

#### Success Criteria

- Golden Jobs match for all six shapes; the forced object matches the
  Phase 1.1 fixture's.
- `TestBuildEnv_RejectsForbiddenOptions` covers `force`.

### Phase 6: The narrowed token

#### Tasks

- [x] 6.1 `platform.Minter.Mint(ctx, installationID, repoIDs, perms)`
  with `perms map[string]string` (nil keeps today's behaviour);
  `internal/platform/github` sends `permissions` in the access-token
  request.
- [x] 6.2 `RunRenovate` passes `sandbox.token_permissions` for sandboxed
  runs; ordinary runs pass nil.
- [x] 6.3 `test/fakegithub` records the requested permissions per token
  and rejects a permission the fake App was not granted (GitHub answers
  422).
- [x] 6.4 A 422 on mint is a non-retryable `TokenPermissions` error with
  the missing permission named, so a misconfigured set fails loudly.

  Landed together. The GitHub client builds the access-token request by
  hand so an unknown permission name reaches GitHub rather than being
  dropped by go-github's struct. GitHub's 422 does not say which
  permission it refused, so the error names the requested set; the fake
  names the permission in its body. The error type is
  `workflows.ErrTypeTokenPermissions` (`token-permissions`); until
  Phase 8, RepoWorkflow treats it like any other failed run.

#### Success Criteria

- The mint request body carries the set for sandboxed runs only
  (`fakegithub` assertion).
- A set the App lacks fails the run with `TokenPermissions`.

### Phase 7: Floor detection in PlanRun

#### Tasks

- [x] 7.1 `internal/platform/github`: `ListTree(ctx, repo, ref)` over
  `GET /repos/{owner}/{repo}/git/trees/{ref}?recursive=1`, returning
  paths and `truncated`.
- [x] 7.2 `unsafe.MatchFloor(paths)`: the floor managers whose default
  patterns match any path.
- [x] 7.3 `PlanRunInput` gains `RepoID` and `DefaultBranch`;
  `PlanRun` lists the tree (OQ4), adds matched managers to the resolve
  input, and treats `truncated` as a floor match. `RunPlan` gains
  `Sandboxed`, `FloorRaised` and `FloorManagers`.
- [x] 7.4 A tree-listing failure is not fatal: PlanRun resolves from the
  known managers, logs at warn and counts
  `boopd_floor_detection_errors_total`.
- [x] 7.5 `test/fakegithub` serves trees; tests for a match, no match, a
  truncated tree and an error.

  Landed together. `ListTree(ctx, repoID, ref)` uses
  `GET /repositories/{id}/git/trees/{ref}?recursive=1`, by id like
  `CheckRepo`, and returns a `github.Tree`. `MatchFloor(floor, paths)`
  takes the floor (`Config.Floor`, so `floor_add` counts); it reads
  `/.../` patterns as regexps and others as globs. PlanRun lists only
  when the resolver has a floor and the input has `RepoID` and
  `DefaultBranch`, so files without a sandbox and old histories cost
  nothing. In `report` mode PlanRun returns the ordinary profile with
  `FloorRaised` (8.4 logs it). Resolver gains `ResolveRules`,
  `HasFloor`, `FloorManagers` and `Raise`.

  `pip-compile` has no default patterns, so no file name finds it. The
  first success criterion holds through 4.3 instead: with a `sandbox`
  block a repository whose managers are unknown resolves sandboxed
  before its first run (`TestPlanRun_FloorDetection`, "first run").

#### Success Criteria

- A repository whose tree has `requirements.txt` with a pip-compile
  header file resolves sandboxed before its first run.
- The REST spend per run grows by exactly one call (fake counter).

### Phase 8: RunRenovate, RepoWorkflow and failing closed

#### Tasks

- [x] 8.1 `RunRenovate`: for a sandboxed plan, check the sandbox (the
  RuntimeClass exists, OQ2) before minting; when it does not, or no
  `sandbox` block is configured, return the non-retryable
  `NeedsSandbox` error without creating anything.
- [x] 8.2 A sandboxed Job that stays unschedulable past
  `sandbox.pending_timeout` (OQ9) is deleted and classified
  `NeedsSandbox`, not `Pending`, when its pod events show the
  RuntimeClass or placement as the cause.
- [x] 8.3 `RepoWorkflow`, behind a new `GetVersion` change
  (`sandbox-1`): on `NeedsSandbox`, phase `needs-sandbox`, a
  `repository_event` log line (OQ6), and a wait until the next cadence;
  `recheck` retries at once.
- [x] 8.4 In `report` mode, a floor-raised plan runs as an ordinary Job
  (today's behaviour, OQ7) and logs `would_sandbox=true` with the floor
  managers.
- [x] 8.5 `RunResult.Sandbox` and `RunResult.UnsafeExecutions`; the
  `Sandboxed` (Bool) search attribute registered by `boopd worker` and
  upserted from the plan.
- [x] 8.6 Replay: record a `RepoWorkflow` history from the current code
  before 8.3 and keep `TestReplay_Histories` green; add a history for a
  `needs-sandbox` run.

  Landed together. `kube.Runner.RuntimeClassExists` (needs `get` on
  `runtimeclasses`, cluster-wide) and `SandboxPendingCause` (no pod,
  an `Unschedulable` pod, or a `FailedScheduling` or
  `FailedCreatePodSandBox` event; events need `list` on `events`) are
  the checks; the chart's RBAC for both is Phase 10's, and until then a
  forbidden RuntimeClass read is an infrastructure error. A sandboxed
  run waits `sandbox.pending_timeout`. The error type is
  `workflows.ErrTypeNeedsSandbox` (`needs-sandbox`, non-retryable).
  RepoWorkflow reads `sandbox-1` once at the start of each execution;
  from it a NeedsSandbox run logs `repository_event` at warn, waits in
  phase `needs-sandbox` until start + cadence, and upserts `Sandboxed`.
  PlanRun logs `would_sandbox=true` for 8.4, since it is where report
  mode keeps the ordinary profile (Phase 7). The replay histories are
  `repo-pre-sandbox-run-recheck-continue.json` (recorded before the
  workflow change) and `repo-needs-sandbox-then-recheck.json`; the older
  baselines are unchanged.

#### Success Criteria

- The workflow test suite covers sandboxed success, `NeedsSandbox`, the
  wait and a recheck, and `report` mode.
- Every committed replay history still replays.

### Phase 9: Observability

#### Tasks

- [x] 9.1 `boopd_runs_total` and the run duration histograms gain a
  `sandboxed` label.
- [x] 9.2 `boopd_sandbox_ready` (gauge, 1 when the RuntimeClass exists),
  refreshed by the worker every minute; it does not affect `/readyz`,
  so a missing sandbox never stops ordinary runs.
- [x] 9.3 `boopd_runs_needs_sandbox_total{app}` and
  `boopd_floor_raised_total{app, manager, mode}`.
- [x] 9.4 The run's log fields include `sandbox`, `unsafe_executions`,
  `floor_managers` and `would_sandbox`.

#### Success Criteria

- The metric set test lists every new instrument with its labels.

### Phase 10: Chart

#### Tasks

- [x] 10.1 Values and schema: `sandbox.enabled`, `runtimeClass`,
  `nodeSelector`, `tolerations`, `egressAllow`, `floorMode`,
  `floorAdd`, `tokenPermissions`, `pendingTimeout`,
  `serviceAccount.create`; `networkPolicies.provider` (`cilium`,
  `kubernetes`, `vpc-cni`), `sandbox.egress.denyCIDRs` and
  `allowCIDRs`; rendered into `boopd.hcl`.
- [x] 10.2 `templates/sandbox-serviceaccount.yaml`: `boopd-sandbox`,
  `automountServiceAccountToken: false`, no bindings.
- [x] 10.3 `templates/sandbox-networkpolicy.yaml`, per sandboxed
  profile:
  - `cilium`: a `CiliumNetworkPolicy` with no ingress, DNS through the
    DNS proxy to `kube-dns`, and 443 to `toFQDNs` (sandbox plus profile
    `egress_allow`); rendered only when the API version exists;
  - `kubernetes`: a `NetworkPolicy` with DNS to `kube-dns` and 443 to
    `0.0.0.0/0` except `denyCIDRs` (private, link-local, CGNAT and the
    configured cluster CIDRs), narrowed by `allowCIDRs`;
  - `vpc-cni`: the `kubernetes` objects plus `169.254.169.254/32` and
    the VPC CIDR (a required value) in the deny list.

  Done (2026-11-12). The ordinary egress-class policies now select only
  pods without `boopd.dev/sandbox`: a sandboxed profile inherits its
  parent's `boopd.dev/egress` label, and policies add up, so it would
  otherwise gain the ordinary 443-anywhere and Redis. Open for Phase 11:
  Cilium's DNS proxy refuses names off the allowlist, search-domain
  expansions included; check on the homelab that Renovate's resolver
  falls through to the bare name.
- [x] 10.4 RBAC for the RuntimeClass check (OQ2): a ClusterRole with
  `get` on `runtimeclasses.node.k8s.io`, limited by `resourceNames` to
  the configured class, and its binding; `sandbox.checkRuntimeClass:
  false` omits both and the worker falls back to the pod admission
  failure. Any error on the check fails closed.

  Done (2026-11-12). The fallback needed a worker-side switch:
  `sandbox.check_runtime_class` (default `true`) in `boopd.hcl`. With
  `false` the worker skips the lookup and the `boopd_sandbox_ready`
  refresher, and a missing class is the Job creating no pod, which
  `SandboxPendingCause` turns into `NeedsSandbox`. The runs Role also
  gains `list` on events with the sandbox.
- [x] 10.5 The runs quota adds the RuntimeClass overhead
  (`sandbox.overhead`, default 250m and 250Mi, the homelab class's) for
  sandboxed Jobs.
- [x] 10.6 `PrometheusRule`: `BoopdSandboxNotReady`,
  `BoopdRunsNeedSandbox`, and `BoopdSandboxEgressDenied` (Hubble
  metrics, `cilium` only).
- [x] 10.7 `NOTES.txt`: the `kubernetes` and `vpc-cni` warning that host
  names are not filtered; the `report` mode notice.
- [x] 10.8 helm-unittest suites for every template and provider, the
  schema's rejections, and `boopd config validate` on the rendered
  config.
- [x] 10.9 `runs.hostUsers` (default `true`) rendered into `boopd.hcl`;
  `NOTES.txt` names the node requirements when it is `false`
  (Kubernetes 1.33+, containerd 2.x, Linux 6.3+).

#### Success Criteria

- `just helm-test` passes, with a snapshot per provider.
- The rendered config validates in `report` and `enforce` mode.

### Phase 11: End to end

#### Tasks

- [ ] 11.1 The k3d harness registers RuntimeClass `kata` with handler
  `runc` (OQ10) and, for the dedicated mode, labels and taints one k3d
  agent.
- [ ] 11.2 `TestChart_Sandbox_Run`: a repository whose fake tree has a
  floor file runs sandboxed: runtime class, ServiceAccount, no
  `RENOVATE_REDIS_URL`, `allowedUnsafeExecutions` in the stub's
  `RENOVATE_CONFIG`, narrowed token permissions at the fake.
- [ ] 11.3 `TestChart_Sandbox_Dedicated`: the same with placement; the
  pod lands on the tainted agent.
- [ ] 11.4 `TestChart_Sandbox_FailClosed`: with the RuntimeClass
  deleted, the run ends `needs-sandbox`, no Job is created, and the
  metric counts it; restoring it and a recheck runs.
- [ ] 11.5 `TestChart_Floor_Enforce`: an ordinary run's `RENOVATE_CONFIG`
  carries the forced floor object; in `report` mode it does not.
- [ ] 11.6 The stub Renovate image prints its `RENOVATE_CONFIG` keys and
  pod facts the tests read (runtime class from the downward API).

#### Success Criteria

- `just e2e` and CI's E2E job pass with the new scenarios.

### Phase 12: Documentation

#### Tasks

- [ ] 12.1 `docs/sandbox.md`: what the sandbox is for, prerequisites
  (Kata and its RuntimeClass; Cilium, standard NetworkPolicy or VPC
  CNI), the `boopd.hcl` and chart settings, no in-cluster egress (an
  internal registry by its external name through `egress_allow`, OQ13;
  behind an in-cluster Cilium Gateway the operator also allows egress
  from `boopd.dev/sandbox: "true"` pods to the registry's backend
  port, with an example policy), the token and default-branch
  protection, `report` to `enforce`, troubleshooting `needs-sandbox`.
- [ ] 12.2 `docs/config.md` and the chart README (helm-docs).
- [ ] 12.3 CLAUDE.md: the layout line for `internal/renovate/unsafe`,
  and the "Decisions already made" entry for the sandboxed tier.
- [ ] 12.4 DESIGN-0005 → Approved at the start of Phase 2; →
  Implemented in Phase 13. Approved on 2026-11-09 (IMPL-0006 → In
  Progress the same day); Implemented waits on Phase 13.

#### Success Criteria

- markdownlint passes; the config reference test passes.

### Phase 13: Releases and the homelab

#### Tasks

- [ ] 13.1 The PRs (OQ1), each with its label.
- [ ] 13.2 **Deferred, human required.** Homelab config: add the
  `profile_rule` blocks; a `sandbox` block on RuntimeClass `kata` with
  `networkPolicies.provider = "cilium"`; sandboxed `python` and `jvm`
  (`unsafe_executions = ["gradleWrapper"]`) profiles; `floor_mode =
  "report"`; a `boopd-sandbox-registry` CiliumNetworkPolicy from
  `boopd.dev/sandbox: "true"` pods to `zot` on 5000 (1.5), checked by
  a sandboxed run's lookup in `registry.fartlab.dev`.
- [ ] 13.3 **Deferred, human required.** A week in `report` mode: read
  `boopd_floor_raised_total` and the `would_sandbox` lines; confirm the
  list of repositories that will move.
- [ ] 13.4 **Deferred, human required.** Switch to `enforce`; run
  DESIGN-0005 § Testing Strategy's homelab checks over the IMPL-0001
  8.1 fixtures; record them for IMPL-0001 8.8 in the spike results
  investigation. Include 1.4's live checks on a sandboxed run: it pushes
  a branch, opens a PR and updates the dashboard; an update under
  `.github/workflows/` is refused for want of `workflows`; a
  `minimumReleaseAge` update sets `renovate/stability-days`.
- [ ] 13.5 The chart default moves to `enforce` in the release after
  13.4 (DESIGN-0005 OQ13).
- [ ] 13.6 **Deferred, human required.** Homelab: set `runs.hostUsers:
  false`; confirm ordinary Jobs start, and that a pod's process maps to
  a host uid other than 12021 (`/proc/<pid>/uid_map` on the node) and
  differs between two concurrent Jobs. The default stays `true` in this
  IMPL; flipping it is a later release.
- [ ] 13.7 IMPL status → Completed; DESIGN-0005 → Implemented.

#### Success Criteria

- The homelab runs `enforce` with every floor repository sandboxed and
  no `needs-sandbox` outside the fixtures' failure cases.
- IMPL-0001 8.8's containment checks pass and are recorded.
- Ordinary homelab Jobs run in their own user namespaces.

## File Changes

| Path | Phase | Change |
| - | - | - |
| `internal/renovate/testdata/renovate-44-forced-floor.log`, README | 1 | fixture |
| `internal/renovate/unsafe/*`, `cmd/renovate-unsafe-gen` | 2 | floor, gated list, patterns, generator, drift test |
| `.github/workflows/ci.yml`, `justfile` | 2 | `renovate-drift` job, `generate-unsafe` |
| `internal/config/{schema,config,validate,jobinput,profiles}.go`, testdata | 3 | `sandbox` block, profile fields, validation |
| `examples/boopd.hcl`, `docs/config.md` | 3, 12 | example and reference |
| `internal/profiles/profiles.go` | 4 | floor and raise |
| `internal/jobspec/{job,env}.go` | 5 | sandboxed pod, forced floor, `force` forbidden |
| `internal/platform/platform.go`, `internal/platform/github/{app,tree}.go` | 6, 7 | mint permissions, tree listing |
| `test/fakegithub/fakegithub.go` | 6, 7 | permissions, trees |
| `internal/activities/{plan,run,classify,metrics}.go` | 7, 8, 9 | detection, sandbox check, `NeedsSandbox` |
| `internal/workflows/{repo,run_types,search,names}.go`, testdata/replay | 8 | phase, fields, search attribute, version |
| `internal/worker/worker.go`, `internal/observability/metrics.go` | 8, 9 | gauge, metrics, search attribute registration |
| `charts/boopd/{values.yaml,values.schema.json,templates/*,tests/*}` | 10 | sandbox objects |
| `test/e2e/*`, `test/stub-renovate/*` | 11 | scenarios |
| `docs/sandbox.md`, CLAUDE.md, DESIGN-0005 | 12, 13 | docs, status |

## Testing Plan

- **e2e in k3d is the main gate** (Phase 11): the sandboxed run, both
  placement modes, failing closed, and the forced floor object, against
  the real chart with a `runc`-backed `kata` RuntimeClass, the stub
  Renovate and the fake GitHub.
- **Real Renovate behaviour is pinned by fixtures:** the forced-disable
  log (Phase 1.1) and the drift test over the pinned image (Phase 2).
- **Unit tests** for the resolver table, config validation, the builder's
  golden Jobs, tree matching and the mint body.
- **Workflow tests** in the Temporal `testsuite` for the new branch, and
  replay over the committed histories.
- **The isolation itself is proven in the homelab** (Phases 1 and 13),
  since k3d has no Kata.

## Dependencies

- DESIGN-0005 (all questions resolved) and #33 (`allowedUnsafeExecutions`
  refused).
- The homelab: Kata RuntimeClass `kata`, Cilium 1.20 with the DNS proxy
  and Hubble metrics, and the IMPL-0001 8.1 fixtures.
- Docker in CI for the drift test.
- GitHub App permissions that cover OQ5's set (they do: on 2026-11-09
  boop-bot grants Contents, Pull requests, Issues, Checks and Commit
  statuses read and write, Metadata and Dependabot alerts read).

## Open Questions

Each question lists options; **a** is the recommendation and the phases
above are written to it.

### OQ1: How is the work split into PRs?

**Answer (2026-10-25): a.**

- **a** (recommended): three PRs. A: Phases 1–5 (fixture, floor, drift
  test, config, resolver, builder), `minor`. B: Phases 6–12 (token,
  detection, workflows, observability, chart, e2e, docs), released in
  `report` mode, `minor`. C: the `enforce` default (13.5), `minor`.
- **b**: one PR for everything, then the default flip.
- **c**: one PR per phase.
- **other:**

### OQ2: How does the worker know the sandbox RuntimeClass exists?

**Answer (2026-10-25): a**, after weighing whether cluster-scoped RBAC
is a step back in posture. It is a `get` on one named object, and a
RuntimeClass holds no secrets: a handler name, the overhead and the
scheduling labels, which any node already exposes. The ClusterRole has
no `list` or `watch` and covers no other resource. The worker already
holds the App key and creates Secrets in its namespace, so this read
adds nothing an attacker would want. Without it (b), a missing sandbox
is found only after a token has been minted and a Job created, which is
the worse failure. A 403 or any other error on the check counts as "not
ready" and fails closed. `sandbox.checkRuntimeClass: false` drops the
ClusterRole for clusters where installs may not create one, and falls
back to b.

- **a** (recommended): a ClusterRole with `get` on
  `runtimeclasses.node.k8s.io`, limited by `resourceNames` to the
  configured class; checked before each sandboxed run and every minute
  for the gauge.
- **b**: no API check; create the Job and treat the pod admission
  failure (`FailedCreate`) or the pending timeout as `NeedsSandbox`.
  No cluster-scoped RBAC, but slower and noisier failures.
- **c**: trust the config: `sandbox.enabled` means it exists.
- **other:**

### OQ3: Where does the Renovate drift test run?

**Answer (2026-10-25): a.**

- **a** (recommended): a Go test under a `renovate` build tag that
  extracts the chart's pinned image with Docker, in a CI job required
  when the pinned image or `internal/renovate/unsafe` change, and in
  `just test-renovate` locally.
- **b**: only the generator, run by hand on Renovate upgrades; CI checks
  the generated file is committed.
- **c**: a scheduled CI job against the latest Renovate image, to warn
  before the pin moves.
- **other:**

### OQ4: When does PlanRun look for floor files?

**Answer (2026-10-25): a.**

- **a** (recommended): before every run: one REST tree call per run,
  which also catches a floor file added between runs.
- **b**: only in `CheckRepo` (discovery passes and config pushes), and
  rely on the forced disable between them.
- **c**: never; only reports of sandboxed runs and profile rules.
- **other:**

### OQ5: Which permissions does the default sandbox token set carry?

**Answer (2026-10-25): a, amended 2026-11-09:** `checks` and `statuses`
move to write. Renovate writes branch statuses (`renovate/stability-days`
for `minimumReleaseAge`, which automerge waits on), and its GitHub App
docs list both as read and write. The set is `contents`,
`pull_requests`, `issues`, `checks` and `statuses` write; `metadata` and
`vulnerability_alerts` read; still never `workflows`. The boop-bot App
grants exactly those on 2026-11-09 (Dependabot alerts lowered to read).

- **a** (recommended): `contents`, `pull_requests` and `issues` write;
  `checks`, `statuses`, `metadata` and `vulnerability_alerts` read (the
  shared preset turns on `vulnerabilityAlerts`); configurable as
  `sandbox.token_permissions`, never with `workflows`,
  `administration` or `secrets`. Phase 1.4 confirms it.
- **b**: the same without `vulnerability_alerts`; security PRs come only
  from ordinary repositories.
- **c**: a fixed set, not configurable.
- **other:**

### OQ6: Where does the `needs-sandbox` repository event go before the store exists?

**Answer (2026-10-25): a.**

- **a** (recommended): a structured `repository_event` log line, the
  metric, the `Phase` search attribute and the alert; IMPL-0005's store
  records it as an event when it lands.
- **b**: wait for IMPL-0005 and ship only the metric and phase now.
- **other:**

### OQ7: What does `report` mode do to a floor repository?

**Answer (2026-10-25): a.**

- **a** (recommended): it runs as an ordinary Job exactly as today (no
  forced disable), with `would_sandbox` logged and counted, so the first
  release changes nothing.
- **b**: it already forces the floor managers off in ordinary runs, and
  only `needs-sandbox` waits for `enforce`; Python and Ruby updates stop
  wherever no sandbox is configured.
- **other:**

### OQ8: User namespaces for ordinary Jobs?

**Answer (2026-10-25): a**, default off. Tasks 3.6, 5.7, 10.9 and 13.6.

With `hostUsers: false` the kubelet gives each pod its own range of
host uids, so uid 12021 in one Job maps to a different unprivileged host
uid than in the next. Today every boopd Job runs as host uid 12021. A
process that escapes one ordinary runc Job can read other boopd Jobs'
processes on the same node, including the `RENOVATE_TOKEN` in their
environment (`/proc/<pid>/environ`) and their `emptyDir` checkouts.
User namespaces close that cross-Job path for ordinary runs, which
stay on runc even after the sandbox ships. The sandbox does not need
them: Kata rejects `hostUsers: false` and the VM separates Jobs.

What it needs: Kubernetes 1.33 or later (GA in 1.36), a runtime with
idmap mounts (containerd 2.x), and Linux 6.3 or later for idmapped
tmpfs. Nodes without them fail pod creation, which today would end as
`Pending`. The homelab has all three. On EKS it depends on the AMI's
kernel version.

The change is small: a run setting, one line in `podTemplate` for runc
Jobs, validation that no sandboxed profile sets it, a chart value, a
golden Job, and a homelab check.

- **a** (recommended): add it here as an opt-in `runs.host_users = false`
  setting, default off, turned on in the homelab during Phase 13; the
  default changes in a later release once it is proven.
- **b**: a follow-up issue, outside this IMPL.
- **c**: add it here, on by default.
- **other:**

### OQ9: Pending timeout for sandboxed Jobs?

**Answer (2026-10-25): a.**

- **a** (recommended): its own `sandbox.pending_timeout`, defaulting to
  the runs pending timeout plus 60 s for the VM boot, tuned by Phase
  1.2's measurement.
- **b**: the runs pending timeout for both.
- **other:**

### OQ10: How does e2e stand in for Kata?

**Answer (2026-10-25): a.**

- **a** (recommended): RuntimeClass `kata` with handler `runc` in k3d;
  the isolation itself is a homelab check.
- **b**: skip the sandbox e2e scenarios; unit and helm tests only.
- **c**: a CI runner with nested virtualisation running real Kata in
  k3d.
- **other:**

### OQ11: Where do the floor managers' default patterns come from at build time?

**Answer (2026-10-25): a.**

- **a** (recommended): generated into `internal/renovate/unsafe` from
  the pinned image (Phase 2), so the builder needs no image at run
  time.
- **b**: read from the Renovate image at worker start through a helper
  Job.
- **c**: hand-maintained in Go, checked by the drift test.
- **other:**

### OQ12: What happens to the python profile's `PIP_ONLY_BINARY` and `UV_NO_BUILD`?

**Answer (2026-10-26): a.** Done ahead of Phase 3 (task 3.7). The
homelab retest without them (run attempt 7, branch at `06d3b90`) wrote a
`requirements.txt` without `--only-binary :all:` and built the `git+`
dependency as before.

They did not stop a `git+` build (Findings), and pip-compile copies
`--only-binary :all:` into the lock file it writes, which changes how the
repository's users install. Ordinary runs no longer depend on them once
the floor forces pip-compile, pipenv, poetry and pep621 off, and
DESIGN-0005 OQ9 already leaves them out of the sandbox.

- **a** (recommended): remove both from the chart's and the example's
  python profile in Phase 3 (task 3.7), with a note in `docs/config.md`
  on why; the python profile keeps its resources and egress label.
- **b**: keep them for ordinary runs in `report` mode only, and remove
  them when the default moves to `enforce` (13.5).
- **c**: keep them; document the lock-file side effect.
- **other:**

### OQ13: How do sandboxed runs reach an in-cluster registry?

**Answer (2026-11-09): b.** No in-cluster egress from the sandbox. A
sandboxed repository reaches the registry by its external name through
`egress_allow`, even if that leaves the cluster and comes back. Task
1.5 checks that it works under Cilium; `docs/sandbox.md` says so (12.1).

Found checking the homelab prerequisites (2026-11-09). The homelab's
global Renovate config has `hostRules = [{matchHost =
"registry.fartlab.dev", allowInternal = true}]`, and a homelab
`CiliumNetworkPolicy`, `boopd-runs-registry`, lets run pods reach
`zot` in namespace `zot` on 5000. The sandbox policy (10.3) allows only
DNS and 443 to named external hosts and denies cluster and private
addresses, so a sandboxed repository with images in that registry
would fail its lookups. The registry is read-only to run pods and
receives no boopd token; a compromised run could still read whatever
the registry serves to anonymous pulls.

- **a** (recommended): a `sandbox.egress_endpoints` list (namespace,
  pod labels, port), empty by default, rendered as `toEndpoints` in the
  `cilium` policy and as a `namespaceSelector`/`podSelector` peer in
  the `kubernetes` and `vpc-cni` ones; the homelab lists `zot`.
- **b**: no in-cluster egress from the sandbox; repositories that need
  the internal registry stay ordinary, or the registry is exposed on an
  external name and allowed by `egress_allow`.
- **c**: allow the cluster's whole service CIDR to sandboxed pods.
- **other:**

<!--docz:references:start-->
## References

- DESIGN-0005 (the design; OQ answers 2026-10-25)
- DESIGN-0001 § Process builder; ADR-0009
- IMPL-0001 8.1 (fixtures), 8.8 (re-scoped)
- IMPL-0004 Phase 1 (replay histories), Phase 10 (chart patterns)
- INV-0003 (Kata VMM), INV-0004 (nix)
- #33 (`allowedUnsafeExecutions` refused)
- Renovate 44.149.2 (`renovate:44-full`, pinned) and 44.179.2
<!--docz:references:end-->
