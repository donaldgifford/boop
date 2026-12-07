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
	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// assessEvents assess site #7, open with its lodash update merged on
// cdn, and decide cdn #5 clean.
func assessEvents() []store.Event {
	at := ago(10 * time.Minute)
	since := ago(4 * day)
	add, del, files := 12, 4, 1
	d := &assess.Distance{Patches: 1}
	fleet := assess.Fleet{Merged: 1, Open: 1, OpenSince: &since}
	return []store.Event{
		{
			Key: "assess:1:7", OccurredAt: at, Kind: store.KindUpdateAssessed, Source: store.SourceWorker,
			InstallationID: 10, RepoID: 1, PRNumber: 7, Summary: "assessed",
			Data: &store.UpdateAssessed{
				V: 1, Number: 7, Branch: "renovate/lodash-4.x", ComputedAt: at, Digest: "d7",
				Signals: assess.Signals{
					UpdateType: "minor", Distance: d, Additions: &add, Deletions: &del, ChangedFiles: &files,
					DiffShape: assess.ShapeLockfile, CI: assess.CISuccess, Fleet: fleet,
					Updates: []assess.Update{{
						PackageFile: "package.json", PackageName: "lodash", Manager: "npm", Datasource: "npm", UpdateType: "minor",
						From: "4.17.20", To: "4.17.21", PurlFrom: "pkg:npm/lodash@4.17.20", PurlTo: "pkg:npm/lodash@4.17.21",
						Distance: d, Fleet: fleet,
					}},
				},
			},
		},
		{
			Key: "outcome:2:5", OccurredAt: at, Kind: store.KindUpdateOutcome, Source: store.SourceWorker,
			InstallationID: 10, RepoID: 2, PRNumber: 5, Summary: "outcome",
			Data: &store.UpdateOutcome{
				V: 1, Number: 5,
				Outcome:    assess.Outcome{Outcome: assess.OutcomeClean, DecidedAt: ago(2 * day), Final: true, Evidence: []string{"pr:pr.merged:f"}},
				RecordedAt: at,
			},
		},
	}
}

func assessSeeded(t *testing.T) *store.Store {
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
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(), slices.Concat(seedEvents(), assessEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return store.New(ro, "boopd_ro", nil)
}

// The assessment reads (IMPL-0007 16.7): the compact assessment on
// /pull-requests and /updates, and the detail with each update and the
// outcome's evidence on a pull request.
func TestAPI_Assessment(t *testing.T) {
	a := newSeededAPI(t, assessSeeded(t), func(o *boopapi.Options) {
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Assessment: true}
	})

	t.Run("compact on pull requests", func(t *testing.T) {
		got := get[gen.PullRequestList](t, a, "/pull-requests?repo=1", a.platform)
		if len(got.Items) != 1 {
			t.Fatalf("site pull requests = %+v", got.Items)
		}
		c := got.Items[0].Assessment
		if c == nil || c.Ci != assess.CISuccess || c.DiffShape != assess.ShapeLockfile || *c.UpdateType != "minor" ||
			c.Distance == nil || c.Distance.Patches != 1 || *c.Additions != 12 || c.Fleet.Merged != 1 || c.Outcome != nil {
			t.Fatalf("site #7 assessment = %+v", c)
		}
		if c.Fleet.OpenDays == nil || *c.Fleet.OpenDays != 4 {
			t.Errorf("open days = %v, want 4", c.Fleet.OpenDays)
		}
		if u := got.Items[0].Updates[0].Assessment; u == nil || u.Distance == nil || u.Distance.Patches != 1 || u.Fleet.Merged != 1 {
			t.Errorf("lodash on #7 = %+v", u)
		}
		cdn := get[gen.PullRequestList](t, a, "/pull-requests?repo=2", a.platform)
		o := cdn.Items[0].Assessment
		if o == nil || o.Outcome == nil || o.Outcome.Outcome != assess.OutcomeClean || !o.Outcome.Final ||
			o.Outcome.Evidence != nil || o.DiffShape != assess.ShapeUnknown || o.ComputedAt != nil {
			t.Errorf("cdn #5 assessment = %+v", o)
		}
		// Not assessed yet: none.
		if l := get[gen.PullRequestList](t, a, "/pull-requests?repo=3", a.platform); l.Items[0].Assessment != nil {
			t.Errorf("ledger #3 assessment = %+v, want none", l.Items[0].Assessment)
		}
	})

	t.Run("compact on updates", func(t *testing.T) {
		got := get[gen.UpdateList](t, a, "/updates", a.platform)
		n := 0
		for _, u := range got.Items {
			if u.RepoId == 1 {
				n++
				if u.Assessment == nil || u.Assessment.Ci != assess.CISuccess || u.Assessment.Fleet.Open != 1 {
					t.Errorf("site update assessment = %+v", u.Assessment)
				}
			}
		}
		if n == 0 {
			t.Fatalf("no site update in %+v", got.Items)
		}
	})

	t.Run("detail on a pull request", func(t *testing.T) {
		pr := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform)
		d := pr.AssessmentDetail
		if d == nil || len(d.Updates) != 1 || d.Updates[0].PackageName != "lodash" || *d.Updates[0].PurlTo != "pkg:npm/lodash@4.17.21" ||
			d.Classification != nil || pr.Assessment == nil {
			t.Fatalf("site #7 detail = %+v", d)
		}
		cdn := get[gen.PullRequestDetail](t, a, "/pull-requests/2/5", a.platform)
		if o := cdn.AssessmentDetail; o == nil || o.Outcome == nil || o.Outcome.Evidence == nil ||
			!slices.Equal(*o.Outcome.Evidence, []string{"pr:pr.merged:f"}) || len(o.Updates) != 0 {
			t.Errorf("cdn #5 detail = %+v", o)
		}
	})
}

// With the assessment capability off nothing carries an assessment.
func TestAPI_AssessmentCapabilityOff(t *testing.T) {
	a := newSeededAPI(t, assessSeeded(t))
	for _, pr := range get[gen.PullRequestList](t, a, "/pull-requests", a.platform).Items {
		if pr.Assessment != nil {
			t.Errorf("%d#%d assessment = %+v, want none", pr.RepoId, pr.Number, pr.Assessment)
		}
	}
	if d := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform); d.AssessmentDetail != nil || d.Assessment != nil {
		t.Errorf("detail = %+v, want no assessment", d.AssessmentDetail)
	}
	for _, u := range get[gen.UpdateList](t, a, "/updates", a.platform).Items {
		if u.Assessment != nil {
			t.Errorf("update assessment = %+v, want none", u.Assessment)
		}
	}
}

// classifiedSeeded is assessSeeded with site #7's lodash update
// classified high by jev, the shown classifier, and low by haiku in
// shadow; cdn #5, decided clean, points at the same update.
func classifiedSeeded(t *testing.T) *store.Store {
	t.Helper()
	db := storetest.Start(t)
	if _, err := store.Migrate(t.Context(), db.OwnerDSN(), quiet); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	pool, err := store.Open(t.Context(), db.OwnerDSN())
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	owner := store.New(pool, "boopd_owner", nil)
	ref := &assess.ClassificationRef{
		PurlFrom: "pkg:npm/lodash@4.17.20", PurlTo: "pkg:npm/lodash@4.17.21", Classifier: "jev", PromptVersion: "v1",
		Status: assess.ClassPending,
	}
	evs := assessEvents()
	evs[0].Data.(*store.UpdateAssessed).Classification = ref
	at := ago(5 * time.Minute)
	evs = append(evs, store.Event{
		Key: "assess:2:5", OccurredAt: at, Kind: store.KindUpdateAssessed, Source: store.SourceWorker,
		InstallationID: 10, RepoID: 2, PRNumber: 5, Summary: "assessed",
		Data: &store.UpdateAssessed{
			V: 1, Number: 5, Branch: "renovate/lodash-4.x", ComputedAt: at, Digest: "d5",
			Signals: assess.Signals{UpdateType: "minor", DiffShape: assess.ShapeLockfile, CI: assess.CISuccess}, Classification: ref,
		},
	})
	if err := owner.Append(t.Context(), slices.Concat(seedEvents(), evs)...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	for _, c := range []*store.NewClassification{
		{
			Classifier: "jev", Status: assess.ClassClassified, BreakingRisk: "high", Confidence: 0.8,
			BreakingChanges: []string{"Drops Node 18"}, RequiresAction: []string{"Upgrade Node"}, NotesQuality: "full",
			Endpoint: "in-cluster", Usage: map[string]any{"model": "jev-1"},
		},
		{Classifier: "haiku", Status: assess.ClassClassified, BreakingRisk: "low", Confidence: 0.9, NotesQuality: "full", Endpoint: "haiku"},
	} {
		c.PurlFrom, c.PurlTo, c.PromptVersion, c.InputSHA256, c.CreatedAt = ref.PurlFrom, ref.PurlTo, "v1", "x", at
		if _, err := owner.RecordClassification(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return store.New(ro, "boopd_ro", nil)
}

// The classification reads (IMPL-0007 17.9, 17.10): the shown
// classifier's answer on the compact and detail assessment, never the
// shadow's; the risk filter; the eval, an operator's only.
func TestAPI_Classification(t *testing.T) {
	st := classifiedSeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Assessment: true}
		o.Classifiers = boopapi.Classifiers{Shown: []string{"jev"}, Shadow: []string{"haiku"}}
	})

	t.Run("compact", func(t *testing.T) {
		got := get[gen.PullRequestList](t, a, "/pull-requests?repo=1", a.platform)
		c := got.Items[0].Assessment.Classification
		if c == nil || c.Status != assess.ClassClassified || *c.BreakingRisk != "high" || *c.Confidence != 0.8 ||
			c.Conflict != nil || c.Classifier != nil || c.BreakingChanges != nil {
			t.Fatalf("site #7 compact classification = %+v", c)
		}
		if u := got.Items[0].Updates[0].Assessment; u == nil || u.Classification == nil || *u.Classification.BreakingRisk != "high" {
			t.Errorf("lodash's update row = %+v, want the lead update's classification", u)
		}
	})

	t.Run("detail", func(t *testing.T) {
		c := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform).AssessmentDetail.Classification
		if c == nil || *c.Classifier != "jev" || *c.PromptVersion != "v1" || *c.Model != "jev-1" || *c.Endpoint != "in-cluster" ||
			!slices.Equal(*c.BreakingChanges, []string{"Drops Node 18"}) || *c.NotesQuality != "full" || c.CreatedAt == nil {
			t.Fatalf("site #7 detail classification = %+v", c)
		}
	})

	t.Run("risk filter", func(t *testing.T) {
		if got := get[gen.PullRequestList](t, a, "/pull-requests?risk=high", a.platform); len(got.Items) != 2 {
			t.Errorf("risk=high = %d pull requests, want site #7 and cdn #5", len(got.Items))
		}
		// haiku answered low, in shadow: not shown, not filtered on.
		if got := get[gen.PullRequestList](t, a, "/pull-requests?risk=low", a.platform); len(got.Items) != 0 {
			t.Errorf("risk=low = %+v, want none", got.Items)
		}
		if got := get[gen.PullRequestList](t, a, "/pull-requests?risk=high", a.team); len(got.Items) != 2 {
			t.Errorf("team-web risk=high = %d, want its 2", len(got.Items))
		}
	})

	t.Run("eval", func(t *testing.T) {
		got := get[gen.EvalList](t, a, "/assessments/eval", a.platform)
		if len(got.Items) != 2 {
			t.Fatalf("eval = %+v", got.Items)
		}
		h, j := got.Items[0], got.Items[1]
		if h.Classifier != "haiku" || !h.Shadow || h.Shown || j.Classifier != "jev" || !j.Shown || j.Shadow ||
			j.Outcomes != 1 || j.NotClean != 0 || j.High.Predicted != 1 || j.High.Precision == nil || *j.High.Precision != 0 {
			t.Errorf("eval rows = %+v", got.Items)
		}
		if resp := a.client.Get("/assessments/eval", a.team); resp.Status != http.StatusForbidden {
			t.Errorf("eval as a non-operator = %d, want 403", resp.Status)
		}
	})

	t.Run("off", func(t *testing.T) {
		off := newSeededAPI(t, st)
		if resp := off.client.Get("/assessments/eval", off.platform); resp.Status != http.StatusNotFound {
			t.Errorf("eval with assessment off = %d, want 404", resp.Status)
		}
	})
}
