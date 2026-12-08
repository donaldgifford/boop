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

package imports_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/imports/decode"
	"github.com/donaldgifford/boop/internal/imports/importrun"
	"github.com/donaldgifford/boop/internal/scan/grype"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
	"github.com/donaldgifford/boop/internal/store/storetest"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// The repositories boopd knows: acme/site, and acme/api, renamed from
// acme/old-api.
const (
	repoSite = 701
	repoAPI  = 702
)

var t0 = time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)

// memObjects is the object store in memory.
type memObjects struct {
	mu   sync.Mutex
	objs map[string][]byte
}

func (m *memObjects) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.objs == nil {
		m.objs = map[string][]byte{}
	}
	m.objs[key] = bytes.Clone(data)
	return artifacts.Object{Key: key}, nil
}

func (m *memObjects) Get(_ context.Context, key, _ string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.objs[key]
	if !ok {
		return nil, fmt.Errorf("%s: %w", key, artifacts.ErrNotFound)
	}
	return bytes.Clone(b), nil
}

// fixture is a migrated store with the two repositories, the importer
// over boopd_scan, and the read-only store the API reads through.
type fixture struct {
	owner   *pgxpool.Pool
	scan    *store.Store
	ro      *store.Store
	objects *memObjects
	im      *imports.Importer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	srv := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), srv.OwnerDSN(), slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	f := &fixture{owner: pool(t, srv.OwnerDSN()), objects: &memObjects{}}
	if _, err := f.owner.Exec(t.Context(), `INSERT INTO repositories (id, installation_id, owner, slug, updated_at) VALUES
		($1, 1, 'acme', 'acme/site', $3), ($2, 1, 'acme', 'acme/api', $3)`, repoSite, repoAPI, t0); err != nil {
		t.Fatalf("seed repositories: %v", err)
	}
	f.scan = store.New(pool(t, srv.RoleDSN(storetest.RoleScan)), storetest.RoleScan, nil)
	f.ro = store.New(pool(t, srv.RoleDSN(storetest.RoleRO)), storetest.RoleRO, nil)
	f.im = &imports.Importer{Store: f.scan, Repos: imports.StoreRepos(f.scan), Objects: f.objects}
	return f
}

func pool(t *testing.T, dsn string) *pgxpool.Pool {
	t.Helper()
	p, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func (f *fixture) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := f.owner.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) importFile(t *testing.T, src *imports.Source, path string, raw *imports.Raw) *imports.Outcome {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw.Body = body
	return f.importRaw(t, src, raw)
}

func (f *fixture) importRaw(t *testing.T, src *imports.Source, raw *imports.Raw) *imports.Outcome {
	t.Helper()
	a, ok := decode.Lookup(src.Adapter)
	if !ok {
		t.Fatalf("no adapter %s", src.Adapter)
	}
	if raw.ReceivedAt.IsZero() {
		raw.ReceivedAt = t0
	}
	out, err := f.im.Import(t.Context(), src, a, raw)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	return out
}

func pushSource(name, adapter string) *imports.Source {
	return &imports.Source{Name: name, Adapter: adapter, Mode: config.SourcePush, Limits: imports.DefaultLimits()}
}

const (
	grypeCDX = "decode/testdata/grype/node.cdx.json"
	syftCDX  = "../scan/testdata/syft/node.cdx.json"
)

// Criterion 1: a CycloneDX file with a vulnerabilities section produces
// components and findings under the named source; the document is kept.
func TestImport_CycloneDXWithVulnerabilities(t *testing.T) {
	f := newFixture(t)
	out := f.importFile(t, pushSource("ci-grype", "cyclonedx"), grypeCDX, &imports.Raw{Repo: "acme/site"})
	if out.Outcome != store.ImportAppliedOutcome || out.RepoID != repoSite || !out.Full || out.Findings == 0 || out.Components == 0 {
		t.Fatalf("outcome = %+v", out)
	}
	if n := f.count(t, "SELECT count(*) FROM components WHERE repo_id = $1 AND source = 'ci-grype'", repoSite); n != out.Components {
		t.Errorf("components = %d, want %d", n, out.Components)
	}
	if n := f.count(t, "SELECT count(*) FROM findings WHERE repo_id = $1 AND source = 'ci-grype' AND state = 'open'", repoSite); n != out.Findings {
		t.Errorf("findings = %d, want %d", n, out.Findings)
	}
	if n := f.count(t, "SELECT count(*) FROM sboms WHERE repo_id = $1 AND source = 'ci-grype'", repoSite); n != 1 {
		t.Errorf("sboms = %d, want 1", n)
	}
	if n := f.count(t, "SELECT count(*) FROM imports WHERE id = $1 AND outcome = 'applied' AND full_set", out.ID); n != 1 {
		t.Errorf("imports rows = %d", n)
	}
	if _, ok := f.objects.objs[out.ObjectKey]; !ok || !strings.HasPrefix(out.ObjectKey, "import/ci-grype/") {
		t.Errorf("object %q not stored", out.ObjectKey)
	}
	rows, err := f.ro.Sources(t.Context(), store.Scope{All: true}, true, t0.Add(-time.Hour))
	if err != nil || len(rows) != 1 || rows[0].Name != "ci-grype" || rows[0].LastOkAt == nil || rows[0].Documents != 1 {
		t.Errorf("sources = %+v, %v", rows, err)
	}
}

// Criterion 2: every hostile document is rejected and recorded, and
// none leaves a component, a finding, an SBOM or an advisory behind.
func TestImport_HostileSetLeavesNothing(t *testing.T) {
	f := newFixture(t)
	grypeBody, err := os.ReadFile(grypeCDX)
	if err != nil {
		t.Fatal(err)
	}
	nested := strings.Repeat("[", 200) + strings.Repeat("]", 200)
	small := pushSource("hostile", "cyclonedx")
	small.Limits.MaxDocument = 1 << 10
	fewFindings := pushSource("hostile", "cyclonedx")
	fewFindings.Limits.MaxFindings = 1
	cases := []struct {
		name string
		src  *imports.Source
		body []byte
	}{
		{"oversized", small, grypeBody},
		{"too many findings", fewFindings, grypeBody},
		{"deeply nested", pushSource("hostile", "cyclonedx"), []byte(nested)},
		{"not JSON", pushSource("hostile", "sarif"), []byte("<sarif/>")},
		{"wrong type", pushSource("hostile", "spdx"), grypeBody},
		{"unknown boopd field", pushSource("hostile", "boopd"), []byte(`{"boopd":1,"repo":"acme/site","shell":"rm -rf /"}`)},
		{
			"no advisory", pushSource("hostile", "boopd"),
			[]byte(`{"boopd":1,"repo":"acme/site","findings":[{"kind":"vulnerability","purl":"pkg:npm/a@1"}]}`),
		},
	}
	for i, c := range cases {
		out := f.importRaw(t, c.src, &imports.Raw{Body: c.body, ReceivedAt: t0.Add(time.Duration(i) * time.Second)})
		if out.Outcome != store.ImportRejectedOutcome || out.Reason == "" {
			t.Errorf("%s: outcome = %+v, want rejected with a reason", c.name, out)
		}
	}
	for table, query := range map[string]string{
		"components": "SELECT count(*) FROM components WHERE source = 'hostile'",
		"findings":   "SELECT count(*) FROM findings WHERE source = 'hostile'",
		"sboms":      "SELECT count(*) FROM sboms WHERE source = 'hostile'",
		"advisories": "SELECT count(*) FROM advisories",
		"applied":    "SELECT count(*) FROM imports WHERE outcome <> 'rejected'",
	} {
		if n := f.count(t, query); n != 0 {
			t.Errorf("%s = %d after the hostile set, want 0", table, n)
		}
	}
	if n := f.count(t, "SELECT count(*) FROM imports WHERE source = 'hostile' AND outcome = 'rejected'"); n != len(cases) {
		t.Errorf("rejected imports = %d, want %d", n, len(cases))
	}
	// Inert, not rejected: script in a title and a javascript: URL are
	// stored as plain text and dropped.
	out := f.importRaw(t, pushSource("inert", "boopd"), &imports.Raw{Body: []byte(`{"boopd":1,"repo":"acme/site",
		"findings":[{"kind":"vulnerability","advisory_id":"CVE-2026-1","purl":"pkg:npm/a@1","title":"<script>alert(1)</script>"}],
		"advisories":[{"id":"CVE-2026-1","summary":"<img onerror=x>","urls":["javascript:alert(1)","https://example.com/a"]}]}`)})
	if out.Outcome != store.ImportAppliedOutcome {
		t.Fatalf("inert document = %+v", out)
	}
	var urls []string
	if err := f.owner.QueryRow(t.Context(), "SELECT urls FROM advisories WHERE id = 'CVE-2026-1'").Scan(&urls); err != nil ||
		!slices.Equal(urls, []string{"https://example.com/a"}) {
		t.Errorf("advisory urls = %v, %v; want the https one only", urls, err)
	}
}

// osvServer serves /v1/querybatch and /v1/vulns/{id} from the
// osv-scanner fixture's records: lodash@4.17.15 is affected by
// GHSA-35jh-r3h4-6jhm (CVE-2021-23337), unless quiet is set.
func osvServer(t *testing.T, quiet *bool) *httptest.Server {
	t.Helper()
	body, err := os.ReadFile("decode/testdata/hand/osv-scanner.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Results []struct {
			Packages []struct {
				Vulnerabilities []json.RawMessage `json:"vulnerabilities"`
			} `json:"packages"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	lodash := doc.Results[0].Packages[0].Vulnerabilities[0]
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/querybatch", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Queries []struct {
				Package struct{ PURL string } `json:"package"`
			} `json:"queries"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		type res struct {
			Vulns []map[string]string `json:"vulns,omitempty"`
		}
		out := struct {
			Results []res `json:"results"`
		}{Results: make([]res, len(req.Queries))}
		for i, q := range req.Queries {
			if q.Package.PURL == "pkg:npm/lodash@4.17.15" && !*quiet {
				out.Results[i].Vulns = []map[string]string{{"id": "GHSA-35jh-r3h4-6jhm"}}
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /v1/vulns/GHSA-35jh-r3h4-6jhm", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(lodash)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// Criterion 3 and 10.10: boopd's SBOM of acme/site gives the osv source
// lodash@4.17.15 to ask about; osv and Grype report CVE-2021-23337 on it
// and the read groups them as one row with both sources. osv is
// partial, so a pull that no longer reports it resolves nothing; the
// stale check labels it, then resolves it, and the item stays open on
// Grype's report.
func TestImport_OSVAndGrypeOneRow(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	syftBody, err := os.ReadFile(syftCDX)
	if err != nil {
		t.Fatal(err)
	}
	comps, err := findings.ComponentsFromCycloneDX(syftBody)
	if err != nil {
		t.Fatal(err)
	}
	grypeJSON, err := os.ReadFile("../scan/testdata/grype/node.json")
	if err != nil {
		t.Fatal(err)
	}
	res, err := grype.Runner{}.Parse(bytes.NewReader(grypeJSON), nil)
	if err != nil {
		t.Fatal(err)
	}
	// What a scan and a match record for acme/site.
	if err := f.scan.Append(ctx,
		store.Event{
			Key: store.SBOMStoredKey(repoSite, "syft", "sum"), OccurredAt: t0, Kind: store.KindSBOMStored, Source: store.SourceWorker,
			RepoID: repoSite, Summary: "sbom",
			Data: &store.SBOMStored{V: 1, SBOM: findings.SBOM{
				RepoID: repoSite, CommitSHA: "abc", Source: "syft", Format: "cyclonedx-json", ObjectKey: "sbom/x", SHA256: "sum",
				ComponentCount: len(comps), GeneratedAt: t0,
			}, Components: comps},
		},
		store.Event{
			Key: store.FindingsSyncedKey(repoSite, "grype", "m1"), OccurredAt: t0, Kind: store.KindFindingsSynced,
			Source: store.SourceWorker, RepoID: repoSite, Summary: "grype",
			Data: &store.FindingsSynced{V: 1, ScanID: "m1", Source: "grype", ObservedAt: t0, Full: true, Findings: res.Findings},
		},
	); err != nil {
		t.Fatalf("seed the scan: %v", err)
	}

	quiet := false
	srv := osvServer(t, &quiet)
	cfg := &config.Config{Sources: []*config.Source{{
		Name: "osv", Adapter: "osv", Mode: config.SourcePull, Endpoint: srv.URL, StaleAfter: 14 * 24 * time.Hour,
		MaxDocument: 50 << 20, MaxComponents: 50000, MaxFindings: 20000,
	}}}
	acts := importrun.New(&importrun.Deps{
		Config: cfg, Store: f.scan, Objects: f.objects, HTTP: srv.Client(), Logger: slog.New(slog.DiscardHandler),
	})
	pulled, err := acts.PullSource(ctx, &workflows.PullSourceInput{Source: "osv", At: t0.Add(time.Hour)})
	if err != nil {
		t.Fatalf("PullSource: %v", err)
	}
	if pulled.Documents != 1 || pulled.Applied != 1 || pulled.Cursor == "" {
		t.Errorf("pull = %+v, want one document for acme/site", pulled)
	}

	row := func() db.ListFindingsRow {
		t.Helper()
		repo, adv := int64(repoSite), "CVE-2021-23337"
		rows, err := f.ro.Findings(ctx, store.Scope{All: true}, true, &db.ListFindingsParams{RepoID: &repo, Advisory: &adv, Lim: 10})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 {
			t.Fatalf("CVE-2021-23337 rows = %+v, want one", rows)
		}
		return rows[0]
	}
	if r := row(); !slices.Equal(r.Sources, []string{"grype", "osv"}) || r.State != "open" {
		t.Errorf("row = %+v, want one open row from grype and osv", r)
	}

	// The next pull no longer reports it: partial, so nothing resolves.
	quiet = true
	if _, err := acts.PullSource(ctx, &workflows.PullSourceInput{Source: "osv", At: t0.Add(2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	osvState := func() (state string, stale bool, reason *string) {
		t.Helper()
		if err := f.owner.QueryRow(ctx, `SELECT state, stale, resolved_reason FROM findings
			WHERE source = 'osv' AND repo_id = $1`, repoSite).Scan(&state, &stale, &reason); err != nil {
			t.Fatal(err)
		}
		return state, stale, reason
	}
	if st, stale, _ := osvState(); st != "open" || stale {
		t.Errorf("osv finding after a silent pull = %s stale %v, want open", st, stale)
	}

	// The stale check: unseen for stale_after, labelled; at the next
	// check, resolved with reason stale.
	check := func(at time.Time) *workflows.SourceStaleResult {
		t.Helper()
		r, err := acts.CheckSourceStale(ctx, &workflows.CheckSourceStaleInput{Source: "osv", At: at})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := check(t0.Add(24 * time.Hour)); r.Recorded {
		t.Errorf("check a day on = %+v, want nothing to record", r)
	}
	if r := check(t0.Add(15 * 24 * time.Hour)); !r.Recorded || r.Due != 1 {
		t.Errorf("check after stale_after = %+v", r)
	}
	if st, stale, _ := osvState(); st != "open" || !stale {
		t.Errorf("osv finding after the first check = %s stale %v, want open and stale", st, stale)
	}
	check(t0.Add(16 * 24 * time.Hour))
	if st, _, reason := osvState(); st != "resolved" || reason == nil || *reason != "stale" {
		t.Errorf("osv finding after the second check = %s %v, want resolved, stale", st, reason)
	}
	// The item stays open while Grype reports it; sources still lists
	// every report, the resolved one included.
	if r := row(); r.State != "open" {
		t.Errorf("row after osv drained = %+v, want open on grype's report", r)
	}
}

// Full against partial: a full document resolves what it leaves out; a
// partial one does not.
func TestImport_FullAndPartial(t *testing.T) {
	f := newFixture(t)
	body, err := os.ReadFile(grypeCDX)
	if err != nil {
		t.Fatal(err)
	}
	var bom map[string]any
	if err := json.Unmarshal(body, &bom); err != nil {
		t.Fatal(err)
	}
	vulns := bom["vulnerabilities"].([]any)
	first, err := f.im.Import(t.Context(), pushSource("ci-grype", "cyclonedx"), mustLookup(t, "cyclonedx"),
		&imports.Raw{Body: body, Repo: "acme/site", ReceivedAt: t0})
	if err != nil || !first.Full {
		t.Fatalf("first = %+v, %v", first, err)
	}
	open := func(src string) int {
		return f.count(t, "SELECT count(*) FROM findings WHERE repo_id = $1 AND source = $2 AND state = 'open'", repoSite, src)
	}
	all := open("ci-grype")
	if all < 2 {
		t.Fatalf("open findings = %d, want several", all)
	}

	bom["vulnerabilities"] = vulns[:1]
	fewer, err := json.Marshal(bom)
	if err != nil {
		t.Fatal(err)
	}
	second := &imports.Raw{Body: fewer, Repo: "acme/site", ReceivedAt: t0.Add(time.Hour)}
	if out := f.importRaw(t, pushSource("ci-grype", "cyclonedx"), second); !out.Full {
		t.Fatalf("second = %+v", out)
	}
	if n := open("ci-grype"); n != 1 {
		t.Errorf("open after a full set with one = %d, want 1", n)
	}

	// The same as a partial set: a SARIF document's findings are added,
	// and a later one without them resolves nothing.
	sarif := func(rules ...string) []byte {
		results := make([]string, 0, len(rules))
		for _, r := range rules {
			results = append(results, fmt.Sprintf(`{"ruleId":%q,"level":"error","message":{"text":"m"},
				"locations":[{"physicalLocation":{"artifactLocation":{"uri":"main.tf"},"region":{"startLine":1}}}]}`, r))
		}
		return []byte(`{"version":"2.1.0","runs":[{"tool":{"driver":{"name":"ci","rules":[]}},"results":[` +
			strings.Join(results, ",") + `]}]}`)
	}
	f.importRaw(t, pushSource("ci-sarif", "sarif"), &imports.Raw{Body: sarif("R1", "R2"), Repo: "acme/site", ReceivedAt: t0})
	later := &imports.Raw{Body: sarif("R1"), Repo: "acme/site", ReceivedAt: t0.Add(time.Hour)}
	if out := f.importRaw(t, pushSource("ci-sarif", "sarif"), later); out.Full {
		t.Errorf("SARIF document is full: %+v", out)
	}
	if n := open("ci-sarif"); n != 2 {
		t.Errorf("open after a partial set with one = %d, want both", n)
	}
}

func mustLookup(t *testing.T, format string) imports.Adapter {
	t.Helper()
	a, ok := decode.Lookup(format)
	if !ok {
		t.Fatalf("no adapter %s", format)
	}
	return a
}

// Subjects: an explicit repository, the document's own repository by
// ID after a rename, and an unknown one, which is recorded unattached.
func TestImport_Subjects(t *testing.T) {
	f := newFixture(t)
	doc := func(fields string) []byte {
		return []byte(`{"boopd":1,` + fields + `,"findings":[{"kind":"misconfig","rule_id":"R1","severity":"low",
			"location":{"file":"main.tf"}}]}`)
	}
	cases := []struct {
		name      string
		raw       imports.Raw
		repo      int64
		unmatched bool
	}{
		{"explicit", imports.Raw{Body: doc(`"repo":"acme/gone"`), Repo: "acme/site"}, repoSite, false},
		{"renamed, by its id", imports.Raw{Body: doc(`"repo_id":702,"repo_url":"https://github.com/acme/old-api"`)}, repoAPI, false},
		{"renamed, by its old name", imports.Raw{Body: doc(`"repo_url":"https://github.com/acme/old-api"`)}, 0, true},
		{"unknown", imports.Raw{Body: doc(`"repo":"acme/gone"`)}, 0, true},
		{"none", imports.Raw{Body: doc(`"generator":"ci"`)}, 0, false},
	}
	for i, c := range cases {
		c.raw.ReceivedAt = t0.Add(time.Duration(i) * time.Minute)
		out := f.importRaw(t, pushSource("ci", "boopd"), &c.raw)
		if out.Outcome != store.ImportAppliedOutcome || out.RepoID != c.repo || out.Unmatched != c.unmatched {
			t.Errorf("%s: outcome = %+v, want repo %d unmatched %v", c.name, out, c.repo, c.unmatched)
		}
	}
	if n := f.count(t, "SELECT count(*) FROM findings WHERE source = 'ci' AND repo_id IS NULL"); n != 1 {
		t.Errorf("unattached findings = %d, want the one finding, fingerprinted once", n)
	}
	if n := f.count(t, "SELECT count(*) FROM imports WHERE source = 'ci' AND unmatched"); n != 2 {
		t.Errorf("unmatched imports = %d, want 2", n)
	}
}

// Round trip: boopd's own SBOM re-imported under another source gives
// the same components.
func TestImport_OwnSBOMRoundTrip(t *testing.T) {
	f := newFixture(t)
	body, err := os.ReadFile(syftCDX)
	if err != nil {
		t.Fatal(err)
	}
	comps, err := findings.ComponentsFromCycloneDX(body)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.scan.Append(t.Context(), store.Event{
		Key: store.SBOMStoredKey(repoSite, "syft", "sum"), OccurredAt: t0, Kind: store.KindSBOMStored, Source: store.SourceWorker,
		RepoID: repoSite, Summary: "sbom",
		Data: &store.SBOMStored{V: 1, SBOM: findings.SBOM{
			RepoID: repoSite, CommitSHA: "abc", Source: "syft", Format: "cyclonedx-json", ObjectKey: "sbom/x", SHA256: "sum",
			ComponentCount: len(comps), GeneratedAt: t0,
		}, Components: comps},
	}); err != nil {
		t.Fatal(err)
	}
	f.importFile(t, pushSource("ci-syft", "cyclonedx"), syftCDX, &imports.Raw{Repo: "acme/site"})
	components := func(src string) []string {
		rows, err := f.owner.Query(t.Context(), `SELECT purl || '|' || purl_base || '|' || version || '|' || distro || '|' ||
			scope || '|' || array_to_string(locations, ',') FROM components WHERE repo_id = $1 AND source = $2 ORDER BY purl`, repoSite, src)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	own, imported := components("syft"), components("ci-syft")
	if len(own) == 0 || !slices.Equal(own, imported) {
		t.Errorf("components:\n syft    %v\n ci-syft %v", own, imported)
	}
}

// The github-dependabot source, through PullSource and the scan App
// against the fake GitHub: an open alert becomes a finding on its
// repository, and since each document is every open alert, the alert
// Dependabot closes resolves its finding on the next pull (IMPL-0007
// 11.4).
func TestImport_DependabotPull(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	gh := fakegithub.New(t)
	gh.SetRepos(fakegithub.Repo{ID: repoAPI, NodeID: "R_702", Slug: "acme/api", DefaultBranch: "main"})
	lodash := fakegithub.DependabotAlert{
		Number: 1, Ecosystem: "npm", Package: "lodash", Manifest: "package-lock.json", GHSA: "GHSA-35jh-r3h4-6jhm",
		CVE: "CVE-2021-23337", Summary: "Command Injection in lodash", Severity: "high", Range: "< 4.17.21", Patched: "4.17.21",
	}
	gh.SetDependabotAlerts("acme/api", lodash)
	cfg := &config.Config{
		Apps: []*config.App{{
			Name: "boop-scan", AppID: 2, Role: config.RoleScan, Endpoint: gh.BaseURL(), PrivateKey: config.NewSecret(gh.PEM),
			Permissions: map[string]string{config.PermissionDependabotAlerts: config.PermissionRead},
		}},
		Sources: []*config.Source{{
			Name: "dependabot", Adapter: config.AdapterDependabot, Mode: config.SourcePull, App: "boop-scan",
			StaleAfter: 14 * 24 * time.Hour, MaxDocument: 50 << 20, MaxComponents: 50000, MaxFindings: 20000,
		}},
	}
	acts := importrun.New(&importrun.Deps{Config: cfg, Store: f.scan, Objects: f.objects, Logger: slog.New(slog.DiscardHandler)})
	open := func() []db.ListFindingsRow {
		t.Helper()
		repo, src, state := int64(repoAPI), "dependabot", "open"
		rows, err := f.ro.Findings(ctx, store.Scope{All: true}, true, &db.ListFindingsParams{RepoID: &repo, Source: &src, State: &state, Lim: 10})
		if err != nil {
			t.Fatal(err)
		}
		return rows
	}

	pulled, err := acts.PullSource(ctx, &workflows.PullSourceInput{Source: "dependabot", At: t0})
	if err != nil {
		t.Fatalf("PullSource: %v", err)
	}
	if pulled.Documents != 1 || pulled.Applied != 1 {
		t.Errorf("pull = %+v", pulled)
	}
	if rows := open(); len(rows) != 1 || rows[0].AdvisoryID != "CVE-2021-23337" {
		t.Fatalf("open findings = %+v, want lodash's", rows)
	}

	lodash.State = "fixed"
	gh.SetDependabotAlerts("acme/api", lodash)
	if _, err := acts.PullSource(ctx, &workflows.PullSourceInput{Source: "dependabot", At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if rows := open(); len(rows) != 0 {
		t.Errorf("open findings after the fix = %+v, want none", rows)
	}
}
