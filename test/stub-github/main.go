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

// Command stub-github serves test/fakegithub over TLS, so a boopd
// worker running in a cluster has a GitHub to talk to (IMPL-0001 task
// 7.8). It is an e2e image only and is never published.
//
// Environment:
//
//	STUB_GITHUB_ADDR      listen address (default :8443)
//	STUB_GITHUB_TLS_CERT  PEM certificate file (required)
//	STUB_GITHUB_TLS_KEY   PEM key file (required)
//	STUB_GITHUB_FIXTURE   JSON file: {"installations": [...], "repos": [...]}
//	                      in fakegithub's Installation and Repo shapes
//
// GET /_stub/state returns the recorded mints, revokes, probe queries
// and rate reads for assertions. The ingest e2e changes the fake as it
// goes:
//
//	POST   /_stub/repos               JSON []Repo: replace the repositories
//	POST   /_stub/installations       JSON []Installation: replace the installations
//	DELETE /_stub/installations/{id}  the installation is deleted (mint 404)
//	POST   /_stub/deliveries          JSON stubDelivery: list a delivery
//
// Under /v2/ it is also an in-memory container registry, the image
// e2e's (IMPL-0007 14.12), at the same host and certificate; GET
// /_stub/registry returns the blob fetches and manifest reads it served.
//
// With STUB_FORWARD_TO=host:port it is instead a plain TCP forwarder on
// STUB_GITHUB_ADDR, so the e2e can take Temporal away from boopd by
// scaling it to zero.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/donaldgifford/boop/test/fakegithub"
)

// fixture is what STUB_GITHUB_FIXTURE holds.
type fixture struct {
	Installations []fakegithub.Installation `json:"installations"`
	Repos         []fakegithub.Repo         `json:"repos"`
}

// state is the /_stub/state body.
type state struct {
	Mints        []fakegithub.Mint `json:"mints"`
	Revokes      []string          `json:"revokes"`
	ProbeQueries int               `json:"probeQueries"`
	RateReads    int               `json:"rateReads"`
}

// stubDelivery is the /_stub/deliveries body: a delivery the test made,
// with the status ingest answered.
type stubDelivery struct {
	Event   string          `json:"event"`
	GUID    string          `json:"guid"`
	Status  int             `json:"status"`
	Payload json.RawMessage `json:"payload"`
}

func main() {
	if err := run(); err != nil {
		slog.Error("stub-github", "error", err)
		os.Exit(1)
	}
}

func run() error {
	if to := os.Getenv("STUB_FORWARD_TO"); to != "" {
		return forward(envOr("STUB_GITHUB_ADDR", ":7233"), to)
	}
	cert, key := os.Getenv("STUB_GITHUB_TLS_CERT"), os.Getenv("STUB_GITHUB_TLS_KEY")
	if cert == "" || key == "" {
		return errors.New("STUB_GITHUB_TLS_CERT and STUB_GITHUB_TLS_KEY are required")
	}
	gh, err := fakegithub.NewFake()
	if err != nil {
		return err
	}
	if path := os.Getenv("STUB_GITHUB_FIXTURE"); path != "" {
		if err := load(gh, path); err != nil {
			return err
		}
	}
	addr := envOr("STUB_GITHUB_ADDR", ":8443")

	mux := http.NewServeMux()
	mux.HandleFunc("GET /_stub/state", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		err := json.NewEncoder(w).Encode(state{
			Mints: gh.Mints(), Revokes: gh.Revokes(), ProbeQueries: gh.ProbeQueries(), RateReads: gh.RateReads(),
		})
		if err != nil {
			slog.Error("write state", "error", err)
		}
	})
	mux.HandleFunc("POST /_stub/repos", func(w http.ResponseWriter, r *http.Request) {
		var repos []fakegithub.Repo
		if err := json.NewDecoder(r.Body).Decode(&repos); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gh.SetRepos(repos...)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /_stub/installations", func(w http.ResponseWriter, r *http.Request) {
		var in []fakegithub.Installation
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gh.SetInstallations(in...)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /_stub/installations/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gh.DeleteInstallation(id)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /_stub/deliveries", func(w http.ResponseWriter, r *http.Request) {
		var d stubDelivery
		if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gh.AddDelivery(d.Event, d.GUID, d.Payload, d.Status)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /_stub/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	reg := newRegistryStub()
	mux.Handle("/v2/", reg)
	mux.HandleFunc("GET /_stub/registry", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(reg.state()); err != nil {
			slog.Error("write registry state", "error", err)
		}
	})
	mux.Handle("/", gh.Handler())

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	slog.Info("stub-github listening", "addr", addr)
	return srv.ListenAndServeTLS(cert, key)
}

func load(gh *fakegithub.Server, path string) error {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the fixture path is the operator's
	if err != nil {
		return fmt.Errorf("read fixture: %w", err)
	}
	var f fixture
	if err := json.Unmarshal(b, &f); err != nil {
		return fmt.Errorf("decode fixture %s: %w", path, err)
	}
	if len(f.Installations) > 0 {
		gh.SetInstallations(f.Installations...)
	}
	gh.SetRepos(f.Repos...)
	return nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// forward copies every connection on addr to and from to.
func forward(addr, to string) error {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}
	slog.Info("stub-github forwarding", "addr", addr, "to", to)
	var d net.Dialer
	for {
		in, err := ln.Accept()
		if err != nil {
			return fmt.Errorf("accept: %w", err)
		}
		go func() {
			defer closeConn(in)
			out, err := d.DialContext(context.Background(), "tcp", to)
			if err != nil {
				slog.Warn("forward dial", "to", to, "error", err)
				return
			}
			defer closeConn(out)
			done := make(chan struct{}, 2)
			pipe := func(dst, src net.Conn) {
				if _, err := io.Copy(dst, src); err != nil {
					slog.Debug("forward copy", "error", err)
				}
				done <- struct{}{}
			}
			go pipe(out, in)
			go pipe(in, out)
			<-done
		}()
	}
}

func closeConn(c net.Conn) {
	if err := c.Close(); err != nil {
		slog.Debug("forward close", "error", err)
	}
}
