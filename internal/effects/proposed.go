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
	"fmt"

	"github.com/donaldgifford/boop/internal/findings"
)

// What the annotation of a pull request is built from (DESIGN-0009 §
// Surfaces on GitHub, IMPL-0007 Phase 13).

// Proposed is one proposed update of a repository with the Renovate
// fields a package rule matches it by, and the advisories it fixes.
type Proposed struct {
	UpdateKey
	// UpdateType is Renovate's: major, minor, patch, digest, pin,
	// pinDigest and so on.
	UpdateType string
	// CurrentVersion is the version the update moves from.
	CurrentVersion string
	// CurrentValue and NewValue are the values in the file before and
	// after, as Renovate's report gives them; empty for an update
	// recorded before they were.
	CurrentValue, NewValue string
	// Fixes are the advisories the update fixes in this repository;
	// none for an update that fixes nothing.
	Fixes []Fix
	// Image is what an image update removes from the image, for its
	// note (DESIGN-0012 § Surfaces); nil for a package update or an image
	// update that fixes nothing.
	Image *ImageFixes
}

// ImageFixes is an image update's fixes by severity, how many of them
// are in OS packages, and how many matches remain.
type ImageFixes struct {
	Fixes   SeverityCounts
	Base    int
	Remains int
}

// ImageSummary is an image update's fixes in words (DESIGN-0012 §
// Surfaces): "412 fixes, 380 in the base image".
func ImageSummary(fixes, base int) string {
	noun := "fixes"
	if fixes == 1 {
		noun = "fix"
	}
	return fmt.Sprintf("%d %s, %d in the base image", fixes, noun, base)
}

// FixesSomething reports whether the update fixes anything: an advisory,
// or a match in its image.
func (p *Proposed) FixesSomething() bool { return len(p.Fixes) > 0 || p.Image != nil }

// Fix is one advisory an update fixes.
type Fix struct {
	AdvisoryID string
	Severity   findings.Severity
	// KEV is the advisory's known-exploited flag.
	KEV bool
}

// Urgent reports whether a fix asks for the repository's next run
// sooner: a critical or known-exploited advisory (IMPL-0007 13.5).
func (f *Fix) Urgent() bool {
	return f.KEV || f.Severity == findings.SeverityCritical
}

// UrgentKey names one update's fix of one advisory.
type UrgentKey struct {
	UpdateKey
	AdvisoryID string
}

// UrgentFixes is the urgent fixes among es: Fixes effects whose
// advisory is critical or, by kev, known exploited.
func UrgentFixes(es []Effect, kev map[string]bool) map[UrgentKey]bool {
	out := make(map[UrgentKey]bool)
	for i := range es {
		e := &es[i]
		// An image effect sets no priority (DESIGN-0012 § Image effects
		// and policy tiers).
		if e.Kind != Fixes || e.Image() {
			continue
		}
		f := Fix{AdvisoryID: e.AdvisoryID, Severity: e.Severity, KEV: kev[e.AdvisoryID]}
		if f.Urgent() {
			out[UrgentKey{UpdateKey: e.UpdateKey, AdvisoryID: e.AdvisoryID}] = true
		}
	}
	return out
}

// NewUrgent reports whether next holds an urgent fix prev does not.
func NewUrgent(prev, next map[UrgentKey]bool) bool {
	for k := range next {
		if !prev[k] {
			return true
		}
	}
	return false
}
