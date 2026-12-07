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

package fakegithub

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// DefaultHeadSHA is a repository's default-branch commit when its
// HeadSHA is empty.
const DefaultHeadSHA = "0123456789abcdef0123456789abcdef01234567"

// codeloadPrefix is where the tarball endpoint redirects, as GitHub
// redirects to codeload.github.com.
const codeloadPrefix = "/_codeload/"

// TarballRead is one tarball download the fake served.
type TarballRead struct {
	Slug, Ref string
	// InstallationID is the installation the token was minted for; 0
	// for an unknown token.
	InstallationID int64
}

// headSHA is the repository's default-branch commit.
func (r *Repo) headSHA() string {
	if r.HeadSHA == "" {
		return DefaultHeadSHA
	}
	return r.HeadSHA
}

// SetTarballStatus answers every tarball request with code; 0 serves
// them.
func (s *Server) SetTarballStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tarballStatus = code
}

// TarballReads is every tarball download, in order.
func (s *Server) TarballReads() []TarballRead {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.tarballReads)
}

// tarballRedirect serves GET /repos/{owner}/{name}/tarball/{ref}: a 302
// to the archive, as GitHub answers. The token is checked here, where
// GitHub checks it; the archive URL carries the installation.
func (s *Server) tarballRedirect(w http.ResponseWriter, r *http.Request, repo *Repo, ref string) {
	if s.tarballStatus != 0 {
		writeJSON(w, s.tarballStatus, message("tarball failed"))
		return
	}
	if ref == "" {
		ref = repo.DefaultBranch
	}
	if ref != repo.DefaultBranch && ref != repo.headSHA() {
		notFound(w)
		return
	}
	inst := tokenInstallation(r, s.mints)
	loc := fmt.Sprintf("%s%s%s/legacy.tar.gz/%s?installation=%d", s.origin(r), codeloadPrefix, repo.Slug, ref, inst)
	w.Header().Set("Location", loc)
	w.WriteHeader(http.StatusFound)
}

// codeload serves the redirect's target: a gzipped tar of the
// repository's files under <owner>-<name>-<sha>/, as GitHub's tarball
// is laid out. Each file's content is its Contents entry, the config
// text for the config file, or its path.
func (s *Server) codeload(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, codeloadPrefix)
	slug, ref, ok := strings.Cut(rest, "/legacy.tar.gz/")
	if !ok {
		notFound(w)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.repos, func(repo Repo) bool { return repo.Slug == slug })
	if i < 0 {
		notFound(w)
		return
	}
	repo := &s.repos[i]
	var inst int64
	if _, err := fmt.Sscan(r.URL.Query().Get("installation"), &inst); err != nil {
		inst = 0
	}
	s.tarballReads = append(s.tarballReads, TarballRead{Slug: slug, Ref: ref, InstallationID: inst})
	body, err := tarball(repo)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, message(err.Error()))
		return
	}
	w.Header().Set("Content-Type", "application/x-gzip")
	if _, err := w.Write(body); err != nil {
		return // the client hung up
	}
}

// tarball builds repo's archive.
func tarball(repo *Repo) ([]byte, error) {
	files := slices.Clone(repo.Files)
	if repo.HasConfig {
		files = append(files, repo.configPath())
	}
	top := strings.ReplaceAll(repo.Slug, "/", "-") + "-" + repo.headSHA()[:7] + "/"
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: top, Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return nil, err
	}
	for _, f := range files {
		content := f + "\n"
		switch {
		case repo.Contents[f] != "":
			content = repo.Contents[f]
		case repo.HasConfig && f == repo.configPath():
			content = repo.Config
		}
		if err := tw.WriteHeader(&tar.Header{Name: top + f, Mode: 0o644, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
			return nil, err
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// commit serves GET /repos/{owner}/{name}/commits/{ref} for the default
// branch or the head commit: the commit's SHA as plain text with the
// application/vnd.github.sha media type, else {"sha": ...}.
func (*Server) commit(w http.ResponseWriter, r *http.Request, repo *Repo, ref string) {
	if ref != repo.DefaultBranch && ref != repo.headSHA() {
		notFound(w)
		return
	}
	if r.Header.Get("Accept") == "application/vnd.github.sha" {
		w.Header().Set("Content-Type", "application/vnd.github.sha")
		if _, err := w.Write([]byte(repo.headSHA())); err != nil {
			return // the client hung up
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sha": repo.headSHA()})
}
