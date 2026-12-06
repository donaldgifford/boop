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

// Package policy decides which proposed updates become pull requests
// (DESIGN-0010): the tier of each candidate from what it fixes, the
// order inside a tier, and the slot arithmetic of gate mode (slots, the
// reserved routine slot, overflow for kev and critical, min_tier and the
// cascade). It is pure: the boopd worker's PlanRun reads the facts from
// the store and turns the decision into Renovate config.
package policy

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
)

// Tier is a candidate update's urgency: the highest of the findings it
// fixes (DESIGN-0010 § Tiers). Higher is more urgent.
type Tier int

// The tiers, ascending.
const (
	// TierRoutine fixes nothing.
	TierRoutine Tier = iota
	// TierLow fixes a low or unknown-severity finding.
	TierLow
	// TierMedium fixes a medium finding.
	TierMedium
	// TierHigh fixes a high finding.
	TierHigh
	// TierCritical fixes a critical finding.
	TierCritical
	// TierKEV fixes an advisory flagged known-exploited.
	TierKEV
)

var tierNames = [...]string{"routine", "low", "medium", "high", "critical", "kev"}

// TierNames are the tiers' names, ascending.
func TierNames() []string { return slices.Clone(tierNames[:]) }

// String is the tier's name.
func (t Tier) String() string {
	if t < TierRoutine || int(t) >= len(tierNames) {
		return fmt.Sprintf("tier(%d)", int(t))
	}
	return tierNames[t]
}

// ParseTier reads a tier's name.
func ParseTier(s string) (Tier, bool) {
	i := slices.Index(tierNames[:], strings.ToLower(strings.TrimSpace(s)))
	if i < 0 {
		return TierRoutine, false
	}
	return Tier(i), true
}

// MarshalText writes the tier's name.
func (t Tier) MarshalText() ([]byte, error) { return []byte(t.String()), nil }

// UnmarshalText reads a tier's name.
func (t *Tier) UnmarshalText(b []byte) error {
	v, ok := ParseTier(string(b))
	if !ok {
		return fmt.Errorf("policy: unknown tier %q", b)
	}
	*t = v
	return nil
}

// Security reports whether the tier is above routine.
func (t Tier) Security() bool { return t > TierRoutine }

// Priority is the tier's Renovate prPriority: higher is processed first.
// Routine is 0, Renovate's default.
func (t Tier) Priority() int { return int(t) * 10 }

// SeverityTier is the tier of a fix of an advisory at s, known
// exploited or not.
func SeverityTier(s findings.Severity, kev bool) Tier {
	if kev {
		return TierKEV
	}
	switch s {
	case findings.SeverityCritical:
		return TierCritical
	case findings.SeverityHigh:
		return TierHigh
	case findings.SeverityMedium:
		return TierMedium
	default:
		return TierLow
	}
}

// Mode is what a policy does (DESIGN-0010 § Modes).
type Mode string

// The four modes.
const (
	// ModeOff does nothing; Renovate behaves as configured.
	ModeOff Mode = "off"
	// ModeAnnotate is DESIGN-0009 only.
	ModeAnnotate Mode = "annotate"
	// ModePrioritize sets prPriority by tier.
	ModePrioritize Mode = "prioritize"
	// ModeGate fills slots by tier and holds the rest for approval.
	ModeGate Mode = "gate"
)

// Modes are the modes' names.
func Modes() []string {
	return []string{string(ModeOff), string(ModeAnnotate), string(ModePrioritize), string(ModeGate)}
}

// Renovate's own alerts (DESIGN-0010 § Renovate's own alerts).
const (
	// AlertsKeep leaves vulnerabilityAlerts and osvVulnerabilityAlerts as
	// the repository set them; their pull requests count against slots.
	AlertsKeep = "keep"
	// AlertsDisable forces both off.
	AlertsDisable = "disable"
)

// Fallback reasons: why a run fell back to annotate (DESIGN-0010 §
// Failing open).
const (
	FallbackStoreUnreachable = "store-unreachable"
	FallbackFindingsStale    = "findings-stale"
	FallbackDBStale          = "db-stale"
	FallbackRuleCap          = "rule-cap"
)

// FallbackReasons are the four, in the design's order.
func FallbackReasons() []string {
	return []string{FallbackStoreUnreachable, FallbackFindingsStale, FallbackDBStale, FallbackRuleCap}
}

// How a released entry got its place.
const (
	// ViaOpen is a branch with an open pull request: it keeps its slot.
	ViaOpen = "open"
	// ViaSlot is a free slot.
	ViaSlot = "slot"
	// ViaOverflow is a kev or critical fix beyond the slot count.
	ViaOverflow = "overflow"
	// ViaPriority is prioritize mode: ordered, not gated.
	ViaPriority = "priority"
)

// Why a held entry waits.
const (
	// HeldNoSlot waits for a slot.
	HeldNoSlot = "no-slot"
	// HeldOverflowFull is a kev or critical fix with the overflow spent.
	HeldOverflowFull = "overflow-full"
	// HeldIntroduces would introduce a finding at or above its tier and
	// is left for a person (introduces_demote).
	HeldIntroduces = "introduces"
	// HeldNoMatcher has an upgrade boopd cannot write a rule for yet
	// (recorded before the values the matchers need).
	HeldNoMatcher = "no-matcher"
)

// Settings are a policy's numbers (DESIGN-0010 § boopd.hcl).
type Settings struct {
	// Slots is the most open pull requests the policy plans for.
	Slots int
	// ReservedRoutine slots are kept for routine updates.
	ReservedRoutine int
	// Overflow is how far kev and critical fixes may exceed Slots.
	Overflow int
	// MinTier is the lowest tier released as security; below it a fix
	// competes as routine.
	MinTier Tier
	// EPSSPromote promotes an update fixing an advisory with an EPSS
	// score at or above it by one tier; 0 promotes nothing.
	EPSSPromote float64
	// IntroducesDemote holds an update that introduces a finding at or
	// above the tier it fixes.
	IntroducesDemote bool
}

// Fix is one advisory a candidate fixes, or introduces.
type Fix struct {
	AdvisoryID string
	Severity   findings.Severity
	KEV        bool
	// EPSS is the advisory's score; 0 when unknown.
	EPSS float64
	// FirstSeen is when the repository's oldest open finding of the
	// advisory was first seen; zero when unknown.
	FirstSeen time.Time
}

// Candidate is one branch Renovate proposes, with what its upgrades fix
// and introduce. A branch is released whole: Renovate releases a branch
// only when every upgrade in it is (INV-0007).
type Candidate struct {
	Branch string
	// Fixes and Introduces are the union over the branch's upgrades.
	Fixes      []Fix
	Introduces []Fix
	// DashboardSeen is when the Dependency Dashboard first listed the
	// branch; zero when unknown.
	DashboardSeen time.Time
	// Open is set when the branch has an open pull request.
	Open bool
	// Alert is a Renovate vulnerability-alert branch.
	Alert bool
	// Unmatchable is set when an upgrade lacks what its rule's matchers
	// need, so no rule can release the branch.
	Unmatchable bool
}

// Entry is one candidate's place in a plan, as policy.planned records
// it and the API shows it.
type Entry struct {
	Branch string `json:"branch"`
	Tier   Tier   `json:"tier"`
	// Advisories are the advisories the branch fixes, most severe first.
	Advisories []string `json:"advisories,omitempty"`
	// Via is how a released entry got its place; Reason is why a held
	// one waits.
	Via    string `json:"via,omitempty"`
	Reason string `json:"reason,omitempty"`
	// Ahead is, for a held entry waiting for a slot, how many wait
	// ahead of it in its tier.
	Ahead int `json:"ahead,omitempty"`
}

// Plan is a gate decision: the release set and the held queue.
type Plan struct {
	Slots    int `json:"slots"`
	Reserved int `json:"reserved"`
	Overflow int `json:"overflow"`
	// Open is the branches with an open pull request; OpenSecurity those
	// of them in a security tier or raised by Renovate's alerts.
	Open         int `json:"open"`
	OpenSecurity int `json:"open_security"`
	// Free is the slots left after the release set.
	Free int `json:"free"`
	// Released holds or was granted a slot, open ones first; Held is the
	// rest, in release order.
	Released []Entry `json:"released"`
	Held     []Entry `json:"held"`
}

// MarshalJSON keeps an empty list a list.
func (p *Plan) MarshalJSON() ([]byte, error) {
	type plain Plan
	q := plain(*p)
	if q.Released == nil {
		q.Released = []Entry{}
	}
	if q.Held == nil {
		q.Held = []Entry{}
	}
	return json.Marshal(q)
}

// ReleasedBranches is the release set's branches that have no open pull
// request yet: the ones a run's rules must release.
func (p *Plan) ReleasedBranches() []string {
	var out []string
	for i := range p.Released {
		if p.Released[i].Via != ViaOpen {
			out = append(out, p.Released[i].Branch)
		}
	}
	return out
}

// ranked is a candidate with its tier and order.
type ranked struct {
	c       *Candidate
	tier    Tier
	demoted bool
	oldest  time.Time
}

// TierOf is c's tier under s: the highest it fixes, kev on top, promoted
// one tier by an EPSS score at or above EPSSPromote, and routine below
// MinTier. demoted is set when IntroducesDemote holds it: it introduces
// a finding at or above that tier.
func TierOf(c *Candidate, s *Settings) (tier Tier, demoted bool) {
	promote := false
	for i := range c.Fixes {
		f := &c.Fixes[i]
		tier = max(tier, SeverityTier(f.Severity, f.KEV))
		promote = promote || (s.EPSSPromote > 0 && f.EPSS >= s.EPSSPromote)
	}
	if promote && tier.Security() && tier < TierKEV {
		tier++
	}
	if tier.Security() && tier < max(s.MinTier, TierLow) {
		return TierRoutine, false
	}
	if !tier.Security() || !s.IntroducesDemote {
		return tier, false
	}
	for i := range c.Introduces {
		if SeverityTier(c.Introduces[i].Severity, c.Introduces[i].KEV) >= tier {
			return tier, true
		}
	}
	return tier, false
}

// rank orders candidates: the higher tier first; inside a tier the
// oldest finding first, then the dashboard item first seen, then the
// branch name. Unknown times sort last.
func rank(cands []Candidate, s *Settings) []ranked {
	out := make([]ranked, len(cands))
	for i := range cands {
		c := &cands[i]
		t, d := TierOf(c, s)
		r := ranked{c: c, tier: t, demoted: d}
		for j := range c.Fixes {
			if fs := c.Fixes[j].FirstSeen; !fs.IsZero() && (r.oldest.IsZero() || fs.Before(r.oldest)) {
				r.oldest = fs
			}
		}
		out[i] = r
	}
	slices.SortStableFunc(out, func(a, b ranked) int {
		return cmp.Or(
			cmp.Compare(b.tier, a.tier),
			compareTime(a.oldest, b.oldest),
			compareTime(a.c.DashboardSeen, b.c.DashboardSeen),
			strings.Compare(a.c.Branch, b.c.Branch),
		)
	})
	return out
}

// compareTime orders a before b, a zero time last.
func compareTime(a, b time.Time) int {
	switch {
	case a.Equal(b):
		return 0
	case a.IsZero():
		return 1
	case b.IsZero():
		return -1
	}
	return a.Compare(b)
}

// entry is r as a plan entry.
func (r *ranked) entry() Entry {
	return Entry{Branch: r.c.Branch, Tier: r.tier, Advisories: advisories(r.c.Fixes)}
}

// advisories are fixes' identifiers, most severe first, without
// duplicates.
func advisories(fixes []Fix) []string {
	fs := slices.Clone(fixes)
	slices.SortFunc(fs, func(a, b Fix) int {
		return cmp.Or(
			cmp.Compare(SeverityTier(b.Severity, b.KEV), SeverityTier(a.Severity, a.KEV)),
			strings.Compare(a.AdvisoryID, b.AdvisoryID),
		)
	})
	var out []string
	for i := range fs {
		if id := fs[i].AdvisoryID; id != "" && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// Decide is gate mode (DESIGN-0010 § Slots in gate mode). Every branch
// with an open pull request keeps its slot. Security candidates fill up
// to Slots - ReservedRoutine minus the open security pull requests, the
// highest tier first (the cascade); routine candidates fill what is
// left of the free slots; then kev and critical candidates still
// waiting take the overflow, up to Slots + Overflow open in all. A
// candidate introduce_demote holds, or one no rule can release, is held
// with its reason and takes no slot.
func Decide(cands []Candidate, s *Settings) Plan {
	p := Plan{Slots: s.Slots, Reserved: s.ReservedRoutine, Overflow: s.Overflow}
	order := rank(cands, s)
	d := decision{held: map[*ranked]string{}}
	for i := range order {
		d.classify(&p, &order[i])
	}
	free := max(0, s.Slots-p.Open)
	room := max(0, min(free, s.Slots-s.ReservedRoutine-p.OpenSecurity))
	released := 0
	var waiting []*ranked
	for _, r := range d.security {
		if released < room {
			p.release(r, ViaSlot)
			released++
			continue
		}
		waiting = append(waiting, r)
	}
	for _, r := range d.routine {
		if released < free {
			p.release(r, ViaSlot)
			released++
			continue
		}
		d.held[r] = HeldNoSlot
	}
	total := p.Open + released
	for _, r := range waiting {
		switch {
		case r.tier < TierCritical:
			d.held[r] = HeldNoSlot
		case total < s.Slots+s.Overflow:
			p.release(r, ViaOverflow)
			total++
		default:
			d.held[r] = HeldOverflowFull
		}
	}
	p.Free = max(0, s.Slots-total)
	p.Held = d.heldEntries(order)
	return p
}

// decision sorts ranked candidates for Decide.
type decision struct {
	security, routine []*ranked
	held              map[*ranked]string
}

// classify puts r in the release set when its branch is open, holds it
// when it is demoted or unmatchable, and otherwise queues it as security
// or routine.
func (d *decision) classify(p *Plan, r *ranked) {
	switch {
	case r.c.Open:
		p.release(r, ViaOpen)
		p.Open++
		if r.tier.Security() || r.c.Alert {
			p.OpenSecurity++
		}
	case r.demoted:
		d.held[r] = HeldIntroduces
	case r.c.Unmatchable:
		d.held[r] = HeldNoMatcher
	case r.tier.Security():
		d.security = append(d.security, r)
	default:
		d.routine = append(d.routine, r)
	}
}

// heldEntries are the held candidates in rank order, each waiting one
// with how many wait ahead of it in its tier.
func (d *decision) heldEntries(order []ranked) []Entry {
	var out []Entry
	ahead := map[Tier]int{}
	for i := range order {
		r := &order[i]
		reason, ok := d.held[r]
		if !ok {
			continue
		}
		e := r.entry()
		e.Reason = reason
		if reason == HeldNoSlot || reason == HeldOverflowFull {
			e.Ahead = ahead[r.tier]
			ahead[r.tier]++
		}
		out = append(out, e)
	}
	return out
}

func (p *Plan) release(r *ranked, via string) {
	e := r.entry()
	e.Via = via
	p.Released = append(p.Released, e)
}

// Prioritize is prioritize mode: every candidate in a security tier, in
// order, each to get its tier's prPriority. Nothing is held and no
// count changes. Candidates no rule can match, and those
// introduces_demote holds, are left out.
func Prioritize(cands []Candidate, s *Settings) []Entry {
	var out []Entry
	order := rank(cands, s)
	for i := range order {
		r := &order[i]
		if !r.tier.Security() || r.c.Unmatchable || r.demoted {
			continue
		}
		e := r.entry()
		e.Via = ViaPriority
		out = append(out, e)
	}
	return out
}
