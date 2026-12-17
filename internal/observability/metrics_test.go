package observability_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/observability"
)

var (
	_ activities.Metrics   = (*observability.Metrics)(nil)
	_ kube.RequestRecorder = (*observability.Metrics)(nil)
)

func collect(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

// TestMetrics_Names pins the metric names the design and dashboards use.
func TestMetrics_Names(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	m, err := observability.NewMetrics(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	if err != nil {
		t.Fatalf("NewMetrics: %v", err)
	}
	m.RunStarted("default")
	m.RunCompleted("Succeeded", "done", "default", false, time.Minute, 10*time.Second, 2*time.Second)
	m.RunEnded("default")
	m.PendingTimeout()
	m.TokenMint("success")
	m.TokenRevocation("failure")
	m.ProbeCost(1, "graphql", 3)
	m.ProbeSplits(1, 2)
	m.ProbeFallbacks(1, 1)
	m.ConfigProbed(1, "absent")
	m.RecordRequest("create", "jobs", "201")
	m.Delivery("boop-bot", "issues", "routed")
	m.TemporalCall("signal", 20*time.Millisecond)
	m.FloorDetectionError()
	m.SetSandboxReady("kata", true)
	m.NeedsSandbox("boop-bot")
	m.FloorRaised("boop-bot", "poetry", "enforce")
	m.StoreAppend("boopd_worker", "run.finished", "applied")
	m.StoreAppendSeconds("boopd_worker", 3*time.Millisecond)
	m.DashboardParse("parsed")
	m.APIRequest("GET /api/v1/me", "200", 4*time.Millisecond)
	m.APIAuthFailure("expired")
	m.ScanRunner("syft", "Succeeded")
	m.ScanFinished("Succeeded", time.Minute, 4096)
	m.SBOMStored("syft", 120)
	m.VulnDBAge("grype", time.Hour)
	m.MatchFinished("grype", time.Minute, 3)
	m.Finding("grype", "vulnerability", "high")
	m.LangfuseScore(observability.ExportOK)

	got := collect(t, reader)
	names := make([]string, 0, len(got))
	for n := range got {
		names = append(names, n)
	}
	slices.Sort(names)
	want := []string{
		"boopd_api_auth_failures_total",
		"boopd_api_request_seconds",
		"boopd_api_requests_total",
		"boopd_dashboard_parse_total",
		"boopd_discovery_probe_cost",
		"boopd_discovery_probe_fallbacks_total",
		"boopd_discovery_probe_splits_total",
		"boopd_discovery_repos_total",
		"boopd_findings_total",
		"boopd_floor_detection_errors_total",
		"boopd_floor_raised_total",
		"boopd_ingest_deliveries_total",
		"boopd_ingest_temporal_seconds",
		"boopd_kube_requests_total",
		"boopd_langfuse_scores_total",
		"boopd_match_duration_seconds",
		"boopd_run_duration_seconds",
		"boopd_run_overhead_seconds",
		"boopd_run_pending_timeouts_total",
		"boopd_run_pod_start_seconds",
		"boopd_runs_active",
		"boopd_runs_needs_sandbox_total",
		"boopd_runs_total",
		"boopd_sandbox_ready",
		"boopd_sbom_components",
		"boopd_scan_duration_seconds",
		"boopd_scan_tarball_bytes",
		"boopd_scans_total",
		"boopd_store_append_seconds",
		"boopd_store_append_total",
		"boopd_token_mints_total",
		"boopd_token_revocations_total",
		"boopd_vulndb_age_seconds",
	}
	if !slices.Equal(names, want) {
		t.Fatalf("metric names:\n got %v\nwant %v", names, want)
	}

	runs := got["boopd_runs_total"].Data.(metricdata.Sum[int64]).DataPoints[0]
	for key, want := range map[string]string{"outcome": "Succeeded", "result": "done", "profile": "default", "sandboxed": "false"} {
		if v, ok := runs.Attributes.Value(attribute.Key(key)); !ok || v.String() != want {
			t.Errorf("boopd_runs_total %s = %v, want %s", key, v.String(), want)
		}
	}
	for _, name := range []string{"boopd_run_duration_seconds", "boopd_run_pod_start_seconds", "boopd_run_overhead_seconds"} {
		dp := got[name].Data.(metricdata.Histogram[float64]).DataPoints[0]
		if v, ok := dp.Attributes.Value("sandboxed"); !ok || v.AsBool() {
			t.Errorf("%s sandboxed = %v, want false", name, v.String())
		}
	}
	for name, want := range map[string]map[string]string{
		"boopd_sandbox_ready":            {"runtime_class": "kata"},
		"boopd_runs_needs_sandbox_total": {"app": "boop-bot"},
		"boopd_floor_raised_total":       {"app": "boop-bot", "manager": "poetry", "mode": "enforce"},
		"boopd_scans_total":              {"runner": "syft", "outcome": "Succeeded"},
		"boopd_findings_total":           {"source": "grype", "kind": "vulnerability", "severity": "high"},
	} {
		attrs := firstPoint(t, got[name])
		if attrs.Len() != len(want) {
			t.Errorf("%s labels = %v, want %v", name, attrs.ToSlice(), want)
		}
		for k, v := range want {
			if got, ok := attrs.Value(attribute.Key(k)); !ok || got.AsString() != v {
				t.Errorf("%s %s = %v, want %s", name, k, got.String(), v)
			}
		}
	}
	if ready := got["boopd_sandbox_ready"].Data.(metricdata.Gauge[int64]).DataPoints[0].Value; ready != 1 {
		t.Errorf("boopd_sandbox_ready = %d, want 1", ready)
	}
	if active := got["boopd_runs_active"].Data.(metricdata.Sum[int64]).DataPoints[0].Value; active != 0 {
		t.Errorf("boopd_runs_active = %d after start and end, want 0", active)
	}
	if cost := got["boopd_discovery_probe_cost"].Data.(metricdata.Sum[int64]).DataPoints[0].Value; cost != 3 {
		t.Errorf("boopd_discovery_probe_cost = %d, want 3", cost)
	}
}

// firstPoint returns the attributes of an instrument's first point.
func firstPoint(t *testing.T, m metricdata.Metrics) attribute.Set {
	t.Helper()
	switch d := m.Data.(type) {
	case metricdata.Sum[int64]:
		return d.DataPoints[0].Attributes
	case metricdata.Gauge[int64]:
		return d.DataPoints[0].Attributes
	default:
		t.Fatalf("%s: unexpected data %T", m.Name, m.Data)
		return attribute.Set{}
	}
}
