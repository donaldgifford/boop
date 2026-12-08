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
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/scan/registry"
)

// The private registry cases (DESIGN-0012 § Which hosts boopd will fetch
// from, amended 2026-12-08). Every listener is on loopback, so the
// classifiers are swapped by port: ports in pub are "public", ports in
// priv "private", the rest neither. The fixture is reached as localhost
// (the declared private name) or 127.0.0.1 (a name nobody declared).

// policy classifies addresses by port.
type policy struct{ pub, priv map[uint16]bool }

func (p policy) client(o *registry.Options) *registry.Client {
	o.Insecure = true
	return registry.NewWithPolicy(o,
		func(ap netip.AddrPort) bool { return p.pub[ap.Port()] },
		func(ap netip.AddrPort) bool { return p.priv[ap.Port()] })
}

func port(t *testing.T, host string) uint16 {
	t.Helper()
	_, p, ok := strings.Cut(host, ":")
	if !ok {
		t.Fatalf("no port in %s", host)
	}
	n, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		t.Fatal(err)
	}
	return uint16(n)
}

// redirector answers the registry ping and redirects every other
// request to the same path on target, as a registry does a blob to its
// storage host. It returns its host and port.
func redirector(t *testing.T, target string) (string, uint16) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		http.Redirect(w, r, "http://"+target+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	host := strings.TrimPrefix(srv.URL, "http://")
	return host, port(t, host)
}

// localhost is host with its 127.0.0.1 written as localhost.
func localhost(host string) string { return strings.Replace(host, "127.0.0.1", "localhost", 1) }

// undeclared is host with its 127.0.0.1 written as "localhost.": the
// same address under a name nobody declared. A name, not 127.0.0.1,
// because go-containerregistry itself refuses a redirect to a private
// IP literal; the dialer is what stands between a name and its address.
func undeclared(host string) string { return strings.Replace(host, "127.0.0.1", "localhost.", 1) }

func TestPrivate(t *testing.T) {
	t.Parallel()
	for addr, want := range map[string]bool{
		"10.43.0.10": true, "172.16.0.1": true, "192.168.1.10": true, "100.64.0.1": true, "fd00::1": true,
		"::ffff:192.168.1.1": true,
		"140.82.112.3":       false, "127.0.0.1": false, "::1": false, "169.254.169.254": false, "fe80::1": false,
		"0.0.0.0": false, "224.0.0.1": false,
	} {
		if got := registry.Private(netip.MustParseAddr(addr)); got != want {
			t.Errorf("Private(%s) = %v, want %v", addr, got, want)
		}
	}
}

// TestPrivateTransport_NeverLoopback: a name declared private still
// reaches no loopback (or link-local) address.
func TestPrivateTransport_NeverLoopback(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a loopback address was reached")
	}))
	defer srv.Close()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, localhost(srv.URL)+"/v2/", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := registry.PrivateTransport([]string{"localhost"}).RoundTrip(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("a loopback address was dialled for a private name")
	}
	if !errors.Is(err, registry.ErrPrivateAddress) {
		t.Errorf("err = %v, want ErrPrivateAddress", err)
	}
}

// TestPrivateRegistry: a declared private registry resolves and
// fetches; the same registry undeclared is refused at dial.
func TestPrivateRegistry(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	p := policy{priv: map[uint16]bool{port(t, f.host): true}}
	host := localhost(f.host)

	declared := p.client(&registry.Options{Allow: []string{host}, Private: []string{"localhost"}})
	got, err := declared.Resolve(t.Context(), host+"/team/app", "1", "linux/amd64")
	if err != nil || got.Digest != f.amd64.String() {
		t.Fatalf("Resolve on a declared private registry = %+v, %v; want %s", got, err, f.amd64)
	}
	if _, err := declared.Fetch(t.Context(), host+"/team/app", f.amd64.String(), 0, t.TempDir()); err != nil {
		t.Errorf("Fetch on a declared private registry: %v", err)
	}

	// Declared with a port, compared without it.
	withPort := p.client(&registry.Options{Allow: []string{host}, Private: []string{host}})
	if _, err := withPort.Resolve(t.Context(), host+"/team/app", "1", "linux/amd64"); err != nil {
		t.Errorf("Resolve with the private host's port: %v", err)
	}

	before := f.requests.Load()
	undeclared := p.client(&registry.Options{Allow: []string{host}})
	if _, err := undeclared.Resolve(t.Context(), host+"/team/app", "1", "linux/amd64"); !errors.Is(err, registry.ErrPrivateAddress) {
		t.Errorf("Resolve on an undeclared private address = %v, want ErrPrivateAddress", err)
	}
	if n := f.requests.Load() - before; n != 0 {
		t.Errorf("the undeclared registry received %d requests, want none", n)
	}
}

// TestPrivateRegistry_Mirror: a mirror is dialled privately only when
// the mirror's own host is declared private, whichever host it mirrors.
func TestPrivateRegistry_Mirror(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	p := policy{priv: map[uint16]bool{port(t, f.host): true}}
	eps := map[string]registry.Endpoint{images.DockerHub: {Mirror: localhost(f.host)}}

	c := p.client(&registry.Options{Allow: []string{images.DockerHub}, Endpoints: eps, Private: []string{"localhost"}})
	if got, err := c.Resolve(t.Context(), "docker.io/team/app", "1", "linux/amd64"); err != nil || got.Digest != f.amd64.String() {
		t.Errorf("Resolve through a private mirror = %+v, %v; want %s", got, err, f.amd64)
	}
	// docker.io declared private allows nothing for its mirror's name.
	c = p.client(&registry.Options{Allow: []string{images.DockerHub}, Endpoints: eps, Private: []string{images.DockerHub}})
	if _, err := c.Resolve(t.Context(), "docker.io/team/app", "1", "linux/amd64"); !errors.Is(err, registry.ErrPrivateAddress) {
		t.Errorf("Resolve through an undeclared mirror = %v, want ErrPrivateAddress", err)
	}
}

// TestPrivateRegistry_Redirects: the private allowance is the target's,
// checked on every name a redirect leads to. A public registry cannot
// redirect to a declared private name, even one the same client has
// already connected to; a private registry cannot redirect to an
// undeclared name at a private address; it may redirect to a public
// one.
func TestPrivateRegistry_Redirects(t *testing.T) {
	t.Parallel()

	t.Run("public to a declared private name", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, nil)
		pubHost, pub := redirector(t, localhost(f.host))
		p := policy{pub: map[uint16]bool{pub: true}, priv: map[uint16]bool{port(t, f.host): true}}
		c := p.client(&registry.Options{
			Allow: []string{pubHost, localhost(f.host)}, Private: []string{"localhost"},
		})
		// The client has a pooled connection to the private name first.
		if _, err := c.Resolve(t.Context(), localhost(f.host)+"/team/app", "1", "linux/amd64"); err != nil {
			t.Fatalf("Resolve on the private registry: %v", err)
		}
		before := f.requests.Load()
		_, err := c.Resolve(t.Context(), pubHost+"/team/app", "1", "linux/amd64")
		if !errors.Is(err, registry.ErrPrivateAddress) {
			t.Errorf("Resolve redirected from a public registry = %v, want ErrPrivateAddress", err)
		}
		_, err = c.Fetch(t.Context(), pubHost+"/team/app", f.amd64.String(), 0, t.TempDir())
		if !errors.Is(err, registry.ErrPrivateAddress) {
			t.Errorf("Fetch redirected from a public registry = %v, want ErrPrivateAddress", err)
		}
		if n := f.requests.Load() - before; n != 0 {
			t.Errorf("the private registry received %d redirected requests, want none", n)
		}
	})

	t.Run("private to an undeclared private name", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, nil)
		privHost, priv := redirector(t, undeclared(f.host))
		p := policy{priv: map[uint16]bool{priv: true, port(t, f.host): true}}
		c := p.client(&registry.Options{Allow: []string{localhost(privHost)}, Private: []string{"localhost"}})
		_, err := c.Resolve(t.Context(), localhost(privHost)+"/team/app", "1", "linux/amd64")
		if !errors.Is(err, registry.ErrPrivateAddress) {
			t.Errorf("Resolve redirected to an undeclared name = %v, want ErrPrivateAddress", err)
		}
		if n := f.requests.Load(); n != 0 {
			t.Errorf("the undeclared name received %d requests, want none", n)
		}
	})

	t.Run("private to a public name", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t, nil)
		privHost, priv := redirector(t, undeclared(f.host))
		p := policy{pub: map[uint16]bool{port(t, f.host): true}, priv: map[uint16]bool{priv: true}}
		c := p.client(&registry.Options{Allow: []string{localhost(privHost)}, Private: []string{"localhost"}})
		got, err := c.Resolve(t.Context(), localhost(privHost)+"/team/app", "1", "linux/amd64")
		if err != nil || got.Digest != f.amd64.String() {
			t.Errorf("Resolve redirected to a public name = %+v, %v; want %s", got, err, f.amd64)
		}
	})
}
