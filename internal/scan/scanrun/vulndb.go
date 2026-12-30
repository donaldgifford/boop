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

package scanrun

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	batchv1 "k8s.io/api/batch/v1"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/workflows"
)

// ErrTypeNoDBRunner is CheckVulnDB's non-retryable error type for a
// runner that is not a configured match runner with a database.
const ErrTypeNoDBRunner = workflows.ErrTypeNoDBRunner

// ErrDBUpdate is a database update that failed with no database on
// the volume to fall back on.
var ErrDBUpdate = errors.New("vulnerability database update failed")

// dbRunner is the configured match runner and its parser.
func (a *Activities) dbRunner(name string) (*config.Runner, scan.DBRunner, error) {
	for _, rc := range a.d.Config.Runners {
		if rc.Name != name || rc.Phase != config.PhaseMatch {
			continue
		}
		r, err := scan.Lookup(name)
		if err != nil {
			return nil, nil, err
		}
		if db, ok := r.(scan.DBRunner); ok {
			return rc, db, nil
		}
	}
	return nil, nil, temporal.NewNonRetryableApplicationError(
		fmt.Sprintf("%q is not a match runner with a database", name), ErrTypeNoDBRunner, nil)
}

// CheckVulnDB runs the database Job (DESIGN-0007 § Matching step 1):
// it updates the runner's database on its volume and reads its build
// time. After a failed update it reports the database already there as
// stale, so the pass matches against it but resolves nothing, and still
// records its age; with no database to read it fails with ErrDBUpdate.
// Either way the runner's own error is in the failure or the warning.
func (a *Activities) CheckVulnDB(ctx context.Context, in *workflows.CheckVulnDBInput) (*workflows.VulnDB, error) {
	rc, db, err := a.dbRunner(in.Runner)
	if err != nil {
		return nil, err
	}
	spec := &jobspec.VulnDBInput{
		Namespace: a.d.Config.Scans.Namespace, Image: a.d.Image,
		Runner: jobspec.ScanRunner{Name: rc.Name, Image: rc.Image, Command: db.Command()},
		Update: db.DBUpdate(), Status: db.DBStatus(), Env: jobspec.EnvList(db.DBEnv(jobspec.MatchDBDir, true)),
		Pass: in.Pass,
	}
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		spec.WorkflowID, spec.RunID = info.WorkflowExecution.ID, info.WorkflowExecution.RunID
	}
	job, err := jobspec.BuildVulnDBJob(spec)
	if err != nil {
		return nil, err
	}
	exits, err := a.runPlain(ctx, job)
	if err != nil {
		return nil, err
	}
	update, _ := exits.Container(jobspec.VulnDBUpdateContainer)
	failure := updateFailure(&update)
	failed := failure != ""
	status, _ := exits.Container(jobspec.VulnDBStatusContainer)
	st, err := db.ParseDBStatus(strings.NewReader(status.Message))
	if err != nil {
		if failed {
			return nil, fmt.Errorf("%w: %s", ErrDBUpdate, failure)
		}
		return nil, err
	}
	if failed {
		a.d.Logger.WarnContext(ctx, "vulnerability database update failed; matching against the last one",
			"runner", rc.Name, "error", failure, "built", st.Built)
	}
	out := &workflows.VulnDB{Runner: rc.Name, Built: st.Built, Schema: st.Schema, Stale: !st.Valid || failed, UpdateFailed: failed}
	if rc.DB != nil && rc.DB.MaxAge > 0 && a.d.Now().Sub(st.Built) > rc.DB.MaxAge {
		out.Stale = true
	}
	a.d.Metrics.VulnDBAge(rc.Name, a.d.Now().Sub(st.Built))
	return out, nil
}

// updateFailure is why the update failed, or empty when it worked. The
// update runs under "boopd-scan exec --report", which exits 0 and
// reports the runner's own exit code and error; a container that did
// not end that way, say one killed for memory, failed too.
func updateFailure(update *kube.ContainerExit) string {
	if !update.Terminated {
		return "the update did not run"
	}
	rep, err := scan.ParseExecReport(update.Message)
	switch {
	case update.Code != 0:
		return strings.TrimSpace(fmt.Sprintf("container exit %d %s: %s", update.Code, update.Reason, update.Message))
	case err != nil:
		return "the update left no report"
	case rep.Code != 0:
		return fmt.Sprintf("exit %d: %s", rep.Code, rep.Stderr)
	default:
		return ""
	}
}

// runPlain runs a Job that needs no token Secret to its end and deletes
// it.
func (a *Activities) runPlain(ctx context.Context, job *batchv1.Job) (*kube.JobExits, error) {
	created, err := a.d.Runner.CreateSuspended(ctx, job)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := a.d.Runner.Delete(context.WithoutCancel(ctx), created.Name); err != nil {
			a.d.Logger.WarnContext(ctx, "delete the job", "job", created.Name, "error", err)
		}
	}()
	if err := a.d.Runner.Unsuspend(ctx, created.Name); err != nil {
		return nil, err
	}
	stop := a.heartbeat(ctx)
	defer stop()
	if _, err := a.d.Runner.WaitRunning(ctx, created.Name, a.pendingTimeout()); err != nil {
		return nil, err
	}
	return a.d.Runner.Exits(ctx, created.Name)
}

// pendingTimeout is scans.pending_timeout, or five minutes.
func (a *Activities) pendingTimeout() time.Duration {
	if a.d.Config.Scans != nil && a.d.Config.Scans.PendingTimeout > 0 {
		return a.d.Config.Scans.PendingTimeout
	}
	return 5 * time.Minute
}
