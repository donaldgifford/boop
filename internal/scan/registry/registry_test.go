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

package registry_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	ggcrregistry "github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/scan/registry"
)

// fixture is an in-process registry with:
//
//	app:1     an index of linux/amd64 and linux/arm64 images
//	app:solo  one linux/amd64 image, no index
//	chart:1   an OCI Helm chart
//	app:arm   an index with linux/arm64 only
type fixture struct {
	host     string
	index    v1.Hash
	amd64    v1.Hash
	solo     v1.Hash
	chart    v1.Hash
	requests atomic.Int32
}

func newFixture(t *testing.T, wrap func(http.Handler) http.Handler) *fixture {
	t.Helper()
	f := &fixture{}
	h := ggcrregistry.New(ggcrregistry.Logger(log.New(io.Discard, "", 0)))
	counted := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.requests.Add(1)
		h.ServeHTTP(w, r)
	})
	// The fixture is pushed straight to the registry; wrap applies to
	// the test's requests after.
	var wrapped http.Handler = counted
	if wrap != nil {
		wrapped = wrap(counted)
	}
	var armed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if armed.Load() {
			wrapped.ServeHTTP(w, r)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	f.host = strings.TrimPrefix(srv.URL, "http://")
	push := func(ref string, fn func(name.Reference) error) {
		t.Helper()
		r, err := name.ParseReference(f.host+"/"+ref, name.Insecure)
		if err != nil {
			t.Fatal(err)
		}
		if err := fn(r); err != nil {
			t.Fatalf("push %s: %v", ref, err)
		}
	}
	amd := randomImage(t, 2)
	arm := randomImage(t, 1)
	idx := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: amd, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}},
		mutate.IndexAddendum{Add: arm, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}}},
	)
	armOnly := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: arm, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64"}}},
	)
	push("team/app:1", func(r name.Reference) error { return remote.WriteIndex(r, idx) })
	push("team/app:arm", func(r name.Reference) error { return remote.WriteIndex(r, armOnly) })
	solo := randomImage(t, 1)
	push("team/app:solo", func(r name.Reference) error { return remote.Write(r, solo) })
	chart := mutate.ConfigMediaType(randomImage(t, 1), types.MediaType(images.MediaTypeHelmConfig))
	push("team/chart:1", func(r name.Reference) error { return remote.Write(r, chart) })
	f.index = digestOf(t, idx)
	f.amd64 = digestOf(t, amd)
	f.solo = digestOf(t, solo)
	f.chart = digestOf(t, chart)
	armed.Store(true)
	return f
}

func randomImage(t *testing.T, layers int64) v1.Image {
	t.Helper()
	img, err := random.Image(1024, layers)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func digestOf(t *testing.T, d interface{ Digest() (v1.Hash, error) }) v1.Hash {
	t.Helper()
	h, err := d.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func (f *fixture) client(o *registry.Options) *registry.Client {
	o.Insecure = true
	if o.Allow == nil {
		o.Allow = []string{f.host}
	}
	return registry.New(o)
}

func TestResolve(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	c := f.client(&registry.Options{})
	ctx := t.Context()
	tests := []struct {
		name, repo, ref, platform string
		want                      registry.Result
	}{
		{
			name: "tag to index to platform", repo: "team/app", ref: "1", platform: "linux/amd64",
			want: registry.Result{IndexDigest: f.index.String(), Digest: f.amd64.String()},
		},
		{
			name: "reported index digest narrowed to the platform", repo: "team/app", ref: f.index.String(), platform: "linux/amd64",
			want: registry.Result{IndexDigest: f.index.String(), Digest: f.amd64.String()},
		},
		{
			name: "single manifest", repo: "team/app", ref: "solo", platform: "linux/amd64",
			want: registry.Result{IndexDigest: f.solo.String(), Digest: f.solo.String()},
		},
		{
			name: "no manifest for the platform", repo: "team/app", ref: "arm", platform: "linux/amd64",
			want: registry.Result{Reason: effects.ReasonNoPlatform},
		},
		{
			name: "helm chart", repo: "team/chart", ref: "1", platform: "linux/amd64",
			want: registry.Result{IndexDigest: f.chart.String(), Reason: effects.ReasonNotAnImage},
		},
		{
			name: "missing tag", repo: "team/app", ref: "9", platform: "linux/amd64",
			want: registry.Result{Reason: effects.ReasonNotFound},
		},
		{
			name: "missing repository", repo: "team/none", ref: "1", platform: "linux/amd64",
			want: registry.Result{Reason: effects.ReasonNotFound},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := c.Resolve(ctx, f.host+"/"+tt.repo, tt.ref, tt.platform)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want.Digest != "" {
				if got.SizeBytes <= 0 {
					t.Errorf("SizeBytes = %d, want the layers' sum", got.SizeBytes)
				}
				got.SizeBytes = 0
			}
			if got.IndexDigest != tt.want.IndexDigest && tt.want.Reason != effects.ReasonNoPlatform {
				t.Errorf("IndexDigest = %q, want %q", got.IndexDigest, tt.want.IndexDigest)
			}
			if got.Digest != tt.want.Digest || got.Reason != tt.want.Reason || got.RetryAt != nil {
				t.Errorf("Resolve = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestResolve_ChartPullsNoLayer: an OCI chart is told by its config
// media type, from the manifest alone.
func TestResolve_ChartPullsNoLayer(t *testing.T) {
	t.Parallel()
	var blobs atomic.Int32
	f := newFixture(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/blobs/") {
				blobs.Add(1)
			}
			h.ServeHTTP(w, r)
		})
	})
	got, err := f.client(&registry.Options{}).Resolve(t.Context(), f.host+"/team/chart", "1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != effects.ReasonNotAnImage {
		t.Fatalf("Reason = %q, want not-an-image", got.Reason)
	}
	if n := blobs.Load(); n != 0 {
		t.Errorf("%d blob requests, want none", n)
	}
}

// TestResolve_Denied: a host outside the allowlist is refused with no
// connection attempted.
func TestResolve_Denied(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	c := f.client(&registry.Options{Allow: []string{"ghcr.io"}})
	for _, repo := range []string{f.host + "/team/app", "evil.example.com/x/y", "10.0.0.1/x"} {
		got, err := c.Resolve(t.Context(), repo, "1", "linux/amd64")
		if err != nil {
			t.Fatal(err)
		}
		if got.Reason != effects.ReasonRegistryDenied {
			t.Errorf("Resolve(%s) = %+v, want registry-denied", repo, got)
		}
	}
	if n := f.requests.Load(); n != 0 {
		t.Errorf("%d requests to a denied registry, want none", n)
	}
	if _, err := c.Fetch(t.Context(), f.host+"/team/app", f.amd64.String(), 0, t.TempDir()); !errors.Is(err, registry.ErrDenied) {
		t.Errorf("Fetch from a denied registry = %v, want ErrDenied", err)
	}
}

func TestResolve_Unauthorized(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if u, p, ok := r.BasicAuth(); !ok || u != "bot" || p != "s3cret" {
				w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
				http.Error(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`, http.StatusUnauthorized)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	got, err := f.client(&registry.Options{}).Resolve(t.Context(), f.host+"/team/app", "1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != effects.ReasonUnauthorized {
		t.Errorf("anonymous: Reason = %q, want unauthorized", got.Reason)
	}
	// The host's credential, as username:password and as a Docker
	// config, is presented.
	auth := base64.StdEncoding.EncodeToString([]byte("bot:s3cret"))
	for _, cred := range []string{"bot:s3cret", `{"auths":{"` + f.host + `":{"auth":"` + auth + `"}}}`} {
		c := f.client(&registry.Options{Endpoints: map[string]registry.Endpoint{f.host: {Credential: []byte(cred)}}})
		got, err := c.Resolve(t.Context(), f.host+"/team/app", "1", "linux/amd64")
		if err != nil {
			t.Fatal(err)
		}
		if got.Digest != f.amd64.String() {
			t.Errorf("with %.10s…: Resolve = %+v, want %s", cred, got, f.amd64)
		}
	}
}

func TestResolve_RateLimited(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodHead {
				w.Header().Set("Retry-After", "120")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			h.ServeHTTP(w, r)
		})
	})
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	c := f.client(&registry.Options{Now: func() time.Time { return now }})
	got, err := c.Resolve(t.Context(), f.host+"/team/app", "1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reason != effects.ReasonRateLimited || got.RetryAt == nil || !got.RetryAt.Equal(now.Add(2*time.Minute)) {
		t.Errorf("Resolve = %+v (retry %v), want rate-limited until %v", got, got.RetryAt, now.Add(2*time.Minute))
	}
	// A 429 is an answer, not retried.
	if n := f.requests.Load(); n > 2 {
		t.Errorf("%d requests, want the 429 not retried", n)
	}
}

// TestResolve_Mirror: a host with a mirror is fetched from the mirror,
// under the host's path.
func TestResolve_Mirror(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	c := f.client(&registry.Options{
		Allow:     []string{images.DockerHub},
		Endpoints: map[string]registry.Endpoint{images.DockerHub: {Mirror: f.host + "/team"}},
	})
	if got := c.Target("docker.io/library/debian"); got != f.host+"/team/library/debian" {
		t.Errorf("Target = %q", got)
	}
	got, err := c.Resolve(t.Context(), "docker.io/app", "1", "linux/amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got.Digest != f.amd64.String() {
		t.Errorf("Resolve through the mirror = %+v, want %s", got, f.amd64)
	}
}

func TestFetch(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	c := f.client(&registry.Options{})
	dir := filepath.Join(t.TempDir(), "image")
	n, err := c.Fetch(t.Context(), f.host+"/team/app", f.amd64.String(), 1<<30, dir)
	if err != nil {
		t.Fatal(err)
	}
	if n <= 0 {
		t.Errorf("size = %d", n)
	}
	p, err := layout.FromPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	img, err := p.Image(f.amd64)
	if err != nil {
		t.Fatalf("layout has no %s: %v", f.amd64, err)
	}
	layers, err := img.Layers()
	if err != nil || len(layers) != 2 {
		t.Errorf("layers = %d, %v; want 2", len(layers), err)
	}
}

// TestFetch_TooLarge: an image whose layers sum past the limit stops
// before any layer is pulled.
func TestFetch_TooLarge(t *testing.T) {
	t.Parallel()
	var blobs atomic.Int32
	f := newFixture(t, func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/blobs/") {
				blobs.Add(1)
			}
			h.ServeHTTP(w, r)
		})
	})
	c := f.client(&registry.Options{})
	dir := filepath.Join(t.TempDir(), "image")
	if _, err := c.Fetch(t.Context(), f.host+"/team/app", f.amd64.String(), 100, dir); !errors.Is(err, registry.ErrTooLarge) {
		t.Fatalf("Fetch = %v, want ErrTooLarge", err)
	}
	// The config is read to check the media type; no layer is.
	if n := blobs.Load(); n > 1 {
		t.Errorf("%d blob requests, want at most the config", n)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("layout written for a too-large image: %v", err)
	}
	if _, err := c.Fetch(t.Context(), f.host+"/team/chart", f.chart.String(), 1<<30, dir); !errors.Is(err, registry.ErrNotAnImage) {
		t.Errorf("Fetch of a chart = %v, want ErrNotAnImage", err)
	}
}

func TestFetch_RateLimited(t *testing.T) {
	t.Parallel()
	f := newFixture(t, func(http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
		})
	})
	_, err := f.client(&registry.Options{}).Fetch(t.Context(), f.host+"/team/app", f.amd64.String(), 0, t.TempDir())
	var re *registry.RegistryError
	if !errors.As(err, &re) || re.Reason != effects.ReasonRateLimited || re.RetryAfter != 30*time.Second {
		t.Errorf("Fetch = %v, want rate-limited for 30s", err)
	}
}

func TestPublic(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]bool{
		"140.82.112.3": true, "2606:50c0:8000::153": true,
		"10.1.2.3": false, "172.16.0.1": false, "192.168.1.1": false, "127.0.0.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "0.0.0.0": false, "::1": false, "fd00::1": false, "fe80::1": false, "::ffff:10.0.0.1": false,
	} {
		if got := registry.Public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Public(%s) = %v, want %v", addr, got, want)
		}
	}
}

// TestPublicTransport: an allowlisted name that resolves to a private
// address gets no connection.
func TestPublicTransport(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the private address was reached")
	}))
	defer srv.Close()
	// localhost names a loopback address, as a hostile DNS answer would.
	url := strings.Replace(srv.URL, "127.0.0.1", "localhost", 1)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url+"/v2/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := registry.PublicTransport().RoundTrip(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("a loopback address was dialled")
	}
	if !errors.Is(err, registry.ErrPrivateAddress) {
		t.Errorf("err = %v, want ErrPrivateAddress", err)
	}
}

func TestAuth(t *testing.T) {
	t.Parallel()
	enc := base64.StdEncoding.EncodeToString([]byte("u:p"))
	tests := []struct {
		name, cred, host string
		want             authn.AuthConfig
		wantErr          bool
	}{
		{name: "none", host: "ghcr.io", want: authn.AuthConfig{}},
		{name: "basic", cred: "u:p\n", host: "ghcr.io", want: authn.AuthConfig{Username: "u", Password: "p"}},
		{
			name: "docker config", cred: `{"auths":{"ghcr.io":{"auth":"` + enc + `"}}}`, host: "ghcr.io",
			want: authn.AuthConfig{Username: "u", Password: "p"},
		},
		{
			name: "docker hub's legacy name", cred: `{"auths":{"https://index.docker.io/v1/":{"username":"u","password":"p"},"x.io":{}}}`,
			host: images.DockerHub, want: authn.AuthConfig{Username: "u", Password: "p"},
		},
		{name: "no entry", cred: `{"auths":{"a.io":{},"b.io":{}}}`, host: "ghcr.io", wantErr: true},
		{name: "neither", cred: "token-only", host: "ghcr.io", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a, err := registry.Auth([]byte(tt.cred), tt.host)
			if tt.wantErr {
				if err == nil {
					t.Fatal("want an error")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := authn.Authorization(t.Context(), a)
			if err != nil {
				t.Fatal(err)
			}
			if got.Username != tt.want.Username || got.Password != tt.want.Password {
				t.Errorf("Auth = %+v, want %+v", *got, tt.want)
			}
		})
	}
}
