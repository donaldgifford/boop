//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
)

// checkoutBranch is the stub Renovate's security fixture's routine
// update: a pending actions/checkout major that fixes nothing.
const checkoutBranch = "renovate/actions-checkout-4.x"

// annotationAndPolicyPlan (21.2, the Phase 13 and 15 criteria against
// the chart): an operator's recheck runs Renovate again, now with the
// effects of the last run known. The run's global config carries a
// package rule for minimist alone, with the security labels and a note
// naming the advisory. The plan recorded for the run releases minimist
// and holds the checkout major; minimist's pull request is open, so it
// is released as open and needs no rule (newlyReleased), and no rule
// names the held checkout major.
func annotationAndPolicyPlan(ctx context.Context, t *testing.T, h *securityHarness, api *apiClient) {
	t.Helper()
	id := h.repo.ID
	before := time.Now()
	status, body := api.call(ctx, t, "operator", http.MethodPost, fmt.Sprintf("/repositories/%d/recheck", id))
	if status != http.StatusAccepted {
		t.Fatalf("recheck = %d %s", status, body)
	}
	h.waitRun(ctx, t, id, before, 3*time.Minute)

	runs := h.jobs.matching(func(j *batchv1.Job) bool {
		return j.Labels["app.kubernetes.io/component"] != "scan" && j.Labels["boopd.dev/repo-id"] == fmt.Sprint(id) &&
			j.CreationTimestamp.After(before.Add(-time.Second))
	})
	if len(runs) == 0 {
		t.Fatal("no Renovate Job for the recheck")
	}
	rules := packageRules(t, &runs[len(runs)-1])

	var minimist []map[string]any
	for _, r := range rules {
		names, _ := r["matchPackageNames"].([]any)
		switch {
		case slices.Contains(names, any("minimist")):
			minimist = append(minimist, r)
		case slices.Contains(names, any("actions/checkout")):
			t.Errorf("a generated rule names the routine update: %v", r)
		}
	}
	labels := make([]string, 0, len(minimist))
	notes := make([]string, 0, len(minimist))
	for _, r := range minimist {
		labels = append(labels, asStrings(r["addLabels"])...)
		notes = append(notes, asStrings(r["prBodyNotes"])...)
	}
	if !slices.Contains(labels, "security") || !slices.Contains(labels, "security:critical") {
		t.Errorf("minimist's labels = %v, want security and security:critical", labels)
	}
	if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, mixedAdvisory) }) {
		t.Errorf("minimist's notes = %v, want one naming %s", notes, mixedAdvisory)
	}

	var mode, effective, fallback string
	var rel, held []byte
	err := h.db.QueryRow(ctx, `SELECT mode, effective_mode, fallback_reason, released, held FROM policy_plans
		WHERE repo_id = $1 ORDER BY planned_at DESC LIMIT 1`, id).Scan(&mode, &effective, &fallback, &rel, &held)
	if err != nil {
		t.Fatalf("the newest policy plan: %v", err)
	}
	if mode != "gate" || effective != "gate" || fallback != "" {
		t.Errorf("plan mode %s, effective %s, fallback %q; want gate, gate, none", mode, effective, fallback)
	}
	if b := planBranches(t, held); !slices.Contains(b, checkoutBranch) || slices.Contains(b, minimistBranch) {
		t.Errorf("held = %v, want the checkout major and not minimist", b)
	}
	if b := planBranches(t, rel); !slices.Contains(b, minimistBranch) || slices.Contains(b, checkoutBranch) {
		t.Errorf("released = %v, want minimist and not the checkout major", b)
	}
}

// packageRules is the package rules in a Renovate Job's global config.
func packageRules(t *testing.T, job *batchv1.Job) []map[string]any {
	t.Helper()
	for i := range job.Spec.Template.Spec.Containers {
		for _, e := range job.Spec.Template.Spec.Containers[i].Env {
			if e.Name != "RENOVATE_CONFIG" {
				continue
			}
			var cfg struct {
				PackageRules []map[string]any `json:"packageRules"`
			}
			if err := json.Unmarshal([]byte(e.Value), &cfg); err != nil {
				t.Fatalf("RENOVATE_CONFIG: %v", err)
			}
			return cfg.PackageRules
		}
	}
	t.Fatalf("Job %s has no RENOVATE_CONFIG", job.Name)
	return nil
}

// planBranches is the branches of a plan's released or held entries.
func planBranches(t *testing.T, raw []byte) []string {
	t.Helper()
	var entries []struct {
		Branch string `json:"branch"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("plan entries %s: %v", raw, err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Branch)
	}
	return out
}

// asStrings is a JSON array of strings.
func asStrings(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
