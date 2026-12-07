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
	"errors"
	"fmt"
	"sync"

	"go.temporal.io/sdk/temporal"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/internal/platform/github"
	"github.com/donaldgifford/boop/internal/workflows"
)

// AppAPI is what the activities need from the App-level client.
type AppAPI interface {
	ListInstallations(ctx context.Context) ([]platform.Installation, error)
	ListHookDeliveries(ctx context.Context, cursor string, perPage int) ([]github.HookDelivery, string, error)
	platform.Minter
}

// InstallationAPI is what the activities need from an installation's
// client.
type InstallationAPI interface {
	DiscoverPages(ctx context.Context, filter platform.DiscoveryFilter, fn func(github.Page) error) error
	ProbeConfig(ctx context.Context, repos []platform.Repository, paths []string, onQuery func()) (*github.ProbeResult, error)
	ProbeConfigREST(ctx context.Context, repos []platform.Repository, paths []string) (*github.ProbeResult, error)
	ReadRateLimit(ctx context.Context) (*workflows.Readings, error)
	CheckRepo(ctx context.Context, repoID int64) (*github.RepoCheck, error)
	RepoIDBySlug(ctx context.Context, slug string) (int64, error)
	ListTree(ctx context.Context, repoID int64, ref string) (*github.Tree, error)
	RepoPrivate(ctx context.Context, repoID int64) (bool, error)
	SearchOpenBotPRs(ctx context.Context, appSlug, account string) (*github.PRSearch, error)
	SearchOpenBotIssues(ctx context.Context, appSlug, account string) (*github.IssueSearch, error)
	GetPullRequest(ctx context.Context, repoID int64, number int) (*github.PullRequest, error)
	SetDiscoveredLimit(limit int)
}

// RateReader reads /rate_limit with a run's own token.
type RateReader interface {
	ReadRateLimit(ctx context.Context) (*workflows.Readings, error)
}

// GitHub builds the clients the activities use.
type GitHub interface {
	App(app *config.App) (AppAPI, error)
	Installation(app *config.App, installationID int64, configPaths []string) (InstallationAPI, error)
	// Forget drops the cached installation client, so the next call
	// mints a fresh token.
	Forget(installationID int64)
	Token(app *config.App, token string) (RateReader, error)
}

// NewGitHub returns the GitHub clients over the real API. App and
// installation clients are cached: an installation client keeps its
// token until it nears expiry, so activities do not mint one per call.
func NewGitHub() GitHub {
	return &ghClients{apps: make(map[string]*github.AppClient), installs: make(map[int64]*github.Client)}
}

type ghClients struct {
	mu       sync.Mutex
	apps     map[string]*github.AppClient
	installs map[int64]*github.Client
}

func (g *ghClients) App(app *config.App) (AppAPI, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.apps[app.Name]; ok {
		return c, nil
	}
	c, err := github.NewAppClient(app.AppID, app.PrivateKey.Bytes(), baseURL(app))
	if err != nil {
		return nil, fmt.Errorf("app %s: %w", app.Name, err)
	}
	g.apps[app.Name] = c
	return c, nil
}

func (g *ghClients) Installation(app *config.App, installationID int64, configPaths []string) (InstallationAPI, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if c, ok := g.installs[installationID]; ok {
		return c, nil
	}
	c, err := github.NewWithApp(github.AppAuth{
		AppID:          app.AppID,
		InstallationID: installationID,
		PEM:            app.PrivateKey.Bytes(),
		BaseURL:        baseURL(app),
	}, github.WithConfigPaths(configPaths))
	if err != nil {
		return nil, fmt.Errorf("installation %d: %w", installationID, err)
	}
	g.installs[installationID] = c
	return c, nil
}

func (g *ghClients) Forget(installationID int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.installs, installationID)
}

func (*ghClients) Token(app *config.App, token string) (RateReader, error) {
	c, err := github.NewWithToken(github.TokenAuth{Token: token, BaseURL: baseURL(app)})
	if err != nil {
		return nil, fmt.Errorf("token client: %w", err)
	}
	return c, nil
}

// baseURL is the app's endpoint with the trailing slash go-github wants.
func baseURL(app *config.App) string {
	if app.Endpoint == "" || app.Endpoint[len(app.Endpoint)-1] == '/' {
		return app.Endpoint
	}
	return app.Endpoint + "/"
}

// honourRetryAfter turns a GitHub rate limit that names its wait into an
// ApplicationError whose NextRetryDelay is that wait, so Temporal's next
// attempt waits as long as GitHub asked instead of the retry policy's
// backoff. A retry inside a secondary limit's window fails again and can
// extend it (#16). Any other error, and a rate limit without a wait, is
// returned unchanged; the error stays retryable either way.
func honourRetryAfter(err error) error {
	rl, ok := errors.AsType[*platform.RateLimitedError](err)
	if !ok || rl.RetryAfter <= 0 {
		return err
	}
	// The message stays short: Error() appends the type and the cause,
	// which already names the activity and the wait.
	return temporal.NewApplicationErrorWithOptions("github rate limit", workflows.ErrTypeGitHubRateLimited,
		temporal.ApplicationErrorOptions{NextRetryDelay: rl.RetryAfter, Cause: err})
}
