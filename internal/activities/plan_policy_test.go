package activities_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	"github.com/donaldgifford/boop/internal/policy"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// policyNow is the clock the policy tests plan at.
var policyNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// memPolicy is the store's policy read.
type memPolicy struct {
	facts *store.PolicyFacts
	err   error
	asked []int64
}

func (m *memPolicy) PolicyFacts(_ context.Context, repoID int64) (*store.PolicyFacts, error) {
	m.asked = append(m.asked, repoID)
	return m.facts, m.err
}

// policyMetrics records the policy metrics as strings.
type policyMetrics struct {
	activities.NopMetrics
	mu    sync.Mutex
	calls []string
}

func (m *policyMetrics) add(format string, args ...any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, fmt.Sprintf(format, args...))
}

func (m *policyMetrics) PolicyReleased(p, tier string, n int) { m.add("released %s %s %d", p, tier, n) }
func (m *policyMetrics) PolicyHeld(p, tier string, n int)     { m.add("held %s %s %d", p, tier, n) }
func (m *policyMetrics) PolicySlotsInUse(p string, n int)     { m.add("slots %s %d", p, n) }
func (m *policyMetrics) PolicyFallback(p, reason string)      { m.add("fallback %s %s", p, reason) }
func (m *policyMetrics) PolicyNotEnforced(p, reason string)   { m.add("not-enforced %s %s", p, reason) }
func (m *policyMetrics) PolicyUnplanned(p string, n int)      { m.add("unplanned %s %d", p, n) }
func (m *policyMetrics) PolicyLatency(tier, stage string, d time.Duration) {
	m.add("latency %s %s %s", tier, stage, d)
}

func (m *policyMetrics) sorted() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.calls)
	slices.Sort(out)
	return out
}

// policyConfig is annotateConfig with one policy in mode, the default
// for every repository: two slots, one kept for routine, one overflow.
func policyConfig(maxRules int, mode policy.Mode) *config.Config {
	cfg := annotateConfig(maxRules)
	alerts := policy.AlertsKeep
	if mode == policy.ModeGate {
		alerts = policy.AlertsDisable
	}
	cfg.Policies = []*config.SecurityPolicy{{
		Name: "gated", Mode: mode, RenovateAlerts: alerts,
		Settings: policy.Settings{
			Slots: 2, ReservedRoutine: 1, Overflow: 1, MinTier: policy.TierLow,
			EPSSPromote: 0.5, IntroducesDemote: true,
		},
		MaxFindingsAge: config.DefaultPolicyMaxFindingsAge, MaxDBAge: config.DefaultPolicyMaxDBAge,
	}}
	cfg.DefaultPolicy = "gated"
	return cfg
}

// policyFacts are three candidates: a critical fix, a high fix and a
// routine update, scanned an hour ago against a day-old database.
func policyFacts() *store.PolicyFacts {
	routine := cryptoUpdate("lodash", findings.SeverityLow)
	routine.Fixes = nil
	updates := []effects.Proposed{
		cryptoUpdate("crypto", findings.SeverityCritical),
		cryptoUpdate("net", findings.SeverityHigh),
		routine,
	}
	fix := func(u *effects.Proposed) store.PolicyEffect {
		f := u.Fixes[0]
		return store.PolicyEffect{UpdateKey: u.UpdateKey, Fix: policy.Fix{
			AdvisoryID: f.AdvisoryID, Severity: f.Severity, FirstSeen: policyNow.Add(-48 * time.Hour),
		}}
	}
	return &store.PolicyFacts{
		Updates:       updates,
		Effects:       []store.PolicyEffect{fix(&updates[0]), fix(&updates[1])},
		PullRequests:  map[string]store.PolicyPR{},
		DashboardSeen: map[string]time.Time{},
		FindingsAt:    policyNow.Add(-time.Hour),
		DBVersion:     policyNow.Add(-24 * time.Hour).Format(time.RFC3339),
	}
}

type policyRun struct {
	plan    workflows.RunPlan
	events  []store.Event
	metrics []string
	reader  *memPolicy
}

func planWithPolicy(t *testing.T, cfg *config.Config, reader *memPolicy, in *workflows.PlanRunInput) policyRun {
	t.Helper()
	rec := &appendRecorder{}
	m := &policyMetrics{}
	gh := &fakeGitHub{installs: map[int64]*fakeInstall{1: {private: true}}}
	deps := &activities.Deps{
		Config: cfg, GitHub: gh, Store: rec, Metrics: m, Now: func() time.Time { return policyNow },
		Annotations: &memAnnotations{updates: reader.facts.Updates}, Policy: reader,
	}
	got := plan(t, deps, in)
	return policyRun{plan: got, events: rec.events, metrics: m.sorted(), reader: reader}
}

func policyInput() *workflows.PlanRunInput {
	return &workflows.PlanRunInput{InstallationID: 1, RepoID: 42, Slug: "acme/app", Policy: true}
}

func ruleNames(rules []workflows.PackageRule) []string {
	out := make([]string, 0, len(rules))
	for i := range rules {
		r := &rules[i]
		s := r.MatchPackageNames[0]
		if r.DependencyDashboardApproval != nil {
			s += fmt.Sprintf(" approval=%t", *r.DependencyDashboardApproval)
		}
		if r.PRPriority != nil {
			s += fmt.Sprintf(" priority=%d", *r.PRPriority)
		}
		out = append(out, s)
	}
	return out
}

func plannedEvent(t *testing.T, events []store.Event) *store.PolicyPlanned {
	t.Helper()
	var out *store.PolicyPlanned
	for i := range events {
		e := &events[i]
		if e.Kind != store.KindPolicyPlanned {
			continue
		}
		if out != nil {
			t.Fatalf("more than one policy.planned: %+v", events)
		}
		d, ok := e.Data.(*store.PolicyPlanned)
		if !ok || e.RepoID != 42 || e.Key == "" || e.Source != store.SourceWorker {
			t.Fatalf("policy.planned = %+v", e)
		}
		out = d
	}
	if out == nil {
		t.Fatalf("no policy.planned in %+v", events)
	}
	return out
}

// Gate mode releases the critical fix into the security slot and the
// routine update into the reserved one, holds the high fix, and tells
// Renovate so: the gate and the release rules in the global config,
// prConcurrentLimit as slots plus overflow and the alerts off in force
// (IMPL-0007 15.3 to 15.6, 15.10).
func TestPlanRun_PolicyGate(t *testing.T) {
	t.Parallel()
	r := planWithPolicy(t, policyConfig(10, policy.ModeGate), &memPolicy{facts: policyFacts()}, policyInput())

	want := &workflows.RunPolicy{
		Name: "gated", Mode: "gate", Gate: true, PRConcurrentLimit: 3, DisableAlerts: true,
		Released: []string{"renovate/crypto", "renovate/lodash"},
	}
	if got := r.plan.Policy; got == nil || got.Name != want.Name || got.Mode != want.Mode || !got.Gate ||
		got.PRConcurrentLimit != want.PRConcurrentLimit || !got.DisableAlerts || got.FallbackReason != "" ||
		!slices.Equal(got.Released, want.Released) {
		t.Errorf("policy = %+v, want %+v", got, want)
	}
	crit := policy.TierCritical.Priority()
	wantRules := []string{
		fmt.Sprintf("crypto approval=false priority=%d", crit),
		"lodash approval=false",
	}
	if got := ruleNames(r.plan.PackageRules); !slices.Equal(got, wantRules) {
		t.Errorf("rules = %q, want %q", got, wantRules)
	}

	d := plannedEvent(t, r.events)
	if d.Policy != "gated" || d.Mode != "gate" || d.EffectiveMode != "gate" || d.HeldTotal != 1 ||
		len(d.Plan.Held) != 1 || d.Plan.Held[0].Branch != "renovate/net" || d.Plan.Held[0].Reason != policy.HeldNoSlot ||
		d.Plan.Free != 0 {
		t.Errorf("policy.planned = %+v", d)
	}
	wantMetrics := []string{"held gated high 1", "released gated critical 1", "released gated routine 1", "slots gated 2"}
	if !slices.Equal(r.metrics, wantMetrics) {
		t.Errorf("metrics = %q, want %q", r.metrics, wantMetrics)
	}
}

// Prioritize sets prPriority on the security branches and nothing else:
// no gate, no limit, no approval in any rule.
func TestPlanRun_PolicyPrioritize(t *testing.T) {
	t.Parallel()
	r := planWithPolicy(t, policyConfig(10, policy.ModePrioritize), &memPolicy{facts: policyFacts()}, policyInput())
	if got := r.plan.Policy; got == nil || got.Mode != "prioritize" || got.Gate || got.PRConcurrentLimit != 0 || got.DisableAlerts {
		t.Errorf("policy = %+v", got)
	}
	want := []string{
		fmt.Sprintf("crypto priority=%d", policy.TierCritical.Priority()),
		fmt.Sprintf("net priority=%d", policy.TierHigh.Priority()),
	}
	if got := ruleNames(r.plan.PackageRules); !slices.Equal(got, want) {
		t.Errorf("rules = %q, want %q", got, want)
	}
	if d := plannedEvent(t, r.events); d.EffectiveMode != "prioritize" || len(d.Plan.Released) != 2 {
		t.Errorf("policy.planned = %+v", d)
	}
}

// A repository whose own config sets dependencyDashboardApproval runs a
// gate policy as prioritize, says why, and counts it (INV-0007).
func TestPlanRun_PolicyNotEnforced(t *testing.T) {
	t.Parallel()
	in := policyInput()
	in.OwnApproval = workflows.ApprovalPackageRule
	r := planWithPolicy(t, policyConfig(10, policy.ModeGate), &memPolicy{facts: policyFacts()}, in)
	got := r.plan.Policy
	if got == nil || got.Mode != "prioritize" || got.Gate || got.PRConcurrentLimit != 0 ||
		got.NotEnforced != workflows.ApprovalPackageRule || !got.DisableAlerts {
		t.Errorf("policy = %+v", got)
	}
	for _, rule := range r.plan.PackageRules {
		if rule.DependencyDashboardApproval != nil {
			t.Errorf("rule %+v sets approval in a policy that is not enforced", rule)
		}
	}
	if d := plannedEvent(t, r.events); d.Mode != "gate" || d.EffectiveMode != "prioritize" || d.NotEnforced != workflows.ApprovalPackageRule {
		t.Errorf("policy.planned = %+v", d)
	}
	if !slices.Contains(r.metrics, "not-enforced gated package-rule") {
		t.Errorf("metrics = %q", r.metrics)
	}
}

// Missing or stale security data falls back to annotate for the run:
// no gate, no limit, no alerts forced and no policy rules, with the
// reason recorded and counted (DESIGN-0010 § Failing open).
func TestPlanRun_PolicyFallbacks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		maxRules int
		reader   func() *memPolicy
		reason   string
	}{
		{
			"store unreachable",
			10,
			func() *memPolicy { return &memPolicy{facts: policyFacts(), err: errors.New("down")} },
			policy.FallbackStoreUnreachable,
		},
		{"never scanned", 10, func() *memPolicy {
			f := policyFacts()
			f.FindingsAt = time.Time{}
			return &memPolicy{facts: f}
		}, policy.FallbackFindingsStale},
		{"findings stale", 10, func() *memPolicy {
			f := policyFacts()
			f.FindingsAt = policyNow.Add(-config.DefaultPolicyMaxFindingsAge - time.Minute)
			return &memPolicy{facts: f}
		}, policy.FallbackFindingsStale},
		{"db stale", 10, func() *memPolicy {
			f := policyFacts()
			f.DBVersion = policyNow.Add(-config.DefaultPolicyMaxDBAge - time.Minute).Format(time.RFC3339)
			return &memPolicy{facts: f}
		}, policy.FallbackDBStale},
		{"no db version", 10, func() *memPolicy {
			f := policyFacts()
			f.DBVersion = ""
			return &memPolicy{facts: f}
		}, policy.FallbackDBStale},
		{"rule cap", 1, func() *memPolicy { return &memPolicy{facts: policyFacts()} }, policy.FallbackRuleCap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			r := planWithPolicy(t, policyConfig(tt.maxRules, policy.ModeGate), tt.reader(), policyInput())
			got := r.plan.Policy
			if got == nil || got.Mode != "annotate" || got.FallbackReason != tt.reason || got.Gate ||
				got.PRConcurrentLimit != 0 || got.DisableAlerts || got.Released != nil {
				t.Errorf("policy = %+v, want annotate with %s", got, tt.reason)
			}
			if r.plan.PackageRules != nil {
				t.Errorf("rules = %+v, want none", r.plan.PackageRules)
			}
			d := plannedEvent(t, r.events)
			if d.EffectiveMode != "annotate" || d.FallbackReason != tt.reason || len(d.Plan.Released) != 0 {
				t.Errorf("policy.planned = %+v", d)
			}
			if want := []string{"fallback gated " + tt.reason}; !slices.Equal(r.metrics, want) {
				t.Errorf("metrics = %q, want %q", r.metrics, want)
			}
		})
	}
}

// The release rules and the annotation rules share max_rules: the
// release rules come first and the annotation takes what is left.
func TestPlanRun_PolicySharesTheCap(t *testing.T) {
	t.Parallel()
	in := policyInput()
	in.Annotate = true
	r := planWithPolicy(t, policyConfig(3, policy.ModeGate), &memPolicy{facts: policyFacts()}, in)
	got := r.plan.PackageRules
	if len(got) != 3 {
		t.Fatalf("rules = %q, want three", ruleNames(got))
	}
	for i, rule := range got[:2] {
		if rule.DependencyDashboardApproval == nil || *rule.DependencyDashboardApproval {
			t.Errorf("rule %d = %+v, want a release rule", i, rule)
		}
	}
	if got[2].DependencyDashboardApproval != nil || len(got[2].AddLabels) == 0 || got[2].MatchPackageNames[0] != "crypto" {
		t.Errorf("rule 2 = %+v, want the critical annotation", got[2])
	}
	var capped bool
	for _, e := range r.events {
		capped = capped || e.Kind == store.KindEffectsCapped
	}
	if !capped {
		t.Errorf("events = %+v, want effects.capped for the annotation dropped", r.events)
	}
}

// Without a policy that acts, the reader is not asked and the plan is
// what it was before Phase 15.
func TestPlanRun_PolicyOff(t *testing.T) {
	t.Parallel()
	for _, mode := range []policy.Mode{policy.ModeOff, policy.ModeAnnotate} {
		reader := &memPolicy{facts: policyFacts()}
		r := planWithPolicy(t, policyConfig(10, mode), reader, policyInput())
		if r.plan.Policy != nil || r.plan.PackageRules != nil || len(reader.asked) != 0 || len(r.events) != 0 {
			t.Errorf("%s: plan = %+v, asked %v, events %+v", mode, r.plan, reader.asked, r.events)
		}
	}
	// A workflow before the security-policy version does not ask.
	reader := &memPolicy{facts: policyFacts()}
	in := policyInput()
	in.Policy = false
	if r := planWithPolicy(t, policyConfig(10, policy.ModeGate), reader, in); r.plan.Policy != nil || len(reader.asked) != 0 {
		t.Errorf("unversioned plan = %+v, asked %v", r.plan, reader.asked)
	}
}

// A pull request opened since the previous gate plan that nothing
// released is unplanned, recorded and counted; one the plan kept open,
// a branch with a closed pull request is not a candidate, and the time
// from finding to pull request is observed for the ones a plan covered.
func TestPlanRun_PolicyUnplannedAndLatency(t *testing.T) {
	t.Parallel()
	f := policyFacts()
	prev := policyNow.Add(-2 * time.Hour)
	opened := policyNow.Add(-time.Hour)
	f.Previous = &store.PlanRecord{PlannedAt: prev, EffectiveMode: "gate", Policy: "gated"}
	f.PullRequests = map[string]store.PolicyPR{
		"renovate/crypto": {Number: 1, State: store.PRStateOpen, OpenedAt: opened, Tier: "critical", ReleasedBy: store.ReleasedByPolicy},
		"renovate/stray":  {Number: 2, State: store.PRStateOpen, OpenedAt: opened, ReleasedBy: store.ReleasedByNone},
		"renovate/net":    {Number: 3, State: store.PRStateClosed, OpenedAt: prev.Add(-time.Hour)},
	}
	r := planWithPolicy(t, policyConfig(10, policy.ModeGate), &memPolicy{facts: f}, policyInput())
	d := plannedEvent(t, r.events)
	if !slices.Equal(d.Unplanned, []string{"renovate/stray"}) {
		t.Errorf("unplanned = %q", d.Unplanned)
	}
	for _, e := range append(slices.Clone(d.Plan.Released), d.Plan.Held...) {
		if e.Branch == "renovate/net" {
			t.Errorf("closed branch planned: %+v", e)
		}
	}
	for _, want := range []string{"unplanned gated 1", "latency critical opened 47h0m0s"} {
		if !slices.Contains(r.metrics, want) {
			t.Errorf("metrics = %q, want %q", r.metrics, want)
		}
	}
	// The open crypto and stray take both slots: nothing is newly
	// released and lodash waits.
	if got := r.plan.Policy.Released; len(got) != 0 || r.plan.PackageRules != nil ||
		len(d.Plan.Held) != 1 || d.Plan.Held[0].Branch != "renovate/lodash" || d.Plan.Open != 2 {
		t.Errorf("released = %q, rules %q, plan %+v", got, ruleNames(r.plan.PackageRules), d.Plan)
	}
}

// runConfigFor is the RENOVATE_CONFIG RunRenovate builds for in.
func runConfigFor(t *testing.T, in *workflows.RunInput) string {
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
				Image: "renovate:44@sha256:" + strings.Repeat("a", 64),
				Global: map[string]any{
					"prConcurrentLimit": 1,
					"packageRules":      []any{map[string]any{"matchManagers": []any{"gomod"}, "enabled": true}},
				},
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
	_, _ = env.ExecuteActivity(workflows.RunRenovateActivity, in)
	mu.Lock()
	defer mu.Unlock()
	return cfg
}

// RunRenovate puts a gate policy's approval in the global config and
// forces only the limit and the alerts; a run without a policy, or with
// one that fell back, builds the config it did before (IMPL-0007 15.6).
func TestRunRenovate_PolicyConfig(t *testing.T) {
	t.Parallel()
	in := func(p *workflows.RunPolicy) *workflows.RunInput {
		return &workflows.RunInput{RepoID: 1, Slug: "acme/app", InstallationID: 1, Profile: "default", Policy: p}
	}
	before := runConfigFor(t, in(nil))
	const want = `{"packageRules":[{"enabled":true,"matchManagers":["gomod"]}],"prConcurrentLimit":1}`
	if before != want {
		t.Errorf("RENOVATE_CONFIG without a policy = %s, want %s", before, want)
	}
	fellBack := &workflows.RunPolicy{Name: "gated", Mode: "annotate", FallbackReason: policy.FallbackDBStale}
	if got := runConfigFor(t, in(fellBack)); got != before {
		t.Errorf("RENOVATE_CONFIG after a fallback = %s, want %s", got, before)
	}

	gate := &workflows.RunPolicy{Name: "gated", Mode: "gate", Gate: true, PRConcurrentLimit: 7, DisableAlerts: true}
	var got map[string]any
	if err := json.Unmarshal([]byte(runConfigFor(t, in(gate))), &got); err != nil {
		t.Fatal(err)
	}
	force, _ := got["force"].(map[string]any)
	if got["dependencyDashboardApproval"] != true || got["prConcurrentLimit"] != float64(1) {
		t.Errorf("global config = %v, want the gate beside the App's own limit", got)
	}
	if _, ok := force["dependencyDashboardApproval"]; ok || force["prConcurrentLimit"] != float64(7) ||
		force["osvVulnerabilityAlerts"] != false || force["vulnerabilityAlerts"] == nil {
		t.Errorf("force = %v, want the limit and the alerts, not the gate", force)
	}
}
