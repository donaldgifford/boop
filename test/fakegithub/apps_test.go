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

package fakegithub_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/google/go-github/v62/github"

	ghplatform "github.com/donaldgifford/boop/internal/platform/github"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// A second App lists only its own installations to its own JWT, and
// delivers under its own id and secret (IMPL-0007 5.10).
func TestAddApp(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.AddApp(fakegithub.App{ID: 2, WebhookSecret: "scan-secret", Installations: []fakegithub.Installation{{ID: 20, Account: "acme"}}})
	ids := func(appID int64) []int64 {
		t.Helper()
		c, err := ghplatform.NewAppClient(appID, gh.PEM, gh.BaseURL())
		if err != nil {
			t.Fatal(err)
		}
		installs, err := c.ListInstallations(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		out := make([]int64, 0, len(installs))
		for _, in := range installs {
			out = append(out, in.ID)
		}
		return out
	}
	if got := ids(1); !slices.Equal(got, []int64{1}) {
		t.Errorf("app 1 installations = %v, want [1]", got)
	}
	if got := ids(2); !slices.Equal(got, []int64{20}) {
		t.Errorf("app 2 installations = %v, want [20]", got)
	}

	rc, url := newReceiver(t, http.StatusAccepted)
	repo := fakegithub.Repo{ID: 7, Slug: "acme/app", DefaultBranch: "main"}
	gh.Deliver(t, url, "push", fakegithub.PushDefault(&repo, 20, "alice"), fakegithub.AsApp(2))
	if got := rc.headers.Get("X-GitHub-Hook-Installation-Target-ID"); got != "2" {
		t.Errorf("target id = %q, want 2", got)
	}
	sig := rc.headers.Get("X-Hub-Signature-256")
	if _, err := github.ValidatePayloadFromBody("application/json", bytes.NewReader(rc.body), sig, []byte("scan-secret")); err != nil {
		t.Errorf("signature does not verify with the scan App's secret: %v", err)
	}
	ev, err := github.ParseWebHook("push", rc.body)
	if err != nil {
		t.Fatal(err)
	}
	if p := ev.(*github.PushEvent); p.GetRef() != "refs/heads/main" || p.GetAfter() != fakegithub.DefaultHeadSHA {
		t.Errorf("push = ref %q after %q", p.GetRef(), p.GetAfter())
	}
}

// mintToken mints a token for installation on the default App's mint
// route (the fake checks no JWT).
func mintToken(t *testing.T, gh *fakegithub.Server, installation string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		gh.URL+"/api/v3/app/installations/"+installation+"/access_tokens", bytes.NewBufferString("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&tok); err != nil {
		t.Fatal(err)
	}
	return tok.Token
}

// One installation's rate limit can be exhausted while the others'
// are not.
func TestSetInstallationRate(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.SetInstallationRate(20, "core", fakegithub.Rate{Limit: 5000, Remaining: 0, Reset: time.Now().Add(time.Hour)})
	remaining := func(installation string) int {
		t.Helper()
		c, err := ghplatform.NewWithToken(ghplatform.TokenAuth{Token: mintToken(t, gh, installation)}, ghplatform.WithBaseURL(gh.BaseURL()))
		if err != nil {
			t.Fatal(err)
		}
		r, err := c.ReadRateLimit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return r.Resources["core"].Remaining
	}
	if got := remaining("20"); got != 0 {
		t.Errorf("installation 20 core remaining = %d, want 0", got)
	}
	if got := remaining("1"); got != 4900 {
		t.Errorf("installation 1 core remaining = %d, want 4900", got)
	}
}

// The tarball endpoint redirects to an archive of the repository's
// files under GitHub's top directory, and records the installation.
func TestTarball(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.SetRepos(fakegithub.Repo{
		ID: 7, Slug: "acme/app", DefaultBranch: "main", Files: []string{"go.mod", "main.go"},
		Contents: map[string]string{"go.mod": "module acme/app\n"},
	})
	tok := mintToken(t, gh, "1")
	get := func(ref string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gh.URL+"/api/v3/repos/acme/app/tarball/"+ref, http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "token "+tok)
		return http.DefaultClient.Do(req)
	}
	res, err := get(fakegithub.DefaultHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		t.Fatalf("status %d: %v", res.StatusCode, err)
	}
	files := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		files[h.Name] = string(b)
	}
	if files["acme-app-0123456/go.mod"] != "module acme/app\n" || files["acme-app-0123456/main.go"] != "main.go\n" {
		t.Errorf("archive = %v", files)
	}
	want := fakegithub.TarballRead{Slug: "acme/app", Ref: fakegithub.DefaultHeadSHA, InstallationID: 1}
	if reads := gh.TarballReads(); len(reads) != 1 || reads[0] != want {
		t.Errorf("reads = %+v", reads)
	}

	gh.SetTarballStatus(http.StatusBadGateway)
	res, err = get("main")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", res.StatusCode)
	}
}
