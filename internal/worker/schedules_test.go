package worker_test

import (
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/worker"
	"github.com/donaldgifford/boop/internal/workflows"
)

func TestDiscoverySchedules(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Apps: []*config.App{
		{Name: "boop-bot", Discovery: config.Discovery{Every: 6 * time.Hour}},
		{Name: "other", Discovery: config.Discovery{Every: time.Hour}},
	}}
	got := worker.DiscoverySchedules(cfg, "boopd")
	if len(got) != 2 {
		t.Fatalf("schedules = %d, want one per app", len(got))
	}
	s := got[0]
	if s.ID != "discovery/boop-bot" || s.Every != 6*time.Hour || s.Workflow != workflows.DiscoveryWorkflowName || s.TaskQueue != "boopd" {
		t.Errorf("schedule = %+v", s)
	}
	if in, ok := s.Args[0].(*workflows.DiscoveryInput); !ok || in.App != "boop-bot" || in.Record {
		t.Errorf("args = %+v, want the app's DiscoveryInput, not recording", s.Args)
	}
	cfg.Store.Enabled = true
	if in := worker.DiscoverySchedules(cfg, "boopd")[0].Args[0].(*workflows.DiscoveryInput); !in.Record {
		t.Errorf("args with the store enabled = %+v, want Record", in)
	}
	if got[1].ID != "discovery/other" || got[1].Every != time.Hour {
		t.Errorf("second schedule = %+v", got[1])
	}
}

// A scan App's Schedule targets the scan queue with a scan pass that
// records nothing (IMPL-0007 5.5).
func TestDiscoverySchedules_ScanApp(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Apps: []*config.App{
		{Name: "boop-scan", Role: config.RoleScan, Discovery: config.Discovery{Every: 6 * time.Hour}},
	}}
	cfg.Store.Enabled = true
	s := worker.DiscoverySchedules(cfg, workflows.ScanTaskQueue)[0]
	in, ok := s.Args[0].(*workflows.DiscoveryInput)
	if s.ID != "discovery/boop-scan" || s.TaskQueue != workflows.ScanTaskQueue || !ok || !in.Scan || in.Record {
		t.Errorf("schedule = %+v args %+v, want a scan pass on %s", s, s.Args, workflows.ScanTaskQueue)
	}
}

// A match runner with a database gets match/<runner> every
// db.check_every on boopd-scan's queue; a tree runner gets none.
func TestMatchSchedules(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Runners: []*config.Runner{
		{Name: "syft", Phase: config.PhaseTree},
		{Name: "grype", Phase: config.PhaseMatch, DB: &config.RunnerDB{CheckEvery: time.Hour}},
	}}
	got := worker.MatchSchedules(cfg, workflows.ScanTaskQueue)
	if len(got) != 1 {
		t.Fatalf("schedules = %d, want one", len(got))
	}
	s := got[0]
	in, ok := s.Args[0].(*workflows.MatchWorkflowInput)
	if s.ID != "match/grype" || s.Every != time.Hour || s.Workflow != workflows.MatchWorkflowName ||
		s.TaskQueue != workflows.ScanTaskQueue || !ok || in.Runner != "grype" {
		t.Errorf("schedule = %+v", s)
	}
}

// Each source gets import/<source> every source.every on boopd-scan's
// queue; only a pull source pulls (IMPL-0007 10.8), and only a push
// source sweeps its pending documents (11.1).
func TestImportSchedules(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{Sources: []*config.Source{
		{Name: "osv", Adapter: "osv", Mode: config.SourcePull, Every: 6 * time.Hour},
		{Name: "ci-grype", Adapter: "cyclonedx", Mode: config.SourcePush, Every: time.Hour},
	}}
	got := worker.ImportSchedules(cfg, workflows.ScanTaskQueue)
	if len(got) != 2 {
		t.Fatalf("schedules = %d, want one per source", len(got))
	}
	for i, want := range []struct {
		id    string
		every time.Duration
		in    workflows.ImportWorkflowInput
	}{
		{"import/osv", 6 * time.Hour, workflows.ImportWorkflowInput{Source: "osv", Pull: true}},
		{"import/ci-grype", time.Hour, workflows.ImportWorkflowInput{Source: "ci-grype", Push: true}},
	} {
		s := got[i]
		in, ok := s.Args[0].(*workflows.ImportWorkflowInput)
		if s.ID != want.id || s.Every != want.every || s.Workflow != workflows.ImportWorkflowName ||
			s.TaskQueue != workflows.ScanTaskQueue || !ok || *in != want.in {
			t.Errorf("schedule %d = %+v args %+v", i, s, s.Args)
		}
	}
}

// Only Apps with a webhook block get a delivery-audit Schedule.
func TestDeliveryAuditSchedules(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{
		Ingest: config.Ingest{AuditEvery: 15 * time.Minute},
		Apps: []*config.App{
			{Name: "boop-bot", Webhook: &config.Webhook{Bot: "boop-bot[bot]"}},
			{Name: "quiet"},
		},
	}
	got := worker.DeliveryAuditSchedules(cfg, "boopd")
	if len(got) != 1 {
		t.Fatalf("schedules = %d, want one for the webhook app", len(got))
	}
	s := got[0]
	if s.ID != "delivery-audit/boop-bot" || s.Every != 15*time.Minute || s.Workflow != workflows.DeliveryAuditWorkflowName || s.TaskQueue != "boopd" {
		t.Errorf("schedule = %+v", s)
	}
	if in, ok := s.Args[0].(*workflows.DeliveryAuditInput); !ok || *in != (workflows.DeliveryAuditInput{App: "boop-bot", Every: 15 * time.Minute}) {
		t.Errorf("args = %+v, want the app's DeliveryAuditInput with the interval", s.Args)
	}
	if none := worker.DeliveryAuditSchedules(&config.Config{Apps: []*config.App{{Name: "quiet"}}}, "boopd"); len(none) != 0 {
		t.Errorf("schedules without a webhook app = %v", none)
	}
}

func TestStoreMaintenanceSchedules(t *testing.T) {
	t.Parallel()
	cfg := &config.Config{}
	if got := worker.StoreMaintenanceSchedules(cfg, "boopd"); len(got) != 0 {
		t.Errorf("schedules without the store = %v, want none", got)
	}
	cfg.Store.Enabled = true
	got := worker.StoreMaintenanceSchedules(cfg, "boopd")
	if len(got) != 1 {
		t.Fatalf("schedules = %d, want one", len(got))
	}
	if s := got[0]; s.ID != "store-maintenance" || s.Every != 24*time.Hour ||
		s.Workflow != workflows.StoreMaintenanceWorkflowName || s.TaskQueue != "boopd" ||
		len(s.Args) != 1 || *s.Args[0].(*workflows.StoreMaintenanceInput) != (workflows.StoreMaintenanceInput{}) {
		t.Errorf("schedule = %+v", s)
	}

	// With the object store, the findings rules run on boopd-scan's queue.
	cfg.Store.Artifacts = &config.Artifacts{Bucket: "b"}
	got = worker.StoreMaintenanceSchedules(cfg, "boopd")
	if in := got[0].Args[0].(*workflows.StoreMaintenanceInput); in.FindingsQueue != workflows.ScanTaskQueue {
		t.Errorf("input with artifacts = %+v, want the findings queue", in)
	}
}
