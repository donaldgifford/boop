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

package scanrun_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan/scanrun"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

var effectsNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// memEffects is the effect pass's store.
type memEffects struct {
	last      string
	unmatched []string
	asked     [][]int64 // the repositories UnmatchedPurls was asked for
	recorded  map[string][]string
	repos     []int64
	inputs    map[int64]*effects.Input
	digests   map[int64]string
	urgent    map[int64]map[effects.UrgentKey]bool // the recorded urgent fixes
}

func (m *memEffects) RecordedUrgentFixes(_ context.Context, repoID int64) (map[effects.UrgentKey]bool, error) {
	return m.urgent[repoID], nil
}

// memRepos records the event signals sent to RepoWorkflows.
type memRepos struct {
	mu   sync.Mutex
	sent map[int64][]workflows.Event
}

func (r *memRepos) SignalRepo(_ context.Context, repoID int64, e *workflows.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sent == nil {
		r.sent = map[int64][]workflows.Event{}
	}
	r.sent[repoID] = append(r.sent[repoID], *e)
	return nil
}

func (m *memEffects) LastDBVersion(context.Context, string) (string, error) { return m.last, nil }

func (m *memEffects) UnmatchedPurls(_ context.Context, _ string, repoIDs []int64) ([]string, error) {
	m.asked = append(m.asked, repoIDs)
	return slices.Clone(m.unmatched), nil
}

func (m *memEffects) RecordPurlMatches(_ context.Context, _ string, _ time.Time, matches map[string][]string) error {
	if m.recorded == nil {
		m.recorded = map[string][]string{}
	}
	for p, ids := range matches {
		m.recorded[p] = ids
	}
	return nil
}

func (m *memEffects) EffectRepositories(context.Context) ([]int64, error) { return m.repos, nil }

func (m *memEffects) EffectInput(_ context.Context, repoID int64, _ string) (*effects.Input, string, error) {
	in := m.inputs[repoID]
	if in == nil {
		in = &effects.Input{}
	}
	return in, m.digests[repoID], nil
}

// putObjects is an object store that takes writes.
type putObjects struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (p *putObjects) Get(_ context.Context, key, _ string) ([]byte, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.m[key], nil
}

func (p *putObjects) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.m[key] = data
	sum := sha256.Sum256(data)
	return artifacts.Object{Key: key, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}, nil
}

// memNotify records the effect requests.
type memNotify struct {
	mu   sync.Mutex
	reqs []workflows.EffectRequest
}

func (m *memNotify) NotifyEffects(_ context.Context, req *workflows.EffectRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reqs = append(m.reqs, *req)
	return nil
}

func matchConfig() *config.Config {
	return &config.Config{
		Runners: []*config.Runner{
			{Name: "syft", Image: "ghcr.io/anchore/syft:v1@sha256:00", Phase: config.PhaseTree},
			{Name: "grype", Image: "ghcr.io/anchore/grype:v0@sha256:00", Phase: config.PhaseMatch, DB: &config.RunnerDB{}},
		},
		Scans: &config.Scans{Namespace: ns, PendingTimeout: 5 * time.Second},
	}
}

// CollectPurls writes the unmatched purls a matcher can match, sorted
// and once each, to purl files; with every purl cached or no database
// it writes nothing.
func TestCollectPurls(t *testing.T) {
	t.Parallel()
	fx := &memEffects{last: "2026-12-05T06:20:24Z", unmatched: []string{
		"pkg:npm/lodash@4.17.21", "pkg:docker/library/node@20", "pkg:npm/lodash@4.17.15", "pkg:npm/lodash@4.17.21", "pkg:npm/left-pad",
	}}
	objs := &putObjects{m: map[string][]byte{}}
	a := scanrun.New(&scanrun.Deps{Config: matchConfig(), Effects: fx, Objects: objs, Store: &memStore{}})
	res, err := a.CollectPurls(t.Context(), &workflows.CollectPurlsInput{
		EffectRequest: workflows.EffectRequest{RepoIDs: []int64{7}}, Pass: "effects-p",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Runner != "grype" || res.DBVersion != fx.last || res.Purls != 2 || len(res.Batches) != 1 {
		t.Fatalf("result = %+v", res)
	}
	key := artifacts.PurlsKey("effects-p", 0)
	if b := res.Batches[0]; b.Key != key || b.Count != 2 || b.SHA256 == "" {
		t.Errorf("batch = %+v", b)
	}
	if got := string(objs.m[key]); got != "pkg:npm/lodash@4.17.15\npkg:npm/lodash@4.17.21\n" {
		t.Errorf("purl file = %q", got)
	}
	if len(fx.asked) != 1 || !slices.Equal(fx.asked[0], []int64{7}) {
		t.Errorf("asked = %v", fx.asked)
	}

	if _, err := a.CollectPurls(t.Context(), &workflows.CollectPurlsInput{
		EffectRequest: workflows.EffectRequest{All: true, RepoIDs: []int64{7}}, Pass: "effects-q",
	}); err != nil || fx.asked[1] != nil {
		t.Errorf("all: err %v, asked %v; want every repository", err, fx.asked[1])
	}

	none := scanrun.New(&scanrun.Deps{Config: matchConfig(), Effects: &memEffects{}, Objects: objs, Store: &memStore{}})
	if res, err := none.CollectPurls(t.Context(), &workflows.CollectPurlsInput{Pass: "x"}); err != nil || res.DBVersion != "" {
		t.Errorf("no database: %+v, %v", res, err)
	}
}

// MatchPurls caches each purl's advisories at the database, matched by
// base and version, an empty list for a purl with none, records the
// advisories, and leaves a failed file's purls unmatched.
func TestMatchPurls(t *testing.T) {
	t.Parallel()
	cs := fake.NewClientset()
	kubelet(t, cs, corev1.PodSucceeded,
		[]*corev1.ContainerStatus{done("match-fetch", 0, ""), done("grype", 0, "")}, done("match-upload", 0, `{"exits":[0,1]}`))
	objs := &putObjects{m: map[string][]byte{
		artifacts.PurlsKey("effects-p", 0):           []byte("pkg:npm/lodash@4.17.15\npkg:npm/minimist@1.2.0\npkg:npm/express@4.0.0\n"),
		artifacts.PurlsKey("effects-p", 1):           []byte("pkg:npm/left-pad@1.0.0\n"),
		artifacts.ScanKey(0, "effects-p-0", "grype"): grypeNode(t),
	}}
	fx := &memEffects{}
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{
		Config: matchConfig(), Image: "ghcr.io/donaldgifford/boopd-scan:dev", Store: st, Objects: objs, Effects: fx,
		Now:    func() time.Time { return effectsNow },
		Runner: kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
	})
	res, err := a.MatchPurls(t.Context(), &workflows.MatchPurlsInput{
		Runner: "grype", DBVersion: "v1", Pass: "effects-p", Batches: []workflows.PurlBatch{
			{Key: artifacts.PurlsKey("effects-p", 0), Count: 3}, {Key: artifacts.PurlsKey("effects-p", 1), Count: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Matched != 3 || res.Failed != 1 {
		t.Errorf("result = %+v", res)
	}
	if n := len(fx.recorded["pkg:npm/lodash@4.17.15"]); n != 5 {
		t.Errorf("lodash advisories = %v, want 5", fx.recorded["pkg:npm/lodash@4.17.15"])
	}
	if n := len(fx.recorded["pkg:npm/minimist@1.2.0"]); n != 2 {
		t.Errorf("minimist advisories = %v, want 2", fx.recorded["pkg:npm/minimist@1.2.0"])
	}
	if ids, ok := fx.recorded["pkg:npm/express@4.0.0"]; !ok || len(ids) != 0 {
		t.Errorf("express = %v, %v; want cached with none", ids, ok)
	}
	if _, ok := fx.recorded["pkg:npm/left-pad@1.0.0"]; ok {
		t.Error("a failed file's purl was cached")
	}
	if k := st.kinds(); !slices.Equal(k, []store.Kind{store.KindAdvisoryUpdated}) {
		t.Errorf("kinds = %v, want the advisories", k)
	}
}

// RecordEffects appends effects.computed when the answer changed and
// nothing when it matches the last digest; a request for all covers
// every repository with updates or findings.
func TestRecordEffects(t *testing.T) {
	t.Parallel()
	in := &effects.Input{
		Updates: []effects.Update{{
			UpdateKey: effects.UpdateKey{Branch: "renovate/lodash", PackageFile: "package.json", PackageName: "lodash"},
			PRNumber:  4, PRState: "open", PurlFrom: "pkg:npm/lodash@4.17.15", PurlTo: "pkg:npm/lodash@4.17.21",
		}},
		Findings: []effects.Finding{{
			Fingerprint: "f1", AdvisoryID: "GHSA-35jh-r3h4-6jhm", PurlBase: "pkg:npm/lodash", Version: "4.17.15",
		}},
		Matches: map[string][]string{"pkg:npm/lodash@4.17.15": {"GHSA-35jh-r3h4-6jhm"}, "pkg:npm/lodash@4.17.21": {}},
	}
	fx := &memEffects{inputs: map[int64]*effects.Input{7: in}, repos: []int64{7, 8}, digests: map[int64]string{}}
	st := &memStore{}
	a := scanrun.New(&scanrun.Deps{Config: matchConfig(), Store: st, Effects: fx, Now: func() time.Time { return effectsNow }})
	res, err := a.RecordEffects(t.Context(), &workflows.RecordEffectsInput{
		EffectRequest: workflows.EffectRequest{RepoIDs: []int64{7}}, DBVersion: "v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Repositories != 1 || res.Changed != 1 || len(st.events) != 1 {
		t.Fatalf("result = %+v, %d events", res, len(st.events))
	}
	e := st.events[0]
	d := e.Data.(*store.EffectsComputed)
	if e.Kind != store.KindEffectsComputed || e.RepoID != 7 || d.DBVersion != "v1" || len(d.Effects) != 1 ||
		d.Effects[0].Kind != effects.Fixes || len(d.Buckets) != 1 || d.Buckets[0].Bucket != effects.FixedByOpenPR {
		t.Errorf("event = %+v, data %+v", e, d)
	}

	fx.digests[7] = d.Digest
	res, err = a.RecordEffects(t.Context(), &workflows.RecordEffectsInput{EffectRequest: workflows.EffectRequest{All: true}, DBVersion: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	// 7 computes what it has; 8 has nothing and has never been recorded.
	if res.Repositories != 2 || res.Changed != 1 || len(st.events) != 2 || st.events[1].RepoID != 8 {
		t.Errorf("all: result = %+v, %d events", res, len(st.events))
	}
}

// MatchSBOMs asks for a pass over every repository after a new database
// and over the synced ones otherwise; RecordScan over its repository.
func TestEffects_Notify(t *testing.T) {
	t.Parallel()
	pass := func(t *testing.T, last string) []workflows.EffectRequest {
		t.Helper()
		cs := fake.NewClientset()
		kubelet(t, cs, corev1.PodSucceeded,
			[]*corev1.ContainerStatus{done("match-fetch", 0, ""), done("grype", 0, "")}, done("match-upload", 0, `{"exits":[0,1]}`))
		n := &memNotify{}
		m := twoSBOMs()
		m.last = last
		a := scanrun.New(&scanrun.Deps{
			Config: matchConfig(), Image: "ghcr.io/donaldgifford/boopd-scan:dev", Store: &memStore{}, Matches: m, Notify: n,
			Objects: memObjects{"scan/7/aaa/grype.json": grypeNode(t)},
			Now:     func() time.Time { return effectsNow },
			Runner:  kube.NewRunner(cs, ns, kube.WithPollInterval(20*time.Millisecond), kube.WithDeleteTimeout(time.Second)),
		})
		db := &workflows.VulnDB{Runner: "grype", Built: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)}
		if _, err := a.MatchSBOMs(t.Context(), &workflows.MatchSBOMsInput{Runner: "grype", Pass: "p1", DB: db}); err != nil {
			t.Fatal(err)
		}
		return n.reqs
	}
	t.Run("new database", func(t *testing.T) {
		t.Parallel()
		if reqs := pass(t, "2026-12-05T00:00:00Z"); len(reqs) != 1 || !reqs[0].All {
			t.Errorf("requests = %+v, want all", reqs)
		}
	})
	t.Run("same database", func(t *testing.T) {
		t.Parallel()
		if reqs := pass(t, "2026-12-06T00:00:00Z"); len(reqs) != 1 || reqs[0].All || !slices.Equal(reqs[0].RepoIDs, []int64{7}) {
			t.Errorf("requests = %+v, want repository 7, whose set synced", reqs)
		}
	})
}

// A pass that records a new critical or known-exploited fix asks the
// repository's RepoWorkflow for a run at raised priority; one whose
// urgent fixes were already recorded, or that fixes only a lower
// severity, asks nothing (IMPL-0007 13.5).
func TestRecordEffects_UrgentFixSignalsTheRepository(t *testing.T) {
	t.Parallel()
	key := effects.UpdateKey{Branch: "renovate/lodash", PackageFile: "package.json", PackageName: "lodash"}
	input := func(id string, sev findings.Severity, kev bool) *effects.Input {
		return &effects.Input{
			Updates: []effects.Update{{
				UpdateKey: key, PRNumber: 4, PRState: "open",
				PurlFrom: "pkg:npm/lodash@4.17.15", PurlTo: "pkg:npm/lodash@4.17.21",
			}},
			Findings: []effects.Finding{{Fingerprint: "f1", AdvisoryID: id, PurlBase: "pkg:npm/lodash", Version: "4.17.15"}},
			Matches:  map[string][]string{"pkg:npm/lodash@4.17.15": {id}, "pkg:npm/lodash@4.17.21": {}},
			Severity: map[string]findings.Severity{id: sev},
			KEV:      map[string]bool{id: kev},
		}
	}
	tests := []struct {
		name   string
		in     *effects.Input
		prior  map[effects.UrgentKey]bool
		signal bool
	}{
		{"new critical", input("GHSA-c", findings.SeverityCritical, false), nil, true},
		{"new known exploited", input("GHSA-k", findings.SeverityMedium, true), nil, true},
		{"high only", input("GHSA-h", findings.SeverityHigh, false), nil, false},
		{
			"critical already recorded", input("GHSA-c", findings.SeverityCritical, false),
			map[effects.UrgentKey]bool{{UpdateKey: key, AdvisoryID: "GHSA-c"}: true},
			false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fx := &memEffects{
				inputs: map[int64]*effects.Input{7: tt.in}, digests: map[int64]string{},
				urgent: map[int64]map[effects.UrgentKey]bool{7: tt.prior},
			}
			repos := &memRepos{}
			a := scanrun.New(&scanrun.Deps{
				Config: matchConfig(), Store: &memStore{}, Effects: fx, Repos: repos, Now: func() time.Time { return effectsNow },
			})
			if _, err := a.RecordEffects(t.Context(), &workflows.RecordEffectsInput{
				EffectRequest: workflows.EffectRequest{RepoIDs: []int64{7}}, DBVersion: "v1",
			}); err != nil {
				t.Fatal(err)
			}
			sent := repos.sent[7]
			switch {
			case !tt.signal && len(sent) != 0:
				t.Errorf("signals = %+v, want none", sent)
			case tt.signal && (len(sent) != 1 || sent[0].Reason != workflows.EventReasonEffects || sent[0].Priority != workflows.PriorityHigh):
				t.Errorf("signals = %+v, want one effects event at high priority", sent)
			}
		})
	}
}
