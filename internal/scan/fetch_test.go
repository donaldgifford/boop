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

package scan_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/scan"
	_ "github.com/donaldgifford/boop/internal/scan/syft"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// mint is a contents:read token for installation 1 of gh.
func mint(t *testing.T, gh *fakegithub.Server) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, gh.URL+"/api/v3/app/installations/1/access_tokens",
		bytes.NewBufferString(`{"permissions":{"contents":"read"}}`))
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

func TestFetch(t *testing.T) {
	t.Parallel()
	gh := fakegithub.New(t)
	gh.SetRepos(fakegithub.Repo{
		ID: 7, Slug: "acme/app", DefaultBranch: "main", Files: []string{"go.mod", "cmd/app/main.go"},
		Contents: map[string]string{"go.mod": "module acme/app\n"},
	})
	dest := t.TempDir()
	n, err := scan.Fetch(t.Context(), &scan.FetchOptions{
		APIURL: gh.URL + "/api/v3/", Slug: "acme/app", SHA: fakegithub.DefaultHeadSHA, Token: mint(t, gh),
		Dest: dest, MaxBytes: 1 << 20,
	})
	if err != nil || n == 0 {
		t.Fatalf("Fetch = %d, %v", n, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "go.mod")); err != nil || string(b) != "module acme/app\n" {
		t.Errorf("go.mod = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dest, "cmd", "app", "main.go")); err != nil {
		t.Errorf("nested file: %v", err)
	}
	if r := gh.TarballReads(); len(r) != 1 || r[0].InstallationID != 1 {
		t.Errorf("tarball reads = %+v, want one with the installation's token", r)
	}

	_, err = scan.Fetch(t.Context(), &scan.FetchOptions{
		APIURL: gh.URL + "/api/v3/", Slug: "acme/app", SHA: fakegithub.DefaultHeadSHA, Token: mint(t, gh),
		Dest: t.TempDir(), MaxBytes: 10,
	})
	if !errors.Is(err, scan.ErrTooLarge) {
		t.Errorf("Fetch over the cap = %v, want ErrTooLarge", err)
	}
}

// tarOf is a gzipped tar of headers, each regular file holding "x".
func tarOf(t *testing.T, headers ...*tar.Header) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		if h.Typeflag == tar.TypeReg {
			h.Size = 1
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte("x")); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// A hostile tarball cannot write outside the destination or plant links.
func TestFetch_Hostile(t *testing.T) {
	t.Parallel()
	body := tarOf(t,
		&tar.Header{Name: "top/", Typeflag: tar.TypeDir, Mode: 0o755},
		&tar.Header{Name: "top/ok.txt", Typeflag: tar.TypeReg, Mode: 0o644},
		&tar.Header{Name: "top/link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"},
		&tar.Header{Name: "top/../../escape.txt", Typeflag: tar.TypeReg, Mode: 0o644},
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(body) }))
	t.Cleanup(srv.Close)
	parent := t.TempDir()
	dest := filepath.Join(parent, "src")
	if err := os.Mkdir(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	o := &scan.FetchOptions{APIURL: srv.URL + "/", Slug: "a/b", SHA: "s", Token: "t", Dest: dest, MaxBytes: 1 << 20}
	if _, err := scan.Fetch(t.Context(), o); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "ok.txt")); err != nil {
		t.Errorf("ok.txt: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "link")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the symlink was written: %v", err)
	}
	for _, p := range []string{filepath.Join(parent, "escape.txt"), filepath.Join(filepath.Dir(parent), "escape.txt")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s was written outside the destination", p)
		}
	}
}

type memPutter map[string][]byte

func (m memPutter) Put(_ context.Context, key string, data []byte) (artifacts.Object, error) {
	m[key] = data
	return artifacts.Object{Key: key, Size: int64(len(data))}, nil
}

func TestUpload(t *testing.T) {
	t.Parallel()
	write := func(dir, runner, body string) {
		t.Helper()
		if err := os.WriteFile(scan.OutputFile(dir, runner), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	write(dir, "syft", `{"bomFormat":"CycloneDX"}`)
	write(dir, "trivy", `{"Results":[]}`)
	p := memPutter{}
	objs, err := scan.Upload(t.Context(), p, &scan.UploadOptions{Dir: dir, RepoID: 7, SHA: "abc", Runners: []string{"syft", "trivy", "missing"}})
	if err != nil || len(objs) != 2 {
		t.Fatalf("Upload = %v, %v", objs, err)
	}
	for _, key := range []string{"sbom/7/abc/syft.cyclonedx-json.json", "scan/7/abc/trivy.json"} {
		if _, ok := p[key]; !ok {
			t.Errorf("no object at %s in %v", key, p)
		}
	}

	bad := t.TempDir()
	write(bad, "syft", "not json")
	_, err = scan.Upload(t.Context(), memPutter{}, &scan.UploadOptions{Dir: bad, RepoID: 7, SHA: "abc", Runners: []string{"syft"}})
	if !errors.Is(err, scan.ErrInvalidOutput) {
		t.Errorf("Upload(not json) = %v, want ErrInvalidOutput", err)
	}
	big := t.TempDir()
	write(big, "syft", `{"a":"0123456789"}`)
	_, err = scan.Upload(t.Context(), memPutter{}, &scan.UploadOptions{Dir: big, RepoID: 7, SHA: "abc", Runners: []string{"syft"}, MaxBytes: 5})
	if !errors.Is(err, scan.ErrOutputTooLarge) {
		t.Errorf("Upload(over the cap) = %v, want ErrOutputTooLarge", err)
	}
}
