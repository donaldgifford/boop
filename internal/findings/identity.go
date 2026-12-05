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

package findings

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
)

// CanonicalID picks an advisory's identifier from all its names: the
// first CVE, else the first GHSA, else the first name given (the
// source's own). The rest are aliases, sorted, without duplicates.
// Names are compared and returned upper-cased for CVE and GHSA.
func CanonicalID(names ...string) (id string, aliases []string) {
	seen := make(map[string]bool, len(names))
	all := make([]string, 0, len(names))
	for _, n := range names {
		n = normalizeID(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		all = append(all, n)
	}
	if len(all) == 0 {
		return "", nil
	}

	id = all[0]
	for _, prefix := range []string{"CVE-", "GHSA-"} {
		if i := slices.IndexFunc(all, func(n string) bool { return strings.HasPrefix(n, prefix) }); i >= 0 {
			id = all[i]
			break
		}
	}

	for _, n := range all {
		if n != id {
			aliases = append(aliases, n)
		}
	}
	slices.Sort(aliases)

	return id, aliases
}

// normalizeID trims a name and upper-cases the CVE and GHSA prefixes
// and bodies, which sources write in either case. GHSA bodies are
// lower case by convention; only the prefix is upper-cased.
func normalizeID(n string) string {
	n = strings.TrimSpace(n)
	switch u := strings.ToUpper(n); {
	case strings.HasPrefix(u, "CVE-"):
		return u
	case strings.HasPrefix(u, "GHSA-"):
		return "GHSA-" + strings.ToLower(n[len("GHSA-"):])
	default:
		return n
	}
}

// Fingerprint returns the stable identity of f within its repository
// and source: a SHA-256 over the fields that say which issue it is,
// and not over what changes between scans (severity, fix versions,
// line numbers). By kind:
//
//   - vulnerability: the advisory as reported, purl base, version, distro
//   - misconfig: rule, file, resource
//   - secret: rule, file and redactedMatch, the scanner's own redacted
//     match, which is never stored (DESIGN-0006 § Secrets)
//   - license: rule, purl base, version, file
//
// redactedMatch is ignored for every kind but secret.
func Fingerprint(f *Finding, redactedMatch string) string {
	var fields []string
	switch f.Kind {
	case KindVulnerability:
		fields = []string{f.AdvisoryID, f.PURLBase, f.Version, f.Distro}
	case KindMisconfig:
		fields = []string{f.RuleID, f.Location.File, f.Location.Resource}
	case KindSecret:
		fields = []string{f.RuleID, f.Location.File, redactedMatch}
	default:
		fields = []string{f.RuleID, f.PURLBase, f.Version, f.Location.File}
	}

	h := sha256.New()
	h.Write([]byte(f.Kind))
	for _, s := range fields {
		h.Write([]byte{0})
		h.Write([]byte(s))
	}

	return hex.EncodeToString(h.Sum(nil))
}
