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

package github_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/donaldgifford/boop/internal/platform"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// ListDependabotAlerts follows GitHub's after cursor across pages, keeps
// only open alerts, returns each as GitHub served it, and classifies a
// repository with alerts turned off as unauthorized (IMPL-0007 11.4).
func TestListDependabotAlerts_AgainstFake(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.SetRepos(
		fakegithub.Repo{ID: 1, NodeID: "R_1", Slug: "acme/api", DefaultBranch: "main"},
		fakegithub.Repo{ID: 2, NodeID: "R_2", Slug: "acme/site", DefaultBranch: "main"},
	)
	alerts := make([]fakegithub.DependabotAlert, 0, 151)
	for n := 1; n <= 150; n++ {
		alerts = append(alerts, fakegithub.DependabotAlert{
			Number: n, Ecosystem: "npm", Package: "lodash", GHSA: "GHSA-35jh-r3h4-6jhm", Severity: "high",
		})
	}
	alerts = append(alerts, fakegithub.DependabotAlert{Number: 151, State: "fixed", Ecosystem: "npm", Package: "x", GHSA: "GHSA-aaaa-bbbb-cccc"})
	gh.SetDependabotAlerts("acme/api", alerts...)
	gh.SetDependabotDisabled("acme/site")
	c := appClient(t, gh)

	got, err := c.ListDependabotAlerts(t.Context(), "acme", "api")
	if err != nil {
		t.Fatalf("ListDependabotAlerts: %v", err)
	}
	if len(got) != 150 || gh.DependabotReads() != 2 {
		t.Fatalf("%d alerts over %d pages, want 150 over 2", len(got), gh.DependabotReads())
	}
	var last struct {
		Number int    `json:"number"`
		State  string `json:"state"`
	}
	if err := json.Unmarshal(got[149], &last); err != nil || last.Number != 150 || last.State != "open" {
		t.Errorf("last alert = %+v, %v", last, err)
	}
	if _, err := c.ListDependabotAlerts(t.Context(), "acme", "site"); !errors.Is(err, platform.ErrUnauthorized) {
		t.Errorf("alerts turned off: %v, want ErrUnauthorized", err)
	}
}
