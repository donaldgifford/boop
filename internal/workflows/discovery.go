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
	"fmt"
	"slices"

	"go.temporal.io/sdk/workflow"
)

// DiscoveryWorkflow is one discovery pass for one App, started by the
// discovery/<app> Schedule (DESIGN-0001 § DiscoveryWorkflow) or, for
// named installations only, by ingest (DESIGN-0003 § Targeted
// discovery): list the
// installations, tell each budget whether it is suspended, then run one
// DiscoverInstallation per active installation in parallel. Repository
// lists never enter the workflow; each activity signals the
// RepoWorkflows itself. A failed installation is counted, not fatal, so
// one bad installation never blocks the others. A recording pass then
// reconciles each discovered installation's bot PRs into the store
// (ReconcilePullRequests) and records itself as discovery.finished.
//
// A pass for an App of role scan (in.Scan) runs on boopd-scan's queue
// behind the scan-discovery gate: its DiscoverInstallation probes no
// config and signals ScanWorkflows, and it skips the reconcile and the
// recording. A Renovate pass never reaches the gate, so its commands
// and histories are unchanged.
func DiscoveryWorkflow(ctx workflow.Context, in *DiscoveryInput) (*DiscoveryResult, error) {
	log := workflow.GetLogger(ctx)
	scan := in.Scan && workflow.GetVersion(ctx, scanDiscoveryChange, workflow.DefaultVersion, 1) >= 1
	var installs []InstallationInfo
	err := workflow.ExecuteActivity(shortOptions(ctx, PriorityNormal, 0), ListInstallationsActivity,
		&ListInstallationsInput{App: in.App}).Get(ctx, &installs)
	if err != nil {
		return nil, err
	}
	if len(in.Installations) > 0 {
		installs = targeted(ctx, installs, in.Installations)
	}

	out := &DiscoveryResult{App: in.App, Installations: len(installs)}
	signals := make([]workflow.Future, 0, len(installs))
	for i := range installs {
		signals = append(signals, workflow.SignalExternalWorkflow(ctx, InstallationWorkflowID(installs[i].ID), "",
			SuspendSignal, Suspend{Suspended: installs[i].Suspended}))
	}

	type pass struct {
		id      int64
		account string
		future  workflow.Future
	}
	passes := make([]pass, 0, len(installs))
	for i := range installs {
		if installs[i].Suspended {
			out.Suspended++
			continue
		}
		id := installs[i].ID
		passes = append(passes, pass{id, installs[i].Account, workflow.ExecuteActivity(discoverOptions(ctx, id),
			DiscoverInstallationActivity, &DiscoverInput{App: in.App, InstallationID: id, Scan: scan})})
	}

	// A budget that does not exist yet has nothing to suspend.
	for i, f := range signals {
		if err := f.Get(ctx, nil); err != nil {
			log.Debug("suspend signal not delivered", "installation", installs[i].ID, "error", err)
		}
	}
	discovered := make([]InstallationInfo, 0, len(passes))
	for _, p := range passes {
		var sum DiscoverSummary
		if err := p.future.Get(ctx, &sum); err != nil {
			out.Failed++
			log.Warn("installation discovery failed", "installation", p.id, "error", err)
			continue
		}
		out.Seen += sum.Seen
		out.Onboarded += sum.Onboarded
		out.ProbeCost += sum.ProbeCost
		discovered = append(discovered, InstallationInfo{ID: p.id, Account: p.account})
	}
	if !scan && in.Record {
		finishPass(ctx, in.App, installs, discovered, out)
	}
	return out, nil
}

// finishPass is a recording Renovate pass's tail: the pull request
// reconcile and the pass's record, each behind its gate.
func finishPass(ctx workflow.Context, app string, installs, discovered []InstallationInfo, out *DiscoveryResult) {
	if workflow.GetVersion(ctx, prReconcileChange, workflow.DefaultVersion, 1) >= 1 {
		reconcilePRs(ctx, app, discovered, out)
	}
	if workflow.GetVersion(ctx, storeRecordChange, workflow.DefaultVersion, 1) >= 1 {
		var seen []InstallationInfo
		if workflow.GetVersion(ctx, installationRecordChange, workflow.DefaultVersion, 1) >= 1 {
			seen = installs
		}
		recordPass(ctx, out, seen)
	}
}

// scanDiscoveryChange gates a pass for an App of role scan (IMPL-0007
// 5.4).
const scanDiscoveryChange = "scan-discovery"

// prReconcileChange gates ReconcilePullRequests in a recording pass
// (IMPL-0005 7.2); passes recorded before it replay without it.
const prReconcileChange = "pr-reconcile"

// reconcilePRs runs ReconcilePullRequests for each installation whose
// discovery succeeded, in parallel, and waits. A failed reconcile is
// counted, not fatal: the next pass reconciles again.
func reconcilePRs(ctx workflow.Context, app string, installs []InstallationInfo, out *DiscoveryResult) {
	futures := make([]workflow.Future, 0, len(installs))
	for i := range installs {
		futures = append(futures, workflow.ExecuteActivity(reconcileOptions(ctx, installs[i].ID), ReconcilePullRequestsActivity,
			&ReconcilePRsInput{App: app, InstallationID: installs[i].ID, Account: installs[i].Account}))
	}
	for i, f := range futures {
		var res ReconcilePRsResult
		if err := f.Get(ctx, &res); err != nil {
			out.ReconcileFailed++
			workflow.GetLogger(ctx).Warn("pull request reconcile failed", "installation", installs[i].ID, "error", err)
			continue
		}
		out.PRsSynced += res.Synced
	}
}

// installationRecordChange gates the installation.* events a recording
// pass appends; passes recorded before it replay without them.
const installationRecordChange = "record-installations"

// recordPass records the pass as discovery.finished (IMPL-0005 5.8) and
// each listed installation as installation.added, or .suspended, so the
// store knows the owners without webhooks (DESIGN-0004 § Event
// catalogue: discovery is a source). Every pass records them again; the
// store keeps the newest. It is the pass's last step, so it waits; the
// activity retries without limit, and a pass that cannot record is still
// a pass.
func recordPass(ctx workflow.Context, out *DiscoveryResult, installs []InstallationInfo) {
	info := workflow.GetInfo(ctx)
	now := workflow.Now(ctx)
	key := func(seq int) string {
		return fmt.Sprintf("wf:%s:%s:%d", info.WorkflowExecution.ID, info.WorkflowExecution.RunID, seq)
	}
	events := make([]RecordedEvent, 0, len(installs)+1)
	for i := range installs {
		in := &installs[i]
		ev := RecordedEvent{
			Key: key(i + 1), Kind: KindInstallationAdded, OccurredAt: now, InstallationID: in.ID,
			Summary:      fmt.Sprintf("%s found on %s", out.App, in.Account),
			Installation: &RecordInstallation{App: out.App, Account: in.Account},
		}
		if in.Suspended {
			ev.Kind, ev.Summary = KindInstallationSuspended, fmt.Sprintf("%s suspended on %s", out.App, in.Account)
		}
		events = append(events, ev)
	}
	ev := RecordedEvent{
		Key:        key(0),
		Kind:       KindDiscoveryFinished,
		OccurredAt: now,
		Summary:    fmt.Sprintf("discovery %s: %d seen, %d onboarded, %d failed", out.App, out.Seen, out.Onboarded, out.Failed),
		Discovery: &RecordDiscovery{
			App: out.App, StartedAt: info.WorkflowStartTime, FinishedAt: now,
			Seen: out.Seen, Onboarded: out.Onboarded, Failed: out.Failed, ProbeCost: out.ProbeCost,
		},
	}
	events = append(events, ev)
	err := workflow.ExecuteActivity(storeOptions(ctx, 0), RecordEventsActivity, &RecordEventsInput{Events: events}).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("discovery pass not recorded", "app", out.App, "error", err)
	}
}

// targeted keeps the listed installations whose IDs were asked for. The
// listing is already filtered by the App's allowlist, so an asked-for ID
// missing from it is outside the allowlist or not the App's: skipped
// with a warn.
func targeted(ctx workflow.Context, installs []InstallationInfo, ids []int64) []InstallationInfo {
	out := make([]InstallationInfo, 0, len(ids))
	for _, id := range ids {
		i := slices.IndexFunc(installs, func(in InstallationInfo) bool { return in.ID == id })
		if i < 0 {
			workflow.GetLogger(ctx).Warn("targeted installation skipped: not in the app's allowlisted listing", "installation", id)
			continue
		}
		out = append(out, installs[i])
	}
	return out
}
