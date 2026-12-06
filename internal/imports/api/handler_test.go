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
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/client"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/oidctest"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	importapi "github.com/donaldgifford/boop/internal/imports/api"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

const audience = "boopd-import"

var t0 = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

type fakeStore struct {
	mu     sync.Mutex
	events []store.Event
	recent int
}

func (s *fakeStore) Append(_ context.Context, events ...store.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, events...)
	return nil
}

func (s *fakeStore) RecentImports(context.Context, string, time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.recent + len(s.events), nil
}

type fakeObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (o *fakeObjects) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.objs == nil {
		o.objs = map[string][]byte{}
	}
	o.objs[key] = bytes.Clone(data)
	return artifacts.Object{Key: key}, nil
}

type signal struct {
	workflowID, name string
	arg              any
	opts             client.StartWorkflowOptions
	input            any
}

type fakeTemporal struct {
	mu      sync.Mutex
	signals []signal
}

func (f *fakeTemporal) SignalWithStartWorkflow(_ context.Context, workflowID, signalName string, signalArg any,
	opts client.StartWorkflowOptions, _ any, args ...any, //nolint:gocritic // client.Client's signature
) (client.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, signal{workflowID, signalName, signalArg, opts, args[0]})
	return nil, nil
}

// harness is the handler over two push sources: ci, which takes SARIF
// and CycloneDX from a GitHub Actions-shaped issuer for acme, and
// other, which takes SARIF from the same issuer for globex.
type harness struct {
	gha, rogue *oidctest.Issuer
	store      *fakeStore
	objects    *fakeObjects
	temporal   *fakeTemporal
	h          http.Handler
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	gha, rogue := oidctest.Start(t, audience), oidctest.Start(t, audience)
	cfg := &config.Config{Sources: []*config.Source{
		{Name: "ci", Adapter: "sarif", Mode: config.SourcePush, MaxDocument: 1 << 10, PerHour: 3, Writers: []*config.SourceWriter{{
			Issuer: gha.URL, Audience: audience, Claim: "repository_owner", Owners: []string{"acme"},
			Formats: []string{"sarif", "cyclonedx"},
		}}},
		{Name: "other", Adapter: "sarif", Mode: config.SourcePush, MaxDocument: 1 << 10, PerHour: 3, Writers: []*config.SourceWriter{{
			Issuer: gha.URL, Audience: audience, Claim: "repository_owner", Owners: []string{"globex"}, Formats: []string{"sarif"},
		}}},
		{Name: "cli", Adapter: "sarif", Mode: config.SourcePush},
		{Name: "osv", Adapter: "osv", Mode: config.SourcePull},
	}}
	log := slog.New(slog.DiscardHandler)
	auths := importapi.NewAuthenticators(cfg, log, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	auths.Start(ctx)
	if err := auths.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	hs := &harness{gha: gha, rogue: rogue, store: &fakeStore{}, objects: &fakeObjects{}, temporal: &fakeTemporal{}}
	hs.h = importapi.NewHandler(&importapi.Options{
		Config: cfg, Store: hs.store, Objects: hs.objects, Temporal: hs.temporal, Authn: auths.Get, Logger: log,
		Now: func() time.Time { return t0 },
	})
	return hs
}

// token is a GitHub Actions-shaped token for owner/repo.
func token(t *testing.T, iss *oidctest.Issuer, owner string) string {
	t.Helper()
	return iss.Mint(t, &oidctest.Token{
		Subject: "repo:" + owner + "/app:ref:refs/heads/main", NoGroups: true,
		Extra: map[string]any{"repository_owner": owner, "repository": owner + "/app"},
	})
}

func (hs *harness) push(t *testing.T, tok, query, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, importapi.Path+"?"+query, strings.NewReader(body))
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	w := httptest.NewRecorder()
	hs.h.ServeHTTP(w, r)
	return w
}

const sarif = `{"version":"2.1.0","runs":[]}`

// A token for its own owner's repository is taken: the document is
// stored unmodified, import.received records the owners and the
// requested repository, and the source's ImportPushWorkflow is signalled
// with the import (IMPL-0007 11.1, 11.2).
func TestPush_Accepted(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	w := hs.push(t, token(t, hs.gha, "Acme"), "source=ci&repo=acme/app", sarif)
	if w.Code != http.StatusAccepted {
		t.Fatalf("push = %d %s", w.Code, w.Body)
	}
	var acc importapi.Accepted
	if err := json.Unmarshal(w.Body.Bytes(), &acc); err != nil {
		t.Fatal(err)
	}
	if acc.ID == "" || acc.Source != "ci" || acc.Format != "sarif" || acc.Outcome != store.ImportReceivedOutcome ||
		w.Header().Get("Location") != boopapi.BaseURL+"/imports/"+acc.ID {
		t.Errorf("answer = %+v, location %q", acc, w.Header().Get("Location"))
	}
	if len(hs.store.events) != 1 || hs.store.events[0].Kind != store.KindImportReceived {
		t.Fatalf("events = %+v", hs.store.events)
	}
	rec, ok := hs.store.events[0].Data.(*store.ImportReceived)
	if !ok || rec.ID != acc.ID || rec.Mode != config.SourcePush || rec.Repo != "acme/app" ||
		strings.Join(rec.Owners, ",") != "acme" || !strings.HasPrefix(rec.Writer, hs.gha.URL+" repo:Acme/app") ||
		!rec.ReceivedAt.Equal(t0) {
		t.Errorf("import.received = %+v", rec)
	}
	if got := string(hs.objects.objs[rec.ObjectKey]); got != sarif {
		t.Errorf("stored %q, want the document unmodified", got)
	}
	if len(hs.temporal.signals) != 1 {
		t.Fatalf("signals = %+v", hs.temporal.signals)
	}
	s := hs.temporal.signals[0]
	in, _ := s.input.(*workflows.ImportPushInput)
	if s.workflowID != "import/ci/push" || s.name != workflows.ImportReceivedSignal || s.arg != acc.ID ||
		s.opts.TaskQueue != workflows.ScanTaskQueue || in == nil || in.Source != "ci" {
		t.Errorf("signal = %+v", s)
	}

	// A format another writer block of the owner allows, with no repo.
	if w := hs.push(t, token(t, hs.gha, "acme"), "source=ci&format=cyclonedx", `{}`); w.Code != http.StatusAccepted {
		t.Errorf("cyclonedx push = %d %s", w.Code, w.Body)
	}
}

// Refusals (IMPL-0007 11.7): another owner's repository, another
// source's writer, an issuer no writer takes, a forged token, a format
// the writer does not allow, and requests the handler cannot place.
// Nothing is stored, recorded or signalled for any of them.
func TestPush_Refused(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	acme := token(t, hs.gha, "acme")
	tests := map[string]struct {
		tok, query string
		want       int
	}{
		"another owner's repository":      {acme, "source=ci&repo=globex/app", http.StatusForbidden},
		"as another source":               {acme, "source=other&repo=acme/app", http.StatusForbidden},
		"another owner's token":           {token(t, hs.gha, "globex"), "source=ci&repo=globex/app", http.StatusForbidden},
		"an issuer no writer takes":       {token(t, hs.rogue, "acme"), "source=ci", http.StatusUnauthorized},
		"a forged signature":              {hs.gha.BadSignature(t), "source=ci", http.StatusUnauthorized},
		"the wrong audience":              {hs.gha.WrongAudience(t), "source=ci", http.StatusUnauthorized},
		"no token":                        {"", "source=ci", http.StatusUnauthorized},
		"a format the writer refuses":     {acme, "source=ci&format=spdx", http.StatusForbidden},
		"no source":                       {acme, "", http.StatusBadRequest},
		"an unknown source":               {acme, "source=nope", http.StatusNotFound},
		"a pull source":                   {acme, "source=osv", http.StatusNotFound},
		"a push source with no writer":    {acme, "source=cli", http.StatusNotFound},
		"a repository that is not a name": {acme, "source=ci&repo=acme", http.StatusBadRequest},
	}
	t.Run("each", func(t *testing.T) {
		t.Parallel()
		for name, tt := range tests {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				if w := hs.push(t, tt.tok, tt.query, sarif); w.Code != tt.want {
					t.Errorf("push = %d %s, want %d", w.Code, w.Body, tt.want)
				}
			})
		}
	})
	t.Cleanup(func() {
		if len(hs.store.events) != 0 || len(hs.objects.objs) != 0 || len(hs.temporal.signals) != 0 {
			t.Errorf("a refused push left %d events, %d objects, %d signals", len(hs.store.events), len(hs.objects.objs),
				len(hs.temporal.signals))
		}
	})
}

// Per-source limits (IMPL-0007 11.3): a document over max_document is
// refused before it is stored, as is an empty one; per_hour refuses the
// push past the source's cap with Retry-After.
func TestPush_Limits(t *testing.T) {
	t.Parallel()
	hs := newHarness(t)
	acme := token(t, hs.gha, "acme")
	big := `{"version":"2.1.0","runs":[],"pad":"` + strings.Repeat("x", 1<<10) + `"}`
	if w := hs.push(t, acme, "source=ci", big); w.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized push = %d %s", w.Code, w.Body)
	}
	if w := hs.push(t, acme, "source=ci", ""); w.Code != http.StatusBadRequest {
		t.Errorf("empty push = %d %s", w.Code, w.Body)
	}
	if len(hs.objects.objs) != 0 {
		t.Errorf("a refused document was stored")
	}
	for i := range 3 {
		if w := hs.push(t, acme, "source=ci", sarif); w.Code != http.StatusAccepted {
			t.Fatalf("push %d = %d %s", i, w.Code, w.Body)
		}
	}
	w := hs.push(t, acme, "source=ci", sarif)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Errorf("push over per_hour = %d %s, Retry-After %q", w.Code, w.Body, w.Header().Get("Retry-After"))
	}
	if len(hs.store.events) != 3 {
		t.Errorf("events = %d, want the three under the cap", len(hs.store.events))
	}
}
