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
	"net/http"
	"slices"
	"testing"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// importEvents are three imports over seedEvents' repositories: osv's
// document for site (acme-web) and for ledger (acme-pay), and a
// ci-grype document rejected before its subject was known.
func importEvents() []store.Event {
	at := ago(time.Hour)
	applied := func(id string, repo int64, slug string, at time.Time) []store.Event {
		return []store.Event{
			{
				Key: store.ImportReceivedKey(id), OccurredAt: at, Kind: store.KindImportReceived, Source: store.SourceImport,
				Summary: "received",
				Data: &store.ImportReceived{
					V: 1, ID: id, Source: "osv", Mode: "pull", Format: "osv", ObjectKey: "import/osv/" + id, SHA256: "s-" + id,
					Size: 120, ReceivedAt: at,
				},
			},
			{
				Key: store.ImportAppliedKey(id), OccurredAt: at, Kind: store.KindImportApplied, Source: store.SourceImport,
				RepoID: repo, CauseKey: store.ImportReceivedKey(id), Summary: "applied",
				Data: &store.ImportApplied{
					V: 1, ID: id, Source: "osv", Adapter: "osv", Mode: "pull", RepoID: repo, Subject: slug,
					Findings: 1, Advisories: 1, AppliedAt: at,
				},
			},
		}
	}
	rejected := []store.Event{
		{
			Key: store.ImportReceivedKey("rej"), OccurredAt: at, Kind: store.KindImportReceived, Source: store.SourceImport,
			Summary: "received",
			Data: &store.ImportReceived{
				V: 1, ID: "rej", Source: "ci-grype", Mode: "push", Format: "cyclonedx", SHA256: "s-rej", Size: 1 << 30, ReceivedAt: at,
			},
		},
		{
			Key: store.ImportRejectedKey("rej"), OccurredAt: at, Kind: store.KindImportRejected, Source: store.SourceImport,
			CauseKey: store.ImportReceivedKey("rej"), Summary: "rejected",
			Data: &store.ImportRejected{
				V: 1, ID: "rej", Source: "ci-grype", Adapter: "cyclonedx", Mode: "push", Reason: "document over 50Mi", RejectedAt: at,
			},
		},
	}
	return slices.Concat(applied("site", 1, "acme-web/site", at), applied("ledger", 3, "acme-pay/ledger", at.Add(time.Minute)), rejected)
}

func importsSeeded(t *testing.T) *store.Store {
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
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(), slices.Concat(seedEvents(), importEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return store.New(ro, "boopd_ro", nil)
}

// TestAPI_Imports: /imports lists what a caller may see, newest first and
// paged; an unattached import is an operator's only; /imports/{id} is
// 404 outside the caller's owners; /sources lists the configured sources
// with their status rows, counted over the caller's owners unless they
// see every owner (IMPL-0007 10.11, DESIGN-0013 OQ12).
func TestAPI_Imports(t *testing.T) {
	st := importsSeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Sources = []boopapi.Source{
			{Name: "osv", Adapter: "osv", Mode: "pull", Every: 6 * time.Hour, StaleAfter: 336 * time.Hour},
			{Name: "ci-grype", Adapter: "cyclonedx", Mode: "push", Every: time.Hour, StaleAfter: 336 * time.Hour},
			{Name: "quiet", Adapter: "sarif", Mode: "push", Every: time.Hour, StaleAfter: time.Hour},
		}
	})

	ids := func(l gen.ImportList) []string {
		out := make([]string, 0, len(l.Items))
		for _, i := range l.Items {
			out = append(out, i.Id)
		}
		return out
	}
	if got := ids(get[gen.ImportList](t, a, "/imports", a.platform)); !slices.Equal(got, []string{"ledger", "site", "rej"}) &&
		!slices.Equal(got, []string{"ledger", "rej", "site"}) {
		t.Errorf("operator imports = %v, want all three, ledger first", got)
	}
	if got := ids(get[gen.ImportList](t, a, "/imports", a.team)); !slices.Equal(got, []string{"site"}) {
		t.Errorf("team-web imports = %v, want site only", got)
	}
	if got := ids(get[gen.ImportList](t, a, "/imports?outcome=rejected", a.platform)); !slices.Equal(got, []string{"rej"}) {
		t.Errorf("rejected imports = %v", got)
	}
	if got := ids(get[gen.ImportList](t, a, "/imports?source=osv", a.platform)); len(got) != 2 {
		t.Errorf("osv imports = %v", got)
	}
	first := get[gen.ImportList](t, a, "/imports?limit=1", a.platform)
	if len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	second := get[gen.ImportList](t, a, "/imports?limit=1&cursor="+*first.NextCursor, a.platform)
	if len(second.Items) != 1 || second.Items[0].Id == first.Items[0].Id {
		t.Errorf("second page = %+v", second)
	}

	site := get[gen.Import](t, a, "/imports/site", a.team)
	if site.Outcome != store.ImportAppliedOutcome || site.RepoId == nil || *site.RepoId != 1 || site.Slug == nil ||
		*site.Slug != "acme-web/site" || site.Findings != 1 || site.AppliedAt == nil {
		t.Errorf("site import = %+v", site)
	}
	rej := get[gen.Import](t, a, "/imports/rej", a.platform)
	if rej.Outcome != store.ImportRejectedOutcome || rej.RejectReason == nil || *rej.RejectReason != "document over 50Mi" || rej.RepoId != nil {
		t.Errorf("rejected import = %+v", rej)
	}
	for _, path := range []string{"/imports/ledger", "/imports/rej", "/imports/missing"} {
		if resp := a.client.Get(path, a.team); resp.Status != http.StatusNotFound {
			t.Errorf("%s as team-web = %d, want 404", path, resp.Status)
		}
	}

	// An owner sees every source's status row, counted over their own
	// repositories, with no other owner's reject as its last error
	// (DESIGN-0013 OQ12; IMPL-0007 note of 2026-12-08: was 403).
	own := get[gen.SourceList](t, a, "/sources", a.team)
	if len(own.Items) != 3 {
		t.Fatalf("sources as team-web = %+v", own.Items)
	}
	if o := own.Items[0]; o.Name != "osv" || o.Documents != 1 || o.Findings != 1 || o.LastOkAt == nil {
		t.Errorf("osv as team-web = %+v, want the site import only", o)
	}
	if c := own.Items[1]; c.Name != "ci-grype" || c.Documents != 0 || c.Rejects != 0 || c.LastError != nil || c.LastErrorAt != nil {
		t.Errorf("ci-grype as team-web = %+v, want no counts and no other owner's reject", c)
	}
	src := get[gen.SourceList](t, a, "/sources", a.platform)
	if len(src.Items) != 3 {
		t.Fatalf("sources = %+v", src.Items)
	}
	osv, ci, quiet := src.Items[0], src.Items[1], src.Items[2]
	if osv.Name != "osv" || osv.EverySeconds != 6*3600 || osv.StaleAfterSeconds != 336*3600 || osv.Documents != 2 ||
		osv.Findings != 2 || osv.Rejects != 0 || osv.LastOkAt == nil || osv.Stale {
		t.Errorf("osv = %+v", osv)
	}
	if ci.Name != "ci-grype" || ci.Documents != 1 || ci.Rejects != 1 || ci.LastError == nil || ci.LastOkAt != nil {
		t.Errorf("ci-grype = %+v", ci)
	}
	if quiet.Name != "quiet" || quiet.Documents != 0 || quiet.LastOkAt != nil {
		t.Errorf("quiet = %+v, want a configured source with no row", quiet)
	}

	off := newSeededAPI(t, st)
	if l := get[gen.SourceList](t, off, "/sources", off.platform); len(l.Items) != 0 {
		t.Errorf("sources with imports off = %+v", l.Items)
	}
}
