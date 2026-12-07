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

// Package api is boopd's API role (DESIGN-0004 § The API): an
// oapi-codegen strict server for api/openapi.yaml behind OIDC
// authentication and owner-scoped authorisation over the store's
// read-only role. Every read is scoped in SQL by the caller's visible
// owners (installation account logins), and an owner or repository
// outside them answers 404, exactly like an unknown one. Actions also
// need an operator group, else 403.
//
// The middleware order is request ID and access log (with the
// boopd_api_requests_total and boopd_api_request_seconds metrics), panic
// recovery, authentication, then authorisation; the operations the spec
// declares with `security: []` skip the last two.
//
// Run serves the handler under BaseURL beside /healthz and /readyz
// (ready once the store's schema checks and OIDC discovery succeeds) and
// /metrics, and drains on stop. Temporal is reached lazily, so reads
// never wait on it.
//
// Lists page by keyset: the cursor is base64url JSON of the last row's
// sort key plus a hash of the request's filters, so a cursor replayed
// under different filters is refused 400.
//
// GET /repositories/{id} adds the workflow's live state Query under a
// 2 s deadline (live: false without it). POST
// /repositories/{id}/recheck signals the RepoWorkflow, and POST
// /repositories/{id}/rescan the ScanWorkflow, each deduplicated per
// replica to one a minute per repository. /estate and /estate/series are
// computed on read and cached 60 s per (scope, range, metric). /status
// is recomputed every 30 s by a StatusPage and is aggregate-only; it
// reads nothing from the security tables.
//
// The security reads (DESIGN-0006) list findings one item per
// repository and issue, folding the sources that reported it; a finding
// tied to no repository is an operator's only. GET
// /repositories/{id}/sbom streams the SBOM from the object store
// (Options.Objects) after checking its SHA-256. GET /capabilities
// answers Options.Capabilities, computed from the config at start.
//
// With the effects capability (DESIGN-0009, effects.go) a page of
// updates, pull requests or dashboard items reads its branches' effects
// in one more query and attaches each update's effect and each branch's
// fixes and introduces; /pull-requests sorts by the most severe fix,
// findings carry their bucket, and /repositories/{id}/security and the
// estate count open findings by bucket. With it off nothing is attached
// and the security tab is 404.
//
// With the images capability too (DESIGN-0012, images.go) an image
// update's effect has its subject, what remains, the base-image share
// and a summary, a pull request's detail lists its image updates with
// their matches by component, and GET /images/{digest} and its SBOM read
// an image a repository in scope refers to. With it off /images is 404.
//
// The policy reads (DESIGN-0010, policy.go) answer from Options.Policies,
// the configured policies and how a slug resolves, and the store's plans:
// GET /repositories/{id}/policy is a repository's resolved policy and
// newest plan, GET /policies every policy with the repositories in scope
// it covers and a page of those repositories, and pull requests carry
// tier and released_by.
//
// problem.go, cursor.go, middleware.go, authn.go, server.go, apitest and
// oidctest are copied from repo-guardian at a72faf9 (each file says what
// changed); boop does not import repo-guardian.
package api

import (
	"context"
)

// Claims are the verified token claims the API uses.
type Claims struct {
	Subject string
	// Client is the azp of the token; the authz clients mapping keys on it.
	Client string
	Name   string
	Groups []string
	// Issuer is the token's iss; All is every verified claim, which the
	// push API maps a writer's claim from (IMPL-0007 11.2).
	Issuer string
	All    map[string]any
}

// Principal is an authenticated, authorised caller.
type Principal struct {
	Claims

	// Visible is the owners the caller may see.
	Visible Scope
	// Operator is whether the caller may POST actions.
	Operator bool
}

type (
	claimsKey    struct{}
	principalKey struct{}
)

func withClaims(ctx context.Context, c *Claims) context.Context {
	return context.WithValue(ctx, claimsKey{}, c)
}

func claimsFrom(ctx context.Context) (*Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(*Claims)
	return c, ok
}

func withPrincipal(ctx context.Context, p *Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// principalFrom returns the request's principal. Handlers behind the
// authz middleware always have one; a missing one is a wiring bug and
// the handler must fail, never default to a wider scope.
func principalFrom(ctx context.Context) (*Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(*Principal)
	return p, ok
}
