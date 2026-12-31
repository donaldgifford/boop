# Changelog

All notable changes to this project are documented here. The format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and
this project adheres to [Semantic Versioning](https://semver.org/).
## [0.23.1] - 2026-12-31

### Bug Fixes

- *(renovate)* Name the request an external-host-error failed on
- *(workflows)* Do not retry a run that pushed and then failed

### Documentation

- *(impl)* Add IMPL-0011 for runs that fail after they pushed

### Testing

- *(e2e)* Cover a run that pushes and then fails in k3d

## [0.23.0] - 2026-12-30

### Features

- *(workflows)* Run more often while updates wait on a schedule

### Bug Fixes

- *(kube)* Leave the expected 404 after a Job delete out of errors
- *(scan)* Keep matching and the reason when the Grype update fails

### Documentation

- *(impl)* Add IMPL-0010 for schedule-aware cadence
- *(impl)* Mark IMPL-0010's homelab tasks as deferred to a person

### Testing

- *(renovate)* Pin the report of a run held by a schedule
- *(e2e)* Cover the schedule cadence in k3d

## [0.22.2] - 2026-12-30

### Refactor

- *(ui)* Use the package's ListCard and Timeline times

### Testing

- *(workflows)* Count run roots by span context

### Miscellaneous Tasks

- *(ui)* Install the design system and ui-server from npmjs.org

## [0.22.1] - 2026-12-28

### Miscellaneous Tasks

- *(ui)* Move to design-system 0.7.0 and drop the drafts

## [0.22.0] - 2026-12-28

### Features

- *(ui)* Run the BFF on @donaldgifford/ui-server

### Refactor

- *(ui)* Split EffectCounts out of SeverityCounts

### Documentation

- *(ui)* Wrap the tracing paragraph
- *(impl)* Record why the estate budget is not a meter

### Testing

- *(ui)* Load the API client under a document in the preload

## [0.21.0] - 2026-12-17

### Features

- *(config)* Add the telemetry and langfuse blocks
- *(config)* Apply the OTEL and Langfuse environment over the file
- *(config)* Read the tracing headers and Langfuse secret key
- *(config)* Validate the tracing and Langfuse settings
- *(observability)* Add the tracer provider
- *(observability)* Count each pipeline's exported spans
- *(observability)* Add trace_id and span_id to log lines
- Start the tracer provider in every role
- *(temporal)* Trace units of work with deterministic span contexts
- *(workflows)* Add the unit helper and unit state
- *(workflows)* Give each run, scan, pass and document its own trace
- *(workflows)* Link the requests that asked for a run or pass
- *(observability)* Trace ingest, API and import-api requests
- *(platform)* Trace GitHub calls
- *(boopd-scan)* Trace classifier calls
- *(registry)* Trace registry calls
- *(artifacts)* Trace S3 calls with the AWS SDK's own tracing
- *(kube)* Trace Kubernetes API calls
- Put the request's traceparent in workflow signals
- *(assessrun)* Add a classify span per classifier call
- *(activities)* Mark RunRenovate's span with the run and its updates
- *(jobspec)* Trace Renovate Jobs under a sampled run
- *(jobspec)* Pass the activity's trace to boopd-scan's Job steps
- *(boopd-scan)* Trace each Job step under the activity's span
- *(chart)* Add the tracing and Langfuse values
- *(chart)* Render the telemetry and langfuse blocks
- *(chart)* Mount the tracing headers and Langfuse key
- *(chart)* Allow egress to the tracing endpoint and Langfuse
- *(chart)* Alert when span exports keep failing
- *(ui)* Start the BFF's tracer provider from OTEL_* variables
- *(ui)* Trace the BFF's requests with Hono's OpenTelemetry middleware
- *(ui)* Carry the BFF span's traceparent to the API
- *(chart)* Pass the tracing values to the UI as OTEL_* variables
- *(classify)* Add the Langfuse recorder's tracer provider
- *(classify)* Return a call's request and raw response in Usage
- *(assessrun)* Record each classifier call as a Langfuse generation
- *(classify)* Capture a Langfuse generation's input and output
- *(cmd)* Build the Langfuse recorder in boopd-scan's worker
- *(classify)* Add a small Langfuse public API client
- *(assessrun)* Push pull request outcomes to Langfuse as scores
- *(workflows)* Schedule PushScores after a page's outcomes
- *(assessrun)* Report the outcomes a page made final
- *(observability)* Count Langfuse outcome scores

### Bug Fixes

- *(cmd)* Give every role's Temporal client the tracing interceptors
- *(deps)* Move to Go 1.27.5, x/net v0.64.0 and go-jose v4.1.6

### Refactor

- Log from activities with their context
- *(chart)* Factor the URL egress rule into boopd.egressForURL

### Documentation

- *(design)* Add DESIGN-0014 for tracing and Langfuse
- *(impl)* Add IMPL-0009 for DESIGN-0014
- *(impl)* Record IMPL-0009's decisions
- *(config)* Document telemetry and langfuse
- Record IMPL-0009 Phase 1 and update package docs
- *(impl)* Regenerate IMPL-0009's table of contents
- Record IMPL-0009 Phase 2 and update package docs
- Record IMPL-0009 Phase 3 and update package docs
- Record IMPL-0009 Phase 4 and document Job tracing
- Record IMPL-0009 Phase 5 and the tracing chart values
- Record Phase 8 of IMPL-0009
- Record Phase 9 of IMPL-0009
- Add the tracing and Langfuse guide
- Point the scanning, UI and chart docs at tracing
- Record Phase 10 of IMPL-0009
- Check off IMPL-0009's testing plan
- Approve DESIGN-0014 and amend DESIGN-0011 OQ8

### Testing

- *(config)* Cover telemetry precedence, validation and secrets
- *(observability)* Cover the tracer provider, export counts and log fields
- *(workflows)* Replay every history with and without tracing
- *(workflows)* Record repo and assess histories with tracing on
- *(workflows)* Trace RepoWorkflow runs against the dev server
- *(assessrun)* Keep content out of classify spans
- *(worker)* Trace a delivery from ingest to its run
- *(e2e)* Check the pinned Renovate exports its spans over OTLP
- *(chart)* Cover the tracing and Langfuse rendering
- *(e2e)* Add stub-otlp, an OTLP/HTTP receiver for the tracing e2e
- *(e2e)* Trace a chart install's run into stub-otlp
- *(ui)* Trace a proxied /api call and the BFF's sampler
- *(e2e)* Follow a request from the BFF to the API in stub-otlp
- *(assessrun)* Export classifier calls to a fake Langfuse
- *(e2e)* Record an assessment's classifier call in Langfuse
- *(classify)* Record a golden run as a Langfuse dataset run
- *(classify)* Run the golden set into a fake Langfuse
- Cover outcome scores in the workflow, activity and replay
- *(workflows)* Lock PushScores' record in the assess tests

### Miscellaneous Tasks

- *(deps)* Add the OTLP trace exporters
- *(ui)* Add OpenTelemetry's JS SDK and record what Bun runs
- *(just)* Add golden-langfuse
- Update the docz config for docz 2.7.0

## [0.20.0] - 2026-12-15

### Features

- *(classify)* Add the systemone provider for Jev
- *(classify)* Cap a classifier's daily spend in dollars
- *(classify)* Let a classifier opt in to private packages

### Documentation

- *(design)* Amend DESIGN-0011 with a System One classifier for Jev

## [0.19.0] - 2026-12-08

### Features

- *(chart)* Count scan pods in the runs quota, bind the grype volume, create the artifacts Secret

### Documentation

- Record the scan network decision and the chart's scan follow-ups
- *(examples)* Comment out the example classifier blocks

### Testing

- *(e2e)* Drop the grype volume bind pod

## [0.18.0] - 2026-12-08

### Features

- *(store)* Released_by is none for a pull request no plan covered
- *(api)* Owners see the source status rows, scoped to their repositories
- Classifier capability hides the risk filter and the risk part
- Fixes links straight to the advisory a pull request fixes alone
- GET /images?purl= gives every image package its Image card
- Closing or merging a bot pull request asks for an effect pass

### Bug Fixes

- *(scan)* A new kev or critical fix asks for a run without annotate
- *(api)* A pull request's detail carries its tier and released_by

### Refactor

- *(ingest)* Name the closed action

### Documentation

- *(design)* Amend DESIGN-0010 and DESIGN-0013 for held on dashboard items
- *(impl)* Record the IMPL-0007 follow-up decisions of 2026-12-08

### Testing

- *(ui)* The Playwright flow reaches the advisory in one click

## [0.17.0] - 2026-12-08

### Features

- *(images)* Opt-in private address for a declared registry
- *(chart)* Private registries in security.images

### Documentation

- *(images)* Amend DESIGN-0012 for registries declared private
- *(impl)* Check off IMPL-0007 14.12

### Testing

- *(classify)* A dead endpoint that keeps its port
- *(e2e)* Image effects against a private in-cluster registry

## [0.16.0] - 2026-12-07

### Features

- *(purl)* Canonical form through packageurl-go, and Base
- *(purl)* FromRenovate returns the canonical form
- *(findings)* Record types, severity scale, advisory identity, fingerprint
- *(store)* Migration 0008: scans, sboms, components, advisories, findings
- *(store)* Migration 0009: findings grants and grant_scan_roles
- *(store)* Findings event kinds, payloads and idempotency keys
- *(store)* Sqlc queries for the findings applies
- *(store)* Applies for scans, SBOMs, findings and advisories
- *(store)* Rebuild covers the findings tables
- *(artifacts)* Object store client over aws-sdk-go-v2
- *(config)* Store.artifacts and the findings retention settings
- *(store)* Findings sets over the inline cap travel as objects
- *(store)* Rebuild restores SBOMs whose event aged out from the object
- *(store)* Findings retention passes in StoreMaintenanceWorkflow
- *(api)* Findings, advisories, components, SBOM, scans and capabilities contract
- *(store)* Owner-scoped reads of findings, advisories, components, scans and SBOMs
- *(api)* Findings, advisory, components, scans and SBOM handlers
- *(config)* Security block and the capabilities it turns on
- *(config)* Scan Apps, the scans block and runner blocks
- *(worker)* Boopd-scan's registration set on its own queue
- *(boopd-scan)* The second binary and image
- *(workflows)* Scan discovery passes signal ScanWorkflow
- *(worker)* Scan Apps' discovery schedules on boopd-scan
- *(workflows)* Capacity/scans, the scans.max_concurrent lease kind
- *(ingest)* The scan App's webhook route
- *(workflows)* Names for the scan and match workflows and activities
- *(activities)* PlanScan takes the installation with the most budget left
- *(scan)* The Runner interface, phases, targets and the registry
- *(scan)* The syft runner through the CycloneDX decoder
- *(boopd-scan)* Fetch and upload, the scan Job's first and last steps
- *(jobspec)* The scan Job
- *(kube)* Every container's exit of a multi-container Job
- *(scan)* RunScan and RecordScan activities (6.6)
- *(workflows)* The ScanWorkflow loop (6.7)
- *(store)* Repositories' scan state (6.8)
- *(api)* POST /repositories/{id}/rescan (6.9)
- *(scan)* Failure handling (6.10)
- *(scan)* Scan metrics (6.11)
- *(scan)* The grype runner (7.1)
- *(jobspec)* The match Job (7.2)
- *(scan)* CheckVulnDB and the database Job (7.3)
- *(scan)* MatchWorkflow and MatchSBOMs (7.4–7.7, 7.10)
- *(chart)* BoopdVulnDBStale alert (7.8)
- *(api)* GET /scanners (7.9)
- *(images)* Boop-trivy, Trivy with its checks bundle (8.1)
- *(scan)* The trivy runner, secret stripping and runner pins (8.2–8.6)
- *(chart)* Boopd-scan behind security.enabled (9.1–9.10)
- *(ui)* SeverityCounts, SlotMeter and ModelOutput as proposed components (18.1)
- *(ui)* Findings, advisory, scans and rescan behind capabilities (18.2–18.10)
- *(imports)* The importer, decoders, sources, ImportWorkflow and the imports API (10.1–10.12)
- *(imports)* The push API and the github-dependabot source (11.1–11.5, 11.7)
- *(chart)* The push API behind importApi.enabled (11.6)
- *(effects)* Schema, set arithmetic, buckets and effects.computed (12.1–12.3, 12.7)
- *(effects)* EffectWorkflow, the purl match pass and its triggers (12.4-12.6, 12.9)
- *(api)* Update effects and finding buckets (12.8)
- *(effects)* Annotate pull requests with generated package rules (13.1-13.6)
- *(api)* KEV and EPSS on advisory effects, fixes_severity on dashboard items
- *(ui)* Sources, imports, update effects and finding buckets (19.1–19.7)
- *(effects)* Image digests, the image tables and the keyed difference (14.1, 14.2, 14.8)
- *(config)* Security.images (14.3)
- *(images)* Resolve, scan and match images (14.4-14.7)
- *(api)* Image effects, /images and the image note (14.9, 14.10)
- *(chart)* Security.images, the images egress policy and pull Secrets (14.11)
- *(ui)* Image effects, the reason for unknown and the Image card (19.8)
- *(policy)* Security_policy, policy_rule and the slot arithmetic (15.1, 15.2)
- *(policy)* Plan, release rules, run config and policy_plans (15.3-15.8, 15.10)
- *(api)* Repository policy, /policies, tier and released_by (15.9)
- *(chart)* Render security policies from values
- *(api)* Held positions on dashboard items (20.3)
- *(ui)* Policy page, policy card, tier and held positions (20.1-20.3)
- *(assess)* Version distance, diff shape, fleet signals and outcomes
- *(workflows)* AssessWorkflow on the boopd-scan queue
- *(store)* Pull request size, checks and the assessment tables
- *(assess)* Run the assessment on boopd-scan behind assessment.enabled
- *(chart)* Render the assessment block from values
- *(api)* The assessment on pull requests and updates
- *(config)* Classifier, endpoint and the assessment's classifier settings
- *(classify)* The classifier package, its clients and prompt
- *(store)* Classifications, the classifier budget and the eval
- *(assess)* ClassifyUpdate on boopd-scan behind the classifiers
- *(api)* The classification, the risk filter and the eval
- *(chart)* Classifiers, their keys and the scan worker's egress
- *(ui)* The assessment column and tab, and the eval for operators

### Bug Fixes

- Strip line breaks from client values in log records; allow Unlicense
- *(imports)* Strip line breaks from pushed values in log records; no sum in an allocation
- *(ui)* ModelOutput strips bidirectional controls
- *(config)* The scan role drops the Redis settings
- *(ingest)* Strip line breaks from the delivery ID in the assessment log record

### Documentation

- *(inv)* INV-0007, generated package rules on the pinned Renovate
- *(impl)* Apply INV-0007, approve the designs, add working rules
- *(impl)* IMPL-0007 covers the scan and import roles in the store setup Job
- *(impl)* IMPL-0007 2.2 blocked: packageurl-go changes stored oci and golang purls
- *(store)* Package doc for the findings kinds and the scan role
- *(store)* Package doc for object-backed sets and findings retention
- The security reads and capabilities in the API docs and package doc
- Phase 5's scan discovery, capacity and PlanScan in the package docs
- Phase 6 package docs; deflake the scan tests
- Phase 7 package docs and criteria note
- Phase 8 criteria note
- Phase 18 UI docs
- Phase 11 docs
- Phase 12 docs
- Phase 13 docs
- *(impl)* 18.1 design-system issues opened
- Phase 19 docs
- Phase 14 docs
- *(config)* One security section
- 19.8 docs
- Phase 15 docs
- Phase 20 policy docs
- Phase 16 docs
- Phase 17 docs
- Phase 20 assessment docs
- IMPL-0007 21.1 to 21.5 done
- Scanning and security policy guides
- CLAUDE.md for boopd-scan's packages, roles and contract
- *(impl)* 22.1 pull requests opened
- *(impl)* 22.1 merged top-down as one release

### Testing

- *(store)* Storetest creates the boopd_scan and boopd_import roles
- *(artifacts)* Artifactstest starts Floci and Garage object stores
- *(scan)* Record Syft, Grype and Trivy output for four fixture trees
- *(stub-scanner)* Stub image that replays recorded scanner output
- *(store)* Findings applies, aliases and grants against Postgres
- *(store)* Oversized sets, tampered objects, SBOM restore and retention
- *(api)* Security contract tests, owner matrix and status privacy guard
- *(cmd,api)* Role tests cut the example's store; status compare ignores latency
- *(activities)* Scan installations read /rate_limit through the scan App
- *(activities)* The scan onboarding rules
- *(fakegithub)* A second App, per-installation rates, the tarball and push
- *(workflows)* ScanWorkflow replay history (6.12)
- *(e2e)* The pinned Renovate labels exactly the generated rule's update (13.7)
- *(ui)* Phase 19 pages and flows in the Playwright suite (19.9)
- *(images)* A newer database re-matches with no pull (14.12)
- *(e2e)* Renovate dry run under a gate policy (15.11)
- *(fakegithub)* Absolute URLs from the request when not under httptest
- *(scan)* The mixed fixture tree, its stubs and the real-scanner test
- *(e2e)* Scans, effects, policy and imports against the chart
- *(ui)* The security flows always run, plus the Assessment tab

### Miscellaneous Tasks

- *(deps)* Add the IMPL-0007 modules: purl, S3, registry, decoders, testcontainers
- The scanner images in the e2e jobs and a non-gating real-scanner job
- Release the boopd-scan and boop-trivy images

## [0.15.0] - 2026-12-04

### Features

- *(chart)* Add the store setup SQL for external Postgres
- *(chart)* Add the store setup script
- *(chart)* Add store.setup values and the argocd-sync migrate mode to the schema
- *(chart)* Render the store setup Job
- *(chart)* Add a NetworkPolicy for the store setup pod
- *(chart)* Count the store setup pod in the runs quota
- *(chart)* Run migrate as an Argo CD Sync hook with hook argocd-sync
- *(chart)* Sync the migrate NetworkPolicy before the Sync hook
- *(chart)* Describe the migrate mode and the setup Job in NOTES.txt

### Bug Fixes

- *(chart)* Harden the store setup Job after review, and document external Postgres

### Documentation

- *(design)* Security designs DESIGN-0006 to 0013, ADR-0010 and INV-0006
- *(impl)* IMPL-0007 plan for DESIGN-0006 to 0013
- *(impl)* IMPL-0007 answers; aws-sdk-go-v2 for the object store
- *(impl)* Boopd-scan binary, off by default; IMPL-0007 questions closed
- *(inv)* INV-0006 Part 1, image digests in Renovate's report
- *(inv)* INV-0006 Part 2, image updates and policy tiers
- *(design)* Apply INV-0006 to DESIGN-0012 and IMPL-0007 Phase 14
- *(design)* Mark OCI charts not-an-image from Renovate's depType
- *(inv)* INV-0006 Part 2 completed for 99 of 101 updates
- *(impl)* IMPL-0008 store setup Job and Argo CD sync ordering
- *(impl)* Record the Phase 1 findings of IMPL-0008
- *(impl)* Record the v0.14.4 render diff and the Phase 2 findings
- *(config)* External Postgres on RDS and the store setup values
- *(design)* Amend DESIGN-0004 and IMPL-0005 OQ8 for the store setup Job
- Describe the store setup Job in CLAUDE.md
- *(impl)* IMPL-0008 in progress, with the e2e and review findings
- *(impl)* Check off IMPL-0008 6.1
- *(impl)* Link the pull request in IMPL-0008 6.2
- *(impl)* Check off IMPL-0008 6.3

### Testing

- *(store)* Storetest options, an RDS-like admin and a setup runner
- *(store)* Run the store setup against PostgreSQL 18 as a non-superuser admin
- *(chart)* Unit tests for the store setup Job
- *(chart)* Check the setup Job's render is stable
- *(chart)* Unit tests for the argocd-sync migrate mode
- *(e2e)* Install the chart with the store setup Job against PostgreSQL 18

### Miscellaneous Tasks

- Pull the store setup image for the integration tests
- Import the store setup image for the e2e suite

## [0.14.4] - 2026-11-25

### Bug Fixes

- *(chart)* ServiceMonitor for the API; count every pod in the runs quota

## [0.14.3] - 2026-11-25

### Bug Fixes

- *(temporal)* Keep renewing the OIDC token after SIGTERM

## [0.14.2] - 2026-11-24

### Bug Fixes

- *(ui)* Tidy the repository page's times and pull request tab

## [0.14.1] - 2026-11-23

### Bug Fixes

- *(activities)* Re-record every dashboard once after 0.14.0

### Testing

- *(activities)* Wrap the seeded dashboard row

## [0.14.0] - 2026-11-23

### Features

- *(ui)* Link a repository to its Dependency Dashboard from the header

### Bug Fixes

- *(store)* Keep whole-repository dashboard boxes out of the items

### Documentation

- *(impl)* Complete IMPL-0005 with the fartlab evidence

## [0.13.0] - 2026-11-23

### Bug Fixes

- *(store)* Keep a schedule recorded before or beside its onboarding
- *(activities)* Reconcile Dependency Dashboards from GitHub

### Documentation

- Record the fartlab findings; the API's DSN on a single CNPG instance

## [0.12.0] - 2026-11-23

### Bug Fixes

- *(workflows)* Adopt RepoWorkflows that predate the store into recording

## [0.11.0] - 2026-11-22

### Miscellaneous Tasks

- *(deps)* Bump the gomod-security group across 1 directory with 2 updates

## [0.10.0] - 2026-11-22

### Features

- *(ui)* The BFF: OIDC code + PKCE, sealed session, API proxy, static, health (IMPL-0005 11.3)
- *(ui)* Generated API types, the drift check and the API client (IMPL-0005 11.6)
- *(ui)* The shell: /me gate, links group, sign-out form, breadcrumbs, palette, error views (IMPL-0005 11.4)
- *(ui)* Check-dist and check-tokens gates, wired into ui-lint and ui-build (IMPL-0005 11.8)
- *(ui)* The estate page on /estate, /estate/series and /installations (IMPL-0005 12.1)
- *(ui)* Pull requests page with URL filters, chips and the detail drawer (IMPL-0005 12.2)
- *(ui)* Waiting page with Dependency Dashboard items by section (IMPL-0005 12.3)
- *(ui)* Repository page with live phase, operator recheck and six tabs (IMPL-0005 12.4)
- *(ui)* Repositories, packages, runs, events, deliveries and status pages on the API (IMPL-0005 12.5)
- *(chart)* Store, api and ui values and schema; store and api blocks in boopd.hcl (IMPL-0005 13.1)
- *(chart)* The migrate hook Job with the owner DSN only, helm or argocd style (IMPL-0005 13.2)
- *(chart)* The API and UI roles, the authz ConfigMap, their routes, and each role's own DSN (IMPL-0005 13.3)
- *(chart)* NetworkPolicies for the API, the UI and migrate, and ingest to Postgres (IMPL-0005 13.4)
- *(chart)* Guards for the store secret, the API's auth and store, and the UI's sign-in (IMPL-0005 13.5)

### Bug Fixes

- *(workflows)* Discovery records each listed installation

### Documentation

- Phase 11 findings, the UI README, layout and the local dev stack (IMPL-0005 Phase 11)
- Phase 12 findings and the design-system component gaps per page (IMPL-0005 12.7)
- Phase 12 UI README and findings; keep golangci-lint out of node_modules (IMPL-0005 Phase 12)
- *(chart)* Helm-docs for the store, api and ui values; validate the rendered store and api config (IMPL-0005 13.7)
- Phase 13 findings (IMPL-0005 Phase 13)
- Phase 14 findings (IMPL-0005 Phase 14)
- The API guide: identity setup, authz file, endpoints, paging, errors, correlator (IMPL-0005 15.3)
- The UI guide: enabling, sessions and key rotation, pages, status page, security (IMPL-0005 15.4)
- Config.md's store, API and UI chart notes; CLAUDE.md layout, recipes and roles (IMPL-0005 15.5)
- DESIGN-0004 implemented; DESIGN-0003's records are stored (IMPL-0005 15.6)
- Phase 15 findings; the workflows package doc names the installation records (IMPL-0005 Phase 15)
- PRs A, B and C opened (IMPL-0005 16.1-16.3)
- 16.6 deferred until the PRs merge and the homelab steps (IMPL-0005 16.6)

### Testing

- *(ui)* Shell, nav, error-view and ESLint-ban tests with the shell harness (IMPL-0005 11.9)
- *(ui)* Polling intervals for lists, events and a running repository (IMPL-0005 12.6)
- *(ui)* Page tests over seeded caches, the Playwright flows, axe and visual specs (IMPL-0005 12.8)
- *(chart)* Store, api and ui suites: hooks, own DSNs, no tokens, guards, policies (IMPL-0005 13.6)
- *(e2e)* Postgres with the four roles and the mock issuer over TLS in the e2e cluster (IMPL-0005 14.1)
- *(e2e)* Store and API scenarios; dashboard sections stored as the API's enum (IMPL-0005 14.2)
- *(e2e)* Per-installation stub repositories; serialize the stub image's digest tag
- *(fakegithub)* Preallocate the listing test's names
- *(e2e)* The UI's Playwright flows against the k3d stack (IMPL-0005 14.3)
- *(workflows)* Lock the reconcile mock the discovery pass calls in parallel

### Miscellaneous Tasks

- *(ui)* BFF and test toolchain, ESLint with the HTML-sink ban, dev proxy (IMPL-0005 11.1)
- *(renovate)* The design system gets its own pull request and the registry token (IMPL-0005 11.2)
- *(ui)* The boopd-ui image and the ui-dev, ui-ci, ui-release bake targets (IMPL-0005 11.7)
- UI and API lint jobs; pull the store's Postgres for the integration tests (IMPL-0005 15.1)
- *(release)* Build, sign and attest the boopd-ui image at the release tag (IMPL-0005 15.2)

## [0.9.0] - 2026-11-22

### Features

- *(api)* The v1 contract, api/openapi.yaml (IMPL-0005 9.1)
- *(api)* Strict std-http server generated into internal/api/gen (IMPL-0005 9.3)
- *(api)* Problem, cursor, middleware, authn and the contract harness from repo-guardian (IMPL-0005 9.4)
- *(api)* Authz visibility, operator gate and owner narrowing (IMPL-0005 9.5)
- *(api)* Boopd api role with read-only pool, lazy Temporal, OIDC readiness (IMPL-0005 9.6)
- *(api)* Read endpoints, live state, recheck, estate and status (IMPL-0005 10.1-10.5)

### Documentation

- Phase 9 findings, the API package and layout (IMPL-0005 Phase 9)
- Phase 10 findings, the API package doc and layout (IMPL-0005 Phase 10)

### Testing

- *(api)* Contract tests with the authn and authz matrix (IMPL-0005 9.7)
- *(api)* Endpoints, visibility, recheck and estate over a seeded store (IMPL-0005 10.6)
- *(activities)* Poll for the budget entity's rate-limit readings

### Miscellaneous Tasks

- *(api)* Vacuum ruleset for the contract (IMPL-0005 9.2)

## [0.8.0] - 2026-11-22

### Features

- *(ui)* Mockup of the boop UI on the design system
- *(ui)* Move the mockup to design-system 0.4.0 and add the status page
- *(store)* Events table, partitions and idempotency keys (IMPL-0005 2.1)
- *(store)* Projection tables and store_meta (IMPL-0005 2.2)
- *(store)* Grants for the worker, ingest and read-only roles (IMPL-0005 2.3)
- *(store)* Migrate over the embedded schema and RequireVersion (IMPL-0005 2.4)
- Boopd migrate and the store config block (IMPL-0005 2.5)
- *(store)* Order-guard columns for repositories, deliveries and dashboards
- *(store)* Event type, kind catalogue and typed payloads (IMPL-0005 3.1)
- *(store)* Append with key-first idempotency and append metrics (IMPL-0005 3.2)
- *(store)* Sqlc queries for the applies and rebuild (IMPL-0005 3.3)
- *(store)* Per-kind applies with order guards (IMPL-0005 3.4)
- *(store)* Boopd store rebuild replays the log into fresh projections (IMPL-0005 3.5)
- *(purl)* Package URLs from Renovate datasources, stored on updates and dependencies (IMPL-0005 4.1)
- *(renovate)* Report dependencies on RunResult, capped at 2,000 (IMPL-0005 4.2)
- *(renovate)* Dependency dashboard parser keyed on markers, with Diff (IMPL-0005 4.3)
- *(observability)* Boopd_dashboard_parse_total by parse outcome (IMPL-0005 4.5)
- *(config)* An enabled store requires the worker DSN (IMPL-0005 5.1)
- *(worker)* Open the worker's store pool when enabled, checking the schema (IMPL-0005 5.2)
- *(activities)* RecordRun maps a run's result to run.started and run.finished (IMPL-0005 5.3)
- *(activities)* RecordEvents appends workflow decisions (IMPL-0005 5.4)
- *(workflows)* StoreOptions, unlimited retry at low priority (IMPL-0005 5.5)
- *(workflows)* RepoWorkflow records runs and decisions; recheck carries its actor (IMPL-0005 5.6, 5.7)
- *(workflows)* DiscoveryWorkflow records discovery.finished when the store is enabled (IMPL-0005 5.8)
- *(ingest)* StoreSink records deliveries and derived events (IMPL-0005 6.1, 6.2)
- *(ingest)* Boopd ingest records to the store when enabled (IMPL-0005 6.3)
- *(activities)* Delivery audit records failed, missed and redelivered (IMPL-0005 6.4)
- *(github)* Open bot PR search and single PR read, with the fake's (IMPL-0005 7.1, 7.3)
- *(workflows)* ReconcilePullRequests after each recording discovery pass (IMPL-0005 7.2)
- *(store)* StoreMaintenanceWorkflow applies retention (IMPL-0005 8.1)
- *(worker)* Daily store-maintenance Schedule when the store is enabled (IMPL-0005 8.2)

### Documentation

- INV-0005, boop UI on the design system; amend DESIGN-0004 and IMPL-0005
- *(impl-0005)* Record the mockup and what the UI can start on
- Approve DESIGN-0004 and accept ADR-0006 (IMPL-0005 1.1)
- *(impl-0005)* Record the Phase 2 schema choices
- *(store)* Phase 3 package doc, layout and findings (IMPL-0005)
- Phase 4 layout and findings (IMPL-0005)
- Phase 5 package docs and findings (IMPL-0005 5.10)
- Phase 6 findings, ingest package doc and the missed metric (IMPL-0005 6.5)
- Phase 7 findings and package docs (IMPL-0005 Phase 7)
- Phase 8 findings, retention Schedule in the config reference (IMPL-0005 Phase 8)

### Styling

- *(store)* Wrap a long line in the migrate integration test
- *(store)* Golines formatting in the migrate integration test

### Testing

- *(store)* Storetest runs a pinned postgres:17 container for integration tests (IMPL-0005 1.4)
- *(store)* Check the close error in storetest's readiness probe
- *(store)* Migrate, grants and partition integration tests (IMPL-0005 2.6)
- *(store)* Per-kind apply tests and rebuild-equals-incremental over a recorded log (IMPL-0005 3.6)
- *(renovate)* Proxmox-go-sdk#34 dashboard revisions and an every-section body (IMPL-0005 4.4)
- *(workflows)* Replay histories with store recording, and the pre-store ones kept (IMPL-0005 5.9)
- *(activities)* PR reconcile against fakegithub and the store (IMPL-0005 7.4)
- *(store)* Each retention rule against fixtures placed by a clock override (IMPL-0005 8.3)

### Miscellaneous Tasks

- Add pgx, goose, go-oidc, kin-openapi and the oapi-codegen and sqlc tools (IMPL-0005 1.2)
- Pin vacuum in mise (IMPL-0005 1.3)
- Add the generate, lint-api, lint-sql and ui test/e2e/visual recipes (IMPL-0005 1.5)

## [0.7.0] - 2026-11-12

### Features

- *(observability)* Label run metrics by sandboxed
- *(worker)* Refresh boopd_sandbox_ready every minute
- *(observability)* Count needs-sandbox runs and floor raises
- *(activities)* Log the sandbox and floor evidence on run_complete
- *(chart)* Sandbox values, schema and boopd.hcl block
- *(chart)* The boopd-sandbox ServiceAccount
- *(chart)* Sandbox egress policies per provider
- *(chart)* RBAC for the sandbox's RuntimeClass check and events
- *(chart)* Count the sandbox's pod overhead in the runs quota
- *(chart)* Sandbox alerts
- *(chart)* NOTES for the sandbox's egress and report mode
- *(chart)* Runs.hostUsers

### Bug Fixes

- *(deps)* Build with Go 1.27.4 for GO-2026-6859

### Documentation

- *(impl)* Record that renovate-drift stays a non-required check
- *(impl)* Notes on Phase 10's egress exclusion and runtime-class switch
- CLAUDE.md names Go 1.27.4

### Testing

- *(chart)* Sandbox suites, provider snapshots and config validation

## [0.6.0] - 2026-11-10

### Features

- *(renovate)* Unsafe package: the floor, gated values and default patterns
- *(renovate)* Renovate-unsafe-gen reads a Renovate dist into the unsafe package
- *(config)* Sandbox block, profile sandbox attributes and runs.host_users in the schema
- *(config)* Decode the sandbox block and profile sandbox fields
- *(config)* Validate the sandbox block and sandboxed profiles
- *(config)* Carry the sandbox and profile sandbox fields to jobspec
- *(profiles)* The floor raises repositories into a sandboxed profile
- *(jobspec)* Sandboxed Jobs, the forced floor and user namespaces
- *(platform)* Mint sandboxed run tokens with narrowed permissions
- *(activities)* PlanRun detects floor files in the repository tree
- *(workflows)* Fail sandboxed runs closed with NeedsSandbox

### Bug Fixes

- *(scripts)* Sandbox-token-check revokes its token and shows progress
- *(renovate)* Commit the distscan fixture dist

### Documentation

- Record the homelab Kata checks (IMPL-0006 1.2, 1.3)
- *(impl)* IMPL-0006 prerequisite check: token set and in-cluster egress
- *(impl)* IMPL-0006 OQ13 answered b: no in-cluster egress from the sandbox
- *(impl)* IMPL-0006 1.4 done for the mint; live run moves to 13.4
- *(impl)* IMPL-0006 1.5 first run: Gateway answers 403 to in-cluster sources
- *(impl)* IMPL-0006 1.5 resolved: Gateway checks the client's egress to the backend
- DESIGN-0005 tracking points at internal/renovate/unsafe; IMPL-0006 Phase 2 progress
- DESIGN-0005 Approved, IMPL-0006 In Progress
- *(impl)* IMPL-0006 Phase 3 complete
- *(impl)* Defer the renovate-drift required check until after merge

### Testing

- *(renovate)* Drift test ties the unsafe package to the pinned image
- *(renovate)* Check the drift test's diff without Docker
- *(renovate)* Record the forced-floor run of the pinned Renovate

### Miscellaneous Tasks

- *(scripts)* Sandbox-token-check.sh for IMPL-0006 1.4
- Renovate-drift job runs the drift test when the pin or floor changes

## [0.5.5] - 2026-10-26

### Bug Fixes

- *(scripts)* Phase8-fixtures tags the sdist package without signing
- *(scripts)* Drop phase8-fixtures' INSTALLATION_ID option
- *(github)* Own the clients' default transport
- *(chart)* Drop PIP_ONLY_BINARY and UV_NO_BUILD from the python profile

### Documentation

- *(design)* DESIGN-0005 sandboxed execution of repository code
- *(design)* DESIGN-0005 open questions answered; INV-0003 placeholder
- *(impl)* IMPL-0001 8.8 re-scoped to containment (DESIGN-0005 OQ11)
- *(inv)* INV-0004 placeholder for nix flake updates in boopd Jobs
- *(design)* DESIGN-0005 corrections from the pinned image and Kata
- *(impl)* IMPL-0006 sandboxed execution plan; DESIGN-0005 forced-disable patterns
- *(impl)* IMPL-0006 open questions answered; OQ8 revised
- *(impl)* IMPL-0006 OQ8 answered: opt-in user namespaces for ordinary Jobs
- *(impl)* IMPL-0005 findings on the real fixtures and the copy pin
- Python profile does not contain pip-compile git+ builds

### Testing

- *(renovate)* Real Renovate 44 fixtures (IMPL-0001 4.5)

### Miscellaneous Tasks

- *(scripts)* Phase8-fixtures.sh creates the IMPL-0001 8.1 fixtures

## [0.5.4] - 2026-10-25

### Bug Fixes

- *(jobspec)* Refuse allowedUnsafeExecutions

## [0.5.3] - 2026-10-23

### Bug Fixes

- *(temporal)* OIDC token fetch honours the call's deadline

### Documentation

- Refresh ADR, RFC and IMPL statuses

## [0.5.2] - 2026-10-22

### Bug Fixes

- *(chart)* Count the ingest replicas in the runs quota

### Documentation

- *(chart)* Ingest needs egress to the OIDC token endpoint
- *(impl)* IMPL-0004 homelab setup and timings

## [0.5.1] - 2026-10-21

### Documentation

- *(design)* DESIGN-0003 implemented in v0.4.0 and v0.5.0

## [0.5.0] - 2026-10-19

### Features

- *(ingest)* Verify a delivery's sha256 signature for its App
- *(ingest)* Decode deliveries into go-github's typed events
- *(ingest)* Route deliveries by DESIGN-0003's table
- *(ingest)* Delivery records and the log sink
- *(ingest)* The webhook handler runs routed actions against Temporal
- *(observability)* Ingest delivery and Temporal-call metrics
- *(cmd)* Boopd ingest serves deliveries with health and metrics
- *(chart)* Ingest values and the ingest and webhook blocks in boopd.hcl
- *(chart)* The ingest Deployment, ServiceAccount, Service and PDB
- *(chart)* Ingress and HTTPRoute routing only the ingest path
- *(chart)* Ingest NetworkPolicy with DNS and Temporal egress only
- *(chart)* Ingest delivery alerts and ServiceMonitor

### Bug Fixes

- *(activities)* CheckRepo re-mints after a revoked installation token
- *(chart)* Mount extraVolumes in the ingest pods

### Documentation

- Webhooks guide, config chart notes and the ingest layout
- *(impl)* IMPL-0004 Phase 11 notes
- *(impl)* IMPL-0004 PRs opened; merge and homelab tasks deferred

### Testing

- *(ingest)* Routing table, signature and handler tests
- *(cmd)* Boopd ingest usage, config errors and a dev-server start and stop
- *(chart)* Ingest suite for credentials, routes, policy, guards and schema
- *(e2e)* Webhook ingest scenarios against the chart in k3d

### Miscellaneous Tasks

- *(chart)* Validate the ingest render and regenerate the chart README

## [0.4.0] - 2026-10-19

### Features

- *(config)* Ingest block and per-App webhook block
- *(config)* Read webhook secrets for ingest, apart from the App key
- *(activities)* PlanRun returns the ingest settle and min_interval
- *(github)* CheckRepo returns the config probe; a mint 404 is ErrInstallationGone
- *(activities)* CheckRepo offboards deleted installations and refreshes extends
- *(workflows)* Event and changed signal types and RepoState's pending event
- *(workflows)* RepoWorkflow handles event and changed signals
- *(workflows)* Targeted discovery of named installations
- *(workflows)* TargetedDiscoveryID
- *(github)* List the App's hook deliveries with the App JWT
- *(activities)* ListHookDeliveries audits the App's webhook deliveries
- *(workflows)* DeliveryAuditWorkflow counts failed deliveries per pass
- *(worker)* A delivery-audit Schedule per App with a webhook

### Bug Fixes

- *(activities)* CheckRepo re-mints after a revoked installation token

### Documentation

- Approve DESIGN-0003 and note it in DESIGN-0001 and INV-0001
- *(design-0003)* Fix a line read as a heading
- *(examples)* Ingest block and boop-bot's webhook block
- *(config)* Ingest and webhook settings

### Testing

- *(workflows)* Record replay baselines from the current code
- *(workflows)* Replay the recorded histories in just test
- *(fakegithub)* Signed deliveries, hook deliveries and deleted installations
- *(fakegithub)* Payload builders for the routed webhook events
- *(fakegithub)* Cover deliveries, hook-delivery paging, deleted installations and payloads
- *(workflows)* Event and changed timings on the test clock
- *(workflows)* Targeted discovery passes and the untargeted replay

## [0.3.2] - 2026-10-19

### Features

- *(just)* Temporal recipe through temporal-oidc

### Bug Fixes

- *(github)* Keep a 429's Retry-After in RateLimitedError
- *(discovery)* Retry after GitHub's Retry-After, not the fixed backoff

### Documentation

- Close IMPL-0003 (v0.3.1 shipped, fartlab discovery on GraphQL)
- *(design)* DESIGN-0003 webhook ingest
- *(design)* DESIGN-0004 event store, API and management UI
- *(impl)* IMPL-0004 webhook ingest
- *(impl)* IMPL-0005 event store, API and management UI
- Note the #16 fix in INV-0002 and DESIGN-0003

### Testing

- *(fakegithub)* Secondary rate limits and probe arrival times
- *(activities)* Discovery honours a secondary limit's Retry-After
- *(workflows)* DiscoveryWorkflow retries after NextRetryDelay
- *(e2e)* Discovery retries after a secondary limit's Retry-After

## [0.3.1] - 2026-10-16

### Features

- *(activities)* Heartbeat per probe query; count probe splits and fallbacks

### Bug Fixes

- *(platform)* Size GraphQL probe batches from a lookup budget
- *(platform)* Split timed-out GraphQL probes and fall back to REST
- *(platform)* RetryAfter on a primary rate limit is the time until reset

### Documentation

- Verify release provenance against main; close IMPL-0002
- *(design)* DESIGN-0002 valkey as the bundled Renovate cache
- *(design)* DESIGN-0002 apply OQ answers
- *(design)* DESIGN-0002 resolve OQ6 and OQ11, expand OQ10
- *(design)* DESIGN-0002 resolve OQ10
- *(investigation)* INV-0002 GraphQL config probe times out on large batches
- INV-0002 decisions, interim probe note, IMPL-0003 plan for issue 14
- Restore IMPL-0002 toc anchors
- *(impl)* IMPL-0003 record OQ decisions
- GraphQL probe budget, split and fallback; amend DESIGN-0001
- *(impl)* IMPL-0003 in progress
- *(impl)* IMPL-0003 PR open and green; post-merge steps deferred

### Testing

- *(fakegithub)* GitHub's GraphQL limits: lookup timeout, timeout shapes, 100-id cap
- *(e2e)* Discovery falls back to REST when every GraphQL probe times out

## [0.3.0] - 2026-10-13

### Features

- *(chart)* Redis.auth.existingSecret for GitOps installs
- *(config)* Redis_url with a password-only Secret
- *(chart)* Point boopd at the existing redis password Secret
- *(chart)* Reject redis.auth.existingSecret without the subchart
- *(workflows)* CapacityWorkflow for runs.max_concurrent
- *(workflows)* Take a capacity lease before each run
- *(workflows)* Capacity metrics in the metric list
- *(chart)* [**breaking**] Render the runs ResourceQuota from maxConcurrent

### Bug Fixes

- *(release)* Sign the image and attest both artefacts
- *(release)* Stamp appVersion without the v
- *(chart)* Default the image tag to appVersion without a v
- *(release)* Print the published image tag in release notes

### Refactor

- *(workflows)* Share the lease book between entities

### Documentation

- *(config)* Add the boopd.hcl reference
- *(impl)* Add IMPL-0002 for issues 8-11
- How to verify a release's signatures and provenance
- *(chart)* Say the default image tag has no v
- *(chart)* GitOps installs and redis.auth.existingSecret
- *(config)* The chart's existingSecret redis wiring
- Runs.max_concurrent is a lease, the quota a backstop
- *(design)* Amend OQ12 for the capacity lease
- CapacityWorkflow in the package doc and CLAUDE.md
- *(impl)* IMPL-0002 Phase 5 tasks 5.1 and 5.2
- *(impl)* IMPL-0002 CI green; release checks deferred

### Testing

- *(chart)* Cover redis.auth.existingSecret
- *(e2e)* Redis with an existing password Secret
- *(workflows)* Cover the capacity lease
- *(e2e)* Runs.max_concurrent admits one run at a time

### Miscellaneous Tasks

- Check release.yml's SLSA image references
- *(chart)* Fail when two renders with an existing Secret differ

## [0.2.1] - 2026-10-12

### Bug Fixes

- *(activities)* Measure run overhead from the container's start

## [0.2.0] - 2026-10-12

### Features

- *(discovery)* [**breaking**] Probe every Renovate config file name and parse JSON5

### Documentation

- *(design-0001)* Amend OQ3 to probe every Renovate config file name

## [0.1.1] - 2026-10-12

### Bug Fixes

- *(just)* K3d-install arguments are positional and stay on the k3d context

### Documentation

- *(impl-0001)* Task 7.9 done against boop-test-repo

## [0.1.0] - 2026-10-11

### Features

- *(jobspec)* Port renovate-operator's Job builder for one repository per Job
- *(temporal)* Port repo-guardian's Temporal plumbing and the installation budget entity
- *(platform)* Carry repository id and node id from discovery
- *(platform)* Add an App-level client that lists installations
- *(platform)* Add the Minter seam with scoped mint and revoke
- *(platform)* Expose installation discovery page by page
- *(platform)* Probe for the config file over GraphQL, REST as fallback
- *(platform)* Read core and graphql from /rate_limit
- *(platform)* Derive the client limiter from the discovered limit
- *(platform)* Add CheckRepo with gone, no-config, present and error
- *(config)* Decode the HCL config file with hclkit
- *(config)* Apply defaults and validate every rule with positions
- *(config)* Read secret-backed values from mounted files
- *(profiles)* Resolve a repository's profile from extends and managers
- *(config)* Build jobspec inputs from config and add config validate
- *(kube)* Drive one Renovate Job through its lifecycle
- *(kube)* Reconnect the log follower and drop replayed lines
- *(kube)* Count API requests by verb, resource and code
- *(renovate)* Scan the run's log and parse the report
- *(platform)* Resolve repository ids by slug and re-tune a live limiter
- *(workflows)* Activity types for runs, discovery and CheckRepo
- *(activities)* ListInstallations, CheckRepo and ReadRateLimit
- *(activities)* DiscoverInstallation pages, probes and signals
- *(activities)* Classify a run by the design's table
- *(activities)* RunRenovate runs one repository as a Job
- *(observability)* Run metrics and the run_complete line
- *(activities)* Minter seam and registration under workflow names
- *(workflows)* DiscoveryWorkflow and the discovery schedules
- *(workflows)* RepoWorkflow owns one repository
- *(observability)* Logger, Prometheus exporter, health and budget gauges
- *(temporal)* Register missing search attributes on the namespace
- *(boopd)* Worker role with readiness, schedules and graceful stop
- *(chart)* Rename to boopd; the Deployment runs the worker role
- *(chart)* Render boopd.hcl from values into a mounted ConfigMap
- *(chart)* Worker Role and RoleBinding in the runs namespace
- *(chart)* Temporal connection values and worker-only credential mounts
- *(chart)* Restricted namespace, runs ResourceQuota and egress NetworkPolicies
- *(chart)* Redis subchart for Renovate's datasource cache
- *(just)* K3d-install takes a values file and the App key

### Bug Fixes

- *(chart)* Ct install against a bare cluster
- *(activities)* Heartbeat RunRenovate while the pod is pending
- *(observability)* Close the health server when shutdown runs out

### Documentation

- Review DESIGN-0001 and align ADRs with the spike design
- Rewrite DESIGN-0001 with diagrams, verified facts and lettered open questions
- Add OQ11 (App key custody, OpenBao deferred) and token revocation to DESIGN-0001
- ADR-0009 runs each Renovate run as a Kubernetes Job; rework DESIGN-0001 around it
- Record DESIGN-0001 decisions (a on all open questions except OQ8)
- Record OQ8 decision (report via the Renovate log line)
- Approve DESIGN-0001 and accept ADR-0009
- Mark spike step 4 done and add internal/jobspec to the layout
- Add IMPL-0001, the spike implementation plan with phases, criteria and open questions
- *(impl)* Record the IMPL-0001 decisions; config is HCL via hclkit, tests lean on k3d e2e
- *(impl)* Mark task 4.5 deferred until a scratch repository exists
- Phase 5 activities in the package doc and CLAUDE.md
- Phase 6 layout, worker role and boopd rename
- Phase 7 chart status and configuration contract
- *(impl-0001)* Fixture contents and phase 8 deferred to the homelab

### Testing

- *(platform)* Close IMPL-0001 Phase 2 and refresh the package docs
- *(config)* Golden config renders the jobspec fixture; close Phase 3
- *(e2e)* Add the stub Renovate image
- *(e2e)* Add the k3d e2e harness, just e2e and the E2E CI job
- *(e2e)* Run the kube lifecycle against k3d; read deadlines first
- *(kube)* Pin the create-suspended, Secret, unsuspend request order
- *(fakegithub)* In-process GitHub for activity tests
- *(e2e)* RunRenovate end to end in k3d
- *(activities)* A failed mint is an infrastructure error
- *(workflows)* Every convergence row and the RepoWorkflow paths
- *(e2e)* Worker discovery, run, recheck and graceful stop
- *(chart)* Golden config render and the run and budget alerts
- *(chart)* Keep the golden values out of ct install
- *(e2e)* Stub GitHub image and the chart e2e

### Miscellaneous Tasks

- Initial commit
- Bootstrap boop with founding docs and GitHub platform client
- Bump golangci-lint to 2.13.2 to match mise.toml
- Bump Go to 1.27.2 and golangci-lint to 2.14.0
- *(licenses)* Ignore nexus-proto-annotations, MIT upstream with no LICENSE in its module zip

