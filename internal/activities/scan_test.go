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

package activities_test

import (
	"errors"
	"testing"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// twoScanApps is a fake GitHub with two scan Apps over one repository:
// scan-a's installation 1 and scan-b's installation 20.
func twoScanApps(t *testing.T) (*fakegithub.Server, *testsuite.TestActivityEnvironment) {
	t.Helper()
	gh := fakegithub.New(t)
	gh.AddApp(fakegithub.App{ID: 2, Installations: []fakegithub.Installation{{ID: 20, Account: "acme"}}})
	gh.SetRepos(fakegithub.Repo{ID: 7, Slug: "acme/api", DefaultBranch: "main"})
	app := func(name string, id int64) *config.App {
		return &config.App{Name: name, AppID: id, Role: config.RoleScan, Endpoint: gh.BaseURL(), PrivateKey: config.NewSecret(gh.PEM)}
	}
	cfg := &config.Config{
		Apps:  []*config.App{app("scan-a", 1), app("scan-b", 2)},
		Scans: &config.Scans{Settle: time.Minute, MinInterval: 15 * time.Minute, Cadence: 168 * time.Hour},
		Runners: []*config.Runner{
			{Name: "syft", Phase: config.PhaseTree},
			{Name: "grype", Phase: config.PhaseMatch, DB: &config.RunnerDB{CheckEvery: time.Hour}},
		},
	}
	acts := activities.New(&activities.Deps{Config: cfg, TaskQueue: workflows.ScanTaskQueue})
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	acts.RegisterScan(env)
	return gh, env
}

var bothReach = &workflows.PlanScanInput{RepoID: 7, Installations: []workflows.ScanInstallation{
	{App: "scan-a", InstallationID: 1}, {App: "scan-b", InstallationID: 20},
}}

func planScan(t *testing.T, env *testsuite.TestActivityEnvironment, in *workflows.PlanScanInput) (*workflows.ScanPlan, error) {
	t.Helper()
	val, err := env.ExecuteActivity(workflows.PlanScanActivity, in)
	if err != nil {
		return nil, err
	}
	var plan workflows.ScanPlan
	return &plan, val.Get(&plan)
}

// With two scan Apps over one repository and one out of budget, the
// scan runs on the other (IMPL-0007 5.12).
func TestPlanScan_TakesTheMostBudgetLeft(t *testing.T) {
	t.Parallel()
	for name, exhausted := range map[string]int64{"scan-a exhausted": 1, "scan-b exhausted": 20} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gh, env := twoScanApps(t)
			gh.SetInstallationRate(exhausted, "core", fakegithub.Rate{Limit: 5000, Remaining: 0, Reset: time.Now().Add(time.Hour)})
			plan, err := planScan(t, env, bothReach)
			if err != nil {
				t.Fatalf("PlanScan: %v", err)
			}
			if plan.InstallationID == exhausted || plan.Remaining != 4900 {
				t.Errorf("plan = %+v, want the installation that is not exhausted", plan)
			}
		})
	}
}

// An installation of an App no longer configured is passed over; with
// none left the plan fails without retrying.
func TestPlanScan_NoConfiguredApp(t *testing.T) {
	t.Parallel()
	_, env := twoScanApps(t)
	plan, err := planScan(t, env, &workflows.PlanScanInput{RepoID: 7, Installations: []workflows.ScanInstallation{
		{App: "gone", InstallationID: 9}, {App: "scan-b", InstallationID: 20},
	}})
	if err != nil || plan.App != "scan-b" {
		t.Fatalf("plan = %+v, %v; want scan-b", plan, err)
	}
	_, err = planScan(t, env, &workflows.PlanScanInput{RepoID: 7, Installations: []workflows.ScanInstallation{{App: "gone", InstallationID: 9}}})
	var appErr *temporal.ApplicationError
	if !errors.As(err, &appErr) || appErr.Type() != activities.ErrTypeNoScanInstallation || !appErr.NonRetryable() {
		t.Errorf("err = %v, want a non-retryable %s", err, activities.ErrTypeNoScanInstallation)
	}
}

// The plan carries the scans block's timings, and with no installation
// only those: ScanWorkflow asks for them before any installation
// reaches the repository.
func TestPlanScan_Timings(t *testing.T) {
	t.Parallel()
	_, env := twoScanApps(t)
	for name, in := range map[string]*workflows.PlanScanInput{"plan": bothReach, "timings only": {RepoID: 7}} {
		plan, err := planScan(t, env, in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if plan.Settle != time.Minute || plan.MinInterval != 15*time.Minute || plan.Cadence != 168*time.Hour {
			t.Errorf("%s: plan = %+v, want the scans block's timings", name, plan)
		}
		if len(plan.MatchRunners) != 1 || plan.MatchRunners[0] != "grype" {
			t.Errorf("%s: match runners = %v", name, plan.MatchRunners)
		}
		if name == "timings only" && plan.InstallationID != 0 {
			t.Errorf("timings only planned installation %d", plan.InstallationID)
		}
	}
}
