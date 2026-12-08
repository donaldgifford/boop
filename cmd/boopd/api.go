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
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/temporal"
)

// apiRole is the Postgres role the API reads as.
const apiRole = "boopd_ro"

// errNoAPIAuth stops `boopd api` on a file without api.auth: the API
// never serves unauthenticated.
var errNoAPIAuth = errors.New("api.auth not configured")

// runAPI is `boopd api --config <file>`: the API role until SIGTERM or
// SIGINT, then a graceful stop (DESIGN-0004 § The API).
func runAPI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("api", flag.ContinueOnError)
	fs.SetOutput(stderr)
	path := fs.String("config", defaultConfigPath, "config file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 {
		return exitUsage
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err := runAPIRole(ctx, *path, stdout, stderr, nil); err != nil {
		return write(stderr, exitInvalid, "boopd api: %v\n", err)
	}
	return exitOK
}

// runAPIRole loads the config and the authz file, opens the read-only
// pool as boopd_ro, makes a lazy Temporal client, starts OIDC discovery
// in the background and serves. listening, when set, receives the bound
// listen address.
func runAPIRole(ctx context.Context, path string, stdout, stderr io.Writer, listening func(string)) error {
	log, err := observability.NewLogger(stdout, os.Getenv("LOG_LEVEL"))
	if err != nil {
		return err
	}
	cfg, err := loadAPIConfig(path, stderr)
	if err != nil {
		return err
	}
	authz, err := api.LoadAuthzConfig(cfg.API.AuthzFile)
	if err != nil {
		return err
	}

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
	log = log.With("pod", os.Getenv("POD_NAME"))

	dsn, err := cfg.ReadStoreDSN(cfg.Store.RODSNSecretRef, "store.ro_dsn_secret_ref")
	if err != nil {
		return err
	}
	pool, err := store.OpenReadOnly(ctx, dsn.Reveal())
	if err != nil {
		return err
	}
	defer pool.Close()
	st := store.New(pool, apiRole, metrics)

	caps, objects, err := apiSecurity(ctx, cfg)
	if err != nil {
		return err
	}

	tcfg, err := temporal.ConfigFromEnv()
	if err != nil {
		return err
	}
	c, err := temporal.Dial(ctx, &tcfg, temporal.DialOptions{Logger: log, MeterProvider: mp, Lazy: true})
	if err != nil {
		return err
	}
	defer c.Close()

	a := cfg.API.Auth
	authn := api.NewAuthenticator(&api.AuthnConfig{
		Issuer: a.Issuer, Audience: a.Audience, NameClaim: a.NameClaim, GroupsClaim: a.GroupsClaim,
	}, log, metrics)
	var wg sync.WaitGroup
	discoverCtx, stopDiscovery := context.WithCancel(ctx)
	defer func() {
		stopDiscovery()
		wg.Wait()
	}()
	wg.Go(func() { authn.Start(discoverCtx) })

	status := api.NewStatusPage(&api.StatusOptions{
		Reader: st, Temporal: c, TaskQueue: tcfg.TaskQueue, Version: version, Logger: log,
	})
	return api.Run(ctx, &api.RunOptions{
		Handler: api.Options{
			Reader:             st,
			Authn:              authn,
			Authz:              authz,
			Temporal:           c,
			Status:             status,
			StatusRequiresAuth: !cfg.API.StatusPublic,
			Objects:            objects,
			Capabilities:       caps,
			Scanners:           apiScanners(cfg),
			Sources:            apiSources(cfg),
			Policies:           apiPolicies(cfg),
			Classifiers:        apiClassifiers(cfg),
			Logger:             log,
			Metrics:            metrics,
		},
		Ready: []observability.Check{
			{Name: "store", Check: st.SchemaReady},
			{Name: "oidc", Check: func(context.Context) error {
				if !authn.Ready() {
					return errors.New("issuer not discovered")
				}
				return nil
			}},
		},
		ListenAddr:     envOr("LISTEN_ADDR", defaultListenAddr),
		MetricsAddr:    envOr("METRICS_ADDR", defaultMetricsAddr),
		MetricsHandler: metricsHandler,
		Listening:      listening,
	})
}

// loadAPIConfig loads the file, writing its diagnostics to stderr. The
// API role needs api.auth.
func loadAPIConfig(path string, stderr io.Writer) (*config.Config, error) {
	cfg, diags := config.Load(path)
	if _, err := diags.WriteTo(stderr); err != nil {
		return nil, err
	}
	if diags.HasErrors() {
		return nil, fmt.Errorf("%s: invalid config", path)
	}
	if cfg.API.Auth == nil {
		return nil, errNoAPIAuth
	}
	return cfg, nil
}

// apiScanners are the runners GET /scanners lists: none with scans off.
func apiScanners(cfg *config.Config) []api.Scanner {
	if !cfg.Capabilities().Scans {
		return nil
	}
	out := make([]api.Scanner, 0, len(cfg.Runners))
	for _, r := range cfg.Runners {
		sc := api.Scanner{Name: r.Name, Image: r.Image, Phase: r.Phase}
		if r.DB != nil {
			sc.MaxAge = r.DB.MaxAge
		}
		out = append(out, sc)
	}
	return out
}

// apiSources are the sources GET /sources lists: none with imports off.
func apiSources(cfg *config.Config) []api.Source {
	if !cfg.Capabilities().Imports {
		return nil
	}
	out := make([]api.Source, 0, len(cfg.Sources))
	for _, s := range cfg.Sources {
		out = append(out, api.Source{Name: s.Name, Adapter: s.Adapter, Mode: s.Mode, Every: s.Every, StaleAfter: s.StaleAfter})
	}
	return out
}

// apiPolicies are the security policies /policies and
// /repositories/{id}/policy report, resolved as the worker resolves them.
func apiPolicies(cfg *config.Config) api.Policies {
	out := api.Policies{Default: cfg.DefaultPolicy}
	if len(cfg.Policies) == 0 {
		return out
	}
	for _, p := range cfg.Policies {
		out.Items = append(out.Items, gen.Policy{
			Name: p.Name, Mode: string(p.Mode), RenovateAlerts: p.RenovateAlerts,
			Slots: p.Settings.Slots, ReservedRoutine: p.Settings.ReservedRoutine, Overflow: p.Settings.Overflow,
			MinTier: p.Settings.MinTier.String(), EpssPromote: p.Settings.EPSSPromote,
			IntroducesDemote:      p.Settings.IntroducesDemote,
			MaxFindingsAgeSeconds: int64(p.MaxFindingsAge / time.Second), MaxDbAgeSeconds: int64(p.MaxDBAge / time.Second),
		})
	}
	out.Resolve = func(slug string) string {
		if p := cfg.PolicyFor(slug); p != nil {
			return p.Name
		}
		return ""
	}
	return out
}

// apiClassifiers are the classifiers' names by role, with assessment on;
// the API never holds a classifier's key or endpoint.
func apiClassifiers(cfg *config.Config) api.Classifiers {
	if !cfg.Capabilities().Assessment {
		return api.Classifiers{}
	}
	return api.Classifiers{Shown: cfg.Assessment.Shown(), Shadow: cfg.Assessment.Shadow}
}

// apiSecurity is what the API reports at /capabilities and, when
// findings are on, the object store SBOM downloads read; nil otherwise.
func apiSecurity(ctx context.Context, cfg *config.Config) (gen.Capabilities, store.Objects, error) {
	c := cfg.Capabilities()
	caps := gen.Capabilities{
		Findings: c.Findings, Scans: c.Scans, Imports: c.Imports, Effects: c.Effects,
		Images: c.Images, Policy: c.Policy, Assessment: c.Assessment, Classifier: c.Classifier,
	}
	if !c.Findings {
		return caps, nil, nil
	}
	ac, err := cfg.ArtifactsConfig()
	if err != nil {
		return caps, nil, err
	}
	objects, err := artifacts.New(ctx, ac)
	if err != nil {
		return caps, nil, err
	}
	return caps, objects, nil
}
