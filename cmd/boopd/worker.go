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

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"k8s.io/client-go/kubernetes"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/worker"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Default listen addresses, matching the chart's config.port and
// config.metricsPort.
const (
	defaultListenAddr  = ":8080"
	defaultMetricsAddr = ":9090"
	defaultConfigPath  = "/etc/boopd/config.hcl"
	// workerRole is the database role the worker's DSN logs in as, the
	// store metrics' role label.
	workerRole = "boopd_worker"
)

// runWorker is `boopd worker --config <file>`: the worker role until
// SIGTERM or SIGINT, then a graceful stop.
func runWorker(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", defaultConfigPath, "config file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := runWorkerRole(ctx, *path, stdout, stderr); err != nil {
		return write(stderr, exitInvalid, "boopd worker: %v\n", err)
	}
	return exitOK
}

func runWorkerRole(ctx context.Context, path string, stdout, stderr io.Writer) error {
	log, err := observability.NewLogger(stdout, os.Getenv("LOG_LEVEL"))
	if err != nil {
		return err
	}
	cfg, diags := config.Load(path)
	if _, err := diags.WriteTo(stderr); err != nil {
		return err
	}
	if diags.HasErrors() {
		return fmt.Errorf("%s: invalid config", path)
	}
	// The worker runs Renovate with Apps of role renovate only, and never
	// reads a scan App's key (DESIGN-0007 § Components). The effects,
	// policy and assessment capabilities need the scan Apps, so they are
	// read first.
	caps := cfg.Capabilities()
	effects := caps.Effects
	cfg = cfg.ForRole(config.RoleRenovate)
	if err := cfg.ReadSecrets(); err != nil {
		return err
	}

	mp, metricsHandler, err := observability.NewMeterProvider(temporal.MetricViews()...)
	if err != nil {
		return err
	}
	defer func() {
		if err := mp.Shutdown(context.WithoutCancel(ctx)); err != nil {
			log.Warn("meter provider shutdown", "error", err)
		}
	}()
	metrics, err := observability.NewMetrics(mp)
	if err != nil {
		return err
	}

	tcfg, err := temporal.ConfigFromEnv()
	if err != nil {
		return err
	}
	c, err := temporal.Dial(ctx, &tcfg, temporal.DialOptions{Logger: log, MeterProvider: mp})
	if err != nil {
		return err
	}
	defer c.Close()
	if err := temporal.CheckServerVersion(ctx, c, temporal.MinServerVersion); err != nil {
		return err
	}
	wc, err := temporal.WorkerConfigFromEnv(&tcfg)
	if err != nil {
		return err
	}
	wc.StopTimeout = workflows.RunStartToClose

	rc, err := kube.RestConfig()
	if err != nil {
		return err
	}
	cs, err := kubernetes.NewForConfig(kube.Instrument(rc, metrics))
	if err != nil {
		return fmt.Errorf("kubernetes client: %w", err)
	}

	rec, closeStore, err := openWorkerStore(ctx, cfg, metrics)
	if err != nil {
		return err
	}
	defer closeStore()

	return worker.Run(ctx, &worker.Options{
		Config:         cfg,
		Temporal:       c,
		Namespace:      tcfg.Namespace,
		Worker:         wc,
		Clientset:      cs,
		Logger:         log.With("pod", os.Getenv("POD_NAME")),
		Metrics:        metrics,
		ListenAddr:     envOr("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:    envOr("METRICS_ADDR", defaultMetricsAddr),
		MetricsHandler: metricsHandler,
		Store:          rec,
		Effects:        effects,
		Assess:         caps.Assessment,
		Annotations:    annotations(cfg, effects, rec),
		Policy:         policyReader(caps.Policy, rec),
	})
}

// annotations is the store PlanRun generates package rules from, with
// the effects capability, security.annotate on and the store open
// (IMPL-0007 13.2); nil otherwise, and the run config is unchanged.
func annotations(cfg *config.Config, effects bool, rec activities.Recorder) activities.AnnotationReader {
	if !effects || !cfg.Security.Annotate.On() {
		return nil
	}
	r, ok := rec.(activities.AnnotationReader)
	if !ok {
		return nil
	}
	return r
}

// policyReader is the store's policy read when a policy prioritizes or
// gates (the policy capability); nil otherwise, and PlanRun then plans
// no policy.
func policyReader(on bool, rec activities.Recorder) activities.PolicyReader {
	if !on {
		return nil
	}
	r, ok := rec.(activities.PolicyReader)
	if !ok {
		return nil
	}
	return r
}

// openWorkerStore connects the worker's pool when store.enabled, as
// boopd_worker, after checking the schema. The returned func closes it;
// with the store disabled both are no-ops.
func openWorkerStore(ctx context.Context, cfg *config.Config, metrics *observability.Metrics) (activities.Recorder, func(), error) {
	if !cfg.Store.Enabled {
		return nil, func() {}, nil
	}
	dsn, err := cfg.ReadStoreDSN(cfg.Store.DSNSecretRef, "store.dsn_secret_ref")
	if err != nil {
		return nil, nil, err
	}
	pool, err := store.Open(ctx, dsn.Reveal())
	if err != nil {
		return nil, nil, err
	}
	return store.New(pool, workerRole, metrics), pool.Close, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
