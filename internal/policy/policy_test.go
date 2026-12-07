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

package policy_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/policy"
)

var t0 = time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

func fix(id string, s findings.Severity) policy.Fix {
	return policy.Fix{AdvisoryID: id, Severity: s}
}

func kev(id string) policy.Fix {
	return policy.Fix{AdvisoryID: id, Severity: findings.SeverityHigh, KEV: true}
}

func cand(branch string, fixes ...policy.Fix) policy.Candidate {
	return policy.Candidate{Branch: branch, Fixes: fixes}
}

func open(c policy.Candidate) policy.Candidate { //nolint:gocritic // a value in, a value out
	c.Open = true
	return c
}

func defaults() policy.Settings {
	return policy.Settings{Slots: 5, ReservedRoutine: 1, Overflow: 2, MinTier: policy.TierLow, EPSSPromote: 0.5, IntroducesDemote: true}
}

func TestTierOf(t *testing.T) {
	t.Parallel()
	s := defaults()
	high := s
	high.MinTier = policy.TierHigh
	off := s
	off.EPSSPromote, off.IntroducesDemote = 0, false
	tests := []struct {
		name        string
		c           policy.Candidate
		s           policy.Settings
		want        policy.Tier
		wantDemoted bool
	}{
		{name: "nothing is routine", c: cand("a"), s: s, want: policy.TierRoutine},
		{name: "unknown severity is low", c: cand("a", fix("X", findings.SeverityUnknown)), s: s, want: policy.TierLow},
		{name: "low", c: cand("a", fix("X", findings.SeverityLow)), s: s, want: policy.TierLow},
		{name: "medium", c: cand("a", fix("X", findings.SeverityMedium)), s: s, want: policy.TierMedium},
		{name: "high", c: cand("a", fix("X", findings.SeverityHigh)), s: s, want: policy.TierHigh},
		{name: "critical", c: cand("a", fix("X", findings.SeverityCritical)), s: s, want: policy.TierCritical},
		{name: "kev on top of severity", c: cand("a", fix("X", findings.SeverityCritical), kev("Y")), s: s, want: policy.TierKEV},
		{name: "the highest fix wins", c: cand("a", fix("X", findings.SeverityLow), fix("Y", findings.SeverityHigh)), s: s, want: policy.TierHigh},
		{
			name: "epss at the threshold promotes one tier",
			c:    cand("a", policy.Fix{AdvisoryID: "X", Severity: findings.SeverityHigh, EPSS: 0.5}), s: s, want: policy.TierCritical,
		},
		{
			name: "epss below the threshold does not",
			c:    cand("a", policy.Fix{AdvisoryID: "X", Severity: findings.SeverityHigh, EPSS: 0.49}), s: s, want: policy.TierHigh,
		},
		{
			name: "epss promotes critical to kev",
			c:    cand("a", policy.Fix{AdvisoryID: "X", Severity: findings.SeverityCritical, EPSS: 0.9}), s: s, want: policy.TierKEV,
		},
		{
			name: "epss promotion off",
			c:    cand("a", policy.Fix{AdvisoryID: "X", Severity: findings.SeverityHigh, EPSS: 0.9}), s: off, want: policy.TierHigh,
		},
		{name: "below min_tier competes as routine", c: cand("a", fix("X", findings.SeverityMedium)), s: high, want: policy.TierRoutine},
		{name: "at min_tier stays", c: cand("a", fix("X", findings.SeverityHigh)), s: high, want: policy.TierHigh},
		{
			name: "epss lifts a medium to min_tier high",
			c:    cand("a", policy.Fix{AdvisoryID: "X", Severity: findings.SeverityMedium, EPSS: 0.7}), s: high, want: policy.TierHigh,
		},
		{
			name: "introduces at its tier is demoted",
			c: policy.Candidate{
				Branch:     "a",
				Fixes:      []policy.Fix{fix("X", findings.SeverityHigh)},
				Introduces: []policy.Fix{fix("Y", findings.SeverityHigh)},
			},
			s:           s,
			want:        policy.TierHigh,
			wantDemoted: true,
		},
		{
			name: "introduces below its tier is not",
			c: policy.Candidate{
				Branch:     "a",
				Fixes:      []policy.Fix{fix("X", findings.SeverityHigh)},
				Introduces: []policy.Fix{fix("Y", findings.SeverityMedium)},
			},
			s:    s,
			want: policy.TierHigh,
		},
		{
			name: "introduces_demote off",
			c: policy.Candidate{
				Branch:     "a",
				Fixes:      []policy.Fix{fix("X", findings.SeverityHigh)},
				Introduces: []policy.Fix{fix("Y", findings.SeverityCritical)},
			},
			s:    off,
			want: policy.TierHigh,
		},
		{
			name: "a routine update that introduces is not demoted",
			c:    policy.Candidate{Branch: "a", Introduces: []policy.Fix{fix("Y", findings.SeverityCritical)}},
			s:    s, want: policy.TierRoutine,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, demoted := policy.TierOf(&tt.c, &tt.s)
			if got != tt.want || demoted != tt.wantDemoted {
				t.Errorf("TierOf = %v, %v; want %v, %v", got, demoted, tt.want, tt.wantDemoted)
			}
		})
	}
}

// summary is a plan as "branch:via" and "branch:reason:ahead" lists.
type summary struct {
	Released, Held []string
	Open, OpenSec  int
	Free           int
}

func summarize(p *policy.Plan) summary {
	s := summary{Open: p.Open, OpenSec: p.OpenSecurity, Free: p.Free}
	for _, e := range p.Released {
		s.Released = append(s.Released, e.Branch+":"+e.Via)
	}
	for _, e := range p.Held {
		h := e.Branch + ":" + e.Reason
		if e.Ahead > 0 {
			h += ":" + strings.Repeat("+", e.Ahead)
		}
		s.Held = append(s.Held, h)
	}
	return s
}

func TestDecide(t *testing.T) {
	t.Parallel()
	crit := func(b string) policy.Candidate { return cand(b, fix("C-"+b, findings.SeverityCritical)) }
	high := func(b string) policy.Candidate { return cand(b, fix("H-"+b, findings.SeverityHigh)) }
	med := func(b string) policy.Candidate { return cand(b, fix("M-"+b, findings.SeverityMedium)) }
	tests := []struct {
		name  string
		s     func(*policy.Settings)
		cands []policy.Candidate
		want  summary
	}{
		{
			name:  "nothing to do",
			cands: nil,
			want:  summary{Free: 5},
		},
		{
			name:  "fewer candidates than slots: security and routine all released",
			cands: []policy.Candidate{cand("r1"), high("h1"), cand("r2")},
			want:  summary{Released: []string{"h1:slot", "r1:slot", "r2:slot"}, Free: 2},
		},
		{
			name:  "the cascade: criticals, then highs, then the reserved routine slot",
			cands: []policy.Candidate{cand("r1"), cand("r2"), high("h1"), high("h2"), high("h3"), crit("c1"), crit("c2"), med("m1")},
			want: summary{
				Released: []string{"c1:slot", "c2:slot", "h1:slot", "h2:slot", "r1:slot"},
				Held:     []string{"h3:no-slot", "m1:no-slot", "r2:no-slot"},
			},
		},
		{
			name: "starvation: a security backlog never takes the reserved routine slot",
			cands: []policy.Candidate{
				high("h1"), high("h2"), high("h3"), high("h4"), high("h5"), high("h6"), cand("r1"),
			},
			want: summary{
				Released: []string{"h1:slot", "h2:slot", "h3:slot", "h4:slot", "r1:slot"},
				Held:     []string{"h5:no-slot", "h6:no-slot:+"},
			},
		},
		{
			name: "no routine candidate leaves the reserved slot free",
			cands: []policy.Candidate{
				high("h1"), high("h2"), high("h3"), high("h4"), high("h5"),
			},
			want: summary{Released: []string{"h1:slot", "h2:slot", "h3:slot", "h4:slot"}, Held: []string{"h5:no-slot"}, Free: 1},
		},
		{
			name: "open pull requests keep their slots and count by kind",
			cands: []policy.Candidate{
				open(high("oh1")), open(cand("or1")), open(cand("or2")), high("h1"), high("h2"), cand("r1"),
			},
			want: summary{
				Released: []string{"oh1:open", "or1:open", "or2:open", "h1:slot", "h2:slot"},
				Held:     []string{"r1:no-slot"},
				Open:     3, OpenSec: 1,
			},
		},
		{
			name: "open security fills the security share: routine still gets the free slot",
			cands: []policy.Candidate{
				open(high("oh1")), open(high("oh2")), open(high("oh3")), open(high("oh4")), high("h1"), cand("r1"),
			},
			want: summary{
				Released: []string{"oh1:open", "oh2:open", "oh3:open", "oh4:open", "r1:slot"},
				Held:     []string{"h1:no-slot"},
				Open:     4, OpenSec: 4,
			},
		},
		{
			name: "a full set of open routine pull requests cannot block a critical: overflow",
			cands: []policy.Candidate{
				open(cand("o1")), open(cand("o2")), open(cand("o3")), open(cand("o4")), open(cand("o5")),
				crit("c1"), cand("r1"), high("h1"),
			},
			want: summary{
				Released: []string{"o1:open", "o2:open", "o3:open", "o4:open", "o5:open", "c1:overflow"},
				Held:     []string{"h1:no-slot", "r1:no-slot"},
				Open:     5,
			},
		},
		{
			name: "overflow is bounded: beyond it the fix waits",
			cands: []policy.Candidate{
				open(cand("o1")), open(cand("o2")), open(cand("o3")), open(cand("o4")), open(cand("o5")),
				crit("c1"), crit("c2"), crit("c3"), cand("k1", kev("K1")),
			},
			want: summary{
				Released: []string{"o1:open", "o2:open", "o3:open", "o4:open", "o5:open", "k1:overflow", "c1:overflow"},
				Held:     []string{"c2:overflow-full", "c3:overflow-full:+"},
				Open:     5,
			},
		},
		{
			name: "overflow is not for highs",
			s:    func(s *policy.Settings) { s.Slots, s.ReservedRoutine = 2, 1 },
			cands: []policy.Candidate{
				open(high("oh1")), high("h1"), crit("c1"),
			},
			want: summary{
				Released: []string{"oh1:open", "c1:overflow"},
				Held:     []string{"h1:no-slot"},
				Open:     1, OpenSec: 1,
			},
		},
		{
			name:  "overflow 0 holds criticals too",
			s:     func(s *policy.Settings) { s.Slots, s.ReservedRoutine, s.Overflow = 1, 0, 0 },
			cands: []policy.Candidate{open(cand("o1")), crit("c1")},
			want:  summary{Released: []string{"o1:open"}, Held: []string{"c1:overflow-full"}, Open: 1},
		},
		{
			name:  "min_tier: a medium competes as routine",
			s:     func(s *policy.Settings) { s.Slots, s.MinTier = 2, policy.TierHigh },
			cands: []policy.Candidate{med("m1"), high("h1"), cand("r1")},
			want:  summary{Released: []string{"h1:slot", "m1:slot"}, Held: []string{"r1:no-slot"}},
		},
		{
			name:  "reserve 0: security may take every slot",
			s:     func(s *policy.Settings) { s.Slots, s.ReservedRoutine = 2, 0 },
			cands: []policy.Candidate{high("h1"), high("h2"), cand("r1")},
			want:  summary{Released: []string{"h1:slot", "h2:slot"}, Held: []string{"r1:no-slot"}},
		},
		{
			name: "introduces_demote and no-matcher are held and take no slot",
			cands: []policy.Candidate{
				{Branch: "d1", Fixes: []policy.Fix{fix("X", findings.SeverityHigh)}, Introduces: []policy.Fix{fix("Y", findings.SeverityHigh)}},
				{Branch: "u1", Fixes: []policy.Fix{fix("Z", findings.SeverityCritical)}, Unmatchable: true},
				high("h1"),
			},
			want: summary{Released: []string{"h1:slot"}, Held: []string{"u1:no-matcher", "d1:introduces"}, Free: 4},
		},
		{
			name: "renovate alert pull requests count as security",
			s:    func(s *policy.Settings) { s.Slots = 3 },
			cands: []policy.Candidate{
				{Branch: "renovate/npm-lodash-vulnerability", Open: true, Alert: true},
				{Branch: "renovate/npm-qs-vulnerability", Open: true, Alert: true},
				high("h1"), cand("r1"),
			},
			want: summary{
				Released: []string{"renovate/npm-lodash-vulnerability:open", "renovate/npm-qs-vulnerability:open", "r1:slot"},
				Held:     []string{"h1:no-slot"},
				Open:     2, OpenSec: 2,
			},
		},
		{
			name:  "more open than slots: nothing new but overflow",
			s:     func(s *policy.Settings) { s.Slots, s.Overflow = 1, 1 },
			cands: []policy.Candidate{open(cand("o1")), open(cand("o2")), crit("c1"), cand("r1")},
			want: summary{
				Released: []string{"o1:open", "o2:open"},
				Held:     []string{"c1:overflow-full", "r1:no-slot"},
				Open:     2,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := defaults()
			if tt.s != nil {
				tt.s(&s)
			}
			p := policy.Decide(tt.cands, &s)
			if diff := cmp.Diff(tt.want, summarize(&p)); diff != "" {
				t.Errorf("Decide (-want +got):\n%s", diff)
			}
			if limit := s.Slots + s.Overflow; p.Open+len(p.ReleasedBranches()) > max(limit, p.Open) {
				t.Errorf("release set %d + open %d exceeds slots + overflow %d", len(p.ReleasedBranches()), p.Open, limit)
			}
		})
	}
}

// TestDecide_Combinations runs every combination of open pull requests,
// candidates by tier, reserve, overflow and min_tier, and checks the
// invariants of DESIGN-0010 § Slots in gate mode.
func TestDecide_Combinations(t *testing.T) {
	t.Parallel()
	tiers := []func(string) policy.Candidate{
		func(b string) policy.Candidate { return cand(b) },
		func(b string) policy.Candidate { return cand(b, fix("L", findings.SeverityLow)) },
		func(b string) policy.Candidate { return cand(b, fix("M", findings.SeverityMedium)) },
		func(b string) policy.Candidate { return cand(b, fix("H", findings.SeverityHigh)) },
		func(b string) policy.Candidate { return cand(b, fix("C", findings.SeverityCritical)) },
		func(b string) policy.Candidate { return cand(b, kev("K")) },
	}
	n := 0
	for slots := 1; slots <= 4; slots++ {
		for reserved := 0; reserved < slots; reserved++ {
			for overflow := 0; overflow <= 2; overflow++ {
				for minTier := policy.TierLow; minTier <= policy.TierKEV; minTier++ {
					for openRoutine := 0; openRoutine <= 3; openRoutine++ {
						for openSec := 0; openSec <= 3; openSec++ {
							for mix := range 1 << len(tiers) {
								s := policy.Settings{Slots: slots, ReservedRoutine: reserved, Overflow: overflow, MinTier: minTier}
								var cands []policy.Candidate
								for i := range openRoutine {
									cands = append(cands, open(cand("or"+string(rune('a'+i)))))
								}
								for i := range openSec {
									cands = append(cands, open(cand("os"+string(rune('a'+i)), fix("H", findings.SeverityHigh))))
								}
								for i, mk := range tiers {
									if mix&(1<<i) != 0 {
										cands = append(cands, mk("t"+string(rune('a'+i))+"1"), mk("t"+string(rune('a'+i))+"2"))
									}
								}
								checkInvariants(t, cands, &s)
								n++
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d combinations", n)
}

func checkInvariants(t *testing.T, cands []policy.Candidate, s *policy.Settings) {
	t.Helper()
	p := policy.Decide(cands, s)
	if len(p.Released)+len(p.Held) != len(cands) {
		t.Fatalf("%+v: %d released + %d held != %d candidates", s, len(p.Released), len(p.Held), len(cands))
	}
	var newSec, newRoutine, overflow int
	for _, e := range p.Released {
		switch {
		case e.Via == policy.ViaOpen:
		case e.Via == policy.ViaOverflow:
			overflow++
			if e.Tier < policy.TierCritical {
				t.Fatalf("%+v: %s took overflow at %v", s, e.Branch, e.Tier)
			}
		case e.Tier.Security():
			newSec++
		default:
			newRoutine++
		}
	}
	total := p.Open + newSec + newRoutine + overflow
	if newSec+newRoutine > max(0, s.Slots-p.Open) {
		t.Fatalf("%+v: %d released into %d free slots", s, newSec+newRoutine, s.Slots-p.Open)
	}
	if newSec > max(0, s.Slots-s.ReservedRoutine-p.OpenSecurity) {
		t.Fatalf("%+v: %d security releases above the security share", s, newSec)
	}
	if overflow > 0 && total > max(s.Slots+s.Overflow, p.Open) {
		t.Fatalf("%+v: %d open after overflow, above %d", s, total, s.Slots+s.Overflow)
	}
	// A held candidate of a higher tier than any released new
	// candidate would break the cascade, except a held kev or critical
	// past the overflow, and a routine one held for the reserve.
	for _, h := range p.Held {
		if h.Reason != policy.HeldNoSlot {
			continue
		}
		for _, r := range p.Released {
			if r.Via == policy.ViaSlot && r.Tier.Security() && h.Tier > r.Tier {
				t.Fatalf("%+v: %s (%v) held while %s (%v) released", s, h.Branch, h.Tier, r.Branch, r.Tier)
			}
		}
	}
	// Starvation: a routine candidate is released whenever a slot is free
	// and the reserve is not taken by open routine pull requests.
	routineWaiting := slices.ContainsFunc(p.Held, func(e policy.Entry) bool { return !e.Tier.Security() })
	if routineWaiting && newRoutine < max(0, min(s.ReservedRoutine-(p.Open-p.OpenSecurity), s.Slots-p.Open)) {
		t.Fatalf("%+v: routine starved: %d released, reserve %d, open %d (%d security)",
			s, newRoutine, s.ReservedRoutine, p.Open, p.OpenSecurity)
	}
}

func TestDecide_OrderInsideATier(t *testing.T) {
	t.Parallel()
	s := defaults()
	s.Slots, s.ReservedRoutine = 2, 0
	older := policy.Fix{AdvisoryID: "A", Severity: findings.SeverityHigh, FirstSeen: t0}
	newer := policy.Fix{AdvisoryID: "B", Severity: findings.SeverityHigh, FirstSeen: t0.Add(time.Hour)}
	cands := []policy.Candidate{
		{Branch: "z-unknown", Fixes: []policy.Fix{fix("C", findings.SeverityHigh)}},
		{Branch: "y-newer", Fixes: []policy.Fix{newer}},
		{Branch: "x-dash-late", Fixes: []policy.Fix{fix("D", findings.SeverityHigh)}, DashboardSeen: t0.Add(2 * time.Hour)},
		{Branch: "w-older", Fixes: []policy.Fix{older}},
		{Branch: "v-dash-early", Fixes: []policy.Fix{fix("E", findings.SeverityHigh)}, DashboardSeen: t0},
	}
	p := policy.Decide(cands, &s)
	got := summarize(&p)
	want := summary{
		Released: []string{"w-older:slot", "y-newer:slot"},
		Held:     []string{"v-dash-early:no-slot", "x-dash-late:no-slot:+", "z-unknown:no-slot:++"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("order (-want +got):\n%s", diff)
	}
}

func TestPrioritize(t *testing.T) {
	t.Parallel()
	s := defaults()
	cands := []policy.Candidate{
		cand("r1"),
		cand("h1", fix("H", findings.SeverityHigh)),
		cand("k1", kev("K")),
		{Branch: "u1", Fixes: []policy.Fix{fix("C", findings.SeverityCritical)}, Unmatchable: true},
		{Branch: "d1", Fixes: []policy.Fix{fix("X", findings.SeverityHigh)}, Introduces: []policy.Fix{fix("Y", findings.SeverityCritical)}},
	}
	got := policy.Prioritize(cands, &s)
	names := make([]string, 0, len(got))
	for _, e := range got {
		names = append(names, e.Branch+":"+e.Tier.String())
	}
	if want := []string{"k1:kev", "h1:high"}; !slices.Equal(names, want) {
		t.Errorf("Prioritize = %v, want %v", names, want)
	}
}

func TestTier_TextAndPriority(t *testing.T) {
	t.Parallel()
	for i, name := range policy.TierNames() {
		tr, ok := policy.ParseTier(name)
		if !ok || int(tr) != i || tr.String() != name {
			t.Errorf("ParseTier(%q) = %v, %v", name, tr, ok)
		}
	}
	if _, ok := policy.ParseTier("severe"); ok {
		t.Error("ParseTier(severe) ok")
	}
	if policy.TierKEV.Priority() <= policy.TierCritical.Priority() || policy.TierRoutine.Priority() != 0 {
		t.Error("priorities do not follow the tiers")
	}
	b, err := json.Marshal(&policy.Plan{Slots: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"released":[]`) || !strings.Contains(string(b), `"held":[]`) {
		t.Errorf("empty plan = %s, want empty lists", b)
	}
	var e policy.Entry
	if err := json.Unmarshal([]byte(`{"branch":"b","tier":"critical"}`), &e); err != nil || e.Tier != policy.TierCritical {
		t.Errorf("Entry = %+v, %v", e, err)
	}
}
