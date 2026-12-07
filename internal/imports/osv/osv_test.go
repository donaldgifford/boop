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

package osv_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports/osv"
	"github.com/donaldgifford/boop/internal/store/db"
)

type purls []db.ComponentPURLsRow

func (p purls) ComponentPURLs(context.Context) ([]db.ComponentPURLsRow, error) { return p, nil }

// fakeOSV is /v1/querybatch and /v1/vulns/{id} over a table of purl to
// record ids; one purl's answer is paged.
type fakeOSV struct {
	mu      sync.Mutex
	batches [][]string
	fetched []string
	vulns   map[string][]string
	paged   string
}

func (f *fakeOSV) handler(t *testing.T) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/querybatch", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Queries []struct {
				Package   struct{ PURL string } `json:"package"`
				PageToken string                `json:"page_token"`
			} `json:"queries"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		type vuln struct {
			ID       string `json:"id"`
			Modified string `json:"modified"`
		}
		type result struct {
			Vulns         []vuln `json:"vulns,omitempty"`
			NextPageToken string `json:"next_page_token,omitempty"`
		}
		var batch []string
		out := struct {
			Results []result `json:"results"`
		}{}
		for _, q := range req.Queries {
			batch = append(batch, q.Package.PURL)
			ids := f.vulns[q.Package.PURL]
			var res result
			switch {
			case q.Package.PURL == f.paged && q.PageToken == "":
				ids, res.NextPageToken = ids[:1], "page-2"
			case q.Package.PURL == f.paged:
				ids = ids[1:]
			}
			for _, id := range ids {
				res.Vulns = append(res.Vulns, vuln{ID: id, Modified: "2026-01-01T00:00:00Z"})
			}
			out.Results = append(out.Results, res)
		}
		f.mu.Lock()
		f.batches = append(f.batches, batch)
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("GET /v1/vulns/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		f.mu.Lock()
		f.fetched = append(f.fetched, id)
		f.mu.Unlock()
		if id == "GHSA-gone" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "modified": "2026-01-01T00:00:00Z", "summary": "advisory " + id,
			"affected": []map[string]any{{
				"package": map[string]any{"ecosystem": "npm", "name": "lodash", "purl": "pkg:npm/lodash"},
				"ranges":  []map[string]any{{"type": "SEMVER", "events": []map[string]string{{"introduced": "0"}, {"fixed": "4.17.21"}}}},
			}},
			"database_specific": map[string]any{"severity": "HIGH"},
		})
	})
	return mux
}

// A pull asks about each canonical purl once, in batches, follows a
// page token, fetches each record once, and writes one partial document
// per repository with an affected package (IMPL-0007 10.9).
func TestPull(t *testing.T) {
	t.Parallel()
	f := &fakeOSV{
		vulns: map[string][]string{
			"pkg:npm/lodash@4.17.15": {"GHSA-35jh-r3h4-6jhm", "GHSA-p6mc-m468-83gw"},
			"pkg:npm/minimist@1.2.0": {"GHSA-35jh-r3h4-6jhm", "GHSA-gone"},
		},
		paged: "pkg:npm/lodash@4.17.15",
	}
	srv := httptest.NewServer(f.handler(t))
	t.Cleanup(srv.Close)
	at := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	a := osv.New(srv.URL+"/", srv.Client(), purls{
		{Purl: "pkg:npm/express@4.0.0", RepoIds: []int64{9}},
		{Purl: "pkg:npm/lodash@4.17.15", RepoIds: []int64{7, 8}},
		{Purl: "pkg:npm/minimist@1.2.0", RepoIds: []int64{8}},
		{Purl: "not a purl", RepoIds: []int64{7}},
	}).WithBatch(2)
	a.Now = func() time.Time { return at }

	docs, next, err := a.Pull(t.Context(), "")
	if err != nil {
		t.Fatal(err)
	}
	if next != "2026-12-05T12:00:00Z" {
		t.Errorf("next = %q", next)
	}
	// A batch of two with lodash's second page, then a batch of one.
	want := [][]string{
		{"pkg:npm/express@4.0.0", "pkg:npm/lodash@4.17.15"}, {"pkg:npm/lodash@4.17.15"}, {"pkg:npm/minimist@1.2.0"},
	}
	if !slices.EqualFunc(f.batches, want, slices.Equal) {
		t.Errorf("batches = %v, want %v", f.batches, want)
	}
	slices.Sort(f.fetched)
	if !slices.Equal(f.fetched, []string{"GHSA-35jh-r3h4-6jhm", "GHSA-gone", "GHSA-p6mc-m468-83gw"}) {
		t.Errorf("fetched = %v, want each record once", f.fetched)
	}
	if len(docs) != 2 || docs[0].RepoID != 7 || docs[1].RepoID != 8 {
		t.Fatalf("documents = %+v, want repositories 7 and 8", docs)
	}
	counts := map[int64]int{7: 2, 8: 3}
	for _, d := range docs {
		if d.Cursor != next {
			t.Errorf("repository %d cursor = %q", d.RepoID, d.Cursor)
		}
		doc, err := a.Decode(d.Body)
		if err != nil {
			t.Fatalf("decode repository %d: %v", d.RepoID, err)
		}
		if doc.Full {
			t.Errorf("repository %d document is full; a query is partial", d.RepoID)
		}
		if len(doc.Findings) != counts[d.RepoID] {
			t.Errorf("repository %d findings = %+v", d.RepoID, doc.Findings)
		}
		for _, fd := range doc.Findings {
			if fd.Kind != findings.KindVulnerability || !strings.Contains(fd.PURL, "@") || fd.Severity != findings.SeverityHigh {
				t.Errorf("repository %d finding = %+v", d.RepoID, fd)
			}
		}
	}
}

// A failing API fails the pull; nothing is returned.
func TestPull_Errors(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	a := osv.New(srv.URL, srv.Client(), purls{{Purl: "pkg:npm/lodash@4.17.15", RepoIds: []int64{7}}})
	docs, _, err := a.Pull(t.Context(), "")
	var se *osv.StatusError
	if !errors.As(err, &se) || se.Code != http.StatusServiceUnavailable || docs != nil {
		t.Errorf("Pull = %v, %v; want the 503", docs, err)
	}
	if a.Name() != "osv" {
		t.Errorf("Name = %q", a.Name())
	}
}
