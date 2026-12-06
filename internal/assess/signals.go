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
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// The combined check conclusion of a pull request's head commit
// (DESIGN-0011 OQ3), as the reconcile reads it from GitHub's
// statusCheckRollup.
const (
	CISuccess = "success"
	CIFailure = "failure"
	CIPending = "pending"
	// CINone is a head commit with no checks and no statuses.
	CINone = "none"
	// CIUnknown is a pull request the reconcile has not read since it
	// learnt to.
	CIUnknown = "unknown"
)

// CIFromRollup is the conclusion for GitHub's StatusState: SUCCESS,
// FAILURE, ERROR, PENDING, EXPECTED; empty (no rollup) is none.
func CIFromRollup(state string) string {
	switch strings.ToUpper(state) {
	case "":
		return CINone
	case "SUCCESS":
		return CISuccess
	case "FAILURE", "ERROR":
		return CIFailure
	case "PENDING", "EXPECTED":
		return CIPending
	}
	return CIUnknown
}

// Update is one update on a pull request's branch with its own signals.
// Datasource, PackageName, From and To are the update's identity across
// the fleet: the same four in another repository are the same update.
type Update struct {
	PackageFile string    `json:"package_file"`
	PackageName string    `json:"package_name"`
	DepName     string    `json:"dep_name,omitempty"`
	Manager     string    `json:"manager"`
	Datasource  string    `json:"datasource"`
	UpdateType  string    `json:"update_type,omitempty"`
	From        string    `json:"from_version"`
	To          string    `json:"to_version"`
	PurlFrom    string    `json:"purl_from,omitempty"`
	PurlTo      string    `json:"purl_to,omitempty"`
	Distance    *Distance `json:"distance,omitempty"`
	Fleet       Fleet     `json:"fleet"`
}

// Key is the update's fleet identity.
func (u *Update) Key() UpdateKey {
	return UpdateKey{Datasource: u.Datasource, PackageName: u.PackageName, From: u.From, To: u.To}
}

// UpdateKey is an update's identity across the fleet. Its JSON is the
// subset of Update's that a stored update contains.
type UpdateKey struct {
	Datasource  string `json:"datasource"`
	PackageName string `json:"package_name"`
	From        string `json:"from_version"`
	To          string `json:"to_version"`
}

// Fleet is how the same update fared across the fleet (DESIGN-0011 §
// Signals): the repositories where a pull request carrying it merged,
// of those the ones where the merge was reverted or re-pinned, the ones
// where it was closed unmerged, and its pull requests still open with
// the median time they opened. A reader turns OpenSince into
// fleet_open_days at its own now, so the signal does not change every
// day.
type Fleet struct {
	Merged    int        `json:"merged"`
	Reverted  int        `json:"reverted"`
	Closed    int        `json:"closed"`
	Open      int        `json:"open"`
	OpenSince *time.Time `json:"open_since,omitempty"`
}

// OpenDays is fleet_open_days at now: the median age of the update's
// still-open pull requests, in days; nil with none open.
func (f *Fleet) OpenDays(now time.Time) *float64 {
	if f.OpenSince == nil {
		return nil
	}
	d := max(now.Sub(*f.OpenSince).Hours()/24, 0)
	d = float64(int(d*10)) / 10
	return &d
}

// PR states as the store records them.
const (
	StateOpen   = "open"
	StateMerged = "merged"
	StateClosed = "closed"
)

// FleetPR is one pull request that carries an update, as the fleet
// signal reads it.
type FleetPR struct {
	RepoID   int64
	Number   int
	State    string
	OpenedAt *time.Time
	// Outcome is its recorded outcome, if any.
	Outcome string
}

// FleetOf counts prs, leaving out the pull request (repoID, number)
// being assessed. Merged, Reverted and Closed count repositories;
// Open counts pull requests.
func FleetOf(prs []FleetPR, repoID int64, number int) Fleet {
	merged, reverted, closed := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	var open []time.Time
	var f Fleet
	for i := range prs {
		p := &prs[i]
		if p.RepoID == repoID && p.Number == number {
			continue
		}
		switch p.State {
		case StateMerged:
			merged[p.RepoID] = true
			if p.Outcome == OutcomeReverted {
				reverted[p.RepoID] = true
			}
		case StateClosed:
			closed[p.RepoID] = true
		case StateOpen:
			f.Open++
			if p.OpenedAt != nil {
				open = append(open, p.OpenedAt.UTC())
			}
		}
	}
	f.Merged, f.Reverted, f.Closed = len(merged), len(reverted), len(closed)
	if len(open) > 0 {
		slices.SortFunc(open, func(a, b time.Time) int { return a.Compare(b) })
		// The lower middle: an even count does not average two times.
		m := open[(len(open)-1)/2]
		f.OpenSince = &m
	}
	return f
}

// Signals are one pull request's computed signals (DESIGN-0011 §
// Signals). UpdateType, Distance and Fleet are the lead update's: the
// largest move on the branch. The model's classification is not here;
// it is keyed by update, not by pull request.
type Signals struct {
	UpdateType   string    `json:"update_type,omitempty"`
	Distance     *Distance `json:"distance,omitempty"`
	Additions    *int      `json:"additions,omitempty"`
	Deletions    *int      `json:"deletions,omitempty"`
	ChangedFiles *int      `json:"changed_files,omitempty"`
	DiffShape    string    `json:"diff_shape"`
	CI           string    `json:"ci"`
	Fleet        Fleet     `json:"fleet"`
	// Fixes and Introduces count the advisories the branch's updates fix
	// and introduce (DESIGN-0009); nil while its effect is unknown or
	// effects are off.
	Fixes      *int     `json:"fixes,omitempty"`
	Introduces *int     `json:"introduces,omitempty"`
	Updates    []Update `json:"updates"`
}

// Digest is a hash of s: a pass whose signals hash the same records
// nothing.
func (s *Signals) Digest() string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// typeRank orders update types for the lead update.
var typeRank = map[string]int{updateMajor: 5, "minor": 4, "patch": 3, "digest": 2, "pinDigest": 2, "pin": 1}

// Lead is the index of the largest update in us: by update type, then by
// distance, then by package name; -1 for none.
func Lead(us []Update) int {
	lead := -1
	for i := range us {
		if lead < 0 || compareUpdates(&us[i], &us[lead]) > 0 {
			lead = i
		}
	}
	return lead
}

func compareUpdates(a, b *Update) int {
	if c := cmp.Compare(typeRank[a.UpdateType], typeRank[b.UpdateType]); c != 0 {
		return c
	}
	if c := cmp.Compare(distanceSize(a.Distance), distanceSize(b.Distance)); c != 0 {
		return c
	}
	// The first by name leads a tie, so the lead is stable.
	return cmp.Compare(b.PackageName+"\x00"+b.PackageFile, a.PackageName+"\x00"+a.PackageFile)
}

func distanceSize(d *Distance) int {
	if d == nil {
		return -1
	}
	return d.size()
}

// SortUpdates orders us by package file and name, as stored.
func SortUpdates(us []Update) {
	slices.SortFunc(us, func(a, b Update) int {
		return cmp.Or(cmp.Compare(a.PackageFile, b.PackageFile), cmp.Compare(a.PackageName, b.PackageName))
	})
}
