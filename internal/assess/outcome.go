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

package assess

import (
	"time"
)

// The outcomes (DESIGN-0011 § Measuring it).
const (
	// OutcomeClean merged with no human commits on the branch, not
	// reverted or re-pinned within RevertWindow.
	OutcomeClean = "clean"
	// OutcomeFixedUp merged after human commits on the Renovate branch.
	OutcomeFixedUp = "fixed-up"
	// OutcomeReverted merged, then reverted or re-pinned within
	// RevertWindow.
	OutcomeReverted = "reverted"
	// OutcomeAbandoned closed unmerged, or open longer than
	// AbandonAfter.
	OutcomeAbandoned = "abandoned"
)

// The outcome windows.
const (
	// RevertWindow is how long after a merge a revert or re-pin counts.
	RevertWindow = 14 * 24 * time.Hour
	// AbandonAfter is how long a pull request stays open before it is
	// abandoned.
	AbandonAfter = 60 * 24 * time.Hour
)

// Actor types, as the store records an event's actor.
const actorBot = "bot"

// Push is one pr.synchronized event: a push to the pull request's
// branch.
type Push struct {
	Key string
	// Login and Type are the event's actor: who pushed.
	Login, Type string
	// Author is the pull request's author as the event recorded it,
	// empty for events from before it was recorded.
	Author string
}

// Human reports a push by someone other than the bot that opened the
// pull request. Without the author, any actor who is not a bot is.
func (p *Push) Human() bool {
	if p.Login == "" {
		return false
	}
	if p.Author != "" {
		return p.Login != p.Author
	}
	return p.Type != actorBot
}

// RunDependency is one dependency a run recorded.
type RunDependency struct {
	PackageFile string
	PackageName string
	// Version is the dependency's current version, or its current
	// value when Renovate gave no version.
	Version string
}

// RunUpdate is one update a run proposed.
type RunUpdate struct {
	PackageFile, PackageName, From, To string
}

// Run is one run.finished on the repository after the merge, with its
// report.
type Run struct {
	Key string
	// StartedAt is when the run started: one that started before the
	// merge read the branch from before it.
	StartedAt    time.Time
	Dependencies []RunDependency
	Updates      []RunUpdate
}

// OutcomeInput is what DecideOutcome reads of one pull request.
type OutcomeInput struct {
	State    string
	OpenedAt *time.Time
	MergedAt *time.Time
	ClosedAt *time.Time
	// StateKey is the event that recorded the pull request merged or
	// closed.
	StateKey string
	Pushes   []Push
	// Updates are the updates the pull request carried.
	Updates []Update
	// Runs are the repository's runs that finished in the RevertWindow
	// after the merge, oldest first.
	Runs []Run
	Now  time.Time
}

// Outcome is a pull request's outcome. Final is false while it can
// still change: a merge inside its RevertWindow, a pull request open
// past AbandonAfter. Evidence are the keys of the events it was decided
// from.
type Outcome struct {
	Outcome      string    `json:"outcome"`
	DecidedAt    time.Time `json:"decided_at"`
	Final        bool      `json:"final"`
	HumanCommits int       `json:"human_commits"`
	Evidence     []string  `json:"evidence,omitempty"`
}

// DecideOutcome is in's outcome; false while it has none: open for less
// than AbandonAfter, or merged or closed with no time to decide at.
func DecideOutcome(in *OutcomeInput) (Outcome, bool) {
	switch in.State {
	case StateOpen:
		if in.OpenedAt == nil || in.Now.Sub(*in.OpenedAt) < AbandonAfter {
			return Outcome{}, false
		}
		return Outcome{Outcome: OutcomeAbandoned, DecidedAt: in.OpenedAt.Add(AbandonAfter).UTC()}, true
	case StateClosed:
		at := in.ClosedAt
		if at == nil {
			return Outcome{}, false
		}
		return Outcome{Outcome: OutcomeAbandoned, DecidedAt: at.UTC(), Final: true, Evidence: keys(in.StateKey)}, true
	case StateMerged:
		return mergedOutcome(in)
	}
	return Outcome{}, false
}

func mergedOutcome(in *OutcomeInput) (Outcome, bool) {
	if in.MergedAt == nil {
		return Outcome{}, false
	}
	merged := in.MergedAt.UTC()
	out := Outcome{Outcome: OutcomeClean, DecidedAt: merged, Evidence: keys(in.StateKey)}
	for i := range in.Pushes {
		if p := &in.Pushes[i]; p.Human() {
			out.HumanCommits++
			out.Evidence = append(out.Evidence, p.Key)
		}
	}
	if run := revertedBy(in, merged); run != nil {
		out.Outcome, out.DecidedAt, out.Final = OutcomeReverted, run.StartedAt.UTC(), true
		out.Evidence = append(out.Evidence, run.Key)
		return out, true
	}
	if out.HumanCommits > 0 {
		out.Outcome = OutcomeFixedUp
	}
	out.Final = !in.Now.Before(merged.Add(RevertWindow))
	return out, true
}

// revertedBy is the first run inside the window that shows an update
// undone: its dependency back at the from version or older than the to
// version, or the same update proposed again.
func revertedBy(in *OutcomeInput, merged time.Time) *Run {
	end := merged.Add(RevertWindow)
	for i := range in.Runs {
		r := &in.Runs[i]
		if r.StartedAt.Before(merged) || r.StartedAt.After(end) {
			continue
		}
		for j := range in.Updates {
			if undone(&in.Updates[j], r) {
				return r
			}
		}
	}
	return nil
}

func undone(u *Update, r *Run) bool {
	if u.From == "" || u.To == "" || u.From == u.To {
		return false
	}
	for _, d := range r.Dependencies {
		if d.PackageFile != u.PackageFile || d.PackageName != u.PackageName || d.Version == "" {
			continue
		}
		if d.Version == u.From || Older(u.Datasource, d.Version, u.To) {
			return true
		}
	}
	for _, p := range r.Updates {
		if p.PackageFile == u.PackageFile && p.PackageName == u.PackageName && p.From == u.From && p.To == u.To {
			return true
		}
	}
	return false
}

func keys(k ...string) []string {
	var out []string
	for _, s := range k {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
