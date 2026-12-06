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

// Package importrun holds boopd-scan's import activities (IMPL-0007
// 10.8 to 10.10): PullSource pulls a pull source and imports each
// document, CheckSourceStale labels and resolves a source's findings
// past stale_after. It maps boopd.hcl's source blocks to the importer's
// sources and adapters, for the activities and the import CLI. boopd
// never imports it; cmd/boopd-scan registers it on the scan worker.
package importrun

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/imports/osv"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Store is what the import activities read and write, as boopd_scan;
// *store.Store is one.
type Store interface {
	imports.Appender
	imports.RepoStore
	osv.PURLs
	SourceCursor(ctx context.Context, name string) (string, error)
	SourceStaleCheck(ctx context.Context, source string, at time.Time, staleAfter time.Duration) (store.StaleCheck, error)
}

// ErrUnknownSource is a source the file does not have.
var ErrUnknownSource = errors.New("unknown source")

// Source is the importer's view of a source block: its name, adapter,
// mode and caps.
func Source(s *config.Source) *imports.Source {
	lim := imports.DefaultLimits()
	lim.MaxDocument, lim.MaxComponents, lim.MaxFindings = s.MaxDocument, s.MaxComponents, s.MaxFindings
	return &imports.Source{Name: s.Name, Adapter: s.Adapter, Mode: s.Mode, Limits: lim}
}

// Adapter is a source block's adapter: osv pulls through hc (a default
// client when nil) and the store's purls; every other adapter decodes
// its format only.
func Adapter(s *config.Source, purls osv.PURLs, hc *http.Client) (imports.Adapter, error) {
	if s.Adapter == osv.Name {
		return osv.New(s.Endpoint, hc, purls), nil
	}
	a, ok := decode.Lookup(s.Adapter)
	if !ok {
		return nil, fmt.Errorf("source %s: no adapter %q", s.Name, s.Adapter)
	}
	return a, nil
}

// Deps are the import activities' dependencies.
type Deps struct {
	Config  *config.Config
	Store   Store
	Objects imports.Objects
	// HTTP is the pull adapters' client; a default one when nil.
	HTTP   *http.Client
	Logger *slog.Logger
}

// Activities are the import activities.
type Activities struct {
	d *Deps
}

// New returns the import activities.
func New(d *Deps) *Activities {
	if d.Logger == nil {
		d.Logger = slog.Default()
	}
	return &Activities{d: d}
}

// Register registers PullSource and CheckSourceStale under their
// workflows names.
func (a *Activities) Register(r activities.Registry) {
	r.RegisterActivityWithOptions(a.PullSource, activity.RegisterOptions{Name: workflows.PullSourceActivity})
	r.RegisterActivityWithOptions(a.CheckSourceStale, activity.RegisterOptions{Name: workflows.CheckSourceStaleActivity})
}

// Importer is the importer over the activities' store and objects.
func (a *Activities) Importer() *imports.Importer {
	return &imports.Importer{Store: a.d.Store, Repos: imports.StoreRepos(a.d.Store), Objects: a.d.Objects}
}

func (a *Activities) source(name string) (*config.Source, error) {
	s := a.d.Config.Source(name)
	if s == nil {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("source %q is not in the file", name),
			workflows.ErrTypeUnknownSource, ErrUnknownSource)
	}
	return s, nil
}

// PullSource pulls the source's documents newer than its cursor and
// imports each, received at in.At, so a retried pull records nothing
// twice. A rejected document is recorded and counted; the pull goes on.
func (a *Activities) PullSource(ctx context.Context, in *workflows.PullSourceInput) (*workflows.PullSourceResult, error) {
	cs, err := a.source(in.Source)
	if err != nil {
		return nil, err
	}
	ad, err := Adapter(cs, a.d.Store, a.d.HTTP)
	if err != nil {
		return nil, temporal.NewNonRetryableApplicationError(err.Error(), workflows.ErrTypeUnknownSource, err)
	}
	cursor, err := a.d.Store.SourceCursor(ctx, cs.Name)
	if err != nil {
		return nil, err
	}
	docs, next, err := ad.Pull(ctx, cursor)
	if errors.Is(err, imports.ErrNotSupported) {
		return nil, temporal.NewNonRetryableApplicationError(fmt.Sprintf("source %s: adapter %s does not pull", cs.Name, cs.Adapter),
			workflows.ErrTypeUnknownSource, err)
	}
	if err != nil {
		return nil, fmt.Errorf("pull %s: %w", cs.Name, err)
	}
	src, im := Source(cs), a.Importer()
	res := &workflows.PullSourceResult{Cursor: cursor}
	for i := range docs {
		raw := &docs[i]
		if raw.ReceivedAt.IsZero() {
			raw.ReceivedAt = in.At
		}
		out, err := im.Import(ctx, src, ad, raw)
		if err != nil {
			return nil, err
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, i+1)
		}
		res.Documents++
		if out.Outcome == store.ImportRejectedOutcome {
			res.Rejected++
			a.d.Logger.Warn("import rejected", "source", cs.Name, "import", out.ID, "reason", out.Reason)
			continue
		}
		res.Applied++
		if raw.Cursor != "" {
			res.Cursor = raw.Cursor
		}
	}
	if len(docs) == 0 && next != "" {
		res.Cursor = next
	}
	a.d.Logger.Info("source pulled", "source", cs.Name, "documents", res.Documents, "applied", res.Applied,
		"rejected", res.Rejected)
	return res, nil
}

// CheckSourceStale checks the source at in.At: its open findings unseen
// for stale_after are labelled stale, the ones an earlier check labelled
// are resolved with reason stale, and the source is flagged when nothing
// was applied within stale_after (IMPL-0007 10.10). It records a
// source.stale event only when that changes something.
func (a *Activities) CheckSourceStale(ctx context.Context, in *workflows.CheckSourceStaleInput) (*workflows.SourceStaleResult, error) {
	cs, err := a.source(in.Source)
	if err != nil {
		return nil, err
	}
	at := in.At.UTC()
	chk, err := a.d.Store.SourceStaleCheck(ctx, cs.Name, at, cs.StaleAfter)
	if err != nil {
		return nil, err
	}
	res := &workflows.SourceStaleResult{Due: chk.Due}
	if !chk.Changes() {
		return res, nil
	}
	ev := store.Event{
		Key: store.SourceStaleKey(cs.Name, at), OccurredAt: at, Kind: store.KindSourceStale, Source: store.SourceImport,
		Summary: fmt.Sprintf("%s: %d findings unseen for %s", cs.Name, chk.Due, cs.StaleAfter),
		Data:    &store.SourceStale{V: 1, Source: cs.Name, At: at, StaleAfter: cs.StaleAfter, Labelled: chk.Due},
	}
	if err := a.d.Store.Append(ctx, ev); err != nil {
		return nil, fmt.Errorf("record %s stale check: %w", cs.Name, err)
	}
	res.Recorded = true
	return res, nil
}
