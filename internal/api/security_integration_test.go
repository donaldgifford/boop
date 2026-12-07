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

package api_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// memObjects is an object store in memory, checking the SHA-256 the
// way artifacts.Client.Get does.
type memObjects map[string][]byte

func (m memObjects) Get(_ context.Context, key, want string) ([]byte, error) {
	data, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("get %s: %w", key, artifacts.ErrNotFound)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != want {
		return nil, fmt.Errorf("get %s: %w", key, artifacts.ErrChecksum)
	}
	return data, nil
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

const (
	cveLodash  = "CVE-2026-0001"
	ghsaLodash = "GHSA-aaaa-bbbb-cccc"
	sbomSite   = `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[]}`
)

// securityEvents is the security fixture over seedEvents' repositories:
// lodash on site (reported by grype and trivy) and on ledger (grype),
// a secret tied to no repository, the lodash advisory with a GHSA
// alias, a scan of each, and an SBOM of site and of ledger. The ledger
// SBOM's object is missing.
func securityEvents() []store.Event {
	at := ago(10 * time.Minute)
	set := func(repo, installation int64, source, scanID string, fs ...findings.Finding) store.Event {
		return store.Event{
			Key: store.FindingsSyncedKey(repo, source, scanID), OccurredAt: at, Kind: store.KindFindingsSynced,
			Source: store.SourceWorker, InstallationID: installation, RepoID: repo, Summary: "findings",
			Data: &store.FindingsSynced{V: 1, ScanID: scanID, Source: source, ObservedAt: at, Full: true, Findings: fs},
		}
	}
	lodash := func(sev findings.Severity) findings.Finding {
		return findings.Finding{
			Fingerprint: "fp-lodash", Kind: findings.KindVulnerability, AdvisoryID: cveLodash,
			PURL: "pkg:npm/lodash@4.17.20", PURLBase: "pkg:npm/lodash", Version: "4.17.20", Severity: sev,
			FixState: findings.FixFixed, FixedVersions: []string{"4.17.21"},
			Location: findings.Location{File: "package-lock.json"},
		}
	}
	scan := func(id string, repo, installation int64) store.Event {
		return store.Event{
			Key: store.ScanFinishedKey(id), OccurredAt: at, Kind: store.KindScanFinished, Source: store.SourceWorker,
			InstallationID: installation, RepoID: repo, Summary: "scan finished",
			Data: &store.Scan{V: 1, Scan: findings.Scan{
				ID: id, RepoID: repo, Source: "grype", Outcome: "succeeded", StartedAt: ago(20 * time.Minute), FinishedAt: &at,
			}},
		}
	}
	sbom := func(repo, installation int64, slug, sum string) store.Event {
		key := artifacts.SBOMKey(repo, "abc", "syft", "cyclonedx-json")
		return store.Event{
			Key: store.SBOMStoredKey(repo, "syft", sum), OccurredAt: at, Kind: store.KindSBOMStored, Source: store.SourceWorker,
			InstallationID: installation, RepoID: repo, Summary: slug + " sbom",
			Data: &store.SBOMStored{
				V: 1,
				SBOM: findings.SBOM{
					RepoID: repo, CommitSHA: "abc", Source: "syft", Format: "cyclonedx-json", ObjectKey: key, SHA256: sum,
					ComponentCount: 1, GeneratedAt: at,
				},
				Components: []findings.Component{{
					PURL: "pkg:npm/lodash@4.17.20", PURLBase: "pkg:npm/lodash", Version: "4.17.20", Scope: findings.ScopeDirect,
					Locations: []string{"package-lock.json"},
				}},
			},
		}
	}
	return []store.Event{
		set(1, 10, "grype", "g-site", lodash(findings.SeverityHigh)),
		set(1, 10, "trivy", "t-site", lodash(findings.SeverityCritical)),
		set(3, 20, "grype", "g-ledger", lodash(findings.SeverityHigh)),
		set(0, 0, "import", "i1", findings.Finding{
			Fingerprint: "fp-secret", Kind: findings.KindSecret, RuleID: "aws-access-key", Severity: findings.SeverityHigh,
			Location: findings.Location{File: "prod.env", StartLine: 3, EndLine: 3},
		}),
		{
			Key: store.AdvisoryUpdatedKey("osv", "o1"), OccurredAt: at, Kind: store.KindAdvisoryUpdated, Source: store.SourceWorker,
			Summary: "advisories",
			Data: &store.AdvisoryUpdated{V: 1, Source: "osv", ObservedAt: at, Advisories: []findings.Advisory{{
				ID: cveLodash, Aliases: []string{ghsaLodash}, Summary: "prototype pollution",
				Severity: findings.SeverityCritical, KEV: true, URLs: []string{"https://osv.dev/" + cveLodash},
			}}},
		},
		scan("g-site", 1, 10), scan("g-ledger", 3, 20),
		{
			Key: store.ScanFinishedKey("match-ledger"), OccurredAt: at, Kind: store.KindScanFinished, Source: store.SourceWorker,
			InstallationID: 20, RepoID: 3, Summary: "match finished",
			Data: &store.Scan{V: 1, Scan: findings.Scan{
				ID: "match-ledger", RepoID: 3, Source: "grype", Outcome: "Succeeded", StartedAt: ago(20 * time.Minute),
				FinishedAt: &at, DBVersion: ago(30 * time.Hour).Format(time.RFC3339),
			}},
		},
		sbom(1, 10, "acme-web/site", sha([]byte(sbomSite))),
		sbom(3, 20, "acme-pay/ledger", sha([]byte("gone"))),
	}
}

// securitySeeded is seedEvents with securityEvents, read through
// boopd_ro, and the object store holding site's SBOM.
func securitySeeded(t *testing.T) (*store.Store, memObjects) {
	t.Helper()
	db := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), db.OwnerDSN(), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	owner, err := store.Open(t.Context(), db.OwnerDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(), slices.Concat(seedEvents(), securityEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	objects := memObjects{artifacts.SBOMKey(1, "abc", "syft", "cyclonedx-json"): []byte(sbomSite)}
	return store.New(ro, "boopd_ro", nil), objects
}

// TestAPI_SecurityEmpty: against a store with no security data every
// new list answers 200 and empty, and /capabilities every feature off
// (IMPL-0007 Phase 4 success criteria).
func TestAPI_SecurityEmpty(t *testing.T) {
	a := newSeededAPI(t, seeded(t))

	if f := get[gen.FindingList](t, a, "/findings", a.platform); len(f.Items) != 0 || f.NextCursor != nil {
		t.Errorf("findings = %+v", f)
	}
	if c := get[gen.ComponentList](t, a, "/repositories/1/components", a.platform); len(c.Items) != 0 {
		t.Errorf("components = %+v", c)
	}
	if s := get[gen.ScanList](t, a, "/repositories/1/scans", a.platform); len(s.Items) != 0 {
		t.Errorf("scans = %+v", s)
	}
	if caps := get[gen.Capabilities](t, a, "/capabilities", a.platform); caps != (gen.Capabilities{}) {
		t.Errorf("capabilities = %+v, want every feature off", caps)
	}
	for _, path := range []string{"/findings/1", "/advisories/" + cveLodash, "/repositories/1/sbom"} {
		if resp := a.client.Get(path, a.platform); resp.Status != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, resp.Status)
		}
	}
}

func TestAPI_SecurityOverSeed(t *testing.T) {
	st, objects := securitySeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Objects = objects
		o.Capabilities = gen.Capabilities{Findings: true}
	})

	t.Run("capabilities", func(t *testing.T) {
		if caps := get[gen.Capabilities](t, a, "/capabilities", a.team); !caps.Findings || caps.Scans {
			t.Errorf("capabilities = %+v, want findings only", caps)
		}
	})

	t.Run("findings group the sources of one issue", func(t *testing.T) {
		list := get[gen.FindingList](t, a, "/findings", a.platform)
		if len(list.Items) != 3 {
			t.Fatalf("findings = %+v, want site's lodash, ledger's lodash and the secret", list.Items)
		}
		top := list.Items[0]
		if top.Slug == nil || *top.Slug != "acme-web/site" || top.Severity != "critical" || !top.Kev ||
			!slices.Equal(top.Sources, []string{"grype", "trivy"}) || top.FixState != "fixed" {
			t.Errorf("top = %+v, want site's lodash: critical, KEV, fixed, grype and trivy", top)
		}
		if byAlias := get[gen.FindingList](t, a, "/findings?advisory="+ghsaLodash, a.platform); len(byAlias.Items) != 2 {
			t.Errorf("advisory by alias = %d items, want 2", len(byAlias.Items))
		}
		if high := get[gen.FindingList](t, a, "/findings?severity=high&kind=vulnerability", a.platform); len(high.Items) != 1 {
			t.Errorf("severity=high = %d items, want ledger's", len(high.Items))
		}
		purl := get[gen.FindingList](t, a, "/findings?purl="+url.QueryEscape("pkg:npm/lodash"), a.platform)
		if len(purl.Items) != 2 {
			t.Errorf("purl base = %d items, want 2", len(purl.Items))
		}
	})

	t.Run("the keyset pages", func(t *testing.T) {
		first := get[gen.FindingList](t, a, "/findings?limit=2", a.platform)
		if len(first.Items) != 2 || first.NextCursor == nil {
			t.Fatalf("page 1 = %+v", first)
		}
		next := get[gen.FindingList](t, a, "/findings?limit=2&cursor="+url.QueryEscape(*first.NextCursor), a.platform)
		if len(next.Items) != 1 || next.NextCursor != nil || next.Items[0].Id == first.Items[1].Id {
			t.Errorf("page 2 = %+v", next)
		}
		resp := a.client.Get("/findings?limit=2&kind=secret&cursor="+url.QueryEscape(*first.NextCursor), a.platform)
		if resp.Status != http.StatusBadRequest {
			t.Errorf("cursor under other filters = %d, want 400", resp.Status)
		}
	})

	t.Run("an unattached finding is an operator's only", func(t *testing.T) {
		op := get[gen.FindingList](t, a, "/findings?unattached=true", a.platform)
		if len(op.Items) != 1 || op.Items[0].RepoId != nil || op.Items[0].RuleId == nil || *op.Items[0].RuleId != "aws-access-key" {
			t.Fatalf("operator unattached = %+v", op.Items)
		}
		if team := get[gen.FindingList](t, a, "/findings?unattached=true", a.team); len(team.Items) != 0 {
			t.Errorf("team unattached = %+v, want none", team.Items)
		}
		path := fmt.Sprintf("/findings/%d", op.Items[0].Id)
		if resp := a.client.Get(path, a.team); resp.Status != http.StatusNotFound {
			t.Errorf("team GET %s = %d, want 404", path, resp.Status)
		}
		detail := get[gen.FindingDetail](t, a, path, a.platform)
		r := detail.Reports
		if len(r) != 1 || r[0].Location.File == nil || *r[0].Location.File != "prod.env" || r[0].Location.StartLine == nil {
			t.Errorf("secret reports = %+v", r)
		}
	})

	t.Run("a finding's detail", func(t *testing.T) {
		list := get[gen.FindingList](t, a, "/findings?repo=1", a.team)
		if len(list.Items) != 1 {
			t.Fatalf("site findings = %+v", list.Items)
		}
		d := get[gen.FindingDetail](t, a, fmt.Sprintf("/findings/%d", list.Items[0].Id), a.team)
		if len(d.Reports) != 2 || d.Reports[0].Source != "grype" || d.Reports[1].Source != "trivy" ||
			d.Severity != "critical" || d.State != "open" || d.Id != list.Items[0].Id {
			t.Errorf("detail = %+v", d)
		}
		if d.Advisory == nil || d.Advisory.Id != cveLodash || !slices.Equal(d.Advisory.Aliases, []string{ghsaLodash}) || !d.Kev {
			t.Errorf("advisory = %+v", d.Advisory)
		}
		if !slices.Equal(d.Reports[0].FixedVersions, []string{"4.17.21"}) {
			t.Errorf("fixed versions = %v", d.Reports[0].FixedVersions)
		}
		// Any report's id names the item.
		other := get[gen.FindingDetail](t, a, fmt.Sprintf("/findings/%d", d.Reports[1].Id), a.team)
		if other.Id != d.Id {
			t.Errorf("by trivy's report = %d, want %d", other.Id, d.Id)
		}
	})

	t.Run("an advisory's repositories follow the caller", func(t *testing.T) {
		all := get[gen.AdvisoryDetail](t, a, "/advisories/"+ghsaLodash, a.platform)
		if all.Id != cveLodash || len(all.Repositories) != 2 || all.Repositories[0].Slug != "acme-pay/ledger" {
			t.Errorf("platform advisory = %+v", all)
		}
		team := get[gen.AdvisoryDetail](t, a, "/advisories/"+cveLodash, a.team)
		if len(team.Repositories) != 1 || team.Repositories[0].Slug != "acme-web/site" ||
			team.Repositories[0].Severity != "critical" || !slices.Equal(team.Repositories[0].Purls, []string{"pkg:npm/lodash@4.17.20"}) {
			t.Errorf("team advisory repositories = %+v", team.Repositories)
		}
	})

	t.Run("components and scans", func(t *testing.T) {
		comps := get[gen.ComponentList](t, a, "/repositories/1/components?scope=direct&q=LODASH", a.team)
		if len(comps.Items) != 1 || comps.Items[0].Purl != "pkg:npm/lodash@4.17.20" ||
			!slices.Equal(comps.Items[0].Locations, []string{"package-lock.json"}) {
			t.Errorf("components = %+v", comps.Items)
		}
		if none := get[gen.ComponentList](t, a, "/repositories/1/components?scope=transitive", a.team); len(none.Items) != 0 {
			t.Errorf("transitive = %+v", none.Items)
		}
		scans := get[gen.ScanList](t, a, "/repositories/1/scans", a.team)
		if len(scans.Items) != 1 || scans.Items[0].Id != "g-site" || scans.Items[0].Outcome != "succeeded" {
			t.Errorf("scans = %+v", scans.Items)
		}
	})

	t.Run("the SBOM streams from the object store", func(t *testing.T) {
		resp := a.client.Get("/repositories/1/sbom", a.team)
		if resp.Status != http.StatusOK || string(resp.Body) != sbomSite {
			t.Fatalf("sbom = %d %q", resp.Status, resp.Body)
		}
		if cd := resp.Header.Get("Content-Disposition"); !strings.Contains(cd, `filename="acme-web-site.syft.cyclonedx.json"`) {
			t.Errorf("Content-Disposition = %q", cd)
		}
		if resp := a.client.Get("/repositories/1/sbom?format=spdx-json", a.team); resp.Status != http.StatusNotFound {
			t.Errorf("another format = %d, want 404", resp.Status)
		}
		if resp := a.client.Get("/repositories/3/sbom", a.platform); resp.Status != http.StatusNotFound {
			t.Errorf("an SBOM whose object is gone = %d, want 404", resp.Status)
		}
	})
}

// TestAPI_SecurityOwnerMatrix: team-web (acme-web only) reads no
// acme-pay row through any new endpoint, and an every-owner caller
// does (IMPL-0007 4.6).
func TestAPI_SecurityOwnerMatrix(t *testing.T) {
	st, objects := securitySeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) { o.Objects = objects })

	ledgerFindings := get[gen.FindingList](t, a, "/findings?repo=3", a.platform)
	if len(ledgerFindings.Items) != 1 {
		t.Fatalf("ledger findings = %+v", ledgerFindings.Items)
	}
	ledgerFinding := fmt.Sprintf("/findings/%d", ledgerFindings.Items[0].Id)

	for _, path := range []string{
		ledgerFinding, "/repositories/3/components", "/repositories/3/scans", "/repositories/3/sbom",
		"/findings?owner=acme-pay",
	} {
		if resp := a.client.Get(path, a.team); resp.Status != http.StatusNotFound {
			t.Errorf("team GET %s = %d, want 404", path, resp.Status)
		}
	}
	for _, path := range []string{ledgerFinding, "/repositories/3/components", "/repositories/3/scans"} {
		if resp := a.client.Get(path, a.platform); resp.Status != http.StatusOK {
			t.Errorf("platform GET %s = %d, want 200", path, resp.Status)
		}
	}

	for _, path := range []string{"/findings", "/findings?repo=3", "/findings?advisory=" + cveLodash} {
		for _, f := range get[gen.FindingList](t, a, path, a.team).Items {
			if f.Owner == nil || *f.Owner != "acme-web" {
				t.Errorf("team GET %s read %+v", path, f)
			}
		}
	}
	for _, r := range get[gen.AdvisoryDetail](t, a, "/advisories/"+cveLodash, a.team).Repositories {
		if r.Owner != "acme-web" {
			t.Errorf("team advisory read %+v", r)
		}
	}
}

// latency is the measured Postgres latency in a status document.
var latency = regexp.MustCompile(`"latency_ms":\d+,?`)

// TestAPI_StatusIgnoresSecurityData: /status over a store with security
// data is the status over the same store without it, field for field
// (IMPL-0007 4.5; DESIGN-0006 § Authorisation).
func TestAPI_StatusIgnoresSecurityData(t *testing.T) {
	status := func(st *store.Store) []byte {
		t.Helper()
		page := boopapi.NewStatusPage(&boopapi.StatusOptions{Reader: st, Version: "test", Now: func() time.Time { return seedNow }})
		page.Refresh(t.Context())
		a := newSeededAPI(t, st, func(o *boopapi.Options) { o.Status = page })
		resp := a.client.Get("/status", "")
		if resp.Status != http.StatusOK {
			t.Fatalf("status = %d: %s", resp.Status, resp.Body)
		}
		var s gen.Status
		if err := json.Unmarshal(resp.Body, &s); err != nil {
			t.Fatal(err)
		}
		s.UpdatedAt = time.Time{}
		b, err := json.Marshal(s)
		if err != nil {
			t.Fatal(err)
		}
		// Postgres latency is measured per request, not read from the
		// store: drop it before comparing.
		return latency.ReplaceAll(b, nil)
	}
	withSecurity, _ := securitySeeded(t)
	if got, want := status(withSecurity), status(seeded(t)); !bytes.Equal(got, want) {
		t.Errorf("status with security data:\n%s\nwithout:\n%s", got, want)
	}
}

// TestAPI_Scanners: /scanners lists the configured runners, with a
// match runner's last success and database age from its scan rows, and
// nothing with scans off (IMPL-0007 7.9).
func TestAPI_Scanners(t *testing.T) {
	st, _ := securitySeeded(t)
	off := newSeededAPI(t, st)
	if l := get[gen.ScannerList](t, off, "/scanners", off.team); len(l.Items) != 0 {
		t.Errorf("scanners with scans off = %+v", l.Items)
	}

	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Scanners = []boopapi.Scanner{
			{Name: "syft", Image: "syft:1", Phase: "tree"},
			{Name: "grype", Image: "grype:1", Phase: "match", MaxAge: 24 * time.Hour},
		}
	})
	l := get[gen.ScannerList](t, a, "/scanners", a.team)
	if len(l.Items) != 2 {
		t.Fatalf("scanners = %+v, want syft and grype", l.Items)
	}
	syft, grype := l.Items[0], l.Items[1]
	if syft.Name != "syft" || syft.Image != "syft:1" || syft.LastSuccessAt != nil || syft.DbVersion != nil {
		t.Errorf("syft = %+v, want its image and no runs", syft)
	}
	want := int64((30 * time.Hour).Seconds())
	if grype.LastSuccessAt == nil || !grype.LastSuccessAt.Equal(ago(10*time.Minute)) ||
		grype.DbAgeSeconds == nil || *grype.DbAgeSeconds != want || grype.DbStale == nil || !*grype.DbStale {
		t.Errorf("grype = %+v, want last success 10m ago and a 30h database, stale past 24h", grype)
	}
}
