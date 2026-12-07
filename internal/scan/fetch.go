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

package scan

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrTooLarge is the fetch's error for a tarball over max_tarball: the
// scan ends Skipped, reason too-large (DESIGN-0007 § Failure handling).
var ErrTooLarge = errors.New("tarball over the size cap")

// ExpansionFactor bounds the unpacked tree at this many times the
// tarball cap, against a compression bomb.
const ExpansionFactor = 4

// FetchOptions are one fetch: the commit's tarball through the API, one
// request, unpacked into Dest.
type FetchOptions struct {
	// APIURL is the GitHub API base URL, ending in a slash
	// (https://api.github.com/ or a GHES /api/v3/).
	APIURL string
	// Slug and SHA name the commit.
	Slug, SHA string
	// Token is the repository-scoped contents:read token.
	Token string
	// Dest is the empty directory the tree is unpacked into.
	Dest string
	// MaxBytes caps the tarball (scans.max_tarball).
	MaxBytes int64
	// Client is the HTTP client; http.DefaultClient when nil. It follows
	// GitHub's redirect to the archive and drops the token on the way,
	// as net/http does across hosts.
	Client *http.Client
}

// Fetch downloads the commit's tarball and unpacks it into o.Dest,
// without GitHub's top directory. Regular files and directories only:
// links and devices are skipped, and a path that leaves Dest is an
// error. A tarball over MaxBytes, or a tree over ExpansionFactor times
// it, is ErrTooLarge. It returns the tarball's size.
func Fetch(ctx context.Context, o *FetchOptions) (int64, error) {
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	url := fmt.Sprintf("%srepos/%s/tarball/%s", o.APIURL, o.Slug, o.SHA)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+o.Token)
	resp, err := client.Do(req)
	if err != nil {
		return 0, fmt.Errorf("fetch %s@%s: %w", o.Slug, o.SHA, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("fetch %s@%s: %s", o.Slug, o.SHA, resp.Status)
	}
	if resp.ContentLength > o.MaxBytes {
		return resp.ContentLength, fmt.Errorf("%w: %d bytes", ErrTooLarge, resp.ContentLength)
	}
	counted := &countingReader{r: io.LimitReader(resp.Body, o.MaxBytes+1)}
	err = untar(counted, o.Dest, o.MaxBytes*ExpansionFactor)
	if counted.n > o.MaxBytes {
		return counted.n, fmt.Errorf("%w: over %d bytes", ErrTooLarge, o.MaxBytes)
	}
	return counted.n, err
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// untar unpacks a gzipped tar into dest, dropping the first path
// segment, writing at most limit bytes.
func untar(r io.Reader, dest string, limit int64) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("unpack: %w", err)
	}
	tr := tar.NewReader(gz)
	var written int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("unpack: %w", err)
		}
		rel, ok := stripTop(h.Name)
		if !ok {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if !strings.HasPrefix(target, filepath.Clean(dest)+string(filepath.Separator)) {
			return fmt.Errorf("unpack: %q leaves the destination", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o750); err != nil {
				return err
			}
		case tar.TypeReg:
			if written+h.Size > limit {
				return fmt.Errorf("%w: unpacked tree over %d bytes", ErrTooLarge, limit)
			}
			n, err := writeFile(target, tr, h.Size)
			written += n
			if err != nil {
				return err
			}
		}
	}
}

// stripTop drops GitHub's <owner>-<name>-<sha>/ directory; the entry for
// the directory itself, or one with no path left, is not kept.
func stripTop(name string) (string, bool) {
	name = path.Clean(strings.TrimPrefix(name, "./"))
	_, rel, ok := strings.Cut(name, "/")
	if !ok || rel == "" || path.IsAbs(rel) {
		return "", false
	}
	return rel, true
}

func writeFile(target string, r io.Reader, size int64) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(f, io.LimitReader(r, size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return n, err
}
