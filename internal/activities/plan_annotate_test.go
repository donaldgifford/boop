package activities_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/testsuite"
	batchv1 "k8s.io/api/batch/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// memAnnotations is the store's annotation read.
type memAnnotations struct {
	updates []effects.Proposed
	err     error
	asked   []int64
}

func (m *memAnnotations) AnnotationUpdates(_ context.Context, repoID int64) ([]effects.Proposed, error) {
	m.asked = append(m.asked, repoID)
	return m.updates, m.err
}

// appendRecorder keeps what is appended.
type appendRecorder struct {
	nopRecorder
	mu     sync.Mutex
	events []store.Event
}

func (r *appendRecorder) Append(_ context.Context, events ...store.Event) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, events...)
	return nil
}

func annotateConfig(maxRules int) *config.Config {
	return &config.Config{
		Profiles:       map[string]*config.Profile{"baseline": {Name: "baseline"}},
		Order:          []string{"baseline"},
		DefaultProfile: "baseline",
		UnknownProfile: "baseline",
		Apps:           []*config.App{{Name: "main", AppID: 7, Cadence: time.Hour}},
		Security: config.Security{
			Enabled: true,
			Effects: config.Effects{Enabled: true, MaxRules: maxRules},
			Annotate: config.Annotate{
				Private: config.AnnotateFull, Public: config.AnnotateLabels, Label: config.DefaultAnnotateLabel,
			},
		},
	}
}

func cryptoUpdate(name string, sev findings.Severity) effects.Proposed {
	return effects.Proposed{
		UpdateKey:  effects.UpdateKey{Branch: "renovate/" + name, PackageFile: "go.mod", PackageName: name},
		UpdateType: "minor", CurrentVersion: "v0.31.0", CurrentValue: "v0.31.0", NewValue: "v0.35.0",
		Fixes: []effects.Fix{{AdvisoryID: "CVE-" + name, Severity: sev}},
	}
}

func plan(t *testing.T, deps *activities.Deps, in *workflows.PlanRunInput) workflows.RunPlan {
	t.Helper()
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	activities.New(deps).Register(env)
	val, err := env.ExecuteActivity(workflows.PlanRunActivity, in)
	if err != nil {
		t.Fatalf("PlanRun: %v", err)
	}
	var got workflows.RunPlan
	if err := val.Get(&got); err != nil {
		t.Fatal(err)
	}
	return got
}

// PlanRun returns the generated rules for an Annotate plan at the
// disclosure the repository's visibility gets, and none otherwise
// (IMPL-0007 13.2 to 13.4).
func TestPlanRun_AnnotationRules(t *testing.T) {
	t.Parallel()
	ups := []effects.Proposed{cryptoUpdate("golang.org/x/crypto", findings.SeverityCritical)}
	tests := []struct {
		name     string
		cfg      *config.Config
		reader   *memAnnotations
		private  bool
		annotate bool
		want     []string // the rules' labels, joined per rule
		notes    bool
	}{
		{"private is full", annotateConfig(10), &memAnnotations{updates: ups}, true, true, []string{"security security:critical"}, true},
		{"public is labels", annotateConfig(10), &memAnnotations{updates: ups}, false, true, []string{"security"}, false},
		{"not asked", annotateConfig(10), &memAnnotations{updates: ups}, true, false, nil, false},
		{"read fails", annotateConfig(10), &memAnnotations{err: errors.New("down")}, true, true, nil, false},
		{"nothing fixed", annotateConfig(10), &memAnnotations{updates: []effects.Proposed{{UpdateKey: ups[0].UpdateKey}}}, true, true, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gh := &fakeGitHub{installs: map[int64]*fakeInstall{1: {private: tt.private}}}
			got := plan(t, &activities.Deps{Config: tt.cfg, GitHub: gh, Annotations: tt.reader},
				&workflows.PlanRunInput{InstallationID: 1, RepoID: 42, Annotate: tt.annotate})
			var labels []string
			notes := false
			for _, r := range got.PackageRules {
				labels = append(labels, strings.Join(r.AddLabels, " "))
				notes = notes || len(r.PRBodyNotes) > 0
			}
			if !slices.Equal(labels, tt.want) || notes != tt.notes {
				t.Errorf("rules = %+v, want labels %v and notes %v", got.PackageRules, tt.want, tt.notes)
			}
			if !tt.annotate && len(tt.reader.asked) != 0 {
				t.Errorf("read effects for a plan that did not ask: %v", tt.reader.asked)
			}
		})
	}

	// Without the reader (effects or annotate off) nothing is read or
	// generated, and the plan is as before.
	got := plan(t, &activities.Deps{Config: annotateConfig(10), GitHub: &fakeGitHub{}},
		&workflows.PlanRunInput{InstallationID: 1, RepoID: 42, Annotate: true})
	if got.PackageRules != nil {
		t.Errorf("rules without a reader = %+v", got.PackageRules)
	}
}

// A cap that drops rules is logged and recorded once as effects.capped,
// keyed by what it dropped.
func TestPlanRun_AnnotationCapRecorded(t *testing.T) {
	t.Parallel()
	reader := &memAnnotations{updates: []effects.Proposed{
		cryptoUpdate("a", findings.SeverityLow),
		cryptoUpdate("b", findings.SeverityCritical),
		cryptoUpdate("c", findings.SeverityHigh),
	}}
	rec := &appendRecorder{}
	gh := &fakeGitHub{installs: map[int64]*fakeInstall{1: {private: true}}}
	got := plan(t, &activities.Deps{Config: annotateConfig(2), GitHub: gh, Annotations: reader, Store: rec},
		&workflows.PlanRunInput{InstallationID: 1, RepoID: 42, Annotate: true})
	if len(got.PackageRules) != 2 || got.PackageRules[0].MatchPackageNames[0] != "b" || got.PackageRules[1].MatchPackageNames[0] != "c" {
		t.Errorf("rules = %+v, want b then c", got.PackageRules)
	}
	if len(rec.events) != 1 {
		t.Fatalf("events = %+v, want one effects.capped", rec.events)
	}
	e := rec.events[0]
	d, _ := e.Data.(*store.EffectsCapped)
	if e.Kind != store.KindEffectsCapped || e.RepoID != 42 || d == nil || d.MaxRules != 2 || d.Generated != 3 ||
		len(d.Dropped) != 1 || d.Dropped[0].PackageName != "a" {
		t.Errorf("event = %+v, data %+v", e, d)
	}
	if e.Key != store.EffectsCappedKey(42, d.Dropped) {
		t.Errorf("key = %q", e.Key)
	}
}

// RunRenovate puts the run's generated rules in RENOVATE_CONFIG, the
// global config, after the App's own packageRules and never in force;
// a run without rules builds the config it did before (IMPL-0007 13.3).
func TestRunRenovate_PackageRulesInGlobalConfig(t *testing.T) {
	t.Parallel()
	rules := []workflows.PackageRule{{
		MatchPackageNames: []string{"golang.org/x/crypto"}, MatchCurrentVersion: "v0.31.0", MatchNewValue: "v0.35.0",
		AddLabels: []string{"security"},
	}}
	runConfig := func(t *testing.T, rules []workflows.PackageRule) string {
		t.Helper()
		cs := fake.NewClientset()
		var mu sync.Mutex
		var cfg string
		cs.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
			job := a.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
			job.UID = "job-uid"
			mu.Lock()
			defer mu.Unlock()
			for _, e := range job.Spec.Template.Spec.Containers[0].Env {
				if e.Name == "RENOVATE_CONFIG" {
					cfg = e.Value
				}
			}
			return false, nil, nil
		})
		acts := activities.New(&activities.Deps{
			Config: &config.Config{
				Renovate: config.Renovate{
					Image:  "renovate:44@sha256:" + strings.Repeat("a", 64),
					Global: map[string]any{"packageRules": []any{map[string]any{"matchManagers": []any{"gomod"}, "enabled": true}}},
				},
				Apps:     []*config.App{{Name: "main", AppID: 7}},
				Runs:     config.Runs{Namespace: "boopd", PendingTimeout: 100 * time.Millisecond},
				Profiles: map[string]*config.Profile{"default": {Name: "default"}},
			},
			GitHub:  &fakeGitHub{apps: map[string]*fakeApp{"main": {}}},
			Runner:  kube.NewRunner(cs, "boopd"),
			Timings: activities.RunTimings{Heartbeat: 50 * time.Millisecond, Cleanup: time.Second},
		})
		env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
		acts.Register(env)
		// The fake clientset starts no pod, so the run ends pending.
		_, _ = env.ExecuteActivity(workflows.RunRenovateActivity, &workflows.RunInput{
			RepoID: 1, Slug: "acme/app", InstallationID: 1, Profile: "default", PackageRules: rules,
		})
		mu.Lock()
		defer mu.Unlock()
		return cfg
	}
	const before = `{"packageRules":[{"enabled":true,"matchManagers":["gomod"]}]}`
	if got := runConfig(t, nil); got != before {
		t.Errorf("RENOVATE_CONFIG without rules = %s, want %s", got, before)
	}
	want := `{"packageRules":[{"enabled":true,"matchManagers":["gomod"]},` +
		`{"matchPackageNames":["golang.org/x/crypto"],"matchCurrentVersion":"v0.31.0","matchNewValue":"v0.35.0","addLabels":["security"]}]}`
	if got := runConfig(t, rules); got != want {
		t.Errorf("RENOVATE_CONFIG with rules = %s, want %s", got, want)
	}
}

// Image effects set no priority and no tier (IMPL-0007 14.10,
// DESIGN-0012 § Image effects and policy tiers): an image update that
// fixes critical matches gets the generic label alone and, with full,
// a note of its counts; the plan is otherwise the one an update that
// fixes nothing gets, and the effect is never urgent.
func TestPlanRun_ImageEffectsSetNoPriority(t *testing.T) {
	t.Parallel()
	image := effects.Proposed{
		UpdateKey:  effects.UpdateKey{Branch: "renovate/debian", PackageFile: "Dockerfile", PackageName: "debian"},
		UpdateType: "major", CurrentVersion: "12", CurrentValue: "12-slim", NewValue: "13-slim",
		Image: &effects.ImageFixes{Fixes: effects.SeverityCounts{Critical: 3, High: 400, Low: 9}, Base: 380, Remains: 12},
	}
	gh := &fakeGitHub{installs: map[int64]*fakeInstall{1: {private: true}}}
	in := &workflows.PlanRunInput{InstallationID: 1, RepoID: 42, Annotate: true}
	got := plan(t, &activities.Deps{Config: annotateConfig(10), GitHub: gh, Annotations: &memAnnotations{updates: []effects.Proposed{image}}}, in)
	if len(got.PackageRules) != 1 {
		t.Fatalf("rules = %+v, want one for the image update", got.PackageRules)
	}
	r := got.PackageRules[0]
	if !slices.Equal(r.AddLabels, []string{config.DefaultAnnotateLabel}) {
		t.Errorf("labels = %v, want the generic label alone: no severity label for an image", r.AddLabels)
	}
	want := "**boop:** this image update removes 412 fixes, 380 in the base image from the image. 12 remain."
	if len(r.PRBodyNotes) != 1 || r.PRBodyNotes[0] != want {
		t.Errorf("notes = %q, want %q", r.PRBodyNotes, want)
	}
	none := plan(t, &activities.Deps{Config: annotateConfig(10), GitHub: gh, Annotations: &memAnnotations{}}, in)
	got.PackageRules, none.PackageRules = nil, nil
	if !reflect.DeepEqual(got, none) {
		t.Errorf("plan with an image effect = %+v, want the plan without one %+v", got, none)
	}
	es := []effects.Effect{{
		UpdateKey: image.UpdateKey, Kind: effects.Fixes, Severity: findings.SeverityCritical, Subject: effects.SubjectImage, Count: 3,
	}}
	if u := effects.UrgentFixes(es, nil); len(u) != 0 {
		t.Errorf("urgent = %v, want an image effect never urgent", u)
	}
}
