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

// Package activities holds boopd's Temporal activities: everything that
// reaches GitHub, Kubernetes or the Temporal client (DESIGN-0001 §
// Topology and packages). Workflows execute them by the names in the
// workflows package, so neither side imports the other's
// implementation.
//
// Activities (New, Register) holds ListInstallations,
// DiscoverInstallation, CheckRepo, ReadRateLimit and RunRenovate; Budget
// holds AcquireBudget. GitHub is reached through the consumer-side
// GitHub, AppAPI and InstallationAPI interfaces, with cached real
// clients by default (NewGitHub). RunRenovate drives one Kubernetes Job
// per run through internal/kube and classifies the run with the
// design's table (classify.go). RecordRun and RecordEvents write runs
// and workflow decisions to the event store through the Recorder
// (DESIGN-0004); both are no-ops when store.enabled is false. With the
// store, ListHookDeliveries also records failed, missed and redelivered
// deliveries, and ReconcilePullRequests syncs each installation's bot
// PRs after a discovery pass. With the effects capability (Deps.Effects,
// IMPL-0007 12.5), RecordRun asks EffectWorkflow for a pass when the
// run's report changed the repository's proposed updates; Effects is the
// signal-start both boopd and boopd-scan use. With annotations on
// (Deps.Annotations, IMPL-0007 Phase 13), PlanRun reads the repository's
// proposed updates and their fixes, picks the disclosure by the
// repository's visibility, and returns the package rules (capped, with
// effects.capped recorded); RunRenovate appends them to the global
// config's packageRules. Repos is the signal boopd-scan sends a
// RepoWorkflow when a fix turns urgent. With the policy capability
// (Deps.Policy, IMPL-0007 Phase 15) PlanRun also decides the
// repository's security policy (policy.go): it reads the facts, falls
// back to annotate on missing or stale data, runs internal/policy's slot
// arithmetic, records policy.planned and returns the release rules ahead
// of the annotation rules under the one cap; RunRenovate puts the gate
// in the global config and the limit and alert options in force. The
// config probe's OwnApproval reaches PlanRun through CheckRepo and
// discovery, so a repository that sets approval itself runs as
// prioritize.
//
// RegisterScan is boopd-scan's set (IMPL-0007 Phase 5): its Activities
// hold only the scan Apps, so the discovery, /rate_limit and PlanScan
// calls use the scan Apps' keys. A scan discovery pass probes no config
// and signals ScanWorkflow; PlanScan picks the installation with the
// most budget left and carries the scans block's timings. RunScan and
// RecordScan live in internal/scan/scanrun, which boopd never links. Capacity with Kind LeaseScans is capacity/scans.
package activities

import "go.temporal.io/sdk/activity"

// Registry is the part of worker.Worker activities register on.
type Registry interface {
	RegisterActivityWithOptions(a any, options activity.RegisterOptions)
}
