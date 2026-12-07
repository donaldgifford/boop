//go:build e2e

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

package e2e

import (
	"context"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/workflows"
)

// The fixture repository of TestRenovate_PolicyGateDryRun: three npm
// dependencies pinned well behind, and a repository config with its own
// prConcurrentLimit of 1 and its own package rule.
const (
	policyPackageJSON  = `{"name":"boop-policy-fixture","version":"1.0.0","dependencies":{"lodash":"4.17.20","minimist":"1.2.5","ms":"2.0.0"}}`
	policyRenovateJSON = `{"prConcurrentLimit":1,"packageRules":[{"matchManagers":["npm"],"addLabels":["repo-own"]}]}`
)

// policyBranch is what Renovate resolved for one branch.
type policyBranch struct {
	approval     *bool
	limit        int
	priority     *int
	labels       []string
	dependencies []string
}

// TestRenovate_PolicyGateDryRun runs the chart's pinned Renovate, in dry
// run on its local platform, over a fixture repository with more
// candidates than slots, under the config a gate policy sends
// (IMPL-0007 15.11, INV-0007). The first run, without a policy, gives
// each update's values. boopd's slot arithmetic then releases the
// critical fix and the routine update into two slots and holds the high
// fix; the second run sends the gate and the release rules in the
// global config and prConcurrentLimit in force. Renovate's resolved
// branch configs show: the released branches without approval, the
// held one needing it, the forced limit beating the repository's own
// prConcurrentLimit of 1, the critical fix's priority, and the
// repository's own package rule on every branch. The local platform
// opens no pull requests and has no dashboard, so what reaches GitHub
// (pull requests for the release set, Pending Approval for the rest, a
// tick) is not exercised here. It pulls from the npm registry, so it
// runs only with BOOPD_E2E_RENOVATE=1 (`just e2e-renovate`).
func TestRenovate_PolicyGateDryRun(t *testing.T) {
	if os.Getenv("BOOPD_E2E_RENOVATE") != "1" {
		t.Skip("BOOPD_E2E_RENOVATE=1 runs the pinned Renovate in dry run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	image := chartRenovateImage(t)
	repo := gitFixture(t, map[string]string{"package.json": policyPackageJSON, "renovate.json": policyRenovateJSON})

	// Run 1: no policy. The repository's own limit and rule apply and
	// nothing needs approval.
	first := runRenovateLocal(ctx, t, image, repo, policyRunConfig(t, nil, nil))
	ups := reportUpdates(t, first)
	lodash, minimist, ms := ups["lodash"], ups["minimist"], ups["ms"]
	if lodash.NewValue == "" || minimist.NewValue == "" || ms.NewValue == "" {
		t.Fatalf("report updates = %+v, want lodash, minimist and ms", ups)
	}
	for name, b := range policyBranches(t, first) {
		if (b.approval != nil && *b.approval) || b.limit != 1 {
			t.Errorf("run 1: %s = %+v, want no approval and the repository's limit 1", name, b)
		}
	}

	// The plan: lodash fixes a critical, minimist a high, ms nothing;
	// two slots, one kept for routine, one overflow for kev and critical.
	lodash.Fixes = []effects.Fix{{AdvisoryID: "CVE-0000-00001", Severity: findings.SeverityCritical}}
	minimist.Fixes = []effects.Fix{{AdvisoryID: "CVE-0000-00002", Severity: findings.SeverityHigh}}
	updates := []effects.Proposed{lodash, minimist, ms}
	fix := func(u *effects.Proposed) []policy.Fix {
		out := make([]policy.Fix, 0, len(u.Fixes))
		for _, f := range u.Fixes {
			out = append(out, policy.Fix{AdvisoryID: f.AdvisoryID, Severity: f.Severity})
		}
		return out
	}
	cands := make([]policy.Candidate, 0, len(updates))
	for i := range updates {
		cands = append(cands, policy.Candidate{Branch: updates[i].Branch, Fixes: fix(&updates[i])})
	}
	settings := policy.Settings{Slots: 2, ReservedRoutine: 1, Overflow: 1, MinTier: policy.TierLow, EPSSPromote: 0.5, IntroducesDemote: true}
	plan := policy.Decide(cands, &settings)
	released := plan.ReleasedBranches()
	if !slices.Equal(released, []string{lodash.Branch, ms.Branch}) || len(plan.Held) != 1 || plan.Held[0].Branch != minimist.Branch {
		t.Fatalf("plan = %+v, want lodash and ms released and minimist held", plan)
	}
	rules := config.PolicyRules(updates, plan.Released, true)
	gate, force := config.PolicyOptions(&workflows.RunPolicy{
		Name: "gated", Mode: "gate", Gate: true, PRConcurrentLimit: settings.Slots + settings.Overflow, DisableAlerts: true,
		Released: released,
	})

	// Run 2: the gate policy's config.
	second := runRenovateLocal(ctx, t, image, repo, policyRunConfig(t, config.RuleOptions(rules), &jobspec.BuildInput{
		PolicyGate: gate, ForceOptions: force,
	}))
	got := policyBranches(t, second)
	l, m, s := got["lodash"], got["minimist"], got["ms"]
	if l == nil || m == nil || s == nil {
		t.Fatalf("run 2 branches = %+v, want lodash, minimist and ms", got)
	}
	t.Logf("rules %+v\nlodash %+v\nminimist %+v\nms %+v", rules, *l, *m, *s)
	for name, b := range map[string]*policyBranch{"lodash": l, "ms": s} {
		if b.approval == nil || *b.approval {
			t.Errorf("%s approval = %v, want released (false)", name, b.approval)
		}
	}
	if m.approval == nil || !*m.approval {
		t.Errorf("minimist approval = %v, want held (true)", m.approval)
	}
	for name, b := range got {
		if b.limit != settings.Slots+settings.Overflow {
			t.Errorf("%s prConcurrentLimit = %d, want the forced %d over the repository's 1", name, b.limit, settings.Slots+settings.Overflow)
		}
		if !slices.Contains(b.labels, "repo-own") {
			t.Errorf("%s labels = %v, want the repository's own repo-own", name, b.labels)
		}
	}
	if want := policy.TierCritical.Priority(); l.priority == nil || *l.priority != want {
		t.Errorf("lodash prPriority = %v, want %d", l.priority, want)
	}
	if s.priority != nil {
		t.Errorf("ms prPriority = %d, want none for routine", *s.priority)
	}
}

// policyRunConfig is the RENOVATE_CONFIG jobspec builds for an App with
// no global config, the default profile, rules and, from extra, a
// policy's gate and forced options.
func policyRunConfig(t *testing.T, rules []any, extra *jobspec.BuildInput) string {
	t.Helper()
	in := &jobspec.BuildInput{
		Namespace: "boopd", Image: "renovate", Repo: jobspec.Repo{ID: 1, Slug: "local"},
		Profile: jobspec.Profile{Name: "default"}, TokenSecret: "run-1-0", PackageRules: rules,
	}
	if extra != nil {
		in.PolicyGate, in.ForceOptions = extra.PolicyGate, extra.ForceOptions
	}
	env, err := jobspec.BuildEnv(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range env {
		if e.Name == "RENOVATE_CONFIG" {
			return e.Value
		}
	}
	return ""
}

// policyBranches reads the trace log's branch configs, keyed by the
// dependency of each branch's upgrades.
func policyBranches(t *testing.T, lines []map[string]any) map[string]*policyBranch {
	t.Helper()
	var branches []struct {
		Approval  *bool    `json:"dependencyDashboardApproval"`
		Limit     int      `json:"prConcurrentLimit"`
		Priority  *int     `json:"prPriority"`
		Labels    []string `json:"labels"`
		AddLabels []string `json:"addLabels"`
		Upgrades  []struct {
			DepName string `json:"depName"`
		} `json:"upgrades"`
	}
	if !decodeLine(lines, "branches", "branches", &branches) {
		t.Fatal("no branches line in the trace log")
	}
	out := map[string]*policyBranch{}
	for _, b := range branches {
		pb := &policyBranch{
			approval: b.Approval, limit: b.Limit, priority: b.Priority,
			labels: append(slices.Clone(b.Labels), b.AddLabels...),
		}
		for _, u := range b.Upgrades {
			pb.dependencies = append(pb.dependencies, u.DepName)
			out[u.DepName] = pb
		}
	}
	return out
}
