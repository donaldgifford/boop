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

// Package dependabot is the github-dependabot pull source (DESIGN-0008
// § The adapter interface, IMPL-0007 11.4): through a scan App, which
// must hold "Dependabot alerts: read" (the vulnerability_alerts
// permission; DESIGN-0007 § The scan App), it lists every open
// Dependabot alert of each repository the App's installations reach and
// writes one document per repository. The document is every open alert,
// so it is full: an alert Dependabot closes resolves its finding on the
// next pull. A repository with Dependabot alerts turned off, or that the
// token cannot see, is skipped and writes nothing.
package dependabot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/internal/platform/github"
)

// Name is the adapter's name in boopd.hcl.
const Name = config.AdapterDependabot

// Repo is one repository an installation reaches.
type Repo struct {
	ID   int64
	Slug string
}

// GitHub is what the source reads through the scan App.
type GitHub interface {
	// Installations are the App's installations to read, the allowlist
	// applied and suspended ones left out.
	Installations(ctx context.Context) ([]int64, error)
	// Repos are the repositories an installation reaches, archived ones
	// left out.
	Repos(ctx context.Context, installationID int64) ([]Repo, error)
	// Alerts are a repository's open alerts as GitHub serves them.
	Alerts(ctx context.Context, installationID int64, slug string) ([]json.RawMessage, error)
}

// Adapter is the github-dependabot source: Pull lists alerts, Decode is
// the github-dependabot format decoder.
type Adapter struct {
	gh GitHub
	// Now is the cursor's clock; time.Now when nil.
	Now    func() time.Time
	Logger *slog.Logger
}

// New is the source over gh.
func New(gh GitHub, logger *slog.Logger) *Adapter {
	if logger == nil {
		logger = slog.Default()
	}
	return &Adapter{gh: gh, Logger: logger}
}

// Name is "github-dependabot".
func (*Adapter) Name() string { return Name }

// Decode is the github-dependabot format decoder.
func (*Adapter) Decode(body []byte) (*imports.Document, error) {
	d, err := decode.DecodeDependabot(bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	return d.Document(), nil
}

// Pull lists the open alerts of every repository the App reaches and
// returns one complete document per repository, with Raw.RepoID set, in
// installation and repository order. GitHub has no cursor to page all
// repositories' alerts by, so every pass lists them again; the cursor
// is the time of the pass.
func (a *Adapter) Pull(ctx context.Context, _ string) ([]imports.Raw, string, error) {
	installs, err := a.gh.Installations(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("dependabot: installations: %w", err)
	}
	next := a.now().UTC().Format(time.RFC3339)
	var out []imports.Raw
	for _, inst := range installs {
		repos, err := a.gh.Repos(ctx, inst)
		if err != nil {
			return nil, "", fmt.Errorf("dependabot: repositories of installation %d: %w", inst, err)
		}
		for _, r := range repos {
			alerts, err := a.gh.Alerts(ctx, inst, r.Slug)
			if errors.Is(err, platform.ErrUnauthorized) || errors.Is(err, platform.ErrNotFound) {
				a.Logger.Info("dependabot alerts unavailable; skipped", "repo", r.Slug, "error", err)
				continue
			}
			if err != nil {
				return nil, "", fmt.Errorf("dependabot: alerts of %s: %w", r.Slug, err)
			}
			body, err := Document(r, alerts)
			if err != nil {
				return nil, "", err
			}
			out = append(out, imports.Raw{Body: body, RepoID: r.ID, Cursor: next})
		}
	}
	return out, next, nil
}

// Document is the github-dependabot document of every open alert of a
// repository.
func Document(r Repo, alerts []json.RawMessage) ([]byte, error) {
	if alerts == nil {
		alerts = []json.RawMessage{}
	}
	body, err := json.Marshal(struct {
		Repository decode.DependabotRepo `json:"repository"`
		Complete   bool                  `json:"complete"`
		Alerts     []json.RawMessage     `json:"alerts"`
	}{decode.DependabotRepo{ID: r.ID, FullName: r.Slug}, true, alerts})
	if err != nil {
		return nil, fmt.Errorf("dependabot: encode the document of %s: %w", r.Slug, err)
	}
	return body, nil
}

func (a *Adapter) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// NewGitHub is GitHub over the scan App's API: its installations through
// the App, each installation's repositories and alerts with an
// installation token, which carries the App's permissions. The App's
// installations allowlist and its discovery's skip_archived and
// skip_forks apply, as they do to scans.
func NewGitHub(app *config.App) GitHub {
	return &appGitHub{app: app, clients: map[int64]*github.Client{}}
}

type appGitHub struct {
	app     *config.App
	clients map[int64]*github.Client
}

func (g *appGitHub) base() string {
	if e := g.app.Endpoint; e != "" && !strings.HasSuffix(e, "/") {
		return e + "/"
	}
	return g.app.Endpoint
}

func (g *appGitHub) Installations(ctx context.Context) ([]int64, error) {
	c, err := github.NewAppClient(g.app.AppID, g.app.PrivateKey.Bytes(), g.base())
	if err != nil {
		return nil, fmt.Errorf("app %s: %w", g.app.Name, err)
	}
	all, err := c.ListInstallations(ctx)
	if err != nil {
		return nil, err
	}
	var out []int64
	for i := range all {
		in := &all[i]
		if in.Suspended() || (len(g.app.Installations) > 0 && !slices.Contains(g.app.Installations, in.ID)) {
			continue
		}
		out = append(out, in.ID)
	}
	return out, nil
}

func (g *appGitHub) client(installationID int64) (*github.Client, error) {
	if c, ok := g.clients[installationID]; ok {
		return c, nil
	}
	c, err := github.NewWithApp(github.AppAuth{
		AppID: g.app.AppID, InstallationID: installationID, PEM: g.app.PrivateKey.Bytes(), BaseURL: g.base(),
	})
	if err != nil {
		return nil, fmt.Errorf("installation %d: %w", installationID, err)
	}
	g.clients[installationID] = c
	return c, nil
}

func (g *appGitHub) Repos(ctx context.Context, installationID int64) ([]Repo, error) {
	c, err := g.client(installationID)
	if err != nil {
		return nil, err
	}
	var out []Repo
	filter := platform.DiscoveryFilter{SkipArchived: g.app.Discovery.SkipArchived, SkipForks: g.app.Discovery.SkipForks}
	err = c.DiscoverPages(ctx, filter, func(p github.Page) error {
		for _, r := range p.Repos {
			out = append(out, Repo{ID: r.ID, Slug: r.Slug})
		}
		return nil
	})
	return out, err
}

func (g *appGitHub) Alerts(ctx context.Context, installationID int64, slug string) ([]json.RawMessage, error) {
	c, err := g.client(installationID)
	if err != nil {
		return nil, err
	}
	owner, name, _ := strings.Cut(slug, "/")
	return c.ListDependabotAlerts(ctx, owner, name)
}
