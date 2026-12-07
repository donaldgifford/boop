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

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	importapi "github.com/donaldgifford/boop/internal/imports/api"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/temporal"
)

// importRole is the database role the push API's DSN logs in as.
const importRole = "boopd_import"

// runImportAPI is `boopd-scan import-api --config <file>`: the push API
// (DESIGN-0008 § Commands and chart) until SIGTERM or SIGINT, then a
// graceful stop.
func runImportAPI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import-api", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", defaultConfigPath, "config file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := runImportAPIRole(ctx, *path, stdout, stderr, nil); err != nil {
		return write(stderr, exitInvalid, "boopd-scan import-api: %v\n", err)
	}
	return exitOK
}

// runImportAPIRole loads the file, which needs a push source with a
// writer, connects to Postgres as boopd_import and to the object store,
// makes a lazy Temporal client, starts each writer issuer's discovery
// and serves. It reads no App key. listening, when set, receives the
// bound listen address.
func runImportAPIRole(ctx context.Context, path string, stdout, stderr io.Writer, listening func(string)) error {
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
	if len(importapi.PushSources(cfg)) == 0 {
		return importapi.ErrNoWriter
	}
	log = log.With("pod", os.Getenv("POD_NAME"))

	mp, metricsHandler, err := observability.NewMeterProvider()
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

	st, objects, closeStore, err := openImportStore(ctx, cfg, path, metrics)
	if err != nil {
		return err
	}
	defer closeStore()

	tcfg, err := temporal.ConfigFromEnv()
	if err != nil {
		return err
	}
	c, err := temporal.Dial(ctx, &tcfg, temporal.DialOptions{Logger: log, MeterProvider: mp, Lazy: true})
	if err != nil {
		return err
	}
	defer c.Close()

	return importapi.Run(ctx, &importapi.RunOptions{
		Handler: importapi.Options{
			Config: cfg, Store: st, Objects: objects, Temporal: c, Logger: log,
		},
		Authenticators: importapi.NewAuthenticators(cfg, log, metrics),
		Ready:          []observability.Check{{Name: "store", Check: st.SchemaReady}},
		ListenAddr:     envOr("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:    envOr("METRICS_ADDR", defaultMetricsAddr),
		MetricsHandler: metricsHandler,
		Listening:      listening,
	})
}

// openImportStore opens the object store and the Postgres pool as
// boopd_import, checking the schema version. closeStore closes the pool.
func openImportStore(ctx context.Context, cfg *config.Config, path string, metrics *observability.Metrics) (
	st *store.Store, objects *artifacts.Client, closeStore func(), err error,
) {
	dsn, err := cfg.ReadStoreDSN(cfg.Store.ImportDSNSecretRef, "store.import_dsn_secret_ref")
	if err != nil {
		return nil, nil, nil, err
	}
	ac, err := cfg.ArtifactsConfig()
	if err != nil {
		return nil, nil, nil, err
	}
	if ac == nil {
		return nil, nil, nil, fmt.Errorf("%s: the push API stores documents in store.artifacts, which is not set", path)
	}
	objects, err = artifacts.New(ctx, ac)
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
	return store.New(pool, importRole, metrics), objects, pool.Close, nil
}
