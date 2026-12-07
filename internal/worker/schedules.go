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

// Package worker assembles boopd's worker role (DESIGN-0001 § API /
// Interface Changes): the discovery schedules, the clients, the
// activities and workflows on one Temporal worker, and the health and
// metrics endpoints. cmd/boopd calls it, and so does the e2e suite.
// RunScan is boopd-scan's worker (IMPL-0007 Phase 5): the scan Apps'
// discovery Schedules, budgets and capacity/scans on the boopd-scan
// queue and worker deployment.
package worker

import (
	"context"
	"fmt"
	"time"

	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/workflows"
)

// DiscoverySchedules is one Schedule per configured App: discovery/<app>
// every discovery.every, starting DiscoveryWorkflow for that app, with
// overlap skip (EnsureSchedule's policy). An App of role scan gets a
// scan pass (DiscoveryInput.Scan), which records nothing; boopd-scan
// ensures those on its own queue (IMPL-0007 5.5).
func DiscoverySchedules(cfg *config.Config, taskQueue string) []*temporal.Schedule {
	out := make([]*temporal.Schedule, 0, len(cfg.Apps))
	for _, app := range cfg.Apps {
		scan := app.Role == config.RoleScan
		out = append(out, &temporal.Schedule{
			ID:       workflows.DiscoveryScheduleID(app.Name),
			Every:    app.Discovery.Every,
			Workflow: workflows.DiscoveryWorkflowName,
			Args: []any{&workflows.DiscoveryInput{
				App: app.Name, Record: cfg.Store.Enabled && !scan, Scan: scan,
			}},
			TaskQueue: taskQueue,
			Priority:  workflows.TaskPriority(workflows.PriorityNormal, 0),
		})
	}
	return out
}

// MatchSchedules is one Schedule per match runner with a database:
// match/<runner> every db.check_every, starting MatchWorkflow on
// boopd-scan's queue, overlap skip (DESIGN-0007 § Matching).
func MatchSchedules(cfg *config.Config, taskQueue string) []*temporal.Schedule {
	var out []*temporal.Schedule
	for _, r := range cfg.Runners {
		if r.Phase != config.PhaseMatch || r.DB == nil {
			continue
		}
		out = append(out, &temporal.Schedule{
			ID:        workflows.MatchRunnerScheduleID(r.Name),
			Every:     r.DB.CheckEvery,
			Workflow:  workflows.MatchWorkflowName,
			Args:      []any{&workflows.MatchWorkflowInput{Runner: r.Name}},
			TaskQueue: taskQueue,
			Priority:  workflows.TaskPriority(workflows.PriorityLow, 0),
		})
	}
	return out
}

// ImportSchedules is one Schedule per source: import/<source> every
// source's every, starting ImportWorkflow on boopd-scan's queue, overlap
// skip (DESIGN-0008 § The three ways in). A pull source pulls, then is
// checked for stale findings; a push source has the documents a lost
// signal left received applied, then is checked.
func ImportSchedules(cfg *config.Config, taskQueue string) []*temporal.Schedule {
	out := make([]*temporal.Schedule, 0, len(cfg.Sources))
	for _, s := range cfg.Sources {
		out = append(out, &temporal.Schedule{
			ID:       workflows.ImportScheduleID(s.Name),
			Every:    s.Every,
			Workflow: workflows.ImportWorkflowName,
			Args: []any{&workflows.ImportWorkflowInput{
				Source: s.Name, Pull: s.Mode == config.SourcePull, Push: s.Mode == config.SourcePush,
			}},
			TaskQueue: taskQueue,
			Priority:  workflows.TaskPriority(workflows.PriorityLow, 0),
		})
	}
	return out
}

// DeliveryAuditSchedules is one Schedule per App with a webhook block:
// delivery-audit/<app> every ingest.audit_every, starting
// DeliveryAuditWorkflow, overlap skip. The workflow waits audit_every
// itself and continues as new with its cursor, so the Schedule only
// restarts it if the chain ends (DESIGN-0003 § Delivery audit).
func DeliveryAuditSchedules(cfg *config.Config, taskQueue string) []*temporal.Schedule {
	apps := cfg.WebhookApps()
	out := make([]*temporal.Schedule, 0, len(apps))
	for _, app := range apps {
		out = append(out, &temporal.Schedule{
			ID:        workflows.DeliveryAuditScheduleID(app.Name),
			Every:     cfg.Ingest.AuditEvery,
			Workflow:  workflows.DeliveryAuditWorkflowName,
			Args:      []any{&workflows.DeliveryAuditInput{App: app.Name, Every: cfg.Ingest.AuditEvery}},
			TaskQueue: taskQueue,
			Priority:  workflows.TaskPriority(workflows.PriorityNormal, 0),
		})
	}
	return out
}

// StoreMaintenanceInterval is how often the store-maintenance Schedule
// runs: daily (DESIGN-0004 § Retention).
const StoreMaintenanceInterval = 24 * time.Hour

// StoreMaintenanceSchedules is the store-maintenance Schedule when
// store.enabled, daily, starting StoreMaintenanceWorkflow with overlap
// skip; none otherwise. With store.artifacts, which only boopd-scan
// uses, the pass also runs the findings rules on its queue.
func StoreMaintenanceSchedules(cfg *config.Config, taskQueue string) []*temporal.Schedule {
	if !cfg.Store.Enabled {
		return nil
	}
	in := &workflows.StoreMaintenanceInput{}
	if cfg.Store.Artifacts != nil {
		in.FindingsQueue = workflows.ScanTaskQueue
	}
	return []*temporal.Schedule{{
		ID:        workflows.StoreMaintenanceScheduleID,
		Every:     StoreMaintenanceInterval,
		Workflow:  workflows.StoreMaintenanceWorkflowName,
		Args:      []any{in},
		TaskQueue: taskQueue,
		Priority:  workflows.TaskPriority(workflows.PriorityLow, 0),
	}}
}

// EnsureSchedules creates or updates every discovery, delivery-audit and
// store-maintenance schedule. Every worker calls it at start; it is
// idempotent.
func EnsureSchedules(ctx context.Context, c client.Client, cfg *config.Config, taskQueue string) error {
	for _, s := range DiscoverySchedules(cfg, taskQueue) {
		if err := temporal.EnsureSchedule(ctx, c, s); err != nil {
			return fmt.Errorf("discovery schedule: %w", err)
		}
	}
	for _, s := range DeliveryAuditSchedules(cfg, taskQueue) {
		if err := temporal.EnsureSchedule(ctx, c, s); err != nil {
			return fmt.Errorf("delivery audit schedule: %w", err)
		}
	}
	for _, s := range StoreMaintenanceSchedules(cfg, taskQueue) {
		if err := temporal.EnsureSchedule(ctx, c, s); err != nil {
			return fmt.Errorf("store maintenance schedule: %w", err)
		}
	}
	return nil
}
