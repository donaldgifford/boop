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

// Package fakegithub is an in-process GitHub for boopd's tests: the
// App endpoints (installations, mint, revoke), installation repository
// paging, the GraphQL config probe (with GitHub's 100-id cap and an
// optional lookup limit that times out as GitHub does), the REST contents probe, repository
// lookups, /rate_limit (per installation when set), further Apps, the
// tarball endpoint and a repository's Dependabot alerts. It serves the GHES path shape go-github uses
// for a non-github.com base URL (/api/v3/..., /api/graphql) and records
// mints and revokes for assertions.
package fakegithub

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Repo is one repository the installation can see.
type Repo struct {
	ID            int64
	NodeID        string
	Slug          string
	DefaultBranch string
	Fork          bool
	Archived      bool
	// Private makes the repository private; public otherwise.
	Private bool
	// Config is the config file's text; HasConfig says whether it exists.
	// ConfigPath is where it lives; empty means renovate.json.
	Config     string
	HasConfig  bool
	ConfigPath string
	// Files are the default branch's other files, for the tree listing
	// (the config file is listed too when HasConfig). TreeTruncated
	// marks the listing truncated, as GitHub does past its limits.
	Files         []string
	TreeTruncated bool
	// Installation limits the repository to one installation's listing;
	// zero lists it under every installation.
	Installation int64
	// HeadSHA is the default branch's commit; DefaultHeadSHA when empty.
	HeadSHA string
	// Contents are file contents for the tarball by path; a file without
	// an entry holds its own path.
	Contents map[string]string
}

// configPath is where the repository's config file lives.
func (r *Repo) configPath() string {
	if r.ConfigPath == "" {
		return "renovate.json"
	}
	return r.ConfigPath
}

// Installation is one installation of the App.
type Installation struct {
	ID        int64
	Account   string
	Suspended bool
}

// Mint is one recorded token mint.
type Mint struct {
	InstallationID int64
	RepoIDs        []int64
	// Permissions is the requested set; nil when the request named none.
	Permissions map[string]string
	Token       string
}

// GitHub App permission levels.
const (
	permRead  = "read"
	permWrite = "write"
)

// GrantedPermissions is the fake App's permission set by default:
// boop-bot's (IMPL-0006 OQ5 as amended 2026-11-09).
func GrantedPermissions() map[string]string {
	return map[string]string{
		"contents":             permWrite,
		"pull_requests":        permWrite,
		"issues":               permWrite,
		"checks":               permWrite,
		"statuses":             permWrite,
		"metadata":             permRead,
		"vulnerability_alerts": permRead,
	}
}

// Rate is one /rate_limit resource.
type Rate struct {
	Limit     int
	Remaining int
	Reset     time.Time
}

// TimeoutShape is how an over-limit GraphQL probe is answered: the
// shapes GitHub uses for a query it cut at its 10-second limit
// (INV-0002).
type TimeoutShape int

const (
	// TimeoutBadGateway answers 502 with an empty body, as observed.
	TimeoutBadGateway TimeoutShape = iota
	// TimeoutGatewayTimeout answers 504 with an empty body.
	TimeoutGatewayTimeout
	// TimeoutGraphQLError answers 200 with no data and GitHub's
	// timeout message.
	TimeoutGraphQLError
)

// SecondaryScope picks the requests a secondary rate limit answers.
type SecondaryScope int

const (
	// SecondaryProbe is the GraphQL config probe (POST /graphql).
	SecondaryProbe SecondaryScope = iota
	// SecondaryRepos is the installation's repository listing.
	SecondaryRepos
	// SecondaryLaterPages is the repository listing past its first page.
	SecondaryLaterPages
	// SecondaryInstallations is the App's installation listing.
	SecondaryInstallations
)

// SecondaryLimitDocURL is the documentation_url GitHub sends with a
// secondary rate limit; go-github recognises it by its suffix.
const SecondaryLimitDocURL = "https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"

// SecondaryLimitMessage is GitHub's message for a secondary rate limit.
const SecondaryLimitMessage = "You have exceeded a secondary rate limit. Please wait a few minutes before you try again."

type secondaryLimit struct {
	times      int
	retryAfter time.Duration
}

// MaxNodeIDs is GitHub's cap on nodes(ids:); more is ARGUMENT_LIMIT.
const MaxNodeIDs = 100

// GraphQLTimeoutMessage is the error GitHub returns for a query it cut
// short.
const GraphQLTimeoutMessage = "Something went wrong while executing your query. " +
	"This may be the result of a timeout, or it could be a GitHub bug."

// Server is the fake GitHub. Fields are guarded by its lock; use the
// setters and getters while it serves.
type Server struct {
	*httptest.Server
	// PEM is an App private key the fake accepts (it checks no
	// signature).
	PEM []byte

	mu            sync.Mutex
	installations []Installation
	repos         []Repo
	rates         map[string]Rate
	probeCost     int
	tokenTTL      time.Duration
	revokeStatus  int
	failPages     map[int]int // page -> remaining 502s
	mints         []Mint
	revokes       []string
	pageRequests  []int
	probeQueries  int
	probeSizes    []int
	probeTimeouts int
	lookupLimit   int
	timeoutShape  TimeoutShape
	rateReads     int
	secondary     map[SecondaryScope]secondaryLimit
	probeTimes    []time.Time
	appID         int64
	webhookSecret string
	deliveries    []Delivery
	deleted       map[int64]bool
	granted       map[string]string
	treeReads     int
	treeStatus    int
	pulls         []PR
	issues        []Issue
	searchQueries []string
	pullReads     int
	apps          map[int64]*App
	installRates  map[int64]map[string]Rate
	tarballStatus int
	tarballReads  []TarballRead
	// Dependabot alerts by repository slug, and the repositories with
	// them turned off.
	dependabot      map[string][]DependabotAlert
	dependabotOff   map[string]bool
	dependabotReads int
}

// NewFake returns a fake GitHub with one installation (id 1) and
// healthy rate limits that is not serving yet: mount Handler on any
// server. test/stub-github serves it over TLS in a cluster. BaseURL and
// the embedded httptest.Server are only set by New.
func NewFake() (*Server, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("fakegithub: generate key: %w", err)
	}
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	return &Server{
		PEM:           pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		installations: []Installation{{ID: 1, Account: "acme"}},
		rates: map[string]Rate{
			"core":    {Limit: 5000, Remaining: 4900, Reset: reset},
			"graphql": {Limit: 5000, Remaining: 4900, Reset: reset},
		},
		probeCost:    1,
		tokenTTL:     time.Hour,
		revokeStatus: http.StatusNoContent,
		failPages:    make(map[int]int),
		secondary:    make(map[SecondaryScope]secondaryLimit),
		appID:        1,
		deleted:      make(map[int64]bool),
		granted:      GrantedPermissions(),
	}, nil
}

// New starts a fake GitHub (see NewFake) on a local httptest server; it
// closes with the test.
func New(tb testing.TB) *Server {
	tb.Helper()
	s, err := NewFake()
	if err != nil {
		tb.Fatal(err)
	}
	s.Server = httptest.NewServer(s.Handler())
	tb.Cleanup(s.Close)
	return s
}

// Handler serves the fake's API.
func (s *Server) Handler() http.Handler { return http.HandlerFunc(s.serve) }

// BaseURL is the API base URL to configure as the app's endpoint.
func (s *Server) BaseURL() string { return s.URL + "/" }

// origin is the scheme and host the fake's absolute URLs start with:
// the httptest server's under New, else the request's own, as
// test/stub-github serves it.
func (s *Server) origin(r *http.Request) string {
	if s.Server != nil {
		return s.URL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// SetInstallations replaces the App's installations.
func (s *Server) SetInstallations(in ...Installation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.installations = in
}

// SetRepos replaces the repositories every installation sees.
func (s *Server) SetRepos(repos ...Repo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.repos = repos
}

// SetRate replaces one /rate_limit resource.
func (s *Server) SetRate(resource string, r Rate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rates[resource] = r
}

// SetTokenTTL sets the expiry of minted tokens.
func (s *Server) SetTokenTTL(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenTTL = d
}

// TreeReads returns how many tree listings were served or refused.
func (s *Server) TreeReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.treeReads
}

// SetTreeStatus makes every tree listing answer code with no body; 0
// restores the listing.
func (s *Server) SetTreeStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.treeStatus = code
}

// SetGrantedPermissions replaces the App's permission set. A mint
// asking for more answers 422, as GitHub does.
func (s *Server) SetGrantedPermissions(perms map[string]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.granted = maps.Clone(perms)
}

// SetRevokeStatus sets the status DELETE /installation/token answers.
func (s *Server) SetRevokeStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revokeStatus = code
}

// FailPage makes repository page n answer 502 the next times requests.
func (s *Server) FailPage(n, times int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failPages[n] = times
}

// SetGraphQLLookupLimit makes a probe whose ids × expressions exceeds n
// time out, as GitHub does past 10 s (answered per SetGraphQLTimeoutShape).
// Zero, the default, means no limit.
func (s *Server) SetGraphQLLookupLimit(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookupLimit = n
}

// SetGraphQLTimeoutShape sets how an over-limit probe is answered; the
// default is TimeoutBadGateway.
func (s *Server) SetGraphQLTimeoutShape(shape TimeoutShape) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timeoutShape = shape
}

// SetSecondaryLimit makes the next times requests in scope answer 403
// with GitHub's secondary-limit body and, when retryAfter is positive,
// Retry-After in whole seconds.
func (s *Server) SetSecondaryLimit(scope SecondaryScope, times int, retryAfter time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.secondary[scope] = secondaryLimit{times: times, retryAfter: retryAfter}
}

// secondaryLocked answers a request in scope with the secondary limit
// if one is pending; true when it did. The caller holds s.mu.
func (s *Server) secondaryLocked(w http.ResponseWriter, scope SecondaryScope) bool {
	l := s.secondary[scope]
	if l.times <= 0 {
		return false
	}
	l.times--
	s.secondary[scope] = l
	if l.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(l.retryAfter.Seconds())))
	}
	body := message(SecondaryLimitMessage)
	body["documentation_url"] = SecondaryLimitDocURL
	writeJSON(w, http.StatusForbidden, body)
	return true
}

// Mints returns the recorded mints.
func (s *Server) Mints() []Mint {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Mint(nil), s.mints...)
}

// Revokes returns the revoked tokens.
func (s *Server) Revokes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.revokes...)
}

// PageRequests returns the repository page numbers requested, in order.
func (s *Server) PageRequests() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.pageRequests...)
}

// ProbeQueries returns how many GraphQL probe queries arrived.
func (s *Server) ProbeQueries() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.probeQueries
}

// ProbeSizes returns the ids each GraphQL probe query carried, in order.
func (s *Server) ProbeSizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]int(nil), s.probeSizes...)
}

// ProbeTimeouts returns how many probes the lookup limit rejected.
func (s *Server) ProbeTimeouts() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.probeTimeouts
}

// ProbeTimes returns when each GraphQL probe request arrived, in order,
// including those a secondary limit answered.
func (s *Server) ProbeTimes() []time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]time.Time(nil), s.probeTimes...)
}

// RateReads returns how many /rate_limit reads arrived.
func (s *Server) RateReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rateReads
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Date", time.Now().UTC().Format(http.TimeFormat))
	if r.Method == http.MethodPost && r.URL.Path == "/api/graphql" {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, message(err.Error()))
			return
		}
		if isSearch(body) {
			s.search(w, body)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if !s.probeArrived(w) {
			s.probe(w, r)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, codeloadPrefix) {
		s.codeload(w, r)
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v3")
	if strings.HasPrefix(path, "/app/") {
		s.serveApp(w, r, path)
		return
	}
	if s.revokedToken(r) {
		// GitHub revokes a deleted installation's tokens.
		writeJSON(w, http.StatusUnauthorized, message("Bad credentials"))
		return
	}
	s.serveInstallation(w, r, path)
}

// serveInstallation serves the installation-token REST endpoints.
func (s *Server) serveInstallation(w http.ResponseWriter, r *http.Request, path string) {
	switch {
	case r.Method == http.MethodDelete && path == "/installation/token":
		s.revoke(w, r)
	case r.Method == http.MethodGet && path == "/installation/repositories":
		s.listRepos(w, r)
	case r.Method == http.MethodGet && path == "/rate_limit":
		s.rateLimit(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repositories/"):
		s.serveRepositoryByID(w, r, strings.TrimPrefix(path, "/repositories/"))
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/repos/"):
		s.repoPath(w, r, strings.TrimPrefix(path, "/repos/"))
	default:
		notFound(w)
	}
}

// serveRepositoryByID serves GET /repositories/{id}[/...]: the
// repository, its tree, or one pull request.
func (s *Server) serveRepositoryByID(w http.ResponseWriter, r *http.Request, rest string) {
	switch {
	case strings.Contains(rest, "/pulls/"):
		s.pull(w, rest)
	case strings.Contains(rest, "/git/trees/"):
		s.tree(w, r, rest)
	default:
		s.repoByID(w, rest)
	}
}

// serveApp serves the JWT-authenticated /app endpoints.
func (s *Server) serveApp(w http.ResponseWriter, r *http.Request, path string) {
	id, underInstallations := strings.CutPrefix(path, "/app/installations/")
	id, isTokens := strings.CutSuffix(id, "/access_tokens")
	isMint := underInstallations && isTokens
	switch {
	case r.Method == http.MethodGet && path == "/app/installations":
		s.listInstallations(w, r)
	case r.Method == http.MethodPost && isMint:
		s.mint(w, r, id)
	case r.Method == http.MethodGet && path == "/app/hook/deliveries":
		s.listDeliveries(w, r)
	default:
		notFound(w)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// message is GitHub's error body.
// keyPath is the path key of tree and contents entries.
const keyPath = "path"

// messageKey is the key of GitHub's error message.
const messageKey = "message"

func message(m string) map[string]string { return map[string]string{messageKey: m} }

// queryInt is a positive integer query parameter, or def.
func queryInt(r *http.Request, name string, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n < 1 {
		return def
	}
	return n
}

// revokedToken reports whether r carries a token minted for an
// installation that has since been deleted.
func (s *Server) revokedToken(r *http.Request) bool {
	tok := strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "token ")
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.mints {
		if m.Token == tok {
			return s.deleted[m.InstallationID]
		}
	}
	return false
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, message("Not Found"))
}

func (s *Server) listInstallations(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.secondaryLocked(w, SecondaryInstallations) {
		return
	}
	installs := s.installationsFor(r)
	out := make([]map[string]any, 0, len(installs))
	for _, in := range installs {
		m := map[string]any{"id": in.ID, "account": map[string]any{"login": in.Account}, "repository_selection": "all"}
		if in.Suspended {
			m["suspended_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) mint(w http.ResponseWriter, r *http.Request, id string) {
	instID, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		notFound(w)
		return
	}
	var body struct {
		RepositoryIDs []int64           `json:"repository_ids"`
		Permissions   map[string]string `json:"permissions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, message(err.Error()))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleted[instID] {
		notFound(w)
		return
	}
	for _, name := range slices.Sorted(maps.Keys(body.Permissions)) {
		if !grants(s.granted[name], body.Permissions[name]) {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]any{
				messageKey:          "The permissions requested are not granted to this installation.",
				"documentation_url": "https://docs.github.com/rest/apps/apps#create-an-installation-access-token-for-an-app",
				"permission":        name, // the fake names it; GitHub does not
			})
			return
		}
	}
	tok := fmt.Sprintf("ghs_fake_%d_%d", instID, len(s.mints)+1)
	s.mints = append(s.mints, Mint{InstallationID: instID, RepoIDs: body.RepositoryIDs, Permissions: body.Permissions, Token: tok})
	writeJSON(w, http.StatusCreated, map[string]any{
		"token":      tok,
		"expires_at": time.Now().Add(s.tokenTTL).UTC().Format(time.RFC3339),
	})
}

// grants reports whether a granted level covers the wanted one: write
// covers read.
func grants(granted, want string) bool {
	switch want {
	case permRead:
		return granted == permRead || granted == permWrite
	case permWrite:
		return granted == permWrite
	default:
		return false
	}
}

func (s *Server) revoke(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "token ")
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revokes = append(s.revokes, tok)
	if s.revokeStatus != http.StatusNoContent {
		writeJSON(w, s.revokeStatus, message("revoke failed"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func repoJSON(r *Repo) map[string]any {
	owner, name, _ := strings.Cut(r.Slug, "/")
	return map[string]any{
		"id": r.ID, "node_id": r.NodeID, "full_name": r.Slug, keyName: name,
		"owner":          map[string]any{"login": owner},
		"default_branch": r.DefaultBranch, "fork": r.Fork, "archived": r.Archived,
		"private": r.Private, "visibility": visibility(r.Private),
	}
}

func visibility(private bool) string {
	if private {
		return "private"
	}
	return "public"
}

func (s *Server) listRepos(w http.ResponseWriter, r *http.Request) {
	page := queryInt(r, "page", 1)
	per := queryInt(r, "per_page", 30)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pageRequests = append(s.pageRequests, page)
	if s.secondaryLocked(w, SecondaryRepos) || (page > 1 && s.secondaryLocked(w, SecondaryLaterPages)) {
		return
	}
	if s.failPages[page] > 0 {
		s.failPages[page]--
		writeJSON(w, http.StatusBadGateway, message("bad gateway"))
		return
	}
	repos := s.reposFor(tokenInstallation(r, s.mints))
	lo := min((page-1)*per, len(repos))
	hi := min(lo+per, len(repos))
	out := make([]map[string]any, 0, hi-lo)
	for i := lo; i < hi; i++ {
		out = append(out, repoJSON(&repos[i]))
	}
	if hi < len(repos) {
		w.Header().Set("Link", fmt.Sprintf(`<%s/api/v3/installation/repositories?per_page=%d&page=%d>; rel="next"`, s.origin(r), per, page+1))
	}
	writeJSON(w, http.StatusOK, map[string]any{"total_count": len(repos), "repositories": out})
}

// reposFor is the repositories installation lists: those limited to it
// and those under every installation. s.mu is held.
func (s *Server) reposFor(installation int64) []Repo {
	out := make([]Repo, 0, len(s.repos))
	for i := range s.repos {
		if s.repos[i].Installation == 0 || s.repos[i].Installation == installation {
			out = append(out, s.repos[i])
		}
	}
	return out
}

// tokenInstallation is the installation r's token was minted for, or 0.
func tokenInstallation(r *http.Request, mints []Mint) int64 {
	tok := strings.TrimPrefix(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), "token ")
	for _, m := range mints {
		if m.Token == tok {
			return m.InstallationID
		}
	}
	return 0
}

func (s *Server) rateLimit(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rateReads++
	rates := maps.Clone(s.rates)
	maps.Copy(rates, s.installRates[tokenInstallation(r, s.mints)])
	res := make(map[string]any, len(rates))
	for k, v := range rates {
		res[k] = map[string]any{"limit": v.Limit, "remaining": v.Remaining, "used": v.Limit - v.Remaining, "reset": v.Reset.Unix()}
	}
	writeJSON(w, http.StatusOK, map[string]any{"resources": res})
}

// probeArrived records a probe's arrival and answers it with a pending
// secondary limit; true when it did.
func (s *Server) probeArrived(w http.ResponseWriter) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probeTimes = append(s.probeTimes, time.Now())
	return s.secondaryLocked(w, SecondaryProbe)
}

func (s *Server) probe(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Variables map[string]json.RawMessage `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, message(err.Error()))
		return
	}
	var ids []string
	if err := json.Unmarshal(req.Variables["ids"], &ids); err != nil {
		writeJSON(w, http.StatusBadRequest, message("ids: "+err.Error()))
		return
	}
	// $e<i> is "HEAD:<path>", answered by field c<i>.
	var paths []string
	for i := 0; ; i++ {
		raw, ok := req.Variables["e"+strconv.Itoa(i)]
		if !ok {
			break
		}
		var e string
		if err := json.Unmarshal(raw, &e); err != nil {
			writeJSON(w, http.StatusBadRequest, message("expression: "+err.Error()))
			return
		}
		paths = append(paths, strings.TrimPrefix(e, "HEAD:"))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.probeQueries++
	s.probeSizes = append(s.probeSizes, len(ids))
	if len(ids) > MaxNodeIDs {
		writeJSON(w, http.StatusOK, map[string]any{"errors": []any{map[string]any{
			keyType:   "ARGUMENT_LIMIT",
			"path":    []string{"nodes"},
			"message": fmt.Sprintf("You may not provide more than %d node ids; you provided %d.", MaxNodeIDs, len(ids)),
		}}})
		return
	}
	if s.lookupLimit > 0 && len(ids)*len(paths) > s.lookupLimit {
		s.probeTimeouts++
		s.writeTimeout(w)
		return
	}
	byNode := make(map[string]*Repo, len(s.repos))
	for i := range s.repos {
		byNode[s.repos[i].NodeID] = &s.repos[i]
	}
	nodes := make([]any, 0, len(ids))
	for _, id := range ids {
		repo, ok := byNode[id]
		if !ok {
			nodes = append(nodes, nil)
			continue
		}
		node := map[string]any{"id": id}
		for i, p := range paths {
			var obj any
			if repo.HasConfig && p == repo.configPath() {
				obj = map[string]any{"byteSize": len(repo.Config), "text": repo.Config}
			}
			node["c"+strconv.Itoa(i)] = obj
		}
		nodes = append(nodes, node)
	}
	g := s.rates["graphql"]
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"rateLimit": map[string]any{"cost": s.probeCost, "remaining": g.Remaining, "resetAt": g.Reset.UTC().Format(time.RFC3339)},
		"nodes":     nodes,
	}})
}

// writeTimeout answers a probe GitHub would have cut at 10 s.
func (s *Server) writeTimeout(w http.ResponseWriter) {
	switch s.timeoutShape {
	case TimeoutGatewayTimeout:
		w.WriteHeader(http.StatusGatewayTimeout)
	case TimeoutGraphQLError:
		writeJSON(w, http.StatusOK, map[string]any{"data": nil, "errors": []any{message(GraphQLTimeoutMessage)}})
	default:
		w.WriteHeader(http.StatusBadGateway)
	}
}

// contents answers GET contents/{path} for a repository whose only file
// is its config: the file itself, or a listing of each directory on the
// way to it.
func (*Server) contents(w http.ResponseWriter, repo *Repo, parts []string) {
	p := ""
	if len(parts) == 4 {
		p = strings.Trim(parts[3], "/")
	}
	cfg := repo.configPath()
	switch {
	case !repo.HasConfig:
		if p == "" {
			writeJSON(w, http.StatusOK, []any{})
			return
		}
		notFound(w)
	case p == cfg:
		file := entry("file", cfg[strings.LastIndex(cfg, "/")+1:], p)
		file["size"] = len(repo.Config)
		file["encoding"] = "base64"
		file["content"] = base64.StdEncoding.EncodeToString([]byte(repo.Config))
		writeJSON(w, http.StatusOK, file)
	case p == "" || strings.HasPrefix(cfg, p+"/"):
		rel := strings.TrimPrefix(cfg, p+"/")
		if p == "" {
			rel = cfg
		}
		name, _, nested := strings.Cut(rel, "/")
		kind := "file"
		if nested {
			kind = "dir"
		}
		writeJSON(w, http.StatusOK, []any{entry(kind, name, strings.TrimPrefix(p+"/"+name, "/"))})
	default:
		notFound(w)
	}
}

// entry is one contents API object.
func entry(kind, name, p string) map[string]any {
	return map[string]any{keyType: kind, keyName: name, keyPath: p}
}

func (s *Server) repoByID(w http.ResponseWriter, id string) {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		notFound(w)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.repos {
		if s.repos[i].ID == n {
			writeJSON(w, http.StatusOK, repoJSON(&s.repos[i]))
			return
		}
	}
	notFound(w)
}

// tree serves /repositories/{id}/git/trees/{ref}?recursive=1: the
// repository's files at its default branch.
func (s *Server) tree(w http.ResponseWriter, r *http.Request, rest string) {
	id, ref, _ := strings.Cut(rest, "/git/trees/")
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil {
		notFound(w)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.treeReads++
	if s.treeStatus != 0 {
		writeJSON(w, s.treeStatus, message("tree listing failed"))
		return
	}
	for i := range s.repos {
		repo := &s.repos[i]
		if repo.ID != n {
			continue
		}
		if ref != repo.DefaultBranch || r.URL.Query().Get("recursive") != "1" {
			notFound(w)
			return
		}
		files := slices.Clone(repo.Files)
		if repo.HasConfig {
			files = append(files, repo.configPath())
		}
		entries := make([]map[string]any, 0, len(files))
		for _, f := range files {
			entries = append(entries, map[string]any{keyPath: f, keyType: "blob", "mode": "100644"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"sha": "fake", "tree": entries, "truncated": repo.TreeTruncated})
		return
	}
	notFound(w)
}

// repoPath serves /repos/{owner}/{name},
// /repos/{owner}/{name}/contents/{path} (the config file, or a listing
// of the directory it is in), /repos/{owner}/{name}/tarball/{ref} and
// /repos/{owner}/{name}/dependabot/alerts.
func (s *Server) repoPath(w http.ResponseWriter, r *http.Request, rest string) {
	parts := strings.SplitN(rest, "/", 4)
	if len(parts) < 2 {
		notFound(w)
		return
	}
	slug := parts[0] + "/" + parts[1]
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.repos {
		repo := &s.repos[i]
		if repo.Slug != slug {
			continue
		}
		switch {
		case len(parts) == 2:
			writeJSON(w, http.StatusOK, repoJSON(repo))
		case len(parts) >= 3 && parts[2] == "contents":
			s.contents(w, repo, parts)
		case len(parts) == 4 && parts[2] == "commits":
			s.commit(w, r, repo, parts[3])
		case len(parts) == 4 && parts[2] == "dependabot" && parts[3] == "alerts":
			s.dependabotAlerts(w, r, repo)
		case len(parts) >= 3 && strings.HasPrefix(parts[2], "tarball"):
			_, ref, _ := strings.Cut(strings.Join(parts[2:], "/"), "tarball/")
			s.tarballRedirect(w, r, repo, ref)
		default:
			notFound(w)
		}
		return
	}
	notFound(w)
}
