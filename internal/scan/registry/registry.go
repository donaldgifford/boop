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

// Package registry is boopd-scan's container registry client
// (DESIGN-0012 § From an update to two digests, § The image Job): it
// resolves a reference to the platform manifest's digest for
// ResolveImages, and pulls an image by digest into an OCI layout for the
// image Job's fetch step. A host outside the allowlist is refused before
// any connection; a host with a mirror is fetched from the mirror; the
// host's pull credential, when it has one, is presented to whichever of
// the two is reached. Connections to private, loopback and link-local
// addresses are refused, so an allowlisted name that resolves inside the
// cluster gets nothing. It sits under internal/scan so boopd never links
// go-containerregistry.
package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/images"
)

// DefaultRetryAfter is how long a registry is backed off after a 429
// that states no time.
const DefaultRetryAfter = time.Hour

// ErrPrivateAddress is a connection refused because the address is
// private, loopback, link-local or otherwise not public.
var ErrPrivateAddress = errors.New("registry address is not public")

// Endpoint is how one registry host is reached: a mirror fetched from in
// its place, and the pull credential, "username:password" or a Docker
// config JSON whose auths name the host.
type Endpoint struct {
	Mirror     string
	Credential []byte
}

// Options configure a Client.
type Options struct {
	// Allow is the hosts that may be fetched from. A host with an
	// Endpoint is allowed too.
	Allow []string
	// Endpoints are the hosts with a mirror, a credential or both.
	Endpoints map[string]Endpoint
	// Insecure speaks plain HTTP and allows any address: the in-process
	// test registry only.
	Insecure bool
	// Transport is the base transport; one that refuses non-public
	// addresses when nil.
	Transport http.RoundTripper
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Client resolves and pulls images.
type Client struct {
	o Options
}

// New returns a Client.
func New(o *Options) *Client {
	c := &Client{o: *o}
	if c.o.Now == nil {
		c.o.Now = time.Now
	}
	if c.o.Transport == nil {
		if c.o.Insecure {
			c.o.Transport = http.DefaultTransport
		} else {
			c.o.Transport = PublicTransport()
		}
	}
	return c
}

// Allowed reports whether host may be fetched from.
func (c *Client) Allowed(host string) bool {
	h := strings.ToLower(host)
	if _, ok := c.o.Endpoints[h]; ok {
		return true
	}
	for _, a := range c.o.Allow {
		if a == h {
			return true
		}
	}
	return false
}

// Target is where a repository is fetched from: its mirror's path for a
// host with one, else the repository itself.
func (c *Client) Target(repository string) string {
	if ep, ok := c.o.Endpoints[images.Host(repository)]; ok && ep.Mirror != "" {
		return strings.TrimSuffix(ep.Mirror, "/") + "/" + images.Path(repository)
	}
	return repository
}

// Result is a reference resolved: the digest it names (an index, or a
// single manifest), the platform manifest's digest and its compressed
// size, or the reason there is none.
type Result struct {
	IndexDigest string
	Digest      string
	SizeBytes   int64
	Reason      effects.Reason
	// RetryAt is when a rate-limited registry may be asked again.
	RetryAt *time.Time
}

// Resolve resolves repository:reference, or repository@reference for a
// digest, to the manifest for platform: a HEAD on a tag, then the
// manifest by digest, narrowed through an index to the platform. A
// manifest whose config is not an image's is not-an-image. The answers
// a registry gives (denied, unauthorized, not found, rate-limited) come
// back as the Result's reason; an error is a failure to ask, such as a
// network error, and the reference stays unresolved.
func (c *Client) Resolve(ctx context.Context, repository, reference, platform string) (*Result, error) {
	host := images.Host(repository)
	if !c.Allowed(host) {
		return &Result{Reason: effects.ReasonRegistryDenied}, nil
	}
	repo, err := c.repo(repository)
	if err != nil {
		return &Result{Reason: effects.ReasonNotFound}, nil //nolint:nilerr // a name the registry cannot have is not found
	}
	plat, err := v1.ParsePlatform(platform)
	if err != nil {
		return nil, fmt.Errorf("platform %q: %w", platform, err)
	}
	rt := &retryAfter{base: c.o.Transport}
	opts, err := c.options(ctx, host, rt)
	if err != nil {
		return nil, err
	}
	res, err := c.resolve(repo, reference, plat, opts)
	if err != nil {
		return c.answer(err, rt)
	}
	return res, nil
}

func (c *Client) resolve(repo name.Repository, reference string, plat *v1.Platform, opts []remote.Option) (*Result, error) {
	res := &Result{IndexDigest: reference}
	if !strings.HasPrefix(reference, "sha256:") {
		tag, err := name.NewTag(repo.Name()+":"+reference, c.nameOpts()...)
		if err != nil {
			return &Result{Reason: effects.ReasonNotFound}, nil //nolint:nilerr // a tag the registry cannot have is not found
		}
		head, err := remote.Head(tag, opts...)
		if err != nil {
			return nil, err
		}
		res.IndexDigest = head.Digest.String()
	}
	desc, err := remote.Get(repo.Digest(res.IndexDigest), opts...)
	if err != nil {
		return nil, err
	}
	if desc.MediaType.IsIndex() {
		var ok bool
		if desc, ok, err = platformManifest(repo, desc, plat, opts); err != nil {
			return nil, err
		} else if !ok {
			return &Result{IndexDigest: res.IndexDigest, Reason: effects.ReasonNoPlatform}, nil
		}
	}
	m, err := v1.ParseManifest(strings.NewReader(string(desc.Manifest)))
	if err != nil {
		return nil, fmt.Errorf("manifest %s: %w", desc.Digest, err)
	}
	if !images.IsImageConfig(string(m.Config.MediaType)) {
		return &Result{IndexDigest: res.IndexDigest, Reason: effects.ReasonNotAnImage}, nil
	}
	res.Digest = desc.Digest.String()
	res.SizeBytes = layerSize(m)
	return res, nil
}

// platformManifest is an index's manifest for plat; false when it has
// none.
func platformManifest(repo name.Repository, desc *remote.Descriptor, plat *v1.Platform, opts []remote.Option,
) (*remote.Descriptor, bool, error) {
	idx, err := desc.ImageIndex()
	if err != nil {
		return nil, false, err
	}
	im, err := idx.IndexManifest()
	if err != nil {
		return nil, false, err
	}
	d, ok := pick(im, plat)
	if !ok {
		return nil, false, nil
	}
	got, err := remote.Get(repo.Digest(d.String()), opts...)
	return got, err == nil, err
}

// pick is the index's manifest for plat: os and architecture, and the
// variant when plat names one.
func pick(im *v1.IndexManifest, plat *v1.Platform) (v1.Hash, bool) {
	for i := range im.Manifests {
		p := im.Manifests[i].Platform
		if p == nil || p.OS != plat.OS || p.Architecture != plat.Architecture {
			continue
		}
		if plat.Variant != "" && p.Variant != plat.Variant {
			continue
		}
		return im.Manifests[i].Digest, true
	}
	return v1.Hash{}, false
}

// layerSize is a manifest's compressed size: its layers' sum.
func layerSize(m *v1.Manifest) int64 {
	var n int64
	for i := range m.Layers {
		n += m.Layers[i].Size
	}
	return n
}

// answer maps a registry's refusal to its reason: 401 and 403
// unauthorized, 404 not found, 429 rate-limited until the time it
// states. Anything else is an error.
func (c *Client) answer(err error, rt *retryAfter) (*Result, error) {
	reason, ok := Reason(err)
	if !ok {
		return nil, err
	}
	res := &Result{Reason: reason}
	if reason == effects.ReasonRateLimited {
		at := c.o.Now().UTC().Add(rt.after())
		res.RetryAt = &at
	}
	return res, nil
}

// Reason is the reason a registry's error names, if it names one.
func Reason(err error) (effects.Reason, bool) {
	var te *transport.Error
	if !errors.As(err, &te) {
		return "", false
	}
	switch te.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return effects.ReasonUnauthorized, true
	case http.StatusNotFound:
		return effects.ReasonNotFound, true
	case http.StatusTooManyRequests:
		return effects.ReasonRateLimited, true
	default:
		return "", false
	}
}

func (c *Client) nameOpts() []name.Option {
	if c.o.Insecure {
		return []name.Option{name.Insecure, name.StrictValidation}
	}
	return []name.Option{name.StrictValidation}
}

// repo is the repository to fetch from, its mirror's for a host with
// one.
func (c *Client) repo(repository string) (name.Repository, error) {
	return name.NewRepository(c.Target(repository), c.nameOpts()...)
}

// options are the remote options for host: its credential, the
// transport, and retries for network flakes and server errors but not
// for a 429, which is an answer.
func (c *Client) options(ctx context.Context, host string, rt http.RoundTripper) ([]remote.Option, error) {
	auth, err := Auth(c.o.Endpoints[host].Credential, host)
	if err != nil {
		return nil, err
	}
	return []remote.Option{
		remote.WithContext(ctx), remote.WithAuth(auth), remote.WithTransport(rt),
		remote.WithRetryStatusCodes(http.StatusRequestTimeout, http.StatusInternalServerError, http.StatusBadGateway,
			http.StatusServiceUnavailable, http.StatusGatewayTimeout),
		remote.WithUserAgent("boopd-scan"),
	}, nil
}

// Auth is the authenticator for a credential: anonymous for none, basic
// for "username:password", and the host's entry of a Docker config
// JSON. A config with one entry is that entry, whatever it names.
func Auth(credential []byte, host string) (authn.Authenticator, error) {
	cred := strings.TrimSpace(string(credential))
	if cred == "" {
		return authn.Anonymous, nil
	}
	if !strings.HasPrefix(cred, "{") {
		user, pass, ok := strings.Cut(cred, ":")
		if !ok || user == "" {
			return nil, fmt.Errorf("credential for %s is neither username:password nor a Docker config", host)
		}
		return &authn.Basic{Username: user, Password: pass}, nil
	}
	var cfg struct {
		Auths map[string]authn.AuthConfig `json:"auths"`
	}
	if err := json.Unmarshal([]byte(cred), &cfg); err != nil {
		return nil, fmt.Errorf("credential for %s: Docker config: %w", host, err)
	}
	ac, ok := dockerEntry(cfg.Auths, host)
	if !ok {
		return nil, fmt.Errorf("credential for %s: the Docker config has no entry for it", host)
	}
	if ac.Auth != "" && ac.Username == "" {
		raw, err := base64.StdEncoding.DecodeString(ac.Auth)
		if err != nil {
			return nil, fmt.Errorf("credential for %s: auth: %w", host, err)
		}
		ac.Username, ac.Password, _ = strings.Cut(string(raw), ":")
		ac.Auth = ""
	}
	return authn.FromConfig(ac), nil
}

// dockerEntry is the auths entry for host, by the names Docker writes it
// under.
func dockerEntry(auths map[string]authn.AuthConfig, host string) (authn.AuthConfig, bool) {
	names := []string{host, "https://" + host, "http://" + host, "https://" + host + "/v1/", "https://" + host + "/v2/"}
	if host == images.DockerHub {
		names = append(names, "https://index.docker.io/v1/", "index.docker.io", "registry-1.docker.io")
	}
	for _, n := range names {
		if ac, ok := auths[n]; ok {
			return ac, true
		}
	}
	if len(auths) == 1 {
		for _, ac := range auths {
			return ac, true
		}
	}
	return authn.AuthConfig{}, false
}

// retryAfter remembers the Retry-After of the last 429 it saw.
type retryAfter struct {
	base http.RoundTripper
	mu   sync.Mutex
	at   time.Duration
}

func (r *retryAfter) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := r.base.RoundTrip(req)
	if err == nil && resp.StatusCode == http.StatusTooManyRequests {
		if d, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			r.mu.Lock()
			r.at = d
			r.mu.Unlock()
		}
	}
	return resp, err
}

func (r *retryAfter) after() time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.at <= 0 {
		return DefaultRetryAfter
	}
	return r.at
}

// parseRetryAfter reads Retry-After as seconds or an HTTP date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second, true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(t.Sub(now), 0), true
	}
	return 0, false
}

// PublicTransport is an HTTP transport that refuses to connect to an
// address that is not public: private, loopback, link-local, shared
// (100.64.0.0/10), unspecified or multicast. The check runs on the
// address dialled, after resolution, so a public name that resolves
// inside the cluster is refused too.
func PublicTransport() *http.Transport {
	d := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: refusePrivate}
	return &http.Transport{
		DialContext: d.DialContext, ForceAttemptHTTP2: true, MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: time.Second,
	}
}

// shared is the carrier-grade NAT range, not public either.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// refusePrivate is a dialer's Control: it refuses a non-public address.
func refusePrivate(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !Public(ip) {
		return fmt.Errorf("%w: %s", ErrPrivateAddress, ip)
	}
	return nil
}

// Public reports whether ip is a public unicast address.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !shared.Contains(ip)
}
