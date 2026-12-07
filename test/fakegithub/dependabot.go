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
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// DependabotAlert is one Dependabot alert of a repository, in GitHub's
// REST shape (GET /repos/{owner}/{repo}/dependabot/alerts).
type DependabotAlert struct {
	Number int
	// State is open, fixed, dismissed or auto_dismissed; open when empty.
	State string
	// Ecosystem and Package name the vulnerable package; Manifest is
	// where it was found.
	Ecosystem, Package, Manifest string
	// GHSA, CVE, Summary and Severity describe the advisory.
	GHSA, CVE, Summary, Severity string
	// Range is the vulnerable version range; Patched the first patched
	// version, none when empty.
	Range, Patched string
}

// SetDependabotAlerts replaces a repository's Dependabot alerts.
func (s *Server) SetDependabotAlerts(slug string, alerts ...DependabotAlert) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dependabot == nil {
		s.dependabot = map[string][]DependabotAlert{}
	}
	s.dependabot[slug] = alerts
}

// SetDependabotDisabled answers a repository's alerts with GitHub's 403
// for Dependabot alerts turned off.
func (s *Server) SetDependabotDisabled(slug string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dependabotOff == nil {
		s.dependabotOff = map[string]bool{}
	}
	s.dependabotOff[slug] = true
}

// DependabotReads is how many alert pages were served.
func (s *Server) DependabotReads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dependabotReads
}

// dependabotAlerts serves one page of a repository's alerts, filtered
// by state, paged by GitHub's opaque after cursor with a Link header.
// s.mu is held.
func (s *Server) dependabotAlerts(w http.ResponseWriter, r *http.Request, repo *Repo) {
	s.dependabotReads++
	if s.dependabotOff[repo.Slug] {
		writeJSON(w, http.StatusForbidden, message("Dependabot alerts are disabled for this repository."))
		return
	}
	state := r.URL.Query().Get(keyState)
	var alerts []DependabotAlert
	all := s.dependabot[repo.Slug]
	for i := range all {
		if state == "" || all[i].state() == state {
			alerts = append(alerts, all[i])
		}
	}
	per := queryInt(r, "per_page", 30)
	lo := 0
	if after := r.URL.Query().Get("after"); after != "" {
		b, err := base64.RawURLEncoding.DecodeString(after)
		n, cerr := strconv.Atoi(string(b))
		if err != nil || cerr != nil || n < 0 {
			writeJSON(w, http.StatusBadRequest, message("bad cursor"))
			return
		}
		lo = min(n, len(alerts))
	}
	hi := min(lo+per, len(alerts))
	out := make([]map[string]any, 0, hi-lo)
	for i := lo; i < hi; i++ {
		out = append(out, alerts[i].json(s.origin(r), repo))
	}
	if hi < len(alerts) {
		q := url.Values{
			keyState: {state}, "per_page": {strconv.Itoa(per)},
			"after": {base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(hi)))},
		}
		w.Header().Set("Link", fmt.Sprintf(`<%s/api/v3/repos/%s/dependabot/alerts?%s>; rel="next"`, s.origin(r), repo.Slug, q.Encode()))
	}
	writeJSON(w, http.StatusOK, out)
}

func (a *DependabotAlert) state() string {
	if a.State == "" {
		return "open"
	}
	return a.State
}

func (a *DependabotAlert) json(base string, repo *Repo) map[string]any {
	pkg := map[string]any{"ecosystem": a.Ecosystem, keyName: a.Package}
	ids := []map[string]any{{keyType: "GHSA", "value": a.GHSA}}
	if a.CVE != "" {
		ids = append(ids, map[string]any{keyType: "CVE", "value": a.CVE})
	}
	var cve any
	if a.CVE != "" {
		cve = a.CVE
	}
	var patched any
	if a.Patched != "" {
		patched = map[string]any{"identifier": a.Patched}
	}
	return map[string]any{
		keyNumber:  a.Number,
		keyState:   a.state(),
		"url":      fmt.Sprintf("%s/api/v3/repos/%s/dependabot/alerts/%d", base, repo.Slug, a.Number),
		"html_url": fmt.Sprintf("https://github.com/%s/security/dependabot/%d", repo.Slug, a.Number),
		"dependency": map[string]any{
			"package": pkg, "manifest_path": a.Manifest, "scope": "runtime",
		},
		"security_advisory": map[string]any{
			"ghsa_id": a.GHSA, "cve_id": cve, "summary": a.Summary, "description": a.Summary, "severity": a.Severity,
			"identifiers": ids, "references": []map[string]any{{"url": "https://github.com/advisories/" + a.GHSA}},
			"published_at": "2026-01-01T00:00:00Z", "updated_at": "2026-01-02T00:00:00Z", "withdrawn_at": nil,
		},
		"security_vulnerability": map[string]any{
			"package": pkg, "severity": a.Severity, "vulnerable_version_range": a.Range, "first_patched_version": patched,
		},
		"created_at": "2026-11-01T00:00:00Z", "updated_at": "2026-11-01T00:00:00Z",
	}
}
