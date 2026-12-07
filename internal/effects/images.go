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

package effects

import (
	"slices"
	"strings"

	"github.com/donaldgifford/boop/internal/findings"
)

// Image update effects (DESIGN-0012 § The effect): an image update is
// the difference between the matches of two SBOMs, keyed by advisory and
// component, counted by severity rather than listed.

// Subject is what an effect is about.
type Subject string

// The two subjects.
const (
	// SubjectPackage is a package update: one effect per advisory.
	SubjectPackage Subject = "package"
	// SubjectImage is an image update: counts by effect and severity.
	SubjectImage Subject = "image"
)

// Reason is why an image update's effect is unknown (DESIGN-0012 § When
// the effect is unknown).
type Reason string

// The reasons.
const (
	ReasonPending        Reason = "pending"
	ReasonRegistryDenied Reason = "registry-denied"
	ReasonUnauthorized   Reason = "unauthorized"
	ReasonNotFound       Reason = "not-found"
	ReasonNotAnImage     Reason = "not-an-image"
	ReasonNoReference    Reason = "no-reference"
	ReasonRateLimited    Reason = "rate-limited"
	ReasonTooLarge       Reason = "too-large"
	ReasonNoPlatform     Reason = "no-platform"
	ReasonEmpty          Reason = "empty"
	ReasonFailed         Reason = "failed"
)

// Reasons are every reason, in the design's order.
var Reasons = []Reason{
	ReasonPending, ReasonRegistryDenied, ReasonUnauthorized, ReasonNotFound, ReasonNotAnImage,
	ReasonNoReference, ReasonRateLimited, ReasonTooLarge, ReasonNoPlatform, ReasonEmpty, ReasonFailed,
}

// ImageMatch is one row of an image's match: an advisory in one
// component.
type ImageMatch struct {
	AdvisoryID string `json:"advisory_id"`
	// PurlBase is the component's purl without its version.
	PurlBase      string            `json:"purl_base"`
	Version       string            `json:"version,omitempty"`
	Severity      findings.Severity `json:"severity"`
	FixState      string            `json:"fix_state,omitempty"`
	FixedVersions []string          `json:"fixed_versions,omitempty"`
}

// Base reports whether the component is an OS package: what "in the
// base image" counts (DESIGN-0012 § Image effects and policy tiers).
func (m *ImageMatch) Base() bool { return BasePurl(m.PurlBase) }

// BasePurl reports whether a purl is an OS package's: deb, apk, rpm or
// alpm.
func BasePurl(p string) bool {
	for _, t := range []string{"pkg:deb/", "pkg:apk/", "pkg:rpm/", "pkg:alpm/"} {
		if strings.HasPrefix(p, t) {
			return true
		}
	}
	return false
}

// ImageUpdate is what an effect pass knows about one image update: the
// two platform digests and their matches at the pass's database, or the
// reason it cannot say.
type ImageUpdate struct {
	DigestFrom, DigestTo string
	// Reason is set when the effect is unknown.
	Reason Reason
	// From and To are the two images' matches; equal digests need none.
	From, To []ImageMatch
}

// ImageCounts is an image update's effect by severity: the matches it
// removes, adds and keeps, and of the first two how many are in OS
// packages.
type ImageCounts struct {
	Fixes, Introduces, Remains SeverityCounts
	FixesBase, IntroducesBase  SeverityCounts
}

// ImageDiff is the keyed difference of DESIGN-0012 § The effect, with
// key (advisory, component):
//
//	fixes      = { m in V(F) : key(m) not in keys(V(T)) }
//	introduces = { m in V(T) : key(m) not in keys(V(F)) }
//	remains    = { m in V(T) : key(m) in keys(V(F)) }
//
// A key is counted once on each side. No version is compared: a
// component whose version changed but still has the advisory remains.
func ImageDiff(from, to []ImageMatch) (fixes, introduces, remains []ImageMatch) {
	fromKeys, toKeys := imageKeys(from), imageKeys(to)
	seen := map[imageKey]bool{}
	for i := range from {
		m := &from[i]
		k := keyOf(m)
		if seen[k] {
			continue
		}
		seen[k] = true
		if !toKeys[k] {
			fixes = append(fixes, *m)
		}
	}
	clear(seen)
	for i := range to {
		m := &to[i]
		k := keyOf(m)
		if seen[k] {
			continue
		}
		seen[k] = true
		if fromKeys[k] {
			remains = append(remains, *m)
		} else {
			introduces = append(introduces, *m)
		}
	}
	sortMatches(fixes)
	sortMatches(introduces)
	sortMatches(remains)
	return fixes, introduces, remains
}

// CountImage counts the keyed difference by severity.
func CountImage(from, to []ImageMatch) ImageCounts {
	var c ImageCounts
	fixes, introduces, remains := ImageDiff(from, to)
	for i := range fixes {
		c.Fixes.Add(fixes[i].Severity)
		if fixes[i].Base() {
			c.FixesBase.Add(fixes[i].Severity)
		}
	}
	for i := range introduces {
		c.Introduces.Add(introduces[i].Severity)
		if introduces[i].Base() {
			c.IntroducesBase.Add(introduces[i].Severity)
		}
	}
	for i := range remains {
		c.Remains.Add(remains[i].Severity)
	}
	return c
}

type imageKey struct{ advisory, component string }

func keyOf(m *ImageMatch) imageKey { return imageKey{m.AdvisoryID, m.PurlBase} }

func imageKeys(ms []ImageMatch) map[imageKey]bool {
	out := make(map[imageKey]bool, len(ms))
	for i := range ms {
		out[keyOf(&ms[i])] = true
	}
	return out
}

func sortMatches(ms []ImageMatch) {
	slices.SortFunc(ms, func(a, b ImageMatch) int {
		if c := strings.Compare(a.PurlBase, b.PurlBase); c != 0 {
			return c
		}
		return strings.Compare(a.AdvisoryID, b.AdvisoryID)
	})
}

// severities is the order image rows are written in.
var severities = []findings.Severity{
	findings.SeverityCritical, findings.SeverityHigh, findings.SeverityMedium, findings.SeverityLow,
	findings.SeverityUnknown,
}

// of is c's count at s.
func (c *SeverityCounts) of(s findings.Severity) int {
	switch s {
	case findings.SeverityCritical:
		return c.Critical
	case findings.SeverityHigh:
		return c.High
	case findings.SeverityMedium:
		return c.Medium
	case findings.SeverityLow:
		return c.Low
	default:
		return c.Unknown
	}
}

// imageEffects is one image update's rows: per severity, a fixes row
// when something is fixed or remains there (with what remains), and an
// introduces row when something is introduced.
func imageEffects(key UpdateKey, c *ImageCounts) []Effect {
	var out []Effect
	for _, s := range severities {
		if f, r := c.Fixes.of(s), c.Remains.of(s); f > 0 || r > 0 {
			out = append(out, Effect{
				UpdateKey: key, Kind: Fixes, Severity: s, Subject: SubjectImage,
				Count: f, Base: c.FixesBase.of(s), Remains: r,
			})
		}
		if n := c.Introduces.of(s); n > 0 {
			out = append(out, Effect{
				UpdateKey: key, Kind: Introduces, Severity: s, Subject: SubjectImage,
				Count: n, Base: c.IntroducesBase.of(s),
			})
		}
	}
	return out
}

// computeImage is one image update's state and rows.
func computeImage(key UpdateKey, iu *ImageUpdate) (UpdateState, []Effect) {
	st := UpdateState{
		UpdateKey: key, State: Known, Subject: SubjectImage, DigestFrom: iu.DigestFrom, DigestTo: iu.DigestTo,
	}
	switch {
	case iu.Reason != "":
		st.State, st.Reason = Unknown, iu.Reason
		return st, nil
	case iu.DigestFrom != "" && iu.DigestFrom == iu.DigestTo:
		// The same image on both sides, as every pinDigest is: no change.
		return st, nil
	}
	c := CountImage(iu.From, iu.To)
	return st, imageEffects(key, &c)
}

// ImageTally sums the image rows of es into fixes, introductions and
// what remains, by severity, with the fixes in OS packages.
type ImageTally struct {
	Fixes, Introduces, Remains SeverityCounts
	// FixesBase is how many of Fixes are in OS packages.
	FixesBase int
}

// TallyImage sums es' image rows.
func TallyImage(es []Effect) ImageTally {
	var t ImageTally
	for i := range es {
		e := &es[i]
		if e.Subject != SubjectImage {
			continue
		}
		switch e.Kind {
		case Fixes:
			t.Fixes.AddN(e.Severity, e.Count)
			t.Remains.AddN(e.Severity, e.Remains)
			t.FixesBase += e.Base
		case Introduces:
			t.Introduces.AddN(e.Severity, e.Count)
		case FixesUnreported, Remains:
		}
	}
	return t
}

// AddN counts n of severity s.
func (c *SeverityCounts) AddN(s findings.Severity, n int) {
	switch findings.ParseSeverity(string(s)) {
	case findings.SeverityCritical:
		c.Critical += n
	case findings.SeverityHigh:
		c.High += n
	case findings.SeverityMedium:
		c.Medium += n
	case findings.SeverityLow:
		c.Low += n
	default:
		c.Unknown += n
	}
}

// severityRank orders severities most severe first.
func severityRank(s findings.Severity) int {
	for i, x := range severities {
		if x == s {
			return i
		}
	}
	return len(severities)
}
