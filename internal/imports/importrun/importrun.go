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
// 10.8 to 10.10, 11.1): PullSource pulls a pull source (osv or
// github-dependabot) and imports each document, CheckSourceStale labels
// and resolves a source's findings past stale_after, ApplyImport applies
// one document the push API recorded, and ApplyPendingImports applies a
// push source's documents a lost signal left received. It maps
// boopd.hcl's source blocks to the importer's sources and adapters, for
// the activities and the import CLI. boopd never imports it;
// cmd/boopd-scan registers it on the scan worker.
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
	"github.com/donaldgifford/boop/internal/imports/dependabot"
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
	ReceivedImport(ctx context.Context, id string) (*store.ImportReceived, string, error)
	PendingImports(ctx context.Context, source string, before time.Time, limit int) ([]string, error)
}

// Objects reads and writes the object store; *artifacts.Client is one.
type Objects interface {
	imports.Objects
	Get(ctx context.Context, key, want string) ([]byte, error)
}

// MaxPending is the most documents one ApplyPendingImports applies.
const MaxPending = 500

// ErrUnknownSource is a source the file does not have.
var ErrUnknownSource = errors.New("unknown source")

// Source is the importer's view of a source block: its name, adapter,
// mode and caps.
func Source(s *config.Source) *imports.Source {
	lim := imports.DefaultLimits()
	lim.MaxDocument, lim.MaxComponents, lim.MaxFindings = s.MaxDocument, s.MaxComponents, s.MaxFindings
	return &imports.Source{Name: s.Name, Adapter: s.Adapter, Mode: s.Mode, Limits: lim}
}

// AdapterDeps are what a pull adapter reads through.
type AdapterDeps struct {
	// PURLs are the store's purls, for osv.
	PURLs osv.PURLs
	// HTTP is osv's client; a default one when nil.
	HTTP *http.Client
	// Dependabot builds the github-dependabot source's GitHub over its
	// scan App; dependabot.NewGitHub when nil.
	Dependabot func(app *config.App) dependabot.GitHub
	// Effects asks EffectWorkflow for a pass over the repositories an
	// import synced findings for (IMPL-0007 12.5); nil asks nothing.
	Effects activities.EffectNotifier
	Logger  *slog.Logger
}

// Adapter is a source block's adapter: osv pulls through d.HTTP and the
// store's purls, github-dependabot through its scan App in cfg; every
// other adapter decodes its format only.
func Adapter(cfg *config.Config, s *config.Source, d *AdapterDeps) (imports.Adapter, error) {
	switch s.Adapter {
	case osv.Name:
		return osv.New(s.Endpoint, d.HTTP, d.PURLs), nil
	case dependabot.Name:
		var app *config.App
		for _, a := range cfg.Apps {
			if a.Name == s.App {
				app = a
			}
		}
		if app == nil {
			return nil, fmt.Errorf("source %s: no scan app %q", s.Name, s.App)
		}
		gh := dependabot.NewGitHub
		if d.Dependabot != nil {
			gh = d.Dependabot
		}
		return dependabot.New(gh(app), d.Logger), nil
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
	Objects Objects
	// HTTP is the pull adapters' client; a default one when nil.
	HTTP *http.Client
	// Dependabot overrides the github-dependabot source's GitHub (tests).
	Dependabot func(app *config.App) dependabot.GitHub
	// Effects asks EffectWorkflow for a pass over the repositories an
	// import synced findings for (IMPL-0007 12.5); nil asks nothing.
	Effects activities.EffectNotifier
	Logger  *slog.Logger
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

// Register registers the import activities under their workflows
// names.
func (a *Activities) Register(r activities.Registry) {
	r.RegisterActivityWithOptions(a.PullSource, activity.RegisterOptions{Name: workflows.PullSourceActivity})
	r.RegisterActivityWithOptions(a.CheckSourceStale, activity.RegisterOptions{Name: workflows.CheckSourceStaleActivity})
	r.RegisterActivityWithOptions(a.ApplyImport, activity.RegisterOptions{Name: workflows.ApplyImportActivity})
	r.RegisterActivityWithOptions(a.ApplyPendingImports, activity.RegisterOptions{Name: workflows.ApplyPendingImportsActivity})
}

func (a *Activities) adapterDeps() *AdapterDeps {
	return &AdapterDeps{PURLs: a.d.Store, HTTP: a.d.HTTP, Dependabot: a.d.Dependabot, Logger: a.d.Logger}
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
	ad, err := Adapter(a.d.Config, cs, a.adapterDeps())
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
	synced := &workflows.EffectRequest{}
	defer a.notifyEffects(ctx, synced)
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
			a.d.Logger.WarnContext(ctx, "import rejected", "source", cs.Name, "import", out.ID, "reason", out.Reason)
			continue
		}
		res.Applied++
		if out.RepoID != 0 {
			synced.Merge(&workflows.EffectRequest{RepoIDs: []int64{out.RepoID}})
		}
		if raw.Cursor != "" {
			res.Cursor = raw.Cursor
		}
	}
	if len(docs) == 0 && next != "" {
		res.Cursor = next
	}
	a.d.Logger.InfoContext(ctx, "source pulled", "source", cs.Name, "documents", res.Documents, "applied", res.Applied,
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

// ApplyImport decodes and applies one document the push API recorded as
// received (IMPL-0007 11.1): it reads the import.received the API
// appended, fetches the document by its object key and checksum, and
// applies it with the format the push named, holding its subject to the
// owners the pushing token may write for. An import already applied or
// rejected is left as it is, so a retried or repeated signal records
// nothing twice.
func (a *Activities) ApplyImport(ctx context.Context, in *workflows.ApplyImportInput) (*workflows.ApplyImportResult, error) {
	cs, err := a.source(in.Source)
	if err != nil {
		return nil, err
	}
	out, already, err := a.applyReceived(ctx, cs, in.ID)
	if err != nil {
		return nil, err
	}
	return &workflows.ApplyImportResult{Outcome: out, Already: already}, nil
}

// ApplyPendingImports applies, oldest first, up to MaxPending of a push
// source's documents received before in.Before and never applied: the
// ones whose signal the push API could not send, or whose apply failed
// past its retries.
func (a *Activities) ApplyPendingImports(ctx context.Context, in *workflows.ApplyPendingInput) (*workflows.ApplyPendingResult, error) {
	cs, err := a.source(in.Source)
	if err != nil {
		return nil, err
	}
	ids, err := a.d.Store.PendingImports(ctx, cs.Name, in.Before, MaxPending)
	if err != nil {
		return nil, err
	}
	res := &workflows.ApplyPendingResult{}
	for i, id := range ids {
		out, already, err := a.applyReceived(ctx, cs, id)
		if err != nil {
			return nil, err
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, i+1)
		}
		switch {
		case already:
		case out == store.ImportRejectedOutcome:
			res.Rejected++
		default:
			res.Applied++
		}
	}
	if len(ids) > 0 {
		a.d.Logger.InfoContext(ctx, "pending pushes applied", "source", cs.Name, "applied", res.Applied, "rejected", res.Rejected)
	}
	return res, nil
}

// applyReceived applies one received import of cs; already reports an
// import some earlier apply decided.
func (a *Activities) applyReceived(ctx context.Context, cs *config.Source, id string) (outcome string, already bool, err error) {
	rec, state, err := a.d.Store.ReceivedImport(ctx, id)
	if errors.Is(err, store.ErrImportNotFound) {
		return "", false, temporal.NewNonRetryableApplicationError(err.Error(), workflows.ErrTypeUnknownSource, err)
	}
	if err != nil {
		return "", false, err
	}
	if state != store.ImportReceivedOutcome {
		return state, true, nil
	}
	if rec.Source != cs.Name {
		err := fmt.Errorf("import %s is %s's, not %s's", id, rec.Source, cs.Name)
		return "", false, temporal.NewNonRetryableApplicationError(err.Error(), workflows.ErrTypeUnknownSource, err)
	}
	ad, ok := decode.Lookup(rec.Format)
	if !ok {
		err := fmt.Errorf("import %s: no decoder for format %q", id, rec.Format)
		return "", false, temporal.NewNonRetryableApplicationError(err.Error(), workflows.ErrTypeUnknownSource, err)
	}
	body, err := a.d.Objects.Get(ctx, rec.ObjectKey, rec.SHA256)
	if err != nil {
		return "", false, fmt.Errorf("read import %s: %w", id, err)
	}
	out, err := a.Importer().ApplyReceived(ctx, Source(cs), ad, rec, body)
	if err != nil {
		return "", false, err
	}
	if out.Outcome == store.ImportRejectedOutcome {
		a.d.Logger.WarnContext(ctx, "push rejected", "source", cs.Name, "import", id, "reason", out.Reason)
	} else if out.RepoID != 0 {
		a.notifyEffects(ctx, &workflows.EffectRequest{RepoIDs: []int64{out.RepoID}})
	}
	return out.Outcome, false, nil
}

// notifyEffects asks EffectWorkflow for a pass over req; a failure is
// logged, as the next request or database recomputes.
func (a *Activities) notifyEffects(ctx context.Context, req *workflows.EffectRequest) {
	if a.d.Effects == nil || req.Empty() {
		return
	}
	if err := a.d.Effects.NotifyEffects(ctx, req); err != nil {
		a.d.Logger.WarnContext(ctx, "ask for effects", "repositories", len(req.RepoIDs), "error", err)
	}
}
