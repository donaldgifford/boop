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
	"net/url"
	"slices"
	"testing"
	"time"

	boopapi "github.com/donaldgifford/boop/internal/api"
	"github.com/donaldgifford/boop/internal/api/gen"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/storetest"
)

// effectsEvents computes effects over the security fixture: site's
// lodash bump (PR 7) fixes the critical lodash advisory, whose finding
// is then fixed-by-open-pr; ledger's same bump is unknown, its purl not
// matched yet, and its finding fix-not-proposed. Site's dashboard gains
// an item on the lodash branch beside react's, so a waiting item has a
// known effect.
func effectsEvents() []store.Event {
	at := ago(5 * time.Minute)
	dash := store.Event{
		Key: "dash:1:effects", OccurredAt: ago(2 * day), Kind: store.KindDashboardUpdated, Source: store.SourceWebhook,
		InstallationID: 10, RepoID: 1, Summary: "dashboard updated",
		Data: &store.DashboardUpdated{V: 1, Items: []store.DashboardItem{
			{
				Marker:  "approve-branch",
				Branch:  "renovate/react-18.x",
				Section: "pending-approval",
				Title:   "Update react to v18",
				Deps:    []string{"react"},
			},
			{Marker: "rebase-branch", Branch: "renovate/lodash-4.x", Section: "open", Title: "Update lodash", Deps: []string{"lodash"}},
		}},
	}
	lodash := effects.UpdateKey{Branch: "renovate/lodash-4.x", PackageFile: "package.json", PackageName: "lodash"}
	computed := func(repo, installation int64, d *store.EffectsComputed) store.Event {
		d.V, d.DBVersion, d.ComputedAt = 1, "2026-12-05T06:20:24Z", at
		return store.Event{
			Key: store.EffectsComputedKey(repo, d.Digest, at), OccurredAt: at, Kind: store.KindEffectsComputed,
			Source: store.SourceWorker, InstallationID: installation, RepoID: repo, Summary: "effects", Data: d,
		}
	}
	return []store.Event{
		dash,
		computed(1, 10, &store.EffectsComputed{
			Digest:  "site",
			Updates: []effects.UpdateState{{UpdateKey: lodash, State: effects.Known}},
			Effects: []effects.Effect{{UpdateKey: lodash, AdvisoryID: cveLodash, Kind: effects.Fixes, Severity: "critical"}},
			Buckets: []effects.Bucket{{Fingerprint: "fp-lodash", Bucket: effects.FixedByOpenPR, FixedByBranch: lodash.Branch}},
			Counts:  map[effects.BucketName]int{effects.FixedByOpenPR: 1},
		}),
		computed(3, 20, &store.EffectsComputed{
			Digest:  "ledger",
			Updates: []effects.UpdateState{{UpdateKey: lodash, State: effects.Unknown}},
			Buckets: []effects.Bucket{{Fingerprint: "fp-lodash", Bucket: effects.FixNotProposed}},
			Counts:  map[effects.BucketName]int{effects.FixNotProposed: 1},
		}),
	}
}

// effectsSeeded is securitySeeded with effectsEvents.
func effectsSeeded(t *testing.T) *store.Store {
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
	if err := store.New(owner, "boopd_owner", nil).Append(t.Context(),
		slices.Concat(seedEvents(), securityEvents(), effectsEvents())...); err != nil {
		t.Fatalf("Append: %v", err)
	}
	ro, err := store.OpenReadOnly(t.Context(), db.RoleDSN(storetest.RoleRO))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ro.Close)
	return store.New(ro, "boopd_ro", nil)
}

// The effect reads over the fixture (IMPL-0007 12.8): fixes and
// introduces on pull requests, updates and dashboard items, the
// severity sort and filters, buckets on findings, the repository's
// security tab and the estate's counts and series.
func TestAPI_Effects(t *testing.T) {
	st := effectsSeeded(t)
	a := newSeededAPI(t, st, func(o *boopapi.Options) {
		o.Capabilities = gen.Capabilities{Findings: true, Scans: true, Effects: true}
	})

	t.Run("pull requests sort by the most severe fix", func(t *testing.T) {
		list := get[gen.PullRequestList](t, a, "/pull-requests?state=open&sort=severity", a.platform)
		if len(list.Items) != 2 || list.Items[0].RepoId != 1 || list.Items[1].RepoId != 3 {
			t.Fatalf("severity order = %+v, want site's fix before ledger's older PR", list.Items)
		}
		site := list.Items[0]
		if site.Fixes == nil || site.Fixes.Critical != 1 || site.Fixes.Total != 1 || site.Introduces == nil || site.Introduces.Total != 0 {
			t.Errorf("site fixes %+v introduces %+v", site.Fixes, site.Introduces)
		}
		// One advisory fixed: the list names it, so Fixes links to it.
		if site.FixesAdvisory == nil || *site.FixesAdvisory != cveLodash {
			t.Errorf("site fixes_advisory = %v, want %s", site.FixesAdvisory, cveLodash)
		}
		if list.Items[1].FixesAdvisory != nil {
			t.Errorf("ledger fixes_advisory = %v, want none", *list.Items[1].FixesAdvisory)
		}
		if e := site.Updates[0].Effect; e == nil || e.State != "known" || e.Fixes.Critical != 1 {
			t.Errorf("site update effect = %+v", e)
		}
		if e := list.Items[1].Updates[0].Effect; e == nil || e.State != "unknown" {
			t.Errorf("ledger update effect = %+v, want unknown", e)
		}
		byAge := get[gen.PullRequestList](t, a, "/pull-requests?state=open", a.platform)
		if len(byAge.Items) != 2 || byAge.Items[0].RepoId != 3 {
			t.Errorf("default order = %+v, want ledger's older PR first", byAge.Items)
		}
		first := get[gen.PullRequestList](t, a, "/pull-requests?state=open&sort=severity&limit=1", a.platform)
		if len(first.Items) != 1 || first.NextCursor == nil {
			t.Fatalf("page 1 = %+v", first)
		}
		next := get[gen.PullRequestList](t, a,
			"/pull-requests?state=open&sort=severity&limit=1&cursor="+url.QueryEscape(*first.NextCursor), a.platform)
		if len(next.Items) != 1 || next.Items[0].RepoId != 3 || next.NextCursor != nil {
			t.Errorf("page 2 = %+v, want ledger's", next.Items)
		}
	})

	t.Run("pull requests filter on fixes and introduces", func(t *testing.T) {
		if l := get[gen.PullRequestList](t, a, "/pull-requests?fixes_severity=critical", a.platform); len(l.Items) != 1 ||
			l.Items[0].RepoId != 1 {
			t.Errorf("fixes_severity=critical = %+v", l.Items)
		}
		if l := get[gen.PullRequestList](t, a, "/pull-requests?fixes_severity=low&state=open", a.platform); len(l.Items) != 1 {
			t.Errorf("fixes_severity=low = %d items, want site's (critical is worse)", len(l.Items))
		}
		if l := get[gen.PullRequestList](t, a, "/pull-requests?introduces=true", a.platform); len(l.Items) != 0 {
			t.Errorf("introduces=true = %+v, want none", l.Items)
		}
	})

	t.Run("the pull request lists the advisories with KEV and EPSS", func(t *testing.T) {
		pr := get[gen.PullRequestDetail](t, a, "/pull-requests/1/7", a.platform)
		if pr.Effects == nil || len(*pr.Effects) != 1 || (*pr.Effects)[0].AdvisoryId != cveLodash ||
			(*pr.Effects)[0].Effect != "fixes" || (*pr.Effects)[0].Severity != "critical" {
			t.Fatalf("effects = %+v", pr.Effects)
		}
		if e := (*pr.Effects)[0]; !e.Kev || e.Epss != nil {
			t.Errorf("kev %v epss %v, want the advisory's KEV and no EPSS", e.Kev, e.Epss)
		}
	})

	t.Run("updates and dashboard items", func(t *testing.T) {
		ups := get[gen.UpdateList](t, a, "/updates", a.platform)
		for _, u := range ups.Items {
			want := map[int64]string{1: "known", 3: "unknown"}[u.RepoId]
			if u.Effect == nil || u.Effect.State != want {
				t.Errorf("update of %d effect = %+v, want %s", u.RepoId, u.Effect, want)
			}
		}
		items := get[gen.DashboardItemList](t, a, "/dashboard-items", a.platform)
		if len(items.Items) != 2 {
			t.Fatalf("dashboard items = %+v, want react's and lodash's", items.Items)
		}
		for _, it := range items.Items {
			switch e := it.Effect; it.Branch {
			case "renovate/react-18.x":
				if e == nil || e.State != "unknown" {
					t.Errorf("react's effect = %+v, want unknown", e)
				}
			default:
				if e == nil || e.State != "known" || e.Fixes.Critical != 1 {
					t.Errorf("lodash's effect = %+v, want one critical fixed", e)
				}
			}
		}
		for sev, want := range map[string]int{"critical": 1, "low": 1} {
			l := get[gen.DashboardItemList](t, a, "/dashboard-items?fixes_severity="+sev, a.platform)
			if len(l.Items) != want || l.Items[0].Branch != "renovate/lodash-4.x" {
				t.Errorf("fixes_severity=%s = %+v, want lodash's only", sev, l.Items)
			}
		}
	})

	t.Run("findings carry their bucket", func(t *testing.T) {
		l := get[gen.FindingList](t, a, "/findings?bucket=fixed-by-open-pr", a.platform)
		if len(l.Items) != 1 || l.Items[0].Bucket == nil || *l.Items[0].Bucket != "fixed-by-open-pr" ||
			l.Items[0].FixedBy == nil || l.Items[0].FixedBy.Branch != "renovate/lodash-4.x" ||
			l.Items[0].FixedBy.PrNumber == nil || *l.Items[0].FixedBy.PrNumber != 7 {
			t.Errorf("fixed-by-open-pr = %+v", l.Items)
		}
		if l := get[gen.FindingList](t, a, "/findings?bucket=fix-not-proposed", a.platform); len(l.Items) != 1 ||
			*l.Items[0].RepoId != 3 || l.Items[0].FixedBy != nil {
			t.Errorf("fix-not-proposed = %+v", l.Items)
		}
	})

	t.Run("the repository's security tab", func(t *testing.T) {
		sec := get[gen.RepositorySecurity](t, a, "/repositories/1/security", a.platform)
		if sec.ComputedAt == nil || sec.DbVersion == nil || len(sec.Buckets) != 4 {
			t.Fatalf("security = %+v", sec)
		}
		b := sec.Buckets[0]
		if b.Bucket != "fixed-by-open-pr" || b.Counts.Critical != 1 || b.Counts.Total != 1 || len(b.Top) != 1 {
			t.Errorf("fixed-by-open-pr = %+v", b)
		}
		for _, b := range sec.Buckets[1:] {
			if b.Counts.Total != 0 || len(b.Top) != 0 {
				t.Errorf("%s = %+v, want empty", b.Bucket, b)
			}
		}
		if resp := a.client.Get("/repositories/3/security", a.team); resp.Status != http.StatusNotFound {
			t.Errorf("another owner's repository = %d, want 404", resp.Status)
		}
	})

	t.Run("the estate counts by bucket", func(t *testing.T) {
		e := get[gen.Estate](t, a, "/estate", a.platform)
		if e.FindingsByBucket == nil || len(*e.FindingsByBucket) != 4 {
			t.Fatalf("findings_by_bucket = %+v", e.FindingsByBucket)
		}
		got := map[string]gen.EffectCounts{}
		for _, b := range *e.FindingsByBucket {
			got[b.Bucket] = b.Counts
		}
		if got["fixed-by-open-pr"].Critical != 1 || got["fix-not-proposed"].High != 1 || got["no-fix"].Total != 0 {
			t.Errorf("findings_by_bucket = %+v", got)
		}
		s := get[gen.EstateSeries](t, a, "/estate/series?metric=findings_by_bucket&range=7d", a.platform)
		last := s.Points[len(s.Points)-1]
		if last.By == nil || (*last.By)["fixed-by-open-pr"] != 1 || (*last.By)["fix-not-proposed"] != 1 {
			t.Errorf("last point = %+v", last)
		}
	})
}

// With effects off nothing is attached and the security tab is 404:
// the responses are as before Phase 12.
func TestAPI_EffectsOff(t *testing.T) {
	a := newSeededAPI(t, effectsSeeded(t), func(o *boopapi.Options) {
		o.Capabilities = gen.Capabilities{Findings: true}
	})
	list := get[gen.PullRequestList](t, a, "/pull-requests", a.platform)
	for _, pr := range list.Items {
		if pr.Fixes != nil || pr.Introduces != nil || (len(pr.Updates) > 0 && pr.Updates[0].Effect != nil) {
			t.Errorf("pull request %d carries effects with effects off", pr.Number)
		}
	}
	if e := get[gen.Estate](t, a, "/estate", a.platform); e.FindingsByBucket != nil {
		t.Errorf("estate findings_by_bucket = %+v, want absent", e.FindingsByBucket)
	}
	if resp := a.client.Get("/repositories/1/security", a.platform); resp.Status != http.StatusNotFound {
		t.Errorf("security with effects off = %d, want 404", resp.Status)
	}
}
