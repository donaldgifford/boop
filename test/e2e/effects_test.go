//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/donaldgifford/boop/test/fakegithub"
)

// effectsFixedByOpenPR (21.2, the Phase 12 criteria against the chart):
// the stub Renovate's run proposes minimist 1.2.5 to 1.2.6; the effect
// pass matches both sides with the stub's Grype and records that the
// update fixes the scan's one advisory. Once the bot's pull request
// opens, the finding is in fixed-by-open-pr and the pull request reads
// fixes: 1 critical through the API.
//
//nolint:contextcheck // Deliver uses t.Context
func effectsFixedByOpenPR(ctx context.Context, t *testing.T, h *securityHarness, api *apiClient) {
	t.Helper()
	h.onboard(ctx, t)
	id := h.repo.ID
	eventually(t, 3*time.Minute, "the update's effect", func() bool {
		return h.count(ctx, t, "update_effects", fmt.Sprintf(
			"repo_id = %d AND branch = '%s' AND advisory_id = '%s' AND effect = 'fixes' AND severity = 'critical'",
			id, minimistBranch, mixedAdvisory)) == 1
	})
	if n := h.count(ctx, t, "update_effects", fmt.Sprintf("repo_id = %d AND branch <> '%s'", id, minimistBranch)); n != 0 {
		t.Errorf("effects on other branches = %d, want none", n)
	}

	h.openPR(t, uiPullNumber, minimistBranch)
	h.waitBucket(ctx, t, "fixed-by-open-pr")

	status, body := api.call(ctx, t, "operator", http.MethodGet, fmt.Sprintf("/pull-requests?repo=%d", id))
	if status != http.StatusOK {
		t.Fatalf("pull requests = %d %s", status, body)
	}
	var page struct {
		Items []struct {
			Number int `json:"number"`
			Fixes  *struct {
				Critical int `json:"critical"`
				Total    int `json:"total"`
			} `json:"fixes"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, pr := range page.Items {
		if pr.Number != uiPullNumber {
			continue
		}
		found = true
		if pr.Fixes == nil || pr.Fixes.Critical != 1 || pr.Fixes.Total != 1 {
			t.Errorf("pull request #%d fixes = %+v, want 1 critical", pr.Number, pr.Fixes)
		}
	}
	if !found {
		t.Errorf("no pull request #%d in %s", uiPullNumber, body)
	}
}

// effectsClosedUnmerged (21.2): the bot's pull request closed unmerged
// leaves its finding in fix-not-proposed at the next effect pass.
// Buckets move only in a pass, and the pull request's closing does not
// ask for one: the stub Renovate's next run reports the same updates,
// so the run asks for none either. An operator's rescan does.
//
//nolint:contextcheck // Deliver uses t.Context
func effectsClosedUnmerged(ctx context.Context, t *testing.T, h *securityHarness, api *apiClient) {
	t.Helper()
	pr := fakegithub.PullRequest("closed", &h.repo, 1, uiPullNumber, e2eBot, e2eBot)
	pr["pull_request"].(map[string]any)["head"] = map[string]any{"ref": minimistBranch}
	pr["pull_request"].(map[string]any)["merged"] = false
	h.deliver(t, http.StatusAccepted, "pull_request", pr)
	eventually(t, time.Minute, "pr.closed in the store", func() bool {
		return h.count(ctx, t, "events", fmt.Sprintf("kind = 'pr.closed' AND repo_id = %d", h.repo.ID)) == 1
	})

	status, body := api.call(ctx, t, "operator", http.MethodPost, fmt.Sprintf("/repositories/%d/rescan", h.repo.ID))
	if status != http.StatusAccepted {
		t.Fatalf("rescan = %d %s", status, body)
	}
	h.waitBucket(ctx, t, "fix-not-proposed")
}

// openPR delivers the bot's pull request number for branch, opened.
func (h *securityHarness) openPR(t *testing.T, number int, branch string) {
	t.Helper()
	pr := fakegithub.PullRequest("opened", &h.repo, 1, number, e2eBot, e2eBot)
	pr["pull_request"].(map[string]any)["head"] = map[string]any{"ref": branch}
	h.deliver(t, http.StatusAccepted, "pull_request", pr)
}

// waitBucket waits for the scan's vulnerability finding to be in bucket.
func (h *securityHarness) waitBucket(ctx context.Context, t *testing.T, bucket string) {
	t.Helper()
	eventually(t, 2*time.Minute, "the finding in "+bucket, func() bool {
		return h.count(ctx, t, "findings", fmt.Sprintf(
			"repo_id = %d AND advisory_id = '%s' AND state = 'open' AND bucket = '%s'", h.repo.ID, mixedAdvisory, bucket)) == 1
	})
}
