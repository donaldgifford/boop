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

package api

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
)

// The db rows to the contract's types. Optional strings the store keeps
// as '' stay strings; NULL columns become absent fields.

func ptrInt[T ~int32 | ~int64](v *T) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

func ptrString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func repository(r *db.ListRepositoriesRow) gen.Repository {
	return gen.Repository{
		Id: r.ID, InstallationId: r.InstallationID, Owner: r.Owner, Slug: r.Slug, State: r.State, Profile: r.Profile,
		OnboardedAt: r.OnboardedAt, OffboardedAt: r.OffboardedAt, NextDue: r.NextDue,
		LastRunId: r.LastRunID, LastRunAt: r.LastRunAt, LastOutcome: r.LastOutcome,
		OpenPrs: int(r.OpenPrs), Waiting: int(r.Waiting), DashboardUrl: r.DashboardUrl,
	}
}

func installation(r *db.ListInstallationsRow) (gen.Installation, error) {
	out := gen.Installation{
		Id: r.ID, App: r.App, Owner: r.AccountLogin, AccountType: ptrString(r.AccountType),
		Suspended: r.Suspended, RemovedAt: r.RemovedAt, Repositories: int(r.Repositories),
	}
	if len(r.LastSpend) == 0 || r.LastFinishedAt == nil {
		return out, nil
	}
	var spend map[string]store.Spend
	if err := json.Unmarshal(r.LastSpend, &spend); err != nil {
		return out, fmt.Errorf("installation %d spend: %w", r.ID, err)
	}
	budget := func(res string) *gen.Budget {
		s, ok := spend[res]
		if !ok {
			return nil
		}
		used := s.Before - s.After
		return &gen.Budget{Remaining: s.After, UsedSinceRunStart: &used, ObservedAt: *r.LastFinishedAt}
	}
	out.Core, out.Graphql = budget("core"), budget("graphql")
	return out, nil
}

func event(e *db.Event) (gen.Event, error) {
	data := map[string]any{}
	if len(e.Data) > 0 {
		if err := json.Unmarshal(e.Data, &data); err != nil {
			return gen.Event{}, fmt.Errorf("event %d data: %w", e.ID, err)
		}
	}
	return gen.Event{
		Id: e.ID, Key: e.Key, OccurredAt: e.OccurredAt, RecordedAt: e.RecordedAt, Kind: e.Kind, Source: e.Source,
		InstallationId: e.InstallationID, RepoId: e.RepoID, PrNumber: ptrInt(e.PrNumber),
		ActorLogin: e.ActorLogin, ActorType: e.ActorType, CauseKey: e.CauseKey, Summary: e.Summary, Data: data,
	}, nil
}

func events(rows []db.Event) ([]gen.Event, error) {
	out := make([]gen.Event, 0, len(rows))
	for i := range rows {
		e, err := event(&rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, nil
}

func run(r *db.ListRunsRow) (gen.Run, error) {
	out := gen.Run{
		Id: r.ID, RepoId: r.RepoID, Owner: r.Owner, Slug: r.Slug, Cause: r.Cause, CauseKey: r.CauseKey,
		Outcome: r.Outcome, RepositoryResult: ptrString(r.RepositoryResult), StartedAt: r.StartedAt,
		FinishedAt: r.FinishedAt, QueuedMs: r.QueuedMs, DurationMs: r.DurationMs,
		RenovateVersion: ptrString(r.RenovateVersion), Updates: int(r.Updates),
	}
	var spend map[string]gen.Spend
	if len(r.Spend) > 0 {
		if err := json.Unmarshal(r.Spend, &spend); err != nil {
			return out, fmt.Errorf("run %s spend: %w", r.ID, err)
		}
	}
	if len(spend) > 0 {
		out.Spend = &spend
	}
	var problems []string
	if len(r.Problems) > 0 {
		if err := json.Unmarshal(r.Problems, &problems); err != nil {
			return out, fmt.Errorf("run %s problems: %w", r.ID, err)
		}
	}
	if len(problems) > 0 {
		out.Problems = &problems
	}
	return out, nil
}

func dependency(d *db.ListDependenciesRow) gen.Dependency {
	return gen.Dependency{
		RepoId: d.RepoID, Owner: d.Owner, Slug: d.Slug, Manager: d.Manager, PackageFile: d.PackageFile,
		PackageName: d.PackageName, DepName: ptrString(d.DepName), Datasource: d.Datasource,
		CurrentValue: d.CurrentValue, CurrentVersion: d.CurrentVersion, Purl: d.Purl,
	}
}

// update converts both update row shapes, which share their columns.
func update[R db.ListUpdatesRow | db.BranchUpdatesRow](row *R) gen.Update {
	u := db.ListUpdatesRow(*row)
	return gen.Update{
		RepoId: u.RepoID, Owner: u.Owner, Slug: u.Slug, Branch: u.Branch, PrNumber: ptrInt(u.PrNumber),
		PackageFile: u.PackageFile, PackageName: u.PackageName, DepName: ptrString(u.DepName), Manager: u.Manager,
		Datasource: u.Datasource, UpdateType: u.UpdateType, FromVersion: u.FromVersion, ToVersion: u.ToVersion,
		PurlFrom: u.PurlFrom, PurlTo: u.PurlTo, RunId: ptrString(u.RunID),
	}
}

func pullRequest(p *db.ListPullRequestsRow, updates []gen.Update) gen.PullRequest {
	labels := p.Labels
	if labels == nil {
		labels = []string{}
	}
	if updates == nil {
		updates = []gen.Update{}
	}
	return gen.PullRequest{
		RepoId: p.RepoID, Owner: p.Owner, Slug: p.Slug, Number: int(p.Number), Branch: p.Branch, State: p.State,
		Title: p.Title, Labels: labels, Automerge: p.Automerge, Url: p.Url, OpenedAt: p.OpenedAt,
		MergedAt: p.MergedAt, ClosedAt: p.ClosedAt, UpdatedAt: p.GhUpdatedAt, Updates: updates,
		Tier: p.Tier, ReleasedBy: p.ReleasedBy,
	}
}

func dashboardItem(d *db.ListDashboardItemsRow) (gen.DashboardItem, error) {
	deps := []string{}
	if len(d.Deps) > 0 {
		if err := json.Unmarshal(d.Deps, &deps); err != nil {
			return gen.DashboardItem{}, fmt.Errorf("dashboard item %d/%s deps: %w", d.RepoID, d.Marker, err)
		}
	}
	if deps == nil {
		deps = []string{}
	}
	return gen.DashboardItem{
		RepoId: d.RepoID, Owner: d.Owner, Slug: d.Slug, Marker: d.Marker, Branch: d.Branch, Section: d.Section,
		Title: d.Title, Deps: deps, FirstSeenAt: d.FirstSeenAt, LastSeenAt: d.LastSeenAt,
		TickedAt: d.TickedAt, TickedBy: d.TickedBy,
	}, nil
}

func pkg(p *db.ListPackagesRow) gen.Package {
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return gen.Package{
		Purl: p.Purl, Repositories: int(p.Repositories), Updates: int(p.Updates),
		FromVersions: orEmpty(p.FromVersions), ToVersions: orEmpty(p.ToVersions), Managers: orEmpty(p.Managers),
	}
}

func delivery(d *db.ListDeliveriesRow) (gen.Delivery, error) {
	id, err := uuid.Parse(d.DeliveryID)
	if err != nil {
		return gen.Delivery{}, fmt.Errorf("delivery %s: %w", d.DeliveryID, err)
	}
	return gen.Delivery{
		DeliveryId: id, Attempt: int(d.Attempt), App: d.App, Event: d.Event, Action: d.Action, Outcome: d.Outcome,
		GithubStatus: ptrInt(d.GithubStatus), Missed: d.Missed, InstallationId: d.InstallationID, RepoId: d.RepoID,
		ReceivedAt: d.ReceivedAt, AuditedAt: d.AuditedAt,
	}, nil
}

// severityOfRank is the store's severity rank as its name.
func severityOfRank(rank int32) string {
	switch rank {
	case 4:
		return string(findings.SeverityCritical)
	case 3:
		return string(findings.SeverityHigh)
	case 2:
		return string(findings.SeverityMedium)
	case 1:
		return string(findings.SeverityLow)
	default:
		return string(findings.SeverityUnknown)
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func finding(r *db.ListFindingsRow) gen.Finding {
	return gen.Finding{
		Id: r.ID, RepoId: r.RepoID, Owner: r.Owner, Slug: r.Slug, Kind: r.Kind,
		AdvisoryId: ptrString(r.AdvisoryID), RuleId: ptrString(r.RuleID), Purl: ptrString(r.Purl),
		PurlBase: ptrString(r.PurlBase), Version: ptrString(r.Version), Distro: ptrString(r.Distro),
		Severity: severityOfRank(r.Rank), State: r.State, FixState: r.FixState, Title: r.Title, Kev: r.Kev,
		Sources: orEmpty(r.Sources), FirstSeenAt: r.FirstSeenAt, LastSeenAt: r.LastSeenAt, Bucket: ptrString(r.Bucket),
		FixedBy: fixedBy(r),
	}
}

// fixedBy is the branch that fixes a finding, nil for none.
func fixedBy(r *db.ListFindingsRow) *gen.FixedBy {
	if r.FixedByBranch == "" {
		return nil
	}
	out := &gen.FixedBy{Branch: r.FixedByBranch}
	if r.FixedByPr != 0 {
		n := int(r.FixedByPr)
		out.PrNumber = &n
	}
	return out
}

// findingDetail folds every source's report of one issue into the item
// ListFindings would list, with the reports: the same rules as the
// query's, in Go.
func findingDetail(reports []db.ListFindingReportsRow) (*gen.FindingDetail, error) {
	first := &reports[0]
	out := &gen.FindingDetail{
		Id: first.ID, RepoId: first.RepoID, Owner: first.Owner, Slug: first.Slug, Kind: first.Kind,
		AdvisoryId: first.AdvisoryID, RuleId: first.RuleID, Purl: first.Purl, PurlBase: first.PurlBase,
		Version: first.Version, Distro: first.Distro, FirstSeenAt: first.FirstSeenAt, LastSeenAt: first.LastSeenAt,
		Reports: make([]gen.FindingReport, 0, len(reports)),
	}
	sev := findings.SeverityUnknown
	states, fixes := map[string]bool{}, map[string]bool{}
	sources := make([]string, 0, len(reports))
	for i := range reports {
		r := &reports[i]
		out.Id = min(out.Id, r.ID)
		if r.FirstSeenAt.Before(out.FirstSeenAt) {
			out.FirstSeenAt = r.FirstSeenAt
		}
		if r.LastSeenAt.After(out.LastSeenAt) {
			out.LastSeenAt = r.LastSeenAt
		}
		out.Title = max(out.Title, r.Title)
		sev = findings.Max(sev, findings.Severity(r.Severity))
		states[r.State], fixes[r.FixState] = true, true
		sources = append(sources, r.Source)

		var loc findings.Location
		if len(r.Location) > 0 {
			if err := json.Unmarshal(r.Location, &loc); err != nil {
				return nil, fmt.Errorf("finding %d location: %w", r.ID, err)
			}
		}
		out.Reports = append(out.Reports, gen.FindingReport{
			Id: r.ID, Source: r.Source, Severity: r.Severity, State: r.State, FixState: r.FixState,
			FixedVersions: orEmpty(r.FixedVersions), Location: location(&loc), ScanId: r.ScanID,
			FirstSeenAt: r.FirstSeenAt, LastSeenAt: r.LastSeenAt, ResolvedAt: r.ResolvedAt,
		})
	}
	out.Severity, out.Sources = string(sev), sources
	out.State = firstOf(states, string(findings.StateOpen), string(findings.StateSuppressed), string(findings.StateResolved))
	out.FixState = firstOf(fixes, string(findings.FixFixed), string(findings.FixNotFixed), string(findings.FixWontFix),
		string(findings.FixUnknown))
	return out, nil
}

// firstOf is the first of order in set, else the last of order.
func firstOf(set map[string]bool, order ...string) string {
	for _, o := range order {
		if set[o] {
			return o
		}
	}
	return order[len(order)-1]
}

func location(l *findings.Location) gen.FindingLocation {
	var out gen.FindingLocation
	if l.File != "" {
		out.File = &l.File
	}
	if l.StartLine != 0 {
		out.StartLine = &l.StartLine
	}
	if l.EndLine != 0 {
		out.EndLine = &l.EndLine
	}
	if l.Resource != "" {
		out.Resource = &l.Resource
	}
	if len(l.Path) > 0 {
		out.Path = &l.Path
	}
	return out
}

func advisory(a *db.GetAdvisoryRow) gen.Advisory {
	return gen.Advisory{
		Id: a.ID, Aliases: orEmpty(a.Aliases), Summary: a.Summary, Severity: a.Severity, Cvss: a.Cvss,
		CvssVector: a.CvssVector, Epss: a.Epss, Kev: a.Kev, PublishedAt: a.PublishedAt, ModifiedAt: a.ModifiedAt,
		Urls: orEmpty(a.Urls), RangeText: a.RangeText,
	}
}
