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
// cluster gets nothing. The one exception is a registry declared private
// (amended 2026-12-08): a fetch whose target is one may dial the
// declared private names, and only those, at a private address; the
// check is on the name in each request, redirects included, and a fetch
// from any other registry uses a transport that allows no private
// address at all. It sits under internal/scan so boopd never links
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
	"github.com/donaldgifford/boop/internal/observability"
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
	// Private is the registry hosts declared private (DESIGN-0012 §
	// Which hosts boopd will fetch from, amended 2026-12-08). A fetch
	// whose target, the host or its mirror, is one of them may dial
	// these names, and only these, at a private address. Any other
	// fetch dials public addresses only, wherever it is redirected.
	Private []string
	// Insecure speaks plain HTTP and allows any address: the in-process
	// test registry only.
	Insecure bool
	// Transport is the base transport for every fetch; when nil, one
	// that refuses non-public addresses, and for a fetch from a private
	// registry one that also lets the Private names dial private ones.
	Transport http.RoundTripper
	// Now is the clock; time.Now when nil.
	Now func() time.Time
}

// Client resolves and pulls images.
type Client struct {
	o Options
	// private is Options.Private by host name, without the port.
	private map[string]bool
	// public serves every fetch whose target is not private; privateRT
	// the rest. Two transports, so a connection a private fetch opened
	// is never reused by a public one's redirect.
	public, privateRT http.RoundTripper
}

// New returns a Client.
func New(o *Options) *Client { return newClient(o, nil) }

// newClient is New with a dial policy: nil for the default, or the
// insecure transport with o.Insecure.
func newClient(o *Options, p *dialPolicy) *Client {
	c := &Client{o: *o, private: hostNames(o.Private)}
	if c.o.Now == nil {
		c.o.Now = time.Now
	}
	switch {
	case c.o.Transport != nil:
		c.public, c.privateRT = c.o.Transport, c.o.Transport
	case p == nil && c.o.Insecure:
		c.public, c.privateRT = http.DefaultTransport, http.DefaultTransport
	default:
		if p == nil {
			p = &defaultPolicy
		}
		c.public, c.privateRT = p.transport(nil), p.transport(c.private)
	}
	// Both are traced (DESIGN-0014); the pull credentials are headers,
	// which the spans never record.
	c.public, c.privateRT = observability.HTTPTransport(c.public), observability.HTTPTransport(c.privateRT)
	return c
}

// hostNames is a set of the hosts' names, without their ports.
func hostNames(hosts []string) map[string]bool {
	m := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		m[images.HostName(h)] = true
	}
	return m
}

// transport is the base transport for a fetch from repository: the
// private one when its target, the mirror or the host, is a private
// registry.
func (c *Client) transport(repository string) http.RoundTripper {
	if c.private[images.HostName(images.Host(c.Target(repository)))] {
		return c.privateRT
	}
	return c.public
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
	rt := &retryAfter{base: c.transport(repository)}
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
func PublicTransport() *http.Transport { return defaultPolicy.transport(nil) }

// PrivateTransport is PublicTransport, except that a host name in
// private (compared without its port) may also be dialled at a private
// or shared address: the registries declared private. Loopback,
// link-local (the cloud metadata address among them), unspecified and
// multicast addresses are refused for every name. The name checked is
// the one in the request's URL, so a redirect to another name is
// checked as that name.
func PrivateTransport(private []string) *http.Transport {
	return defaultPolicy.transport(hostNames(private))
}

// dialPolicy says which addresses a dial may reach: public ones for any
// name, private ones for a name declared private. Tests swap the
// classifiers to tell two loopback listeners apart.
type dialPolicy struct {
	public, private func(netip.AddrPort) bool
}

// defaultPolicy is Public and Private on the address alone.
var defaultPolicy = dialPolicy{
	public:  func(ap netip.AddrPort) bool { return Public(ap.Addr()) },
	private: func(ap netip.AddrPort) bool { return Private(ap.Addr()) },
}

// transport is an HTTP transport whose dials are checked after
// resolution, on the address dialled: a name in private may reach a
// public or a private address, any other name a public one only. It
// uses no proxy, so the address dialled is the registry's.
func (p *dialPolicy) transport(private map[string]bool) *http.Transport {
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, _, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		allowPrivate := private[images.HostName(host)]
		d := &net.Dialer{
			Timeout: 30 * time.Second, KeepAlive: 30 * time.Second,
			Control: func(_, address string, _ syscall.RawConn) error { return p.check(address, allowPrivate) },
		}
		return d.DialContext(ctx, network, addr)
	}
	return &http.Transport{
		DialContext: dial, ForceAttemptHTTP2: true, MaxIdleConns: 100, IdleConnTimeout: 90 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second, ExpectContinueTimeout: time.Second,
	}
}

// check is a dialer's Control: it refuses an address that is not
// public, unless allowPrivate and the address is private.
func (p *dialPolicy) check(address string, allowPrivate bool) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if p.public(ap) || (allowPrivate && p.private(ap)) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrPrivateAddress, ap.Addr())
}

// shared is the carrier-grade NAT range, not public either.
var shared = netip.MustParsePrefix("100.64.0.0/10")

// Public reports whether ip is a public unicast address.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !shared.Contains(ip)
}

// Private reports whether ip is a private (RFC 1918, fc00::/7) or shared
// (100.64.0.0/10) unicast address: where a registry declared private
// may be. Loopback, link-local, unspecified and multicast are neither
// public nor private.
func Private(ip netip.Addr) bool {
	ip = ip.Unmap()
	return ip.IsValid() && (ip.IsPrivate() || shared.Contains(ip))
}
