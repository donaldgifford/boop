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

package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/observability"
)

// DefaultDrainTimeout bounds the drain of pushes in flight on stop. The
// chart's grace period is above it.
const DefaultDrainTimeout = 30 * time.Second

// ErrNoWriter is a config with no push source that has a writer block:
// there is nothing to take pushes for.
var ErrNoWriter = errors.New("import-api: no push source has a writer block")

// PushSources are the push sources with a writer block.
func PushSources(cfg *config.Config) []*config.Source {
	var out []*config.Source
	for _, s := range cfg.Sources {
		if s.Mode == config.SourcePush && len(s.Writers) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// Authenticators are one boopapi.Authenticator per issuer and audience
// the push sources' writers name, each discovering its issuer.
type Authenticators struct {
	byKey map[[2]string]*boopapi.Authenticator
}

// NewAuthenticators builds the writers' Authenticators; call Start.
// metrics may be nil.
func NewAuthenticators(cfg *config.Config, logger *slog.Logger, metrics boopapi.Metrics) *Authenticators {
	a := &Authenticators{byKey: map[[2]string]*boopapi.Authenticator{}}
	for _, s := range PushSources(cfg) {
		for _, w := range s.Writers {
			k := [2]string{w.Issuer, w.Audience}
			if _, ok := a.byKey[k]; !ok {
				a.byKey[k] = boopapi.NewAuthenticator(&boopapi.AuthnConfig{Issuer: w.Issuer, Audience: w.Audience}, logger, metrics)
			}
		}
	}
	return a
}

// Get is the Authenticator of an issuer and audience a writer names.
func (a *Authenticators) Get(issuer, audience string) Authenticator {
	return a.byKey[[2]string{issuer, audience}]
}

// Start runs every issuer's discovery until it succeeds or ctx ends.
func (a *Authenticators) Start(ctx context.Context) {
	var wg sync.WaitGroup
	for _, au := range a.byKey {
		wg.Go(func() { au.Start(ctx) })
	}
	wg.Wait()
}

// Ready reports whether every issuer is discovered.
func (a *Authenticators) Ready(context.Context) error {
	for k, au := range a.byKey {
		if !au.Ready() {
			return fmt.Errorf("issuer %s not discovered", k[0])
		}
	}
	return nil
}

// RunOptions configure the import-api role.
type RunOptions struct {
	Handler Options
	// Authenticators are started with the role; Handler.Authn is set
	// from them when nil.
	Authenticators *Authenticators
	// Ready are the readiness checks beyond OIDC discovery and
	// "stopping": the store's schema.
	Ready []observability.Check

	ListenAddr     string
	MetricsAddr    string
	MetricsHandler http.Handler
	// DrainTimeout bounds the drain on stop; DefaultDrainTimeout when
	// zero.
	DrainTimeout time.Duration
	// Listening, when set, receives the bound listen address.
	Listening func(addr string)
}

// Run is the import-api role until ctx ends: POST /api/v1/imports with
// /healthz and /readyz on ListenAddr and /metrics on MetricsAddr. On
// stop /readyz fails first, then the server drains pushes in flight.
func Run(ctx context.Context, o *RunOptions) error {
	if len(PushSources(o.Handler.Config)) == 0 {
		return ErrNoWriter
	}
	log := o.Handler.Logger
	if log == nil {
		log = slog.Default()
		o.Handler.Logger = log
	}
	drain := o.DrainTimeout
	if drain <= 0 {
		drain = DefaultDrainTimeout
	}
	if o.Handler.Authn == nil {
		o.Handler.Authn = o.Authenticators.Get
	}

	var stopping atomic.Bool
	health := newHealth(o, &stopping)
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", health.Handler())
	mux.Handle("GET /readyz", health.Handler())
	mux.Handle("POST "+Path, observability.HTTPHandler(NewHandler(&o.Handler), "import-api"))

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", o.ListenAddr)
	if err != nil {
		return fmt.Errorf("import-api: listen %s: %w", o.ListenAddr, err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	var wg sync.WaitGroup
	bgCtx, stopBG := context.WithCancel(context.WithoutCancel(ctx))
	defer func() {
		stopBG()
		wg.Wait()
	}()
	wg.Go(func() { o.Authenticators.Start(bgCtx) })
	if o.MetricsHandler != nil && o.MetricsAddr != "" {
		mm := http.NewServeMux()
		mm.Handle("GET /metrics", o.MetricsHandler)
		wg.Go(func() {
			if err := observability.Serve(bgCtx, o.MetricsAddr, mm); err != nil {
				log.Error("server failed", "server", "metrics", "addr", o.MetricsAddr, "error", err)
			}
		})
	}
	if o.Listening != nil {
		o.Listening(ln.Addr().String())
	}
	log.Info("import-api started", "addr", ln.Addr().String(), "path", Path, "sources", len(PushSources(o.Handler.Config)))

	select {
	case err := <-errc:
		return fmt.Errorf("import-api: serve: %w", err)
	case <-ctx.Done():
	}
	stopping.Store(true)
	log.Info("stopping: draining pushes in flight", "drain_timeout", drain)
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), drain)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return fmt.Errorf("import-api: shutdown: %w", err)
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("import-api: serve: %w", err)
	}
	log.Info("import-api stopped")
	return nil
}

// newHealth is /readyz: the caller's checks, the writer issuers'
// discovery, and stopping, which fails once the drain begins.
func newHealth(o *RunOptions, stopping *atomic.Bool) *observability.Health {
	health := observability.NewHealth()
	for _, c := range o.Ready {
		health.Add(c)
	}
	health.Add(observability.Check{Name: "oidc", Check: o.Authenticators.Ready})
	health.Add(observability.Check{Name: "stopping", Check: func(context.Context) error {
		if stopping.Load() {
			return errors.New("stopping")
		}
		return nil
	}})
	return health
}
