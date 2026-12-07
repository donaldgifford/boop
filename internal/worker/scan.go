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

package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"

	"go.temporal.io/sdk/client"
	"k8s.io/client-go/kubernetes"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Registrar registers activities on the scan worker.
type Registrar interface {
	Register(r activities.Registry)
}

// ScanOptions are everything boopd-scan's worker runs with
// (DESIGN-0007 § Components). cmd/boopd-scan builds them; the e2e suite
// builds them against k3d, the dev server and a fake GitHub.
type ScanOptions struct {
	// Config holds the scan Apps only (Config.ForRole), with ReadSecrets
	// done.
	Config *config.Config
	// Temporal is connected to the namespace.
	Temporal  client.Client
	Namespace string
	// Worker's task queue and deployment are always
	// workflows.ScanTaskQueue, whatever it says, so the scan worker never
	// polls boopd's queue nor promotes a build in boopd's deployment.
	Worker temporal.WorkerConfig
	// Clientset reaches the cluster scan Jobs run in.
	Clientset kubernetes.Interface
	Logger    *slog.Logger
	Metrics   *observability.Metrics
	// GitHub overrides the real clients (tests).
	GitHub activities.GitHub
	// Store is the boopd_scan store with the object store, for the
	// findings retention; nil without the store.
	Store activities.Recorder
	// Extra registers activities this package cannot import: the scan
	// Job's RunScan and RecordScan live under internal/scan, which boopd
	// never links (cmd/boopd's imports test), so cmd/boopd-scan hands
	// them in.
	Extra []Registrar

	ListenAddr     string
	MetricsAddr    string
	MetricsHandler http.Handler
}

// RunScan is boopd-scan's worker role (IMPL-0007 5.3): a second
// registration set, on its own task queue and worker deployment, for
// the scan Apps and the import sources. With neither it registers
// nothing, starts no Temporal worker and stays ready, so the chart can
// run it before the App exists. When ctx ends it stops polling and waits up to the stop
// timeout.
func RunScan(ctx context.Context, opts *ScanOptions) error {
	o := *opts
	o.Worker.TaskQueue, o.Worker.Deployment = workflows.ScanTaskQueue, workflows.ScanTaskQueue
	log := o.Logger
	if log == nil {
		log = slog.Default()
	}

	var started atomic.Bool
	health := scanReadiness(&o, &started)
	srvCtx, stopServers := context.WithCancel(context.WithoutCancel(ctx))
	var wg sync.WaitGroup
	serveHealthAndMetrics(srvCtx, &wg, log, o.ListenAddr, health.Handler(), o.MetricsAddr, o.MetricsHandler)
	defer wg.Wait()
	defer stopServers()

	if len(o.Config.Apps) == 0 && len(o.Config.Sources) == 0 {
		started.Store(true)
		log.Info("scan worker idle: no app of role scan and no source", "task_queue", o.Worker.TaskQueue)
		<-ctx.Done()
		started.Store(false)
		return nil
	}

	if err := temporal.EnsureSearchAttributes(ctx, o.Temporal, o.Namespace, workflows.SearchAttributes); err != nil {
		return err
	}
	tq := o.Worker.TaskQueue
	var metrics activities.Metrics = activities.NopMetrics{}
	if o.Metrics != nil {
		metrics = o.Metrics
	}
	acts := activities.New(&activities.Deps{
		Config: o.Config, GitHub: o.GitHub, Temporal: o.Temporal, TaskQueue: tq,
		Metrics: metrics, Logger: log, Store: o.Store,
	})
	budget := activities.NewBudget(o.Temporal, tq, budgetConfig(o.Config))
	capacity := activities.NewCapacity(o.Temporal, tq, scanCapacityConfig(o.Config))

	w := temporal.NewWorker(o.Temporal, &o.Worker)
	workflows.RegisterScan(w)
	acts.RegisterScan(w)
	budget.Register(w)
	capacity.Register(w)
	for _, r := range o.Extra {
		r.Register(w)
	}

	if err := w.Start(); err != nil {
		return fmt.Errorf("start scan worker: %w", err)
	}
	if err := temporal.PromoteBuild(ctx, o.Temporal, o.Worker.DeploymentName(), o.Worker.BuildID, log); err != nil {
		w.Stop()
		return fmt.Errorf("promote build %s: %w", o.Worker.BuildID, err)
	}
	if err := scanBoot(ctx, &o, capacity); err != nil {
		w.Stop()
		return err
	}
	started.Store(true)
	log.Info("scan worker started", "task_queue", tq, "build_id", o.Worker.BuildID, "apps", len(o.Config.Apps),
		"sources", len(o.Config.Sources))

	<-ctx.Done()
	log.Info("stopping the scan worker: no new tasks", "stop_timeout", o.Worker.StopTimeout)
	started.Store(false)
	w.Stop()
	log.Info("scan worker stopped")
	return nil
}

// scanBoot ensures the scan Apps' discovery Schedules, the match
// runners' and the sources' Schedules, and hands scans.max_concurrent to
// capacity/scans.
func scanBoot(ctx context.Context, o *ScanOptions, capacity *activities.Capacity) error {
	scheds := append(DiscoverySchedules(o.Config, o.Worker.TaskQueue), MatchSchedules(o.Config, o.Worker.TaskQueue)...)
	scheds = append(scheds, ImportSchedules(o.Config, o.Worker.TaskQueue)...)
	for _, sched := range scheds {
		if err := temporal.EnsureSchedule(ctx, o.Temporal, sched); err != nil {
			return err
		}
	}
	return capacity.SetCap(ctx)
}

// scanCapacityConfig is capacity/scans' cap: scans.max_concurrent, or
// none without a scans block.
func scanCapacityConfig(cfg *config.Config) activities.CapacityConfig {
	c := activities.CapacityConfig{Kind: workflows.LeaseScans, LeaseTTL: workflows.DefaultLeaseTTL}
	if cfg.Scans != nil {
		c.MaxConcurrentRuns = cfg.Scans.MaxConcurrent
	}
	return c
}

// scanReadiness is the scan worker's ready: connected to Temporal and
// started; with scan Apps, also the deployment's current build and able
// to create Jobs in scans.namespace.
func scanReadiness(o *ScanOptions, started *atomic.Bool) *observability.Health {
	health := observability.NewHealth()
	health.Add(observability.Check{Name: "temporal", Check: func(ctx context.Context) error { return temporal.Ping(ctx, o.Temporal) }})
	health.Add(observability.Check{Name: "worker", Check: func(context.Context) error {
		if !started.Load() {
			return errors.New("not started")
		}
		return nil
	}})
	if len(o.Config.Apps) == 0 || o.Config.Scans == nil {
		return health
	}
	health.Add(observability.Check{Name: "current-version", Check: func(ctx context.Context) error {
		return temporal.RequireCurrentVersion(ctx, o.Temporal, o.Worker.DeploymentName(), o.Worker.BuildID)
	}})
	health.Add(observability.Check{Name: "kubernetes", Check: func(ctx context.Context) error {
		return canCreateJobs(ctx, o.Clientset, o.Config.Scans.Namespace)
	}})
	return health
}

// serveHealthAndMetrics serves the health handler on listenAddr and
// metrics at /metrics on metricsAddr until ctx ends; an empty address
// or nil handler skips its server.
func serveHealthAndMetrics(ctx context.Context, wg *sync.WaitGroup, log *slog.Logger,
	listenAddr string, health http.Handler, metricsAddr string, metrics http.Handler,
) {
	serve := func(name, addr string, h http.Handler) {
		if addr == "" || h == nil {
			return
		}
		wg.Go(func() {
			if err := observability.Serve(ctx, addr, h); err != nil {
				log.Error("server failed", "server", name, "addr", addr, "error", err)
			}
		})
	}
	serve("health", listenAddr, health)
	if metrics != nil {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", metrics)
		serve("metrics", metricsAddr, mux)
	}
}
