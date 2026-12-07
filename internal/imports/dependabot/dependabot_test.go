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

package dependabot_test

import (
	"log/slog"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/dependabot"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// Pull lists every open alert of each repository the scan App reaches,
// through the App against the fake GitHub, and writes one complete
// document per repository: one with no alerts too, so its findings
// resolve, and none for a repository with alerts turned off or an
// archived one (IMPL-0007 11.4, 11.5).
func TestPull_AgainstFake(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.SetInstallations(fakegithub.Installation{ID: 20, Account: "acme"}, fakegithub.Installation{ID: 21, Account: "gone", Suspended: true})
	gh.SetRepos(
		fakegithub.Repo{ID: 701, NodeID: "R_701", Slug: "acme/site", DefaultBranch: "main"},
		fakegithub.Repo{ID: 702, NodeID: "R_702", Slug: "acme/api", DefaultBranch: "main"},
		fakegithub.Repo{ID: 703, NodeID: "R_703", Slug: "acme/off", DefaultBranch: "main"},
		fakegithub.Repo{ID: 704, NodeID: "R_704", Slug: "acme/old", DefaultBranch: "main", Archived: true},
	)
	gh.SetDependabotAlerts("acme/api",
		fakegithub.DependabotAlert{
			Number: 1, Ecosystem: "npm", Package: "lodash", Manifest: "package-lock.json", GHSA: "GHSA-35jh-r3h4-6jhm",
			CVE: "CVE-2021-23337", Summary: "Command Injection in lodash", Severity: "high", Range: "< 4.17.21", Patched: "4.17.21",
		},
		fakegithub.DependabotAlert{Number: 2, State: "dismissed", Ecosystem: "npm", Package: "x", GHSA: "GHSA-aaaa-bbbb-cccc"},
	)
	gh.SetDependabotAlerts("acme/old", fakegithub.DependabotAlert{Number: 1, Ecosystem: "npm", Package: "y", GHSA: "GHSA-dddd-eeee-ffff"})
	gh.SetDependabotDisabled("acme/off")
	app := &config.App{
		Name: "boop-scan", AppID: 2, Role: config.RoleScan, Endpoint: gh.BaseURL(), PrivateKey: config.NewSecret(gh.PEM),
		Discovery: config.Discovery{SkipArchived: true, SkipForks: true},
	}
	at := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	a := dependabot.New(dependabot.NewGitHub(app), slog.New(slog.DiscardHandler))
	a.Now = func() time.Time { return at }

	docs, next, err := a.Pull(t.Context(), "")
	if err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if next != "2026-12-06T12:00:00Z" || len(docs) != 2 {
		t.Fatalf("Pull = %d documents, cursor %q; want acme/site and acme/api", len(docs), next)
	}
	got := map[int64]*imports.Document{}
	for i := range docs {
		d, err := a.Decode(docs[i].Body)
		if err != nil {
			t.Fatalf("Decode %d: %v", docs[i].RepoID, err)
		}
		if docs[i].Cursor != next {
			t.Errorf("document %d cursor %q", docs[i].RepoID, docs[i].Cursor)
		}
		got[docs[i].RepoID] = d
	}
	site, api := got[701], got[702]
	if site == nil || !site.Full || site.SubjectRepo != "acme/site" || len(site.Findings) != 0 {
		t.Errorf("acme/site = %+v, want a full document with no findings", site)
	}
	if api == nil || !api.Full || api.SubjectRepoID != 702 || len(api.Findings) != 1 || api.Findings[0].AdvisoryID != "CVE-2021-23337" ||
		api.Findings[0].PURL != "pkg:npm/lodash" || api.Findings[0].FixedVersions[0] != "4.17.21" {
		t.Errorf("acme/api = %+v", api)
	}
}
