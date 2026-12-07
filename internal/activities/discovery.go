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
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/internal/platform/github"
	"github.com/donaldgifford/boop/internal/workflows"
)

// Starter is the part of client.Client DiscoverInstallation uses.
type Starter interface {
	SignalWithStartWorkflow(ctx context.Context, workflowID, signalName string, signalArg any,
		options client.StartWorkflowOptions, workflow any, workflowArgs ...any) (client.WorkflowRun, error)
}

// reserveTick bounds a reserve sleep between heartbeats.
const reserveTick = 10 * time.Second

// DiscoverInstallation is one installation's whole discovery pass
// (DESIGN-0001 § DiscoveryWorkflow): page the repositories, probe each
// page for the config file, and SignalWithStart repo/github/<id> with
// discovered for every repository that has it. No repository list
// leaves the activity. It heartbeats {page, seen, onboarded} after each
// page, and a retry skips the pages its last heartbeat covered. Within a
// page it heartbeats after every probe query too, since a GraphQL probe
// that times out splits into many (INV-0002).
func (a *Activities) DiscoverInstallation(ctx context.Context, in *workflows.DiscoverInput) (*workflows.DiscoverSummary, error) {
	app, err := a.app(in.App)
	if err != nil {
		return nil, err
	}
	api, err := a.gh.Installation(app, in.InstallationID, a.cfg.Renovate.ConfigPaths)
	if err != nil {
		return nil, err
	}
	a.remember(app.Name, in.InstallationID)

	var resume workflows.DiscoverProgress
	if activity.HasHeartbeatDetails(ctx) {
		if err := activity.GetHeartbeatDetails(ctx, &resume); err != nil {
			resume = workflows.DiscoverProgress{}
		}
	}
	prog := resume
	sum := &workflows.DiscoverSummary{InstallationID: in.InstallationID}
	filter := platform.DiscoveryFilter{SkipForks: app.Discovery.SkipForks, SkipArchived: app.Discovery.SkipArchived}
	if in.Scan {
		filter = a.scanFilter()
	}
	err = api.DiscoverPages(ctx, filter, func(p github.Page) error {
		sum.Pages = p.Number
		if p.Number <= resume.Page {
			return nil
		}
		if err := a.awaitReserve(ctx, api, app, prog); err != nil {
			return err
		}
		// A page's probe can split into many queries; heartbeat after each
		// so the attempt outlives them. The progress is the last page's, so
		// a retry still resumes at this one.
		beat := func() { activity.RecordHeartbeat(ctx, prog) }
		var onboarded, cost int
		var err error
		if in.Scan {
			onboarded, err = a.discoverScanPage(ctx, app, in.InstallationID, p)
		} else {
			onboarded, cost, err = a.discoverPage(ctx, api, app, in.InstallationID, p, beat)
		}
		if err != nil {
			return err
		}
		sum.ProbeCost += cost
		prog = workflows.DiscoverProgress{Page: p.Number, Seen: prog.Seen + p.Seen, Onboarded: prog.Onboarded + onboarded}
		activity.RecordHeartbeat(ctx, prog)
		return nil
	})
	if err != nil {
		return nil, honourRetryAfter(fmt.Errorf("discover installation %d: %w", in.InstallationID, err))
	}
	sum.Seen, sum.Onboarded = prog.Seen, prog.Onboarded
	return sum, nil
}

// awaitReserve reads /rate_limit and, while a tracked resource is under
// the app's reserve, sleeps to its reset, heartbeating. Discovery takes
// no lease; its spend shows in the budget's next readings.
func (a *Activities) awaitReserve(ctx context.Context, api InstallationAPI, app *config.App, prog workflows.DiscoverProgress) error {
	for {
		r, err := api.ReadRateLimit(ctx)
		if err != nil {
			return fmt.Errorf("read rate limit: %w", err)
		}
		if core, ok := r.Resources[workflows.ResourceCore]; ok {
			api.SetDiscoveredLimit(core.Limit)
		}
		until, low := underReserve(r, app.Budget.ReserveFraction, a.now())
		if !low {
			return nil
		}
		a.log.InfoContext(ctx, "discovery under reserve, sleeping to reset", "app", app.Name, "until", until)
		for wait := until.Sub(a.now()); wait > 0; wait = until.Sub(a.now()) {
			t := time.NewTimer(min(wait, reserveTick))
			select {
			case <-ctx.Done():
				t.Stop()
				return ctx.Err()
			case <-t.C:
			}
			activity.RecordHeartbeat(ctx, prog)
		}
	}
}

// underReserve reports whether a tracked resource is under the reserve
// and the latest reset among those that are. A resource whose reset has
// passed has refilled, so it does not count.
func underReserve(r *workflows.Readings, fraction float64, now time.Time) (time.Time, bool) {
	var until time.Time
	for _, name := range workflows.TrackedResources {
		res, ok := r.Resources[name]
		if !ok || res.Limit <= 0 || !res.Reset.After(now) {
			continue
		}
		if float64(res.Remaining) < fraction*float64(res.Limit) && res.Reset.After(until) {
			until = res.Reset
		}
	}
	return until, !until.IsZero()
}

// discoverPage probes one page and signals every repository with a config
// file, counting each by its config outcome. The GraphQL probe runs beat
// after each query. It returns how many it signalled and the probe's
// cost.
func (a *Activities) discoverPage(ctx context.Context, api InstallationAPI, app *config.App,
	installationID int64, page github.Page, beat func(),
) (onboarded, cost int, err error) {
	repos := page.Repos
	if len(repos) == 0 {
		return 0, 0, nil
	}
	paths := a.cfg.Renovate.ConfigPaths
	var res *github.ProbeResult
	resource := workflows.ResourceGraphQL
	if app.Discovery.Probe == config.ProbeREST {
		resource = workflows.ResourceCore
		res, err = api.ProbeConfigREST(ctx, repos, paths)
	} else {
		res, err = api.ProbeConfig(ctx, repos, paths, beat)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("probe: %w", err)
	}
	a.metrics.ProbeCost(installationID, resource, res.Cost)
	a.metrics.ProbeSplits(installationID, res.Splits)
	a.metrics.ProbeFallbacks(installationID, res.Fallbacks)
	if res.Splits > 0 {
		a.log.InfoContext(ctx, "config probe timed out and split", "app", app.Name, "installation", installationID,
			"page", page.Number, "splits", res.Splits, "fallbacks", res.Fallbacks)
	}

	now := a.now()
	for i := range repos {
		repo := &repos[i]
		probe := res.Configs[repo.NodeID]
		switch {
		case !probe.Exists:
			a.metrics.ConfigProbed(installationID, ConfigAbsent)
			a.log.DebugContext(ctx, "no Renovate config, not onboarded", "app", app.Name, "repo", repo.Slug)
			continue
		case probe.ParseErr != nil:
			a.metrics.ConfigProbed(installationID, ConfigUnparsed)
			a.log.WarnContext(ctx, "Renovate config unparsed, onboarding without its extends",
				"app", app.Name, "repo", repo.Slug, "path", probe.Path, "error", probe.ParseErr)
		default:
			a.metrics.ConfigProbed(installationID, ConfigPresent)
		}
		if err := a.signalDiscovered(ctx, app, installationID, repo, &probe, now); err != nil {
			return onboarded, res.Cost, err
		}
		onboarded++
	}
	return onboarded, res.Cost, nil
}

// scanFilter is the scan onboarding rules' listing filter (DESIGN-0007
// § The scan App): archived repositories never, forks only with
// scans.include_forks.
func (a *Activities) scanFilter() platform.DiscoveryFilter {
	f := platform.DiscoveryFilter{SkipForks: true, SkipArchived: true}
	if s := a.cfg.Scans; s != nil {
		f.SkipForks = !s.IncludeForks
	}
	return f
}

// discoverScanPage signals each repository of a scan App's page that the
// onboarding rules keep to its ScanWorkflow. There is no config probe:
// every repository is scanned unless excluded. It returns how many it
// signalled.
func (a *Activities) discoverScanPage(ctx context.Context, app *config.App, installationID int64, page github.Page) (int, error) {
	onboarded := 0
	for i := range page.Repos {
		repo := &page.Repos[i]
		if s := a.cfg.Scans; s != nil && s.Excluded(repo.Slug) {
			a.log.DebugContext(ctx, "excluded from scanning", "app", app.Name, "repo", repo.Slug)
			continue
		}
		sig := workflows.ScanDiscovered{
			App: app.Name, InstallationID: installationID, Slug: repo.Slug, DefaultBranch: repo.DefaultBranch,
		}
		state := &workflows.ScanState{
			Platform: workflows.Platform, RepoID: repo.ID, Slug: repo.Slug, DefaultBranch: repo.DefaultBranch,
		}
		id := workflows.ScanWorkflowID(repo.ID)
		opts := client.StartWorkflowOptions{ID: id, TaskQueue: a.taskQueue}
		if _, err := a.temporal.SignalWithStartWorkflow(ctx, id, workflows.DiscoveredSignal, sig, opts,
			workflows.ScanWorkflowName, state); err != nil {
			return onboarded, fmt.Errorf("signal %s: %w", id, err)
		}
		onboarded++
	}
	return onboarded, nil
}

// signalDiscovered starts repo/github/<id> if it is not running and
// sends it discovered.
func (a *Activities) signalDiscovered(ctx context.Context, app *config.App, installationID int64,
	repo *platform.Repository, probe *github.ConfigProbe, now time.Time,
) error {
	extends := probe.Extends
	sig := workflows.Discovered{
		Slug:              repo.Slug,
		DefaultBranch:     repo.DefaultBranch,
		InstallationID:    installationID,
		DiscoveryInterval: app.Discovery.Every,
		Extends:           extends,
		Record:            a.store != nil,
		OwnApproval:       probe.OwnApproval,
	}
	state := &workflows.RepoState{
		Platform:          workflows.Platform,
		RepoID:            repo.ID,
		Slug:              repo.Slug,
		DefaultBranch:     repo.DefaultBranch,
		InstallationID:    installationID,
		DiscoveryInterval: app.Discovery.Every,
		Extends:           extends,
		LastSeen:          now,
		OwnApproval:       probe.OwnApproval,
	}
	id := workflows.RepoWorkflowID(repo.ID)
	opts := client.StartWorkflowOptions{ID: id, TaskQueue: a.taskQueue}
	if _, err := a.temporal.SignalWithStartWorkflow(ctx, id, workflows.DiscoveredSignal, sig, opts, workflows.RepoWorkflowName, state); err != nil {
		return fmt.Errorf("signal %s: %w", id, err)
	}
	return nil
}
