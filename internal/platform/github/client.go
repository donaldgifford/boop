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

// Package github implements boopd's GitHub access on google/go-github/v62
// and bradleyfalzon/ghinstallation/v2.
//
// Two clients, by credential:
//
//   - AppClient authenticates as the App (JWT). It lists installations
//     (ListInstallations) and implements platform.Minter: Mint creates an
//     installation token scoped with repository_ids, Revoke deletes it.
//   - Client authenticates as one installation (NewWithApp) or with a
//     token (NewWithToken). It discovers repositories page by page
//     (DiscoverPages, GET /installation/repositories), probes for the
//     config files over GraphQL (ProbeConfig, about 100 path lookups per
//     query) or REST (ProbeConfigREST), reads /rate_limit (ReadRateLimit),
//     re-checks one repository (CheckRepo), and lists the App's open pull
//     requests (SearchOpenBotPRs) and reads one (GetPullRequest) for the
//     store's reconcile.
//
// Every call except ReadRateLimit passes a client-side limiter; once the
// installation's core limit is known, WithDiscoveredLimit sets it to
// limit/3600 per second (DESIGN-0001 § InstallationWorkflow). Errors are
// classified into the platform sentinels. No test touches the network.
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	ghinstallation "github.com/bradleyfalzon/ghinstallation/v2"
	gogithub "github.com/google/go-github/v62/github"
	"golang.org/x/time/rate"

	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/platform"
)

// Default rate-limit budget: 4500 req/hr sustained, 100 burst, per GitHub
// App installation. Conservative against the 5000/hr primary cap. It
// stands only until the installation's limit has been read once
// (WithDiscoveredLimit).
const (
	defaultRateLimit rate.Limit = 4500.0 / 3600.0 // ~1.25 req/sec
	defaultRateBurst            = 100

	// discoveredRateBurst is the burst once the limit is known
	// (DESIGN-0001 § InstallationWorkflow, Client-side limiter).
	discoveredRateBurst = 10
)

// defaultTransport is the base transport for clients built without
// WithHTTPClient or WithAppHTTPClient: one pool shared by every client,
// like http.DefaultTransport, but owned by this package. httptest's
// Server.Close calls http.DefaultTransport.CloseIdleConnections, which
// breaks a parallel test's connection as it is reused, and a POST (the
// GraphQL probe) is not retried. It is traced (DESIGN-0014), so App,
// installation and token clients all are; tokens travel in the
// Authorization header, which the spans never record.
var defaultTransport = observability.HTTPTransport(newDefaultTransport())

func newDefaultTransport() http.RoundTripper {
	if t, ok := http.DefaultTransport.(*http.Transport); ok {
		return t.Clone()
	}
	return http.DefaultTransport
}

// DiscoveredRate turns an installation's hourly core limit from
// /rate_limit into a limiter rate and burst: limit / 3600 per second,
// burst 10. ok is false for a non-positive limit, when the default
// should stand.
func DiscoveredRate(limit int) (r rate.Limit, burst int, ok bool) {
	if limit <= 0 {
		return 0, 0, false
	}
	return rate.Limit(float64(limit) / 3600), discoveredRateBurst, true
}

// WithDiscoveredLimit sets the limiter from the installation's
// discovered core limit (DiscoveredRate). A non-positive limit means no
// reading exists yet and keeps the default.
func WithDiscoveredLimit(limit int) ClientOption {
	return func(c *Client) {
		if r, burst, ok := DiscoveredRate(limit); ok {
			c.limiter = rate.NewLimiter(r, burst)
		}
	}
}

// AppAuth is the inputs needed to mint an installation token. The PEM bytes
// come from the mirrored Secret in the Run's namespace.
type AppAuth struct {
	AppID          int64
	InstallationID int64
	PEM            []byte
	BaseURL        string // optional GHES URL; empty means api.github.com
}

// TokenAuth is for personal-access-token / fine-grained-token flows.
type TokenAuth struct {
	Token   string
	BaseURL string // optional GHES URL
}

// ClientOption tunes the constructed Client.
type ClientOption func(*Client)

// WithRateLimit overrides the default 4500/hr rate limit. Used in tests to
// remove the rate limiter (rate.Inf, large burst) so VCR fixtures replay fast.
func WithRateLimit(r rate.Limit, burst int) ClientOption {
	return func(c *Client) {
		c.limiter = rate.NewLimiter(r, burst)
	}
}

// WithHTTPClient injects a custom *http.Client. Used in tests to wire up the
// VCR transport.
func WithHTTPClient(httpClient *http.Client) ClientOption {
	return func(c *Client) {
		c.httpClient = httpClient
	}
}

// WithConfigPaths sets the Renovate config paths the client probes, in
// precedence order; empty keeps platform.DefaultConfigPaths.
func WithConfigPaths(paths []string) ClientOption {
	return func(c *Client) {
		c.configPaths = slices.Clone(paths)
	}
}

// WithBaseURL overrides the GHES base URL after construction.
func WithBaseURL(base string) ClientOption {
	return func(c *Client) {
		c.baseURL = base
	}
}

// Client implements platform.Client against GitHub.
type Client struct {
	gh          *gogithub.Client
	httpClient  *http.Client
	baseURL     string
	limiter     *rate.Limiter
	configPaths []string

	// appTransport is set when the Client was constructed via NewWithApp.
	// MintAccessToken pulls a fresh installation token from it.
	appTransport *ghinstallation.Transport

	// staticToken is set when the Client was constructed via NewWithToken
	// (PAT auth). MintAccessToken returns it unchanged.
	staticToken string
}

// SetDiscoveredLimit re-tunes a live client's limiter from the
// installation's discovered core limit (DiscoveredRate); a non-positive
// limit changes nothing. Safe for concurrent use.
func (c *Client) SetDiscoveredLimit(limit int) {
	if r, burst, ok := DiscoveredRate(limit); ok {
		c.limiter.SetLimit(r)
		c.limiter.SetBurst(burst)
	}
}

// NewWithApp constructs a Client backed by GitHub App installation auth.
func NewWithApp(auth AppAuth, opts ...ClientOption) (*Client, error) {
	if auth.AppID == 0 || auth.InstallationID == 0 {
		return nil, fmt.Errorf("github: AppID and InstallationID required")
	}
	if len(auth.PEM) == 0 {
		return nil, fmt.Errorf("github: PEM required")
	}

	c := &Client{
		baseURL: auth.BaseURL,
		limiter: rate.NewLimiter(defaultRateLimit, defaultRateBurst),
	}
	for _, opt := range opts {
		opt(c)
	}

	transport := defaultTransport
	if c.httpClient != nil && c.httpClient.Transport != nil {
		transport = c.httpClient.Transport
	}
	itr, err := ghinstallation.New(transport, auth.AppID, auth.InstallationID, auth.PEM)
	if err != nil {
		return nil, fmt.Errorf("github: install transport: %w", err)
	}
	if c.baseURL != "" && !isPublicGitHub(c.baseURL) {
		itr.BaseURL = c.baseURL
	}

	gh, err := buildGoGitHubClient(&http.Client{Transport: itr}, c.baseURL)
	if err != nil {
		return nil, err
	}
	c.gh = gh
	c.appTransport = itr
	return c, nil
}

// NewWithToken constructs a Client backed by token auth.
func NewWithToken(auth TokenAuth, opts ...ClientOption) (*Client, error) {
	if auth.Token == "" {
		return nil, fmt.Errorf("github: token required")
	}

	c := &Client{
		baseURL: auth.BaseURL,
		limiter: rate.NewLimiter(defaultRateLimit, defaultRateBurst),
	}
	for _, opt := range opts {
		opt(c)
	}

	httpClient := c.httpClient
	if httpClient == nil {
		httpClient = &http.Client{Transport: &tokenTransport{token: auth.Token, base: defaultTransport}}
	} else {
		httpClient.Transport = &tokenTransport{token: auth.Token, base: httpClient.Transport}
	}

	gh, err := buildGoGitHubClient(httpClient, c.baseURL)
	if err != nil {
		return nil, err
	}
	c.gh = gh
	c.staticToken = auth.Token
	return c, nil
}

// MintAccessToken returns a token usable as RENOVATE_TOKEN. App-auth Clients
// mint a fresh installation token via ghinstallation (TTL ~1h on github.com).
// Token-auth Clients return the configured PAT unchanged with a zero
// expiresAt — PATs don't expire on a fixed schedule. See INV-0003.
func (c *Client) MintAccessToken(ctx context.Context) (string, time.Time, error) {
	if c.appTransport != nil {
		tok, err := c.appTransport.Token(ctx)
		if err != nil {
			return "", time.Time{}, fmt.Errorf("github: mint installation token: %w", err)
		}
		expiresAt, _, err := c.appTransport.Expiry()
		if err != nil {
			return "", time.Time{}, fmt.Errorf("github: install-token expiry: %w", err)
		}
		return tok, expiresAt, nil
	}
	if c.staticToken == "" {
		return "", time.Time{}, fmt.Errorf("github: client has no auth credential")
	}
	return c.staticToken, time.Time{}, nil
}

func buildGoGitHubClient(httpClient *http.Client, baseURL string) (*gogithub.Client, error) {
	gh := gogithub.NewClient(httpClient)
	if baseURL == "" || isPublicGitHub(baseURL) {
		return gh, nil
	}
	out, err := gh.WithEnterpriseURLs(baseURL, baseURL)
	if err != nil {
		return nil, fmt.Errorf("github: GHES base URL: %w", err)
	}
	return out, nil
}

// isPublicGitHub reports whether baseURL points at api.github.com — in which
// case go-github's WithEnterpriseURLs would prepend /api/v3/ to every path.
// /api/v3/installation/repositories doesn't return what /installation/repositories
// does on api.github.com, which silently fed empty results to App-auth Discover.
func isPublicGitHub(baseURL string) bool {
	switch strings.TrimRight(baseURL, "/") {
	case "https://api.github.com", "http://api.github.com":
		return true
	}
	return false
}

// tokenTransport injects "Authorization: Bearer <token>" on every request.
type tokenTransport struct {
	token string
	base  http.RoundTripper
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req2 := req.Clone(req.Context())
	req2.Header.Set("Authorization", "Bearer "+t.token)
	return t.base.RoundTrip(req2)
}

// paths are the config paths the client probes, in precedence order.
func (c *Client) paths() []string {
	if len(c.configPaths) == 0 {
		return platform.DefaultConfigPaths
	}
	return c.configPaths
}

// wait blocks until the rate limiter admits one request or ctx is cancelled.
func (c *Client) wait(ctx context.Context) error {
	return c.limiter.Wait(ctx)
}

// classifyErr converts a go-github response/error pair into our error
// sentinels so the reconciler can distinguish transient from permanent
// without importing go-github types.
// mintGone reports whether err is the installation transport's token
// mint answered 404: GitHub no longer has the installation.
func mintGone(err error) bool {
	he, ok := errors.AsType[*ghinstallation.HTTPError](err)
	return ok && he.Response != nil && he.Response.StatusCode == http.StatusNotFound
}

func classifyErr(resp *gogithub.Response, err error) error {
	if err == nil {
		return nil
	}
	if mintGone(err) {
		return fmt.Errorf("%w: %w", platform.ErrInstallationGone, err)
	}
	var rateErr *gogithub.RateLimitError
	var abuseErr *gogithub.AbuseRateLimitError
	switch {
	case errors.As(err, &rateErr):
		// The time until the reset, never negative. Reset is a moment, not
		// a count of seconds (INV-0002 Observation 6).
		var retry time.Duration
		if !rateErr.Rate.Reset.IsZero() {
			retry = max(0, time.Until(rateErr.Rate.Reset.Time).Round(time.Second))
		}
		return &platform.RateLimitedError{RetryAfter: retry, Cause: err}
	case errors.As(err, &abuseErr):
		retry := 0
		if abuseErr.RetryAfter != nil {
			retry = int(abuseErr.RetryAfter.Seconds())
		}
		return &platform.RateLimitedError{RetryAfter: durationFrom(retry), Cause: err}
	}
	if resp != nil {
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return fmt.Errorf("%w: %w", platform.ErrUnauthorized, err)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %w", platform.ErrNotFound, err)
		case http.StatusTooManyRequests:
			// A 429 go-github did not type as a secondary limit still
			// carries GitHub's wait (#16).
			return &platform.RateLimitedError{RetryAfter: retryAfter(resp.Header), Cause: err}
		}
		if resp.StatusCode >= 500 {
			return fmt.Errorf("%w: %w", platform.ErrTransient, err)
		}
	}
	return fmt.Errorf("%w: %w", platform.ErrPermanent, err)
}
