//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The push API e2e (IMPL-0007 21.3): a CI identity token from the mock
// issuer pushes SARIF through the chart's import-api Service.
const (
	importSource   = "ci"
	importAudience = "boopd-import"
	// importClaim names the owner a token writes for, as a GitHub
	// Actions identity token's does.
	importClaim = "repository_owner"
	// The mock issuer's CI users (deployMockOIDC).
	ciUser      = "ci"
	ciOtherUser = "ci-other"
)

// importPushedSARIF (21.3, the Phase 11 criteria): a token for the main
// repository's owner pushes a SARIF document for it, the push workflow
// applies it and its two findings appear under the source; another
// owner's token is refused before anything is stored.
func importPushedSARIF(ctx context.Context, t *testing.T, h *securityHarness) {
	t.Helper()
	api := h.apiClient(ctx, t)
	base := fmt.Sprintf("http://127.0.0.1:%d/api/v1/imports",
		forward(ctx, t, h.env, "app.kubernetes.io/name=boopd-import-api,app.kubernetes.io/instance=boopd", 8080))
	doc := sarifFor(runSlug)

	status, body := pushImport(ctx, t, base, api.tokenFor(ctx, t, ciUser, importAudience), runSlug, doc)
	if status != http.StatusAccepted {
		t.Fatalf("push = %d %s, want 202", status, body)
	}
	var acc struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &acc); err != nil || acc.ID == "" {
		t.Fatalf("push answer %s: %v", body, err)
	}
	eventually(t, 2*time.Minute, "the import applied", func() bool {
		return h.count(ctx, t, "imports", fmt.Sprintf("id = '%s' AND outcome = 'applied'", acc.ID)) == 1
	})
	if n := h.count(ctx, t, "findings",
		fmt.Sprintf("repo_id = %d AND source = '%s' AND state = 'open'", h.repo.ID, importSource)); n != 2 {
		t.Errorf("findings from %s = %d, want the document's two", importSource, n)
	}

	before := h.count(ctx, t, "imports", "true")
	status, body = pushImport(ctx, t, base, api.tokenFor(ctx, t, ciOtherUser, importAudience), runSlug, doc)
	if status != http.StatusForbidden {
		t.Errorf("another owner's push = %d %s, want 403", status, body)
	}
	if after := h.count(ctx, t, "imports", "true"); after != before {
		t.Errorf("a refused push stored an import (%d, then %d)", before, after)
	}
}

// pushImport POSTs doc to the push API for repo with token.
func pushImport(ctx context.Context, t *testing.T, base, token, repo, doc string) (int, []byte) {
	t.Helper()
	q := url.Values{"source": {importSource}, "repo": {repo}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"?"+q.Encode(), strings.NewReader(doc))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, b
}

// sarifFor is a SARIF document from a code scanner with two results in
// slug's repository.
func sarifFor(slug string) string {
	return `{
  "$schema": "https://json.schemastore.org/sarif-2.1.0.json",
  "version": "2.1.0",
  "runs": [{
    "tool": {"driver": {"name": "semgrep", "version": "1.90.0", "rules": [
      {"id": "go.lang.security.weak-hash", "shortDescription": {"text": "Weak hash"}, "defaultConfiguration": {"level": "warning"}},
      {"id": "go.lang.security.sql-injection", "shortDescription": {"text": "SQL built from input"}, "defaultConfiguration": {"level": "error"}}
    ]}},
    "versionControlProvenance": [{"repositoryUri": "https://github.com/` + slug + `.git", "revisionId": "0123456789abcdef"}],
    "results": [
      {"ruleId": "go.lang.security.weak-hash", "message": {"text": "md5 used here"},
       "locations": [{"physicalLocation": {"artifactLocation": {"uri": "src/hash.go"}, "region": {"startLine": 10}}}]},
      {"ruleId": "go.lang.security.sql-injection", "level": "error", "message": {"text": "query built from a request field"},
       "locations": [{"physicalLocation": {"artifactLocation": {"uri": "src/db.go"}, "region": {"startLine": 42}}}]}
    ]
  }]
}`
}
