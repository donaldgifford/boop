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
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Match activity options. CheckVulnDB downloads the database; a match
// pass runs its batches in turn, heartbeating through each Job.
const (
	VulnDBStartToClose = 20 * time.Minute
	MatchStartToClose  = 3 * time.Hour
	MatchHeartbeat     = 2 * time.Minute
)

func vulnDBOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: VulnDBStartToClose,
		HeartbeatTimeout:    MatchHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2, NonRetryableErrorTypes: []string{ErrTypeNoDBRunner}},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func matchOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: MatchStartToClose,
		HeartbeatTimeout:    MatchHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 2, NonRetryableErrorTypes: []string{ErrTypeNoDBRunner}},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

// ErrTypeNoDBRunner is CheckVulnDB's and MatchSBOMs' non-retryable error
// type for a runner that is not a configured match runner with a
// database.
const ErrTypeNoDBRunner = "NoDBRunner"

// MatchPass names one pass: the minute it started, as a Job name allows.
func MatchPass(t time.Time) string { return t.UTC().Format("20060102t1504") }

// MatchWorkflow is one match pass of a runner, started by its
// match/<runner> Schedule (DESIGN-0007 § Matching): CheckVulnDB updates
// the database, then MatchSBOMs re-matches every SBOM the database has
// not seen, or none when neither it nor any SBOM changed. A database
// that could not be checked is matched as it was last recorded, judged
// by its age. Matching costs no GitHub request.
func MatchWorkflow(ctx workflow.Context, in *MatchWorkflowInput) (*MatchResult, error) {
	pass := MatchPass(workflow.Now(ctx))
	var db *VulnDB
	var got VulnDB
	err := workflow.ExecuteActivity(vulnDBOptions(ctx), CheckVulnDBActivity, &CheckVulnDBInput{Runner: in.Runner, Pass: pass}).
		Get(ctx, &got)
	if err != nil {
		workflow.GetLogger(ctx).Warn("vulnerability database check failed; matching against the last one", "runner", in.Runner, "error", err)
	} else {
		db = &got
	}
	var res MatchResult
	err = workflow.ExecuteActivity(matchOptions(ctx), MatchSBOMsActivity, &MatchSBOMsInput{Runner: in.Runner, Pass: pass, DB: db}).
		Get(ctx, &res)
	if err != nil {
		return nil, err
	}
	workflow.GetLogger(ctx).Info("match-pass", "runner", in.Runner, "db_version", res.DBVersion, "stale", res.Stale,
		"pending", res.Pending, "matched", res.Matched, "failed", res.Failed, "findings", res.Findings)
	return &res, nil
}
