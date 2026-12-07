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
	"fmt"
	"maps"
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
	exit := func(dir, runner, code string) {
		t.Helper()
		if err := os.WriteFile(scan.ExitFile(dir, runner), []byte(code+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	write(dir, "syft", `{"bomFormat":"CycloneDX"}`)
	exit(dir, "syft", "0")
	write(dir, "trivy", `{"Results":[]}`)
	exit(dir, "trivy", "0")
	write(dir, "failed", `{"partial":true}`)
	exit(dir, "failed", "1")
	p := memPutter{}
	rep, err := scan.Upload(t.Context(), p, &scan.UploadOptions{
		Dir: dir, RepoID: 7, SHA: "abc", Runners: []string{"syft", "trivy", "failed", "missing"},
	})
	if err != nil || len(rep.Objects) != 2 {
		t.Fatalf("Upload = %+v, %v", rep, err)
	}
	if want := map[string]int{"syft": 0, "trivy": 0, "failed": 1, "missing": scan.ExitMissing}; !maps.Equal(rep.Exits, want) {
		t.Errorf("exits = %v, want %v", rep.Exits, want)
	}
	if _, ok := p["scan/7/abc/failed.json"]; ok {
		t.Error("a failed runner's output was stored")
	}
	for _, key := range []string{"sbom/7/abc/syft.cyclonedx-json.json", "scan/7/abc/trivy.json"} {
		if _, ok := p[key]; !ok {
			t.Errorf("no object at %s in %v", key, p)
		}
	}

	bad := t.TempDir()
	write(bad, "syft", "not json")
	exit(bad, "syft", "0")
	_, err = scan.Upload(t.Context(), memPutter{}, &scan.UploadOptions{Dir: bad, RepoID: 7, SHA: "abc", Runners: []string{"syft"}})
	if !errors.Is(err, scan.ErrInvalidOutput) {
		t.Errorf("Upload(not json) = %v, want ErrInvalidOutput", err)
	}
	big := t.TempDir()
	write(big, "syft", `{"a":"0123456789"}`)
	exit(big, "syft", "0")
	_, err = scan.Upload(t.Context(), memPutter{}, &scan.UploadOptions{Dir: big, RepoID: 7, SHA: "abc", Runners: []string{"syft"}, MaxBytes: 5})
	if !errors.Is(err, scan.ErrOutputTooLarge) {
		t.Errorf("Upload(over the cap) = %v, want ErrOutputTooLarge", err)
	}
}

// sanitizingRunner strips "SECRET" from its output, and refuses an
// output holding "REFUSE".
type sanitizingRunner struct{ fakeRunner }

func (sanitizingRunner) Sanitize(data []byte) ([]byte, error) {
	if bytes.Contains(data, []byte("REFUSE")) {
		return nil, errors.New("refused")
	}
	return bytes.ReplaceAll(data, []byte("SECRET"), []byte("x")), nil
}

// A Sanitizer's output is stored as Sanitize returned it, and a refused
// output is not stored at all (IMPL-0007 8.3).
func TestUpload_Sanitizes(t *testing.T) {
	t.Parallel()
	name := fmt.Sprintf("sanitizing-%d", registered.Add(1))
	scan.Register(sanitizingRunner{fakeRunner{name}})
	run := func(body string) (memPutter, error) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(scan.OutputFile(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(scan.ExitFile(dir, name), []byte("0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		p := memPutter{}
		_, err := scan.Upload(t.Context(), p, &scan.UploadOptions{Dir: dir, RepoID: 7, SHA: "abc", Runners: []string{name}})
		return p, err
	}
	p, err := run(`{"match":"SECRET"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(p["scan/7/abc/"+name+".json"]); got != `{"match":"x"}` {
		t.Errorf("stored %q, want the sanitized output", got)
	}
	p, err = run(`{"match":"REFUSE"}`)
	if err == nil || len(p) != 0 {
		t.Errorf("Upload(refused) = %v, stored %v; want an error and nothing stored", err, p)
	}
}
