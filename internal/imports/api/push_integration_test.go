//go:build integration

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

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/api/oidctest"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	importapi "github.com/donaldgifford/boop/internal/imports/api"
	"github.com/donaldgifford/boop/internal/imports/importrun"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
	"github.com/donaldgifford/boop/internal/store/storetest"
	"github.com/donaldgifford/boop/internal/workflows"
)

// The repositories boopd knows: acme/api and globex/web.
const (
	repoAPI = 702
	repoWeb = 703
)

// memObjects is the object store in memory, with Get checking the
// checksum as artifacts.Client does.
type memObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memObjects) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		m.objs = map[string][]byte{}
	}
	m.objs[key] = bytes.Clone(data)
	return artifacts.Object{Key: key}, nil
}

func (m *memObjects) Get(_ context.Context, key, _ string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objs[key]
	if !ok {
		return nil, fmt.Errorf("%s: %w", key, artifacts.ErrNotFound)
	}
	return bytes.Clone(b), nil
}

// pushFixture is the push API as boopd_import and the import activities
// as boopd_scan over one migrated store, with a GitHub Actions-shaped
// issuer whose tokens may push SARIF to source ci for acme.
type pushFixture struct {
	*harness
	owner *pgxpool.Pool
	ro    *store.Store
	acts  *importrun.Activities
}

func newPushFixture(t *testing.T) *pushFixture {
	t.Helper()
	srv := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), srv.OwnerDSN(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	f := &pushFixture{owner: pool(t, srv.OwnerDSN())}
	if _, err := f.owner.Exec(t.Context(), `INSERT INTO repositories (id, installation_id, owner, slug, updated_at) VALUES
		($1, 1, 'acme', 'acme/api', $3), ($2, 2, 'globex', 'globex/web', $3)`, repoAPI, repoWeb, t0); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}
	gha := oidctest.Start(t, audience)
	cfg := &config.Config{Sources: []*config.Source{{
		Name: "ci", Adapter: "sarif", Mode: config.SourcePush, StaleAfter: 14 * 24 * time.Hour,
		MaxDocument: 1 << 20, MaxComponents: 100, MaxFindings: 100, PerHour: 4,
		Writers: []*config.SourceWriter{{
			Issuer: gha.URL, Audience: audience, Claim: "repository_owner", Owners: []string{"acme"}, Formats: []string{"sarif"},
		}},
	}}}
	log := slog.New(slog.DiscardHandler)
	auths := importapi.NewAuthenticators(cfg, log, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	auths.Start(ctx)

	objects := &memObjects{}
	imp := store.New(pool(t, srv.RoleDSN(storetest.RoleImport)), storetest.RoleImport, nil)
	scan := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	f.ro = store.New(pool(t, srv.RoleDSN(storetest.RoleRO)), storetest.RoleRO, nil)
	f.harness = &harness{gha: gha, temporal: &fakeTemporal{}}
	f.h = importapi.NewHandler(&importapi.Options{
		Config: cfg, Store: imp, Objects: objects, Temporal: f.temporal, Authn: auths.Get, Logger: log,
		Now: time.Now,
	})
	f.acts = importrun.New(&importrun.Deps{Config: cfg, Store: scan, Objects: objects, Logger: log})
	return f
}

func pool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// pushed is a push that must be accepted; it returns the import ID.
func (f *pushFixture) pushed(t *testing.T, tok, query, body string) string {
	t.Helper()
	w := f.push(t, tok, query, body)
	if w.Code != http.StatusAccepted {
		t.Fatalf("push %s = %d %s", query, w.Code, w.Body)
	}
	var acc importapi.Accepted
	if err := json.Unmarshal(w.Body.Bytes(), &acc); err != nil {
		t.Fatal(err)
	}
	return acc.ID
}

// apply runs ApplyImport for id, as the push workflow does on the
// signal.
func (f *pushFixture) apply(t *testing.T, id string) *workflows.ApplyImportResult {
	t.Helper()
	res, err := f.acts.ApplyImport(t.Context(), &workflows.ApplyImportInput{Source: "ci", ID: id})
	if err != nil {
		t.Fatalf("ApplyImport %s: %v", id, err)
	}
	return res
}

func (f *pushFixture) outcome(t *testing.T, id string) (outcome, reason string) {
	t.Helper()
	if err := f.owner.QueryRow(t.Context(), `SELECT outcome, reject_reason FROM imports WHERE id = $1`, id).
		Scan(&outcome, &reason); err != nil {
		t.Fatalf("import %s: %v", id, err)
	}
	return outcome, reason
}

func (f *pushFixture) findings(t *testing.T, repoID int64) []db.ListFindingsRow {
	t.Helper()
	src := "ci"
	rows, err := f.ro.Findings(t.Context(), store.Scope{All: true}, true, &db.ListFindingsParams{RepoID: &repoID, Source: &src, Lim: 50})
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

// Phase 11's success criteria: a GitHub Actions identity token from the
// mock issuer pushes a SARIF document for its own repository and the
// findings appear; the same token is refused for another owner's
// repository, whether the request names it (403, nothing recorded) or
// the document does (recorded, then rejected whole by the apply).
func TestPush_SARIFForItsOwnRepository(t *testing.T) {
	f := newPushFixture(t)
	acme := token(t, f.gha, "acme")
	doc, err := os.ReadFile("../decode/testdata/hand/ci.sarif.json")
	if err != nil {
		t.Fatal(err)
	}

	// The document names Acme/API; the token is acme's.
	id := f.pushed(t, acme, "source=ci", string(doc))
	if out, _ := f.outcome(t, id); out != store.ImportReceivedOutcome {
		t.Errorf("before the apply the import is %s, want received", out)
	}
	if len(f.temporal.signals) != 1 || f.temporal.signals[0].arg != id {
		t.Fatalf("signals = %+v", f.temporal.signals)
	}
	if res := f.apply(t, id); res.Outcome != store.ImportAppliedOutcome || res.Already {
		t.Fatalf("apply = %+v", res)
	}
	rows := f.findings(t, repoAPI)
	if len(rows) != 2 {
		t.Fatalf("acme/api findings from ci = %+v, want the SARIF's two", rows)
	}
	if res := f.apply(t, id); !res.Already || res.Outcome != store.ImportAppliedOutcome {
		t.Errorf("a repeated signal = %+v, want already applied", res)
	}

	// Another owner's repository named by the request: refused.
	if w := f.push(t, acme, "source=ci&repo=globex/web", string(doc)); w.Code != http.StatusForbidden {
		t.Errorf("push for globex/web = %d %s, want 403", w.Code, w.Body)
	}
	// Named by its ID, which only the apply can place, or by the
	// document: recorded, then rejected whole.
	byID := f.pushed(t, acme, fmt.Sprintf("source=ci&repo=%d", repoWeb), string(doc))
	globexDoc := bytes.ReplaceAll(doc, []byte("https://github.com/Acme/API.git"), []byte("https://github.com/globex/web"))
	byDoc := f.pushed(t, acme, "source=ci", string(globexDoc))
	for _, id := range []string{byID, byDoc} {
		if res := f.apply(t, id); res.Outcome != store.ImportRejectedOutcome {
			t.Errorf("apply of %s = %+v, want rejected", id, res)
		}
		if out, reason := f.outcome(t, id); out != store.ImportRejectedOutcome || reason == "" {
			t.Errorf("import %s = %s %q", id, out, reason)
		}
	}
	if rows := f.findings(t, repoWeb); len(rows) != 0 {
		t.Errorf("globex/web has findings from acme's token: %+v", rows)
	}
}

// A push over per_hour is refused by the count boopd_import reads; a
// push whose signal was lost is applied by the source's sweep
// (IMPL-0007 11.3, 11.7).
func TestPush_LimitAndSweep(t *testing.T) {
	f := newPushFixture(t)
	acme := token(t, f.gha, "acme")
	doc, err := os.ReadFile("../decode/testdata/hand/ci.sarif.json")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, 4)
	for range 4 {
		ids = append(ids, f.pushed(t, acme, "source=ci", string(doc)))
	}
	if w := f.push(t, acme, "source=ci", string(doc)); w.Code != http.StatusTooManyRequests {
		t.Errorf("fifth push in the hour = %d %s, want 429", w.Code, w.Body)
	}
	var n int
	if err := f.owner.QueryRow(t.Context(), `SELECT count(*) FROM imports WHERE source = 'ci'`).Scan(&n); err != nil || n != 4 {
		t.Errorf("imports = %d, %v; want the four under the cap", n, err)
	}

	// Nothing applied them: the sweep, with its cutoff after them, does.
	res, err := f.acts.ApplyPendingImports(t.Context(), &workflows.ApplyPendingInput{Source: "ci", Before: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Applied != 4 || res.Rejected != 0 {
		t.Errorf("sweep = %+v, want four applied", res)
	}
	for _, id := range ids {
		if out, _ := f.outcome(t, id); out != store.ImportAppliedOutcome {
			t.Errorf("import %s = %s, want applied", id, out)
		}
	}
	if res, err := f.acts.ApplyPendingImports(t.Context(), &workflows.ApplyPendingInput{Source: "ci", Before: time.Now()}); err != nil ||
		res.Applied+res.Rejected != 0 {
		t.Errorf("second sweep = %+v, %v; want nothing left", res, err)
	}
}
