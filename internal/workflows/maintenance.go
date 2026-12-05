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

package workflows

import (
	"go.temporal.io/sdk/workflow"
)

// findingsRetentionVersion gates the findings rules, so a pass that
// started before them replays as it ran.
const findingsRetentionVersion = "findings-retention"

// StoreMaintenanceWorkflow is one daily retention pass (DESIGN-0004 §
// Retention), started by the store-maintenance Schedule when
// store.enabled: each of MaintenanceRules in turn, as of the workflow's
// start, then, when in names boopd-scan's queue, each of
// FindingsMaintenanceRules there (DESIGN-0006 § Retention). A failed
// rule is logged and counted; the others still run, and the next day's
// pass catches up.
func StoreMaintenanceWorkflow(ctx workflow.Context, in *StoreMaintenanceInput) (*StoreMaintenanceResult, error) {
	log := workflow.GetLogger(ctx)
	now := workflow.Now(ctx)
	out := &StoreMaintenanceResult{}
	run := func(actx workflow.Context, activity, rule string) {
		var res MaintainStoreResult
		err := workflow.ExecuteActivity(actx, activity, &MaintainStoreInput{Rule: rule, Now: now}).Get(ctx, &res)
		if err != nil {
			out.Failed++
			log.Warn("store maintenance rule failed", "rule", rule, "error", err)
			return
		}
		out.Rules = append(out.Rules, res)
	}

	for _, rule := range MaintenanceRules {
		run(maintainOptions(ctx), MaintainStoreActivity, rule)
	}
	if workflow.GetVersion(ctx, findingsRetentionVersion, workflow.DefaultVersion, 1) == 1 &&
		in != nil && in.FindingsQueue != "" {
		for _, rule := range FindingsMaintenanceRules {
			run(maintainFindingsOptions(ctx, in.FindingsQueue), MaintainFindingsActivity, rule)
		}
	}
	log.Info("store maintenance", "rules", out.Rules, "failed", out.Failed)
	return out, nil
}
