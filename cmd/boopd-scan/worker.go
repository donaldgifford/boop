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
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"k8s.io/client-go/kubernetes"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/assess/assessrun"
	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/imports/importrun"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/observability"
	_ "github.com/donaldgifford/boop/internal/scan/grype"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	_ "github.com/donaldgifford/boop/internal/scan/syft"
	_ "github.com/donaldgifford/boop/internal/scan/trivy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/worker"
	"github.com/donaldgifford/boop/internal/workflows"
)

// envScanImage is boopd-scan's own image, which the scan Job's fetch
// and upload containers run; the chart sets it from the image values.
const envScanImage = "BOOPD_SCAN_IMAGE"

// Defaults matching the chart's scan worker.
const (
	defaultListenAddr  = ":8080"
	defaultMetricsAddr = ":9090"
	defaultConfigPath  = "/etc/boopd/boopd.hcl"
	// scanRole is the database role boopd-scan's DSN logs in as.
	scanRole = "boopd_scan"
)

// runWorker is `boopd-scan worker --config <file>`: the scan worker
// until SIGTERM or SIGINT, then a graceful stop.
func runWorker(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", defaultConfigPath, "config file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := runScanWorker(ctx, *path, stdout, stderr); err != nil {
		return write(stderr, exitInvalid, "boopd-scan worker: %v\n", err)
	}
	return exitOK
}

// loadScanConfig loads the file and keeps the scan Apps only, reading
// their keys and never a Renovate App's (DESIGN-0007 § Components).
func loadScanConfig(path string, stderr io.Writer) (*config.Config, error) {
	cfg, diags := config.Load(path)
	if _, err := diags.WriteTo(stderr); err != nil {
		return nil, err
	}
	if diags.HasErrors() {
		return nil, fmt.Errorf("%s: invalid config", path)
	}
	cfg = cfg.ForRole(config.RoleScan)
	if err := cfg.ReadSecrets(); err != nil {
		return nil, err
	}
	if cfg.Capabilities().Images {
		// ResolveImages asks registries with these, and an image Job's
		// fetch is given its registry's one (DESIGN-0012).
		if err := cfg.ReadImageSecrets(); err != nil {
			return nil, err
		}
	}
	if cfg.Capabilities().Assessment && cfg.Assessment.Classifying() {
		// The classifiers' keys; only ClassifyUpdate sends them
		// (IMPL-0007 17.11).
		if err := cfg.ReadClassifierSecrets(); err != nil {
			return nil, err
		}
		// The Langfuse key; only the classifier's recorder sends it
		// (DESIGN-0014 § Pipeline 2).
		if err := cfg.ReadLangfuseSecret(); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

func runScanWorker(ctx context.Context, path string, stdout, stderr io.Writer) error {
	log, err := observability.NewLogger(stdout, os.Getenv("LOG_LEVEL"))
	if err != nil {
		return err
	}
	cfg, err := loadScanConfig(path, stderr)
	if err != nil {
		return err
	}

	mp, metricsHandler, stopTelemetry, err := startTelemetry(ctx, cfg, "boopd-scan", log, temporal.MetricViews()...)
	if err != nil {
		return err
	}
	defer stopTelemetry()
	metrics, err := observability.NewMetrics(mp)
	if err != nil {
		return err
	}
	// Deferred after the telemetry's stop, so it runs first: once the
	// worker has stopped, before the meter provider goes.
	lf, stopLangfuse, err := startLangfuse(ctx, cfg, mp, log)
	if err != nil {
		return err
	}
	defer stopLangfuse()

	tcfg, err := temporal.ConfigFromEnv()
	if err != nil {
		return err
	}
	dopts, err := withTracing(cfg, temporal.DialOptions{Logger: log, MeterProvider: mp})
	if err != nil {
		return err
	}
	c, err := temporal.Dial(ctx, &tcfg, dopts)
	if err != nil {
		return err
	}
	defer c.Close()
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

	st, objects, closeStore, err := openScanStore(ctx, cfg, metrics)
	if err != nil {
		return err
	}
	defer closeStore()
	var rec activities.Recorder
	if st != nil {
		rec = st
	}
	extra, err := scanExtras(cfg, st, objects, cs, c, lf, log, metrics)
	if err != nil {
		return err
	}

	return worker.RunScan(ctx, &worker.ScanOptions{
		Config:         cfg,
		Temporal:       c,
		Namespace:      tcfg.Namespace,
		Worker:         wc,
		Clientset:      cs,
		Logger:         log.With("pod", os.Getenv("POD_NAME")),
		Metrics:        metrics,
		Store:          rec,
		Extra:          extra,
		ListenAddr:     envOr("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:    envOr("METRICS_ADDR", defaultMetricsAddr),
		MetricsHandler: metricsHandler,
	})
}

// scanExtras are the activities the worker package cannot import: the
// scan activities with a scan App, the import activities with a source;
// none without the store. With the effects capability the scan
// activities run the effect pass, and both ask EffectWorkflow for one
// after a findings set (IMPL-0007 12.4, 12.5). With the assessment
// capability, AssessWorkflow's activities (IMPL-0007 16.6), with
// ClassifyUpdate when the file names classifiers (17.6), recording each
// call through lf while Langfuse is on (DESIGN-0014 § Pipeline 2), and
// PushScores while its scores are on too.
func scanExtras(cfg *config.Config, st *store.Store, objects *artifacts.Client, cs kubernetes.Interface, c temporalClient,
	lf *langfuse.Recorder, log *slog.Logger, metrics *observability.Metrics,
) ([]worker.Registrar, error) {
	if st == nil {
		return nil, nil
	}
	var (
		notify  activities.EffectNotifier
		effects scanrun.EffectStore
		repos   activities.RepoSignaler
	)
	if cfg.Capabilities().Effects {
		// A new kev or critical fix asks for the repository's next run
		// sooner, whether or not the annotation is on: that run carries
		// its annotation and its policy plan, and Renovate's own alerts
		// act on it (DESIGN-0010 § Getting a run when it matters;
		// IMPL-0007 13.5 and the note of 2026-12-08).
		notify, effects, repos = &activities.Effects{Temporal: c}, st, &activities.Repos{Temporal: c}
	}
	var extra []worker.Registrar
	if len(cfg.Sources) > 0 {
		extra = append(extra, importrun.New(&importrun.Deps{Config: cfg, Store: st, Objects: objects, Effects: notify, Logger: log}))
	}
	if len(cfg.Apps) > 0 {
		d := &scanrun.Deps{
			Config: cfg, GitHub: activities.NewGitHub(),
			Runner: kube.NewRunner(cs, cfg.Scans.Namespace),
			Image:  os.Getenv(envScanImage), Store: st, Objects: objects, Matches: st,
			Effects: effects, Notify: notify, Repos: repos, Logger: log, Metrics: metrics,
		}
		if cfg.Capabilities().Images {
			d.Images, d.ImageStore = scanrun.NewImageResolver(&cfg.Security.Images), st
		}
		extra = append(extra, scanrun.New(d))
	}
	if cfg.Capabilities().Assessment {
		// AssessWorkflow reads the store only (IMPL-0007 16.6), and
		// with classifiers asks them about release notes (17.6).
		d := &assessrun.Deps{Store: st, Logger: log}
		// Traced, and refusing redirects as classify's own client does.
		hc := &http.Client{Transport: observability.HTTPTransport(nil), CheckRedirect: classify.NoRedirect}
		set, err := classify.FromConfig(&cfg.Assessment, hc)
		if err != nil {
			return nil, err
		}
		if set != nil {
			d.Classify = &assessrun.Classifying{Set: set, Store: st, Recorder: lf}
		}
		if l := &cfg.Assessment.Langfuse; lf != nil && l.Scores {
			// Outcomes as scores on the recorded traces (DESIGN-0014 §
			// Outcomes as scores): the public API takes both keys.
			d.Scores = &assessrun.Scoring{
				Store: st, Client: langfuse.NewClient(l.URL, l.PublicKey, l.SecretKey.Reveal(), nil), Environment: l.Environment,
				Metrics: metrics,
			}
		}
		extra = append(extra, assessrun.New(d))
	}
	return extra, nil
}

// temporalClient is what the scan activities send to other workflows
// with; client.Client is one.
type temporalClient interface {
	activities.Starter
	activities.Signaler
}

// openScanStore connects as boopd_scan, with the object store, when the
// file has a scan App or a source; with neither the scan worker idles
// and needs neither. The returned func closes the pool.
func openScanStore(ctx context.Context, cfg *config.Config, metrics *observability.Metrics) (*store.Store, *artifacts.Client, func(), error) {
	if len(cfg.Apps) == 0 && len(cfg.Sources) == 0 {
		return nil, nil, func() {}, nil
	}
	dsn, err := cfg.ReadStoreDSN(cfg.Store.ScanDSNSecretRef, "store.scan_dsn_secret_ref")
	if err != nil {
		return nil, nil, nil, err
	}
	ac, err := cfg.ArtifactsConfig()
	if err != nil {
		return nil, nil, nil, err
	}
	objects, err := artifacts.New(ctx, ac)
	if err != nil {
		return nil, nil, nil, err
	}
	pool, err := store.Open(ctx, dsn.Reveal())
	if err != nil {
		return nil, nil, nil, err
	}
	if err := store.RequireVersion(ctx, pool, store.SchemaVersion); err != nil {
		pool.Close()
		return nil, nil, nil, err
	}
	return store.New(pool, scanRole, metrics).WithObjects(objects), objects, pool.Close, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
