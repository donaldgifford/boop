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

package imports

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
)

// Limits are a source's caps on one document (DESIGN-0008 § Trust). A
// document over any of them is rejected whole.
type Limits struct {
	// MaxDocument is the largest body, in bytes.
	MaxDocument int64
	// MaxComponents, MaxFindings and MaxAdvisories cap the records one
	// document may hold.
	MaxComponents int
	MaxFindings   int
	MaxAdvisories int
}

// The default caps, which a source block's limits override.
const (
	DefaultMaxDocument   = 50 << 20
	DefaultMaxComponents = 50000
	DefaultMaxFindings   = 20000
	DefaultMaxAdvisories = 20000
)

// MaxDepth is the deepest nesting of arrays and objects a document may
// have; real SBOMs and SARIF stay well under it.
const MaxDepth = 64

// The text caps, in runes (DESIGN-0008 § Trust: text is stored plain and
// length-capped).
const (
	MaxTitle    = 300
	MaxSummary  = 2000
	MaxRange    = 500
	MaxID       = 100
	MaxRuleID   = 200
	MaxPath     = 1024
	MaxVector   = 200
	MaxURL      = 2048
	MaxURLs     = 10
	MaxAliases  = 50
	MaxLocation = 20
)

// DefaultLimits are the caps of a source with no limits block.
func DefaultLimits() Limits {
	return Limits{
		MaxDocument: DefaultMaxDocument, MaxComponents: DefaultMaxComponents,
		MaxFindings: DefaultMaxFindings, MaxAdvisories: DefaultMaxAdvisories,
	}
}

// ErrRejected wraps every reason a document is refused; the import
// records the message.
var ErrRejected = errors.New("document rejected")

func rejectf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrRejected, fmt.Sprintf(format, args...))
}

// CheckShape refuses a body over the size cap, or one that is not a
// single JSON value nested at most MaxDepth deep, before any decoder
// sees it.
func CheckShape(body []byte, lim *Limits) error {
	if lim.MaxDocument > 0 && int64(len(body)) > lim.MaxDocument {
		return rejectf("document is %d bytes, over the source's cap of %d", len(body), lim.MaxDocument)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return rejectf("not JSON: %v", err)
		}
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
			if depth > MaxDepth {
				return rejectf("document is nested deeper than %d", MaxDepth)
			}
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 && dec.More() {
			return rejectf("not a single JSON value")
		}
	}
	return nil
}

// Sanitize makes a decoded document safe to store and checks it against
// the count caps (DESIGN-0008 § Trust). Text is cut to its cap with
// control characters removed; a URL is kept only with an https scheme;
// purls are canonicalized, a component whose purl does not parse is
// dropped, and a finding's package columns are cleared when its purl
// does not parse. Fingerprints are computed here, never taken from the
// document, except that a secret's document value stands in for the
// scanner's redacted match. A finding of an unknown kind, or a
// vulnerability with no advisory, refuses the document.
func Sanitize(doc *Document, lim *Limits) error {
	if n := len(doc.Components); lim.MaxComponents > 0 && n > lim.MaxComponents {
		return rejectf("%d components, over the source's cap of %d", n, lim.MaxComponents)
	}
	if n := len(doc.Findings); lim.MaxFindings > 0 && n > lim.MaxFindings {
		return rejectf("%d findings, over the source's cap of %d", n, lim.MaxFindings)
	}
	if n := len(doc.Advisories); lim.MaxAdvisories > 0 && n > lim.MaxAdvisories {
		return rejectf("%d advisories, over the source's cap of %d", n, lim.MaxAdvisories)
	}
	doc.SubjectURL = SafeURL(doc.SubjectURL)
	doc.SubjectRepo = Text(doc.SubjectRepo, MaxID)
	doc.Generator = Text(doc.Generator, MaxID)
	doc.GeneratorVersion = Text(doc.GeneratorVersion, MaxID)

	doc.Components = sanitizeComponents(doc.Components)
	out := make([]findings.Finding, 0, len(doc.Findings))
	seen := make(map[string]bool, len(doc.Findings))
	for i := range doc.Findings {
		f, err := sanitizeFinding(&doc.Findings[i])
		if err != nil {
			return err
		}
		if seen[f.Fingerprint] {
			continue
		}
		seen[f.Fingerprint] = true
		out = append(out, f)
	}
	doc.Findings = out

	advisories := make([]findings.Advisory, 0, len(doc.Advisories))
	for i := range doc.Advisories {
		a := sanitizeAdvisory(&doc.Advisories[i])
		if a.ID == "" {
			continue
		}
		advisories = append(advisories, a)
	}
	doc.Advisories = advisories
	return nil
}

func sanitizeComponents(cs []findings.Component) []findings.Component {
	out := make([]findings.Component, 0, len(cs))
	seen := make(map[string]bool, len(cs))
	for i := range cs {
		c := cs[i]
		p, err := purl.Canonical(c.PURL)
		if err != nil || seen[p] {
			continue
		}
		seen[p] = true
		c.PURL = p
		c.PURLBase, c.Version, c.Distro = purl.Base(p)
		switch c.Scope {
		case findings.ScopeDirect, findings.ScopeTransitive:
		default:
			c.Scope = findings.ScopeUnknown
		}
		c.Locations = texts(c.Locations, MaxLocation, MaxPath)
		out = append(out, c)
	}
	return out
}

func sanitizeFinding(in *findings.Finding) (findings.Finding, error) {
	f := *in
	switch f.Kind {
	case findings.KindVulnerability, findings.KindMisconfig, findings.KindSecret, findings.KindLicense:
	default:
		return f, rejectf("a finding of unknown kind %q", Text(string(f.Kind), MaxID))
	}
	f.AdvisoryID = ID(f.AdvisoryID)
	if f.Kind == findings.KindVulnerability {
		if f.AdvisoryID == "" {
			return f, rejectf("a vulnerability with no usable advisory id")
		}
		f.AdvisoryID, _ = findings.CanonicalID(f.AdvisoryID)
	} else {
		f.AdvisoryID = ""
	}
	f.RuleID = Text(f.RuleID, MaxRuleID)

	f.PURLBase, f.Version, f.Distro = "", Text(f.Version, MaxID), ""
	if f.PURL != "" {
		if p, err := purl.Canonical(f.PURL); err == nil {
			f.PURL = p
			f.PURLBase, f.Version, f.Distro = purl.Base(p)
		} else {
			// A non-purl is dropped from the package columns, never stored.
			f.PURL, f.Version = "", ""
		}
	}
	f.FixedVersions = texts(f.FixedVersions, MaxURLs, MaxID)
	switch f.FixState {
	case findings.FixFixed, findings.FixNotFixed, findings.FixWontFix:
	default:
		f.FixState = findings.FixUnknown
	}
	f.Severity = findings.ParseSeverity(string(f.Severity))
	f.Location.File = Text(f.Location.File, MaxPath)
	f.Location.Resource = Text(f.Location.Resource, MaxPath)
	f.Location.Path = texts(f.Location.Path, MaxLocation, MaxPath)
	f.Location.StartLine, f.Location.EndLine = max(f.Location.StartLine, 0), max(f.Location.EndLine, 0)
	f.Title = Text(f.Title, MaxTitle)

	match := ""
	if f.Kind == findings.KindSecret {
		// The document's value is the source's own redacted identity of
		// the match; it is hashed in, never stored.
		match = in.Fingerprint
	}
	f.Fingerprint = findings.Fingerprint(&f, match)
	return f, nil
}

func sanitizeAdvisory(in *findings.Advisory) findings.Advisory {
	a := *in
	names := append([]string{ID(a.ID)}, a.Aliases...)
	for i := range names {
		names[i] = ID(names[i])
	}
	a.ID, a.Aliases = findings.CanonicalID(names...)
	if len(a.Aliases) > MaxAliases {
		a.Aliases = a.Aliases[:MaxAliases]
	}
	a.Summary = Text(a.Summary, MaxSummary)
	a.Severity = findings.ParseSeverity(string(a.Severity))
	if a.CVSS != nil && (*a.CVSS < 0 || *a.CVSS > 10) {
		a.CVSS = nil
	}
	a.CVSSVector = Text(a.CVSSVector, MaxVector)
	if a.CVSS == nil {
		a.CVSSVector = ""
	}
	// EPSS and the known-exploited flag come from boopd's own scanner
	// database; an import cannot set them (DESIGN-0008 § Trust).
	a.EPSS, a.KEV = nil, false
	var urls []string
	for _, u := range a.URLs {
		if u = SafeURL(u); u != "" && !slices.Contains(urls, u) && len(urls) < MaxURLs {
			urls = append(urls, u)
		}
	}
	a.URLs = urls
	a.RangeText = Text(a.RangeText, MaxRange)
	return a
}

// idPattern is what an advisory identifier may look like: CVE, GHSA and
// every source's own scheme fit it.
var idPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]*$`)

// ID is s as an identifier: trimmed, at most MaxID long and of
// identifier characters, else empty.
func ID(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > MaxID || !idPattern.MatchString(s) {
		return ""
	}
	return s
}

// Text is s as stored plain text: valid UTF-8, without control
// characters but newline and tab, trimmed, and at most n runes.
func Text(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > n {
		s = strings.TrimSpace(string([]rune(s)[:n]))
	}
	return s
}

// texts caps a list at n entries of at most size runes each, dropping
// empty ones.
func texts(in []string, n, size int) []string {
	var out []string
	for _, s := range in {
		if s = Text(s, size); s != "" && len(out) < n {
			out = append(out, s)
		}
	}
	return out
}

// SafeURL is u when it is an absolute https URL with a host and no
// credentials, at most MaxURL long, and empty otherwise (DESIGN-0008 §
// Trust: URLs are kept only with an https scheme).
func SafeURL(u string) string {
	u = strings.TrimSpace(u)
	if u == "" || len(u) > MaxURL || strings.ContainsFunc(u, unicode.IsControl) {
		return ""
	}
	parsed, err := url.Parse(u)
	if err != nil || !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return parsed.String()
}
