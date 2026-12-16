/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package observability holds boopd's logs, metrics, traces and health
// endpoints (DESIGN-0001 § Observability). Metrics is the boopd metric
// set over an OpenTelemetry meter; instruments carry their full
// Prometheus names, so the exporter must add no unit or counter
// suffixes. NewTracerProvider is pipeline 1 of DESIGN-0014: OTLP
// traces, OpenTelemetry's no-op provider until tracing is turned on;
// NewBatchProcessor bounds and counts any pipeline's spans; NewLogger's
// records carry trace_id and span_id inside a recording span.
// HTTPHandler and HTTPTransport put the server and client spans on the
// roles' HTTP, named by route; TraceParent hands a request's span to a
// workflow signal, which the unit of work it asks for links.
package observability

import (
	"context"
	"errors"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// MeterName is the instrumentation scope of the boopd metric set.
const MeterName = "boopd"

// Metric names (DESIGN-0001 § Observability).
const (
	RunsTotal             = "boopd_runs_total"
	RunsActive            = "boopd_runs_active"
	RunDurationSeconds    = "boopd_run_duration_seconds"
	RunPodStartSeconds    = "boopd_run_pod_start_seconds"
	RunOverheadSeconds    = "boopd_run_overhead_seconds"
	RunPendingTimeouts    = "boopd_run_pending_timeouts_total"
	TokenMintsTotal       = "boopd_token_mints_total"       //nolint:gosec // G101: a metric name
	TokenRevocationsTotal = "boopd_token_revocations_total" //nolint:gosec // G101: a metric name
	DiscoveryProbeCost    = "boopd_discovery_probe_cost"
	DiscoveryReposTotal   = "boopd_discovery_repos_total"
	DiscoveryProbeSplits  = "boopd_discovery_probe_splits_total"
	DiscoveryProbeFalls   = "boopd_discovery_probe_fallbacks_total"
	KubeRequestsTotal     = "boopd_kube_requests_total"
	FloorDetectionErrors  = "boopd_floor_detection_errors_total"
	SandboxReady          = "boopd_sandbox_ready"
	RunsNeedsSandbox      = "boopd_runs_needs_sandbox_total"
	FloorRaisedTotal      = "boopd_floor_raised_total"
	// The ingest role's (DESIGN-0003 § Metrics).
	IngestDeliveriesTotal = "boopd_ingest_deliveries_total"
	IngestTemporalSeconds = "boopd_ingest_temporal_seconds"
	// The event store's (DESIGN-0004 § Observability).
	StoreAppendTotal   = "boopd_store_append_total"
	StoreAppendSeconds = "boopd_store_append_seconds"
	// The dependency dashboard parser's (IMPL-0005 4.5).
	DashboardParseTotal = "boopd_dashboard_parse_total"
	// The API role's (DESIGN-0004 § Observability).
	APIRequestsTotal     = "boopd_api_requests_total"
	APIRequestSeconds    = "boopd_api_request_seconds"
	APIAuthFailuresTotal = "boopd_api_auth_failures_total"
	// boopd-scan's (DESIGN-0007 § Observability).
	ScansTotal          = "boopd_scans_total"
	ScanDurationSeconds = "boopd_scan_duration_seconds"
	ScanTarballBytes    = "boopd_scan_tarball_bytes"
	SBOMComponents      = "boopd_sbom_components"
	VulnDBAgeSeconds    = "boopd_vulndb_age_seconds"
	MatchDurationSecs   = "boopd_match_duration_seconds"
	FindingsTotal       = "boopd_findings_total"
	// The Langfuse outcome scores' (DESIGN-0014 § Metrics).
	LangfuseScoresTotal = "boopd_langfuse_scores_total"
	// The security policy's (DESIGN-0010 § Metrics).
	PolicyReleasesTotal    = "boopd_policy_releases_total"
	PolicyHeldUpdates      = "boopd_policy_held_updates"
	PolicySlotsInUse       = "boopd_policy_slots_in_use"
	PolicyFallbackTotal    = "boopd_policy_fallback_total"
	PolicyNotEnforcedTotal = "boopd_policy_not_enforced_total"
	PolicyUnplannedTotal   = "boopd_policy_unplanned_total"
	PolicyFindingToPR      = "boopd_policy_finding_to_pr_seconds"
)

// slotBuckets span a policy's slots, overflow included.
var slotBuckets = []float64{0, 1, 2, 3, 5, 8, 13, 21, 34, 55, 100}

// latencyBuckets span a fix released within the hour to one that waits
// a quarter.
var latencyBuckets = []float64{3600, 6 * 3600, 86400, 3 * 86400, 7 * 86400, 14 * 86400, 30 * 86400, 90 * 86400}

// tarballBuckets span a small repository's tarball to the 2 GiB cap.
var tarballBuckets = []float64{1 << 16, 1 << 20, 1 << 22, 1 << 24, 1 << 26, 1 << 28, 1 << 30, 1 << 31}

// componentBuckets span an SBOM of a handful of components to a monorepo's.
var componentBuckets = []float64{10, 50, 100, 250, 500, 1000, 2500, 5000, 10000, 50000}

// runBuckets span a pod start of seconds to a run of the full hour.
var runBuckets = []float64{1, 5, 10, 30, 60, 120, 300, 600, 1200, 1800, 2700, 3600}

// temporalBuckets span an ingest Temporal call up to its 5 s deadline.
var temporalBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

// Metrics records the boopd metric set. It implements
// activities.Metrics, kube.RequestRecorder, ingest.Metrics,
// store.Metrics, api.Metrics and scanrun.Metrics. The budget gauges and
// the repository counters come from workflow code through the
// Temporal SDK's metrics handler (internal/workflows).
type Metrics struct {
	runs        metric.Int64Counter
	active      metric.Int64UpDownCounter
	duration    metric.Float64Histogram
	podStart    metric.Float64Histogram
	overhead    metric.Float64Histogram
	pending     metric.Int64Counter
	mints       metric.Int64Counter
	revocations metric.Int64Counter
	probeCost   metric.Int64Counter
	splits      metric.Int64Counter
	fallbacks   metric.Int64Counter
	repos       metric.Int64Counter
	kube        metric.Int64Counter
	deliveries  metric.Int64Counter
	temporal    metric.Float64Histogram
	floorErrors metric.Int64Counter
	sandbox     metric.Int64Gauge
	needsSB     metric.Int64Counter
	floorRaised metric.Int64Counter
	appends     metric.Int64Counter
	appendTime  metric.Float64Histogram
	dashParse   metric.Int64Counter
	apiReqs     metric.Int64Counter
	apiTime     metric.Float64Histogram
	apiAuth     metric.Int64Counter
	scans       metric.Int64Counter
	scanTime    metric.Float64Histogram
	tarball     metric.Int64Histogram
	components  metric.Int64Histogram
	vulnDBAge   metric.Float64Gauge
	matchTime   metric.Float64Histogram
	findings    metric.Int64Counter
	lfScores    metric.Int64Counter

	policyReleases    metric.Int64Counter
	policyHeld        metric.Int64Histogram
	policySlots       metric.Int64Histogram
	policyFallback    metric.Int64Counter
	policyNotEnforced metric.Int64Counter
	policyUnplanned   metric.Int64Counter
	policyLatency     metric.Float64Histogram
}

// NewMetrics creates the instruments on mp's boopd meter. Call it once
// per provider.
func NewMetrics(mp metric.MeterProvider) (*Metrics, error) {
	m := mp.Meter(MeterName)
	var (
		out  Metrics
		errs []error
	)
	add := func(err error) { errs = append(errs, err) }
	hist := func(name, desc string) metric.Float64Histogram {
		h, err := m.Float64Histogram(name, metric.WithDescription(desc), metric.WithExplicitBucketBoundaries(runBuckets...))
		add(err)
		return h
	}
	counter := func(name, desc string) metric.Int64Counter {
		c, err := m.Int64Counter(name, metric.WithDescription(desc))
		add(err)
		return c
	}
	out.runs = counter(RunsTotal, "Renovate runs by outcome, repository result, profile and whether it was sandboxed.")
	active, err := m.Int64UpDownCounter(RunsActive, metric.WithDescription("Renovate runs in flight by profile."))
	add(err)
	out.active = active
	out.duration = hist(RunDurationSeconds, "Pod Running to container exit, by profile and whether it was sandboxed.")
	out.podStart = hist(RunPodStartSeconds, "Job creation to pod Running, by whether it was sandboxed (VM boot included).")
	out.overhead = hist(RunOverheadSeconds, "Container start to the first Renovate log line (kubelet clock), by whether it was sandboxed.")
	out.pending = counter(RunPendingTimeouts, "Runs whose pod was not Running within the pending timeout.")
	out.mints = counter(TokenMintsTotal, "Run token mints by outcome.")
	out.revocations = counter(TokenRevocationsTotal, "Run token revocations by outcome.")
	out.probeCost = counter(DiscoveryProbeCost, "Discovery config-probe spend by installation and resource.")
	out.splits = counter(DiscoveryProbeSplits, "GraphQL config-probe slices halved after a timeout, by installation.")
	out.fallbacks = counter(DiscoveryProbeFalls, "Repositories the GraphQL config probe checked over REST after a timeout, by installation.")
	out.repos = counter(
		DiscoveryReposTotal,
		"Repositories discovery probed, by installation and whether a config file was present, absent or unparsed.",
	)
	out.kube = counter(KubeRequestsTotal, "Kubernetes API requests by verb, resource and status code.")
	out.floorErrors = counter(FloorDetectionErrors, "Tree listings for floor detection that failed; the run resolved from known managers.")
	out.needsSB = counter(RunsNeedsSandbox, "Sandboxed runs that failed closed because the sandbox was missing, by app.")
	out.floorRaised = counter(FloorRaisedTotal, "Plans the floor raised to a sandboxed profile (or would, in report mode), by app, manager and mode.")
	sandbox, err := m.Int64Gauge(SandboxReady,
		metric.WithDescription("1 when the sandbox's RuntimeClass exists, 0 when it does not or the check failed."))
	add(err)
	out.sandbox = sandbox
	out.deliveries = counter(IngestDeliveriesTotal, "Webhook deliveries ingest answered, by app, event and outcome.")
	temporal, err := m.Float64Histogram(IngestTemporalSeconds, metric.WithDescription("Time ingest spent in Temporal calls, by action."),
		metric.WithExplicitBucketBoundaries(temporalBuckets...))
	add(err)
	out.temporal = temporal
	out.appends = counter(StoreAppendTotal, "Events appended to the store, by role, kind and outcome (applied, duplicate, error).")
	out.appendTime, err = m.Float64Histogram(StoreAppendSeconds, metric.WithDescription("Append transactions, event inserts and applies, by role."),
		metric.WithExplicitBucketBoundaries(temporalBuckets...))
	add(err)
	out.dashParse = counter(DashboardParseTotal, "Dependency dashboard bodies parsed, by outcome (parsed, unknown-marker, not-dashboard).")
	out.apiReqs = counter(APIRequestsTotal, "API requests by route pattern and status code.")
	out.apiTime, err = m.Float64Histogram(APIRequestSeconds, metric.WithDescription("API request latency by route pattern."),
		metric.WithExplicitBucketBoundaries(temporalBuckets...))
	add(err)
	out.apiAuth = counter(APIAuthFailuresTotal, "API bearer tokens refused, by reason.")
	add(out.scanInstruments(m, counter, hist))
	add(out.policyInstruments(m, counter))
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return &out, nil
}

// policyInstruments creates the security policy's instruments
// (DESIGN-0010 § Metrics).
func (m *Metrics) policyInstruments(meter metric.Meter, counter func(name, desc string) metric.Int64Counter) error {
	m.policyReleases = counter(PolicyReleasesTotal, "Branches a security policy newly released, by policy and tier.")
	m.policyFallback = counter(PolicyFallbackTotal, "Runs a security policy fell back to annotate for, by policy and reason.")
	m.policyNotEnforced = counter(PolicyNotEnforcedTotal,
		"Gate plans of repositories whose own config sets dependencyDashboardApproval, run as prioritize, by policy and where it is set.")
	m.policyUnplanned = counter(PolicyUnplannedTotal, "Pull requests opened that the gate plan before them did not release, by policy.")
	errs := make([]error, 0, 3)
	var err error
	m.policyHeld, err = meter.Int64Histogram(PolicyHeldUpdates, metric.WithDescription("Branches a gate plan held, per plan, by policy and tier."),
		metric.WithExplicitBucketBoundaries(slotBuckets...))
	errs = append(errs, err)
	m.policySlots, err = meter.Int64Histogram(PolicySlotsInUse,
		metric.WithDescription("A gate plan's open pull requests plus its new releases, per plan, by policy."),
		metric.WithExplicitBucketBoundaries(slotBuckets...))
	errs = append(errs, err)
	m.policyLatency, err = meter.Float64Histogram(PolicyFindingToPR,
		metric.WithDescription("From a fix's oldest open finding to its pull request opening or merging, by tier and stage."),
		metric.WithExplicitBucketBoundaries(latencyBuckets...))
	errs = append(errs, err)
	return errors.Join(errs...)
}

// PolicyReleased implements activities.Metrics.
func (m *Metrics) PolicyReleased(policy, tier string, n int) {
	m.policyReleases.Add(context.Background(), int64(n),
		metric.WithAttributes(attribute.String("policy", policy), attribute.String("tier", tier)))
}

// PolicyHeld implements activities.Metrics.
func (m *Metrics) PolicyHeld(policy, tier string, n int) {
	m.policyHeld.Record(context.Background(), int64(n),
		metric.WithAttributes(attribute.String("policy", policy), attribute.String("tier", tier)))
}

// PolicySlotsInUse implements activities.Metrics.
func (m *Metrics) PolicySlotsInUse(policy string, n int) {
	m.policySlots.Record(context.Background(), int64(n), metric.WithAttributes(attribute.String("policy", policy)))
}

// PolicyFallback implements activities.Metrics.
func (m *Metrics) PolicyFallback(policy, reason string) {
	m.policyFallback.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("policy", policy), attribute.String("reason", reason)))
}

// PolicyNotEnforced implements activities.Metrics.
func (m *Metrics) PolicyNotEnforced(policy, reason string) {
	m.policyNotEnforced.Add(context.Background(), 1,
		metric.WithAttributes(attribute.String("policy", policy), attribute.String("reason", reason)))
}

// PolicyUnplanned implements activities.Metrics.
func (m *Metrics) PolicyUnplanned(policy string, n int) {
	m.policyUnplanned.Add(context.Background(), int64(n), metric.WithAttributes(attribute.String("policy", policy)))
}

// PolicyLatency implements activities.Metrics.
func (m *Metrics) PolicyLatency(tier, stage string, d time.Duration) {
	m.policyLatency.Record(context.Background(), d.Seconds(),
		metric.WithAttributes(attribute.String("tier", tier), attribute.String("stage", stage)))
}

// scanInstruments creates boopd-scan's instruments (DESIGN-0007 §
// Observability).
func (m *Metrics) scanInstruments(
	meter metric.Meter, counter func(name, desc string) metric.Int64Counter, hist func(name, desc string) metric.Float64Histogram,
) error {
	m.scans = counter(ScansTotal, "Scan runner results by runner and outcome (Succeeded, Failed, Skipped).")
	m.scanTime = hist(ScanDurationSeconds, "Scan Job start to finish, by outcome.")
	var err1, err2 error
	m.tarball, err1 = meter.Int64Histogram(ScanTarballBytes, metric.WithDescription("Size of the repository tarballs scans fetched."),
		metric.WithExplicitBucketBoundaries(tarballBuckets...))
	m.components, err2 = meter.Int64Histogram(SBOMComponents, metric.WithDescription("Components per stored SBOM, by runner."),
		metric.WithExplicitBucketBoundaries(componentBuckets...))
	var err3 error
	m.vulnDBAge, err3 = meter.Float64Gauge(VulnDBAgeSeconds,
		metric.WithDescription("Age of each match runner's vulnerability database at its last check, by runner."))
	m.matchTime = hist(MatchDurationSecs, "Match Job creation to its end, by runner.")
	m.findings = counter(FindingsTotal, "Findings each source reported, by source, kind and severity.")
	m.lfScores = counter(LangfuseScoresTotal, "Outcome scores pushed to Langfuse, by outcome (ok, failed).")
	return errors.Join(err1, err2, err3)
}

// LangfuseScore implements assessrun.ScoreMetrics: one outcome score
// pushed (ExportOK) or not (ExportFailed).
func (m *Metrics) LangfuseScore(outcome string) {
	m.lfScores.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// MatchFinished implements scanrun.Metrics.
func (m *Metrics) MatchFinished(runner string, d time.Duration, _ int) {
	m.matchTime.Record(context.Background(), d.Seconds(), metric.WithAttributes(attribute.String("runner", runner)))
}

// Finding implements scanrun.Metrics.
func (m *Metrics) Finding(source, kind, severity string) {
	m.findings.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("source", source), attribute.String("kind", kind), attribute.String("severity", severity)))
}

// VulnDBAge implements scanrun.Metrics.
func (m *Metrics) VulnDBAge(runner string, age time.Duration) {
	m.vulnDBAge.Record(context.Background(), age.Seconds(), metric.WithAttributes(attribute.String("runner", runner)))
}

// ScanRunner implements scanrun.Metrics: one runner's result of a scan.
func (m *Metrics) ScanRunner(runner, outcome string) {
	m.scans.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("runner", runner), attribute.String("outcome", outcome)))
}

// ScanFinished implements scanrun.Metrics: the scan's duration by
// outcome and, when known, its tarball's size.
func (m *Metrics) ScanFinished(outcome string, duration time.Duration, tarballBytes int64) {
	ctx := context.Background()
	if duration > 0 {
		m.scanTime.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("outcome", outcome)))
	}
	if tarballBytes > 0 {
		m.tarball.Record(ctx, tarballBytes)
	}
}

// SBOMStored implements scanrun.Metrics: one stored SBOM's component
// count.
func (m *Metrics) SBOMStored(runner string, components int) {
	m.components.Record(context.Background(), int64(components), metric.WithAttributes(attribute.String("runner", runner)))
}

// RunStarted implements activities.Metrics.
func (m *Metrics) RunStarted(profile string) {
	m.active.Add(context.Background(), 1, metric.WithAttributes(attribute.String("profile", profile)))
}

// RunEnded implements activities.Metrics.
func (m *Metrics) RunEnded(profile string) {
	m.active.Add(context.Background(), -1, metric.WithAttributes(attribute.String("profile", profile)))
}

// RunCompleted implements activities.Metrics.
func (m *Metrics) RunCompleted(outcome, result, profile string, sandboxed bool, duration, podStart, overhead time.Duration) {
	ctx := context.Background()
	sb := attribute.Bool("sandboxed", sandboxed)
	m.runs.Add(ctx, 1, metric.WithAttributes(
		attribute.String("outcome", outcome), attribute.String("result", result), attribute.String("profile", profile), sb))
	if duration > 0 {
		m.duration.Record(ctx, duration.Seconds(), metric.WithAttributes(attribute.String("profile", profile), sb))
	}
	if podStart > 0 {
		m.podStart.Record(ctx, podStart.Seconds(), metric.WithAttributes(sb))
	}
	if overhead > 0 {
		m.overhead.Record(ctx, overhead.Seconds(), metric.WithAttributes(sb))
	}
}

// PendingTimeout implements activities.Metrics.
func (m *Metrics) PendingTimeout() { m.pending.Add(context.Background(), 1) }

// FloorDetectionError implements activities.Metrics.
func (m *Metrics) FloorDetectionError() { m.floorErrors.Add(context.Background(), 1) }

// NeedsSandbox implements activities.Metrics.
func (m *Metrics) NeedsSandbox(app string) {
	m.needsSB.Add(context.Background(), 1, metric.WithAttributes(attribute.String("app", app)))
}

// FloorRaised implements activities.Metrics.
func (m *Metrics) FloorRaised(app, manager, mode string) {
	m.floorRaised.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("app", app), attribute.String("manager", manager), attribute.String("mode", mode)))
}

// SetSandboxReady records boopd_sandbox_ready{runtime_class}.
func (m *Metrics) SetSandboxReady(runtimeClass string, ready bool) {
	var v int64
	if ready {
		v = 1
	}
	m.sandbox.Record(context.Background(), v, metric.WithAttributes(attribute.String("runtime_class", runtimeClass)))
}

// TokenMint implements activities.Metrics.
func (m *Metrics) TokenMint(outcome string) {
	m.mints.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// TokenRevocation implements activities.Metrics.
func (m *Metrics) TokenRevocation(outcome string) {
	m.revocations.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// ProbeCost implements activities.Metrics.
func (m *Metrics) ProbeCost(installationID int64, resource string, cost int) {
	m.probeCost.Add(context.Background(), int64(cost), metric.WithAttributes(
		attribute.String("installation", strconv.FormatInt(installationID, 10)), attribute.String("resource", resource)))
}

// ProbeSplits implements activities.Metrics.
func (m *Metrics) ProbeSplits(installationID int64, n int) {
	m.splits.Add(context.Background(), int64(n), metric.WithAttributes(
		attribute.String("installation", strconv.FormatInt(installationID, 10))))
}

// ProbeFallbacks implements activities.Metrics.
func (m *Metrics) ProbeFallbacks(installationID int64, n int) {
	m.fallbacks.Add(context.Background(), int64(n), metric.WithAttributes(
		attribute.String("installation", strconv.FormatInt(installationID, 10))))
}

// ConfigProbed implements activities.Metrics.
func (m *Metrics) ConfigProbed(installationID int64, config string) {
	m.repos.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("installation", strconv.FormatInt(installationID, 10)), attribute.String("config", config)))
}

// RecordRequest implements kube.RequestRecorder.
func (m *Metrics) RecordRequest(verb, resource, code string) {
	m.kube.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("verb", verb), attribute.String("resource", resource), attribute.String("code", code)))
}

// Delivery implements ingest.Metrics.
func (m *Metrics) Delivery(app, event, outcome string) {
	m.deliveries.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("app", app), attribute.String("event", event), attribute.String("outcome", outcome)))
}

// TemporalCall implements ingest.Metrics.
func (m *Metrics) TemporalCall(action string, d time.Duration) {
	m.temporal.Record(context.Background(), d.Seconds(), metric.WithAttributes(attribute.String("action", action)))
}

// StoreAppend implements store.Metrics.
func (m *Metrics) StoreAppend(role, kind, outcome string) {
	m.appends.Add(context.Background(), 1, metric.WithAttributes(
		attribute.String("role", role), attribute.String("kind", kind), attribute.String("outcome", outcome)))
}

// StoreAppendSeconds implements store.Metrics.
func (m *Metrics) StoreAppendSeconds(role string, d time.Duration) {
	m.appendTime.Record(context.Background(), d.Seconds(), metric.WithAttributes(attribute.String("role", role)))
}

// DashboardParse counts one dependency dashboard body parsed, by
// dashboard.Outcome.
func (m *Metrics) DashboardParse(outcome string) {
	m.dashParse.Add(context.Background(), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
}

// APIRequest implements api.Metrics: one request by route pattern and
// status code.
func (m *Metrics) APIRequest(route, code string, d time.Duration) {
	m.apiReqs.Add(context.Background(), 1, metric.WithAttributes(attribute.String("route", route), attribute.String("code", code)))
	m.apiTime.Record(context.Background(), d.Seconds(), metric.WithAttributes(attribute.String("route", route)))
}

// APIAuthFailure implements api.Metrics: one refused token by reason.
func (m *Metrics) APIAuthFailure(reason string) {
	m.apiAuth.Add(context.Background(), 1, metric.WithAttributes(attribute.String("reason", reason)))
}
