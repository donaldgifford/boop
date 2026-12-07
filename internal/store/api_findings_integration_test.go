//go:build integration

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

package store_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// findingsReadFixture is two owners' repositories, one issue reported by
// two sources, a second issue, an unattached finding, an advisory with
// an alias, an SBOM with components and a scan.
const (
	repoAcme  = 501
	repoOther = 502
)

func seedFindingsReads(t *testing.T) *store.Store {
	t.Helper()
	srv := migrated(t)
	owner := pool(t, srv.OwnerDSN())
	ctx := t.Context()
	if _, err := owner.Exec(ctx, `INSERT INTO repositories (id, installation_id, owner, slug, updated_at) VALUES
		($1, 1, 'Acme', 'Acme/api', $3), ($2, 2, 'other', 'other/web', $3)`, repoAcme, repoOther, base); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}

	scan := store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	set := func(repo int64, source, scanID string, fs ...findings.Finding) store.Event {
		return ev(store.KindFindingsSynced, store.FindingsSyncedKey(repo, source, scanID), base, repo,
			&store.FindingsSynced{V: 1, ScanID: scanID, Source: source, ObservedAt: base, Full: true, Findings: fs})
	}
	lodash := func(sev findings.Severity, fix findings.FixState) findings.Finding {
		return findings.Finding{
			Fingerprint: "fp-lodash", Kind: findings.KindVulnerability, AdvisoryID: "CVE-2026-0001",
			PURL: "pkg:npm/lodash@4.17.20", PURLBase: "pkg:npm/lodash", Version: "4.17.20",
			Severity: sev, FixState: fix, FixedVersions: []string{"4.17.21"},
		}
	}
	low := findings.Finding{
		Fingerprint: "fp-low", Kind: findings.KindVulnerability, AdvisoryID: "CVE-2026-0002",
		PURL: "pkg:npm/left-pad@1.0.0", PURLBase: "pkg:npm/left-pad", Version: "1.0.0", Severity: findings.SeverityLow,
	}
	secret := findings.Finding{
		Fingerprint: "fp-secret", Kind: findings.KindSecret, RuleID: "aws-access-key", Severity: findings.SeverityHigh,
		Location: findings.Location{File: "config/prod.env", StartLine: 3, EndLine: 3},
	}

	at := base.Add(time.Hour)
	events := []store.Event{
		set(repoAcme, "grype", "g1", lodash(findings.SeverityHigh, findings.FixFixed), low),
		set(repoAcme, "trivy", "t1", lodash(findings.SeverityCritical, findings.FixUnknown)),
		set(repoOther, "grype", "g2", lodash(findings.SeverityHigh, findings.FixFixed)),
		set(0, "import", "i1", secret),
		ev(store.KindAdvisoryUpdated, store.AdvisoryUpdatedKey("osv", "o1"), at, 0,
			&store.AdvisoryUpdated{V: 1, Source: "osv", ObservedAt: at, Advisories: []findings.Advisory{{
				ID: "CVE-2026-0001", Aliases: []string{"GHSA-aaaa-bbbb-cccc"}, Summary: "prototype pollution",
				Severity: findings.SeverityCritical, KEV: true,
			}}}),
		ev(store.KindScanFinished, store.ScanFinishedKey("g1"), at, repoAcme, &store.Scan{V: 1, Scan: findings.Scan{
			ID: "g1", RepoID: repoAcme, Source: "grype", Outcome: "succeeded", StartedAt: base, FinishedAt: &at,
		}}),
		ev(store.KindSBOMStored, store.SBOMStoredKey(repoAcme, "syft", "abc"), at, repoAcme, &store.SBOMStored{
			V: 1,
			SBOM: findings.SBOM{
				RepoID: repoAcme, CommitSHA: "abc", Source: "syft", Format: "cyclonedx-json",
				ObjectKey: "sbom/501/abc/syft.cyclonedx-json.json", SHA256: "00", ComponentCount: 2, GeneratedAt: at,
			},
			Components: []findings.Component{
				{PURL: "pkg:npm/lodash@4.17.20", PURLBase: "pkg:npm/lodash", Version: "4.17.20", Scope: findings.ScopeDirect},
				{PURL: "pkg:npm/left-pad@1.0.0", PURLBase: "pkg:npm/left-pad", Version: "1.0.0", Scope: findings.ScopeTransitive},
			},
		}),
	}
	if err := scan.Append(ctx, events...); err != nil {
		t.Fatalf("Append: %v", err)
	}

	return store.New(pool(t, srv.RoleDSN(storetest.RoleRO)), storetest.RoleRO, nil)
}

func TestReads_Findings(t *testing.T) {
	s := seedFindingsReads(t)
	ctx := t.Context()
	acme := store.Scope{Owners: []string{"acme"}}

	t.Run("one item per repository and issue, most severe first", func(t *testing.T) {
		rows, err := s.Findings(ctx, store.Scope{All: true}, false, &db.ListFindingsParams{Lim: 10})
		if err != nil {
			t.Fatalf("Findings: %v", err)
		}
		if len(rows) != 3 {
			t.Fatalf("Findings = %d items, want 3 (two lodash, one left-pad): %+v", len(rows), rows)
		}
		top := rows[0]
		if top.RepoID == nil || *top.RepoID != repoAcme || top.Rank != 4 || !top.Kev || top.FixState != "fixed" ||
			!slices.Equal(top.Sources, []string{"grype", "trivy"}) {
			t.Errorf("top item = %+v, want acme's lodash, critical, KEV, fixed, from grype and trivy", top)
		}
		if rows[2].AdvisoryID != "CVE-2026-0002" {
			t.Errorf("last item = %+v, want the low one", rows[2])
		}
	})

	t.Run("an owner's scope hides the other owner's rows", func(t *testing.T) {
		rows, err := s.Findings(ctx, acme, false, &db.ListFindingsParams{Lim: 10})
		if err != nil {
			t.Fatalf("Findings: %v", err)
		}
		for _, r := range rows {
			if r.RepoID == nil || *r.RepoID != repoAcme {
				t.Errorf("acme's scope read %+v", r)
			}
		}
		if len(rows) != 2 {
			t.Errorf("acme's scope = %d items, want 2", len(rows))
		}
	})

	t.Run("an unattached finding is an operator's only", func(t *testing.T) {
		p := &db.ListFindingsParams{Unattached: true, Lim: 10}
		rows, err := s.Findings(ctx, store.Scope{All: true}, false, p)
		if err != nil || len(rows) != 0 {
			t.Errorf("non-operator unattached = %+v, %v; want none", rows, err)
		}
		rows, err = s.Findings(ctx, store.Scope{All: true}, true, p)
		if err != nil || len(rows) != 1 || rows[0].RepoID != nil || rows[0].RuleID != "aws-access-key" {
			t.Errorf("operator unattached = %+v, %v; want the secret", rows, err)
		}
	})

	t.Run("filters", func(t *testing.T) {
		alias, kev, rank, src := "GHSA-aaaa-bbbb-cccc", false, int32(4), "trivy"
		base := "pkg:npm/left-pad"
		for name, tc := range map[string]struct {
			p    db.ListFindingsParams
			want int
		}{
			"advisory by alias": {db.ListFindingsParams{Advisory: &alias}, 2},
			"not KEV":           {db.ListFindingsParams{Kev: &kev}, 1},
			"critical":          {db.ListFindingsParams{Rank: &rank}, 1},
			"source":            {db.ListFindingsParams{Source: &src}, 1},
			"purl base":         {db.ListFindingsParams{PurlBase: &base}, 1},
		} {
			tc.p.Lim = 10
			rows, err := s.Findings(ctx, store.Scope{All: true}, false, &tc.p)
			if err != nil || len(rows) != tc.want {
				t.Errorf("%s = %d items, %v; want %d", name, len(rows), err, tc.want)
			}
		}
	})

	t.Run("the keyset pages without gaps", func(t *testing.T) {
		var got []int64
		p := db.ListFindingsParams{Lim: 1}
		for range 4 {
			rows, err := s.Findings(ctx, store.Scope{All: true}, true, &p)
			if err != nil {
				t.Fatalf("Findings: %v", err)
			}
			if len(rows) == 0 {
				break
			}
			got = append(got, rows[0].ID)
			p.AfterRank, p.AfterID = &rows[0].Rank, &rows[0].ID
		}
		if len(got) != 4 || len(slices.Compact(slices.Clone(got))) != 4 {
			t.Errorf("paged ids = %v, want four distinct", got)
		}
	})
}

func TestReads_FindingReportsAndAdvisory(t *testing.T) {
	s := seedFindingsReads(t)
	ctx := t.Context()
	acme := store.Scope{Owners: []string{"acme"}}

	all, err := s.Findings(ctx, store.Scope{All: true}, true, &db.ListFindingsParams{Lim: 10})
	if err != nil {
		t.Fatalf("Findings: %v", err)
	}
	var top, unattached int64
	for _, r := range all {
		switch {
		case r.RepoID == nil:
			unattached = r.ID
		case *r.RepoID == repoAcme && r.Rank == 4:
			top = r.ID
		}
	}

	reports, err := s.FindingReports(ctx, acme, false, top)
	if err != nil || len(reports) != 2 || reports[0].Source != "grype" || reports[1].Source != "trivy" {
		t.Errorf("FindingReports(top) = %+v, %v; want grype's and trivy's", reports, err)
	}
	if _, err := s.FindingReports(ctx, store.Scope{Owners: []string{"other"}}, false, top); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("another owner's FindingReports err = %v, want ErrNotFound", err)
	}
	if _, err := s.FindingReports(ctx, store.Scope{All: true}, false, unattached); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("non-operator unattached err = %v, want ErrNotFound", err)
	}
	if r, err := s.FindingReports(ctx, store.Scope{All: true}, true, unattached); err != nil || len(r) != 1 {
		t.Errorf("operator unattached = %+v, %v; want one", r, err)
	}

	a, err := s.Advisory(ctx, acme, "GHSA-aaaa-bbbb-cccc")
	if err != nil {
		t.Fatalf("Advisory by alias: %v", err)
	}
	if a.ID != "CVE-2026-0001" || !a.Kev || len(a.Repositories) != 1 || a.Repositories[0].RepoID != repoAcme {
		t.Errorf("Advisory = %+v, want CVE-2026-0001 with acme's repository only", a)
	}
	if all, err := s.Advisory(ctx, store.Scope{All: true}, "CVE-2026-0001"); err != nil || len(all.Repositories) != 2 {
		t.Errorf("Advisory for all = %+v, %v; want two repositories", all, err)
	}
	if _, err := s.Advisory(ctx, acme, "CVE-1999-0000"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown advisory err = %v, want ErrNotFound", err)
	}
}

func TestReads_ComponentsScansSBOM(t *testing.T) {
	s := seedFindingsReads(t)
	ctx := t.Context()

	direct, q := "direct", "%left%"
	for name, tc := range map[string]struct {
		p    db.ListComponentsParams
		want int
	}{
		"all":    {db.ListComponentsParams{}, 2},
		"direct": {db.ListComponentsParams{Scope: &direct}, 1},
		"q":      {db.ListComponentsParams{Q: &q}, 1},
	} {
		tc.p.RepoID, tc.p.Lim = repoAcme, 10
		rows, err := s.Components(ctx, &tc.p)
		if err != nil || len(rows) != tc.want {
			t.Errorf("Components %s = %d, %v; want %d", name, len(rows), err, tc.want)
		}
	}

	scans, err := s.Scans(ctx, &db.ListScansParams{RepoID: repoAcme, Lim: 10})
	if err != nil || len(scans) != 1 || scans[0].Outcome != "succeeded" {
		t.Errorf("Scans = %+v, %v; want g1", scans, err)
	}

	sb, err := s.SBOM(ctx, &db.GetSBOMParams{RepoID: repoAcme})
	if err != nil || sb.Source != "syft" || sb.ObjectKey == "" {
		t.Errorf("SBOM = %+v, %v; want syft's", sb, err)
	}
	spdx := "spdx-json"
	if _, err := s.SBOM(ctx, &db.GetSBOMParams{RepoID: repoAcme, Format: &spdx}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SBOM in another format err = %v, want ErrNotFound", err)
	}
}
