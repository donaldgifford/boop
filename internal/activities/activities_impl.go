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

package activities

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/internal/profiles"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Recorder is the worker's store: it appends events, answers the two
// reads the worker needs (which deliveries ingest recorded, for the
// delivery audit; which PRs the store holds open, for the PR reconcile)
// and runs retention. *store.Store implements it.
type Recorder interface {
	Append(ctx context.Context, events ...store.Event) error
	ReceivedDeliveries(ctx context.Context, guids []string) (map[string]bool, error)
	OpenPullRequests(ctx context.Context, installationID int64) ([]store.PRRef, error)
	Maintain(ctx context.Context, rule store.MaintenanceRule, now time.Time, r store.Retention) (int64, error)
}

// Deps are what the activities need. Config must have had ReadSecrets
// called.
type Deps struct {
	Config *config.Config
	GitHub GitHub
	// Minter mints and revokes run tokens; the app's own client, holding
	// the key in memory, when nil (DESIGN-0001 OQ11).
	Minter    platform.Minter
	Temporal  Starter
	TaskQueue string
	Runner    *kube.Runner
	Metrics   Metrics
	Logger    *slog.Logger
	// RunLog receives every Renovate line with the correlation fields;
	// JSON on stdout when nil.
	RunLog  *slog.Logger
	Timings RunTimings
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Store records runs and decisions; nil when store.enabled is false.
	Store Recorder
	// Effects asks EffectWorkflow for a pass after a run changes a
	// repository's proposed updates; nil with effects off
	// (Capabilities.Effects).
	Effects EffectNotifier
	// Annotations reads what PlanRun generates package rules from; nil
	// with effects or security.annotate off (IMPL-0007 13.2).
	Annotations AnnotationReader
	// Policy reads what PlanRun decides a security policy from; nil with
	// the policy capability off (IMPL-0007 15.3).
	Policy PolicyReader
	// Assess asks AssessWorkflow for a pass after the reconcile synced
	// pull requests; nil with the assessment capability off (IMPL-0007
	// 16.6).
	Assess AssessNotifier
}

// AnnotationReader reads a repository's proposed updates with the
// advisories each fixes; *store.Store implements it.
type AnnotationReader interface {
	AnnotationUpdates(ctx context.Context, repoID int64) ([]effects.Proposed, error)
}

// Activities holds every boopd activity (DESIGN-0001 § Topology and
// packages). It is safe for concurrent use.
type Activities struct {
	cfg       *config.Config
	gh        GitHub
	minter    platform.Minter
	temporal  Starter
	taskQueue string
	runner    *kube.Runner
	metrics   Metrics
	log       *slog.Logger
	runLog    *slog.Logger
	timings   RunTimings
	now       func() time.Time
	store     Recorder
	effects   EffectNotifier
	annotate  AnnotationReader
	policy    PolicyReader
	assess    AssessNotifier

	mu       sync.Mutex
	appOf    map[int64]string // installation id -> app name, learned from listings
	presetID map[string]int64 // app name -> shared-preset repository id
	profiles *profiles.Resolver
}

// New builds the activities from deps.
func New(deps *Deps) *Activities {
	a := &Activities{
		cfg:       deps.Config,
		gh:        deps.GitHub,
		minter:    deps.Minter,
		temporal:  deps.Temporal,
		taskQueue: deps.TaskQueue,
		runner:    deps.Runner,
		metrics:   deps.Metrics,
		log:       deps.Logger,
		runLog:    deps.RunLog,
		timings:   deps.Timings.withDefaults(),
		now:       deps.Now,
		store:     deps.Store,
		effects:   deps.Effects,
		annotate:  deps.Annotations,
		policy:    deps.Policy,
		assess:    deps.Assess,
		appOf:     make(map[int64]string),
		presetID:  make(map[string]int64),
	}
	if a.gh == nil {
		a.gh = NewGitHub()
	}
	if a.metrics == nil {
		a.metrics = NopMetrics{}
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.runLog == nil {
		a.runLog = slog.New(slog.NewJSONHandler(os.Stdout, nil))
	}
	if a.now == nil {
		a.now = time.Now
	}
	return a
}

// app returns the configured app by name.
func (a *Activities) app(name string) (*config.App, error) {
	if app := a.cfg.App(name); app != nil {
		return app, nil
	}
	return nil, fmt.Errorf("no app %q in config", name)
}

// appFor returns the app an installation belongs to: the only app when
// one is configured, else the one whose listing included it. A worker
// that has not run discovery yet lists every app once to learn. An
// installation in no app's fresh listing is platform.ErrInstallationGone;
// a listing failure is its own error.
func (a *Activities) appFor(ctx context.Context, installationID int64) (*config.App, error) {
	if len(a.cfg.Apps) == 1 {
		return a.cfg.Apps[0], nil
	}
	if name, ok := a.knownApp(installationID); ok {
		return a.app(name)
	}
	for _, app := range a.cfg.Apps {
		if _, err := a.ListInstallations(ctx, &workflows.ListInstallationsInput{App: app.Name}); err != nil {
			return nil, err
		}
	}
	if name, ok := a.knownApp(installationID); ok {
		return a.app(name)
	}
	return nil, fmt.Errorf("installation %d is in no configured app's listing: %w", installationID, platform.ErrInstallationGone)
}

func (a *Activities) knownApp(installationID int64) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	name, ok := a.appOf[installationID]
	return name, ok
}

// installation returns the installation's client.
func (a *Activities) installation(ctx context.Context, installationID int64) (InstallationAPI, error) {
	app, err := a.appFor(ctx, installationID)
	if err != nil {
		return nil, err
	}
	return a.gh.Installation(app, installationID, a.cfg.Renovate.ConfigPaths)
}

func (a *Activities) remember(app string, installationID int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.appOf[installationID] = app
}

// ListInstallations lists the app's installations, filtered by the
// config allowlist, with each one's suspended flag; the workflow signals
// suspend to each installation's budget accordingly.
func (a *Activities) ListInstallations(ctx context.Context, in *workflows.ListInstallationsInput) ([]workflows.InstallationInfo, error) {
	app, err := a.app(in.App)
	if err != nil {
		return nil, err
	}
	api, err := a.gh.App(app)
	if err != nil {
		return nil, err
	}
	installs, err := api.ListInstallations(ctx)
	if err != nil {
		return nil, honourRetryAfter(fmt.Errorf("list installations of %s: %w", app.Name, err))
	}
	out := make([]workflows.InstallationInfo, 0, len(installs))
	for i := range installs {
		in := &installs[i]
		if len(app.Installations) > 0 && !slices.Contains(app.Installations, in.ID) {
			continue
		}
		a.remember(app.Name, in.ID)
		out = append(out, workflows.InstallationInfo{ID: in.ID, Account: in.Account, Suspended: in.Suspended()})
	}
	return out, nil
}

// minterFor is the Minter for app's runs.
func (a *Activities) minterFor(app *config.App) (platform.Minter, error) {
	if a.minter != nil {
		return a.minter, nil
	}
	return a.gh.App(app)
}

// RegisterScan registers the activities boopd-scan's worker runs for
// its scan Apps: discovery, the rate-limit read and the findings
// retention. Nothing here needs a Renovate App's key or the
// boopd_worker role.
func (a *Activities) RegisterScan(r Registry) {
	for name, fn := range map[string]any{
		workflows.ListInstallationsActivity:    a.ListInstallations,
		workflows.DiscoverInstallationActivity: a.DiscoverInstallation,
		workflows.ReadRateLimitActivity:        a.ReadRateLimit,
		workflows.MaintainFindingsActivity:     a.MaintainFindings,
		workflows.PlanScanActivity:             a.PlanScan,
	} {
		r.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
}

// Register registers every activity on r under its workflows package
// name. The budget activity registers separately (Budget.Register).
func (a *Activities) Register(r Registry) {
	for name, fn := range map[string]any{
		workflows.ListInstallationsActivity:     a.ListInstallations,
		workflows.DiscoverInstallationActivity:  a.DiscoverInstallation,
		workflows.CheckRepoActivity:             a.CheckRepo,
		workflows.ReadRateLimitActivity:         a.ReadRateLimit,
		workflows.RunRenovateActivity:           a.RunRenovate,
		workflows.PlanRunActivity:               a.PlanRun,
		workflows.ListHookDeliveriesActivity:    a.ListHookDeliveries,
		workflows.RecordRunActivity:             a.RecordRun,
		workflows.RecordEventsActivity:          a.RecordEvents,
		workflows.ReconcilePullRequestsActivity: a.ReconcilePullRequests,
		workflows.MaintainStoreActivity:         a.MaintainStore,
	} {
		r.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name})
	}
}
