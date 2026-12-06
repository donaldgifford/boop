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

// Package effects computes what each proposed update does to a
// repository's findings (DESIGN-0009): the set arithmetic over the
// advisories a matcher found for both sides of the update, the
// narrowing of fixes to the repository's open findings, and the bucket
// of every open package finding. It is pure: the matcher (grype, run by
// boopd-scan over a file of purls) compares versions, and nothing here
// does. A version is only ever compared for equality, to tie a finding
// to the side of an update it is about.
//
// An image update (DESIGN-0012, images.go) is counted differently: its
// effect is the keyed difference of the two images' matches, by
// advisory and component, with no narrowing to findings. Its rows carry
// counts per severity, how many of them are in OS packages and what
// remains, and they set no rank and are never urgent. With no image
// inputs the effects and their digest are as before.
package effects

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
)

// Kind is what an update does to one advisory.
type Kind string

// The four effects (DESIGN-0009 § The effect of an update).
const (
	// Fixes is in V(from) but not V(to), and the repository has an open
	// finding of it at the update's from version.
	Fixes Kind = "fixes"
	// FixesUnreported is in V(from) but not V(to), with no open finding:
	// the matcher knows something the repository's scans did not.
	FixesUnreported Kind = "fixes-unreported"
	// Introduces is in V(to) but not V(from).
	Introduces Kind = "introduces"
	// Remains is in both.
	Remains Kind = "remains"
)

// State says whether an update's effect is known.
type State string

// The states of an update's effect.
const (
	// Known: both purls were matched at the pass's database.
	Known State = "known"
	// Unknown: a side has no purl, is an image (DESIGN-0012 computes
	// those), or was not matched.
	Unknown State = "unknown"
)

// BucketName is where an open finding stands (DESIGN-0009 § Buckets for
// a finding).
type BucketName string

// The four buckets.
const (
	// FixedByOpenPR: an update with an open pull request fixes it.
	FixedByOpenPR BucketName = "fixed-by-open-pr"
	// FixedByWaitingUpdate: an update without a pull request does
	// (dashboard approval, rate limit, schedule).
	FixedByWaitingUpdate BucketName = "fixed-by-waiting-update"
	// FixNotProposed: the finding has a fixed version and no update
	// covers it.
	FixNotProposed BucketName = "fix-not-proposed"
	// NoFix: the source reports no fixed version.
	NoFix BucketName = "no-fix"
)

// Buckets are the four, in order.
var Buckets = []BucketName{FixedByOpenPR, FixedByWaitingUpdate, FixNotProposed, NoFix}

// UpdateKey names one proposed update: the key of branch_updates.
type UpdateKey struct {
	Branch      string `json:"branch"`
	PackageFile string `json:"package_file"`
	PackageName string `json:"package_name"`
}

// Update is one proposed update of the repository.
type Update struct {
	UpdateKey
	// PRNumber is the branch's pull request, 0 for none yet.
	PRNumber int
	// PRState is the pull request's state as the store knows it: open,
	// closed or merged, or empty when the store has not seen it (then a
	// PRNumber counts as open).
	PRState string
	// PurlFrom and PurlTo are the canonical purls of both sides; empty
	// when the datasource has none.
	PurlFrom, PurlTo string
}

// Finding is one source's report of an open vulnerability finding with
// a package. The reports of one issue share a fingerprint.
type Finding struct {
	Fingerprint   string
	AdvisoryID    string
	PurlBase      string
	Version       string
	FixedVersions []string
	FixState      string
}

// Input is one repository's effect pass.
type Input struct {
	Updates  []Update
	Findings []Finding
	// Matches is the matcher's advisories per purl at the pass's
	// database. A purl missing from it was not matched; a purl matched
	// with none maps to an empty list.
	Matches map[string][]string
	// Canonical maps an advisory name to the store's identifier for it,
	// so a matcher's alias meets a finding's identifier; a name missing
	// from it is its own.
	Canonical map[string]string
	// Severity is each advisory's severity, by identifier; unknown when
	// missing.
	Severity map[string]findings.Severity
	// KEV is the advisories known to be exploited, by identifier. The
	// effects do not depend on it; RecordEffects reads it for urgent
	// fixes (IMPL-0007 13.5).
	KEV map[string]bool
	// Images is what the pass knows of each image update, by update
	// (DESIGN-0012); nil with security.images off, when an image update
	// is unknown as before.
	Images map[UpdateKey]*ImageUpdate
}

// Effect is what one update does to one advisory, or for an image
// update (Subject image, no advisory) how many matches of one severity
// it fixes or introduces.
type Effect struct {
	UpdateKey
	AdvisoryID string            `json:"advisory_id"`
	Kind       Kind              `json:"effect"`
	Severity   findings.Severity `json:"severity"`
	// Subject is empty for a package effect, as events before images
	// carry it.
	Subject Subject `json:"subject,omitempty"`
	// Count is an image row's matches; Base how many of them are in OS
	// packages; Remains, on a fixes row, the matches of that severity
	// both images have.
	Count   int `json:"count,omitempty"`
	Base    int `json:"base,omitempty"`
	Remains int `json:"remains,omitempty"`
}

// Image reports an image row.
func (e *Effect) Image() bool { return e.Subject == SubjectImage }

// UpdateState is whether one update's effect is known.
type UpdateState struct {
	UpdateKey
	State State `json:"state"`
	// Subject is SubjectImage for an image update; empty for a package.
	Subject Subject `json:"subject,omitempty"`
	// Reason says why an image update's effect is unknown.
	Reason Reason `json:"unknown_reason,omitempty"`
	// DigestFrom and DigestTo are the platform digests an image effect
	// was computed from.
	DigestFrom string `json:"digest_from,omitempty"`
	DigestTo   string `json:"digest_to,omitempty"`
}

// Bucket places one open issue, every source's report of it.
type Bucket struct {
	Fingerprint string     `json:"fingerprint"`
	Bucket      BucketName `json:"bucket"`
	// FixedByBranch is the branch that fixes it, for the first two
	// buckets.
	FixedByBranch string `json:"fixed_by_branch,omitempty"`
}

// Result is one repository's effects.
type Result struct {
	Updates []UpdateState
	Effects []Effect
	Buckets []Bucket
	// Counts is the open issues per bucket; every bucket is present.
	Counts map[BucketName]int
}

// Matchable reports whether a purl can be matched by a package matcher:
// it has a version and is not an image. An image's purl names the
// image, not its packages, so a purl matcher has nothing to compare
// (DESIGN-0009 § Limits).
func Matchable(p string) bool {
	if p == "" || strings.HasPrefix(p, "pkg:docker/") || strings.HasPrefix(p, "pkg:oci/") {
		return false
	}
	_, version, _ := purl.Base(p)
	return version != ""
}

// Compute is the effect of every update and the bucket of every issue.
func Compute(in *Input) *Result {
	res := &Result{Counts: make(map[BucketName]int, len(Buckets))}
	for _, b := range Buckets {
		res.Counts[b] = 0
	}
	reported := reportedSet(in.Findings)
	// covering is, per issue key (advisory, base, version), the updates
	// whose fixes include it.
	covering := make(map[issueKey][]*Update)
	for i := range in.Updates {
		u := &in.Updates[i]
		if iu, ok := in.Images[u.UpdateKey]; ok && iu != nil {
			st, es := computeImage(u.UpdateKey, iu)
			res.Updates = append(res.Updates, st)
			res.Effects = append(res.Effects, es...)
			continue
		}
		from, okFrom := in.advisories(u.PurlFrom)
		to, okTo := in.advisories(u.PurlTo)
		if !okFrom || !okTo {
			res.Updates = append(res.Updates, UpdateState{UpdateKey: u.UpdateKey, State: Unknown})
			continue
		}
		res.Updates = append(res.Updates, UpdateState{UpdateKey: u.UpdateKey, State: Known})
		base, version, _ := purl.Base(u.PurlFrom)
		for _, a := range sortedKeys(from) {
			k := issueKey{advisory: a, base: base, version: version}
			kind := Remains
			switch {
			case to[a]:
			case reported[k]:
				kind = Fixes
				covering[k] = append(covering[k], u)
			default:
				kind = FixesUnreported
			}
			res.Effects = append(res.Effects, in.effect(u, a, kind))
		}
		for _, a := range sortedKeys(to) {
			if !from[a] {
				res.Effects = append(res.Effects, in.effect(u, a, Introduces))
			}
		}
	}
	res.Buckets = buckets(in.Findings, covering)
	for i := range res.Buckets {
		res.Counts[res.Buckets[i].Bucket]++
	}
	sortResult(res)
	return res
}

// issueKey ties a finding to an update's from side.
type issueKey struct{ advisory, base, version string }

// reportedSet is every (advisory, base, version) an open finding
// reports.
func reportedSet(fs []Finding) map[issueKey]bool {
	out := make(map[issueKey]bool, len(fs))
	for i := range fs {
		f := &fs[i]
		if f.AdvisoryID != "" {
			out[issueKey{f.AdvisoryID, f.PurlBase, f.Version}] = true
		}
	}
	return out
}

// advisories is the canonical advisory set of a purl, false when the
// purl cannot be or was not matched.
func (in *Input) advisories(p string) (map[string]bool, bool) {
	if !Matchable(p) {
		return nil, false
	}
	ids, ok := in.Matches[p]
	if !ok {
		return nil, false
	}
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[in.canonical(id)] = true
	}
	return out, true
}

func (in *Input) canonical(id string) string {
	if c, ok := in.Canonical[id]; ok && c != "" {
		return c
	}
	return id
}

func (in *Input) effect(u *Update, advisory string, kind Kind) Effect {
	sev, ok := in.Severity[advisory]
	if !ok || sev == "" {
		sev = findings.SeverityUnknown
	}
	return Effect{UpdateKey: u.UpdateKey, AdvisoryID: advisory, Kind: kind, Severity: sev}
}

// buckets places every issue: the reports of one fingerprint together.
// An update with an open pull request (or one the store has not seen
// closed) wins over one without; a closed or merged pull request covers
// nothing, so a finding whose fixing pull request was closed unmerged
// falls back to fix-not-proposed, and one whose pull request merged
// stays there until the next scan resolves it.
func buckets(fs []Finding, covering map[issueKey][]*Update) []Bucket {
	issues, order := groupIssues(fs)
	out := make([]Bucket, 0, len(order))
	for _, fp := range order {
		is := issues[fp]
		open, waiting := coveringBranches(is.keys, covering)
		b := Bucket{Fingerprint: fp}
		switch {
		case open != "":
			b.Bucket, b.FixedByBranch = FixedByOpenPR, open
		case waiting != "":
			b.Bucket, b.FixedByBranch = FixedByWaitingUpdate, waiting
		case is.fixed:
			b.Bucket = FixNotProposed
		default:
			b.Bucket = NoFix
		}
		out = append(out, b)
	}
	return out
}

// issue is one fingerprint's reports: the keys they tie to an update's
// from side, and whether any source reports a fix.
type issue struct {
	keys  []issueKey
	fixed bool
}

// groupIssues gathers the reports by fingerprint, in first-seen order.
func groupIssues(fs []Finding) (map[string]*issue, []string) {
	byFP := make(map[string]*issue)
	var order []string
	for i := range fs {
		f := &fs[i]
		is, ok := byFP[f.Fingerprint]
		if !ok {
			is = &issue{}
			byFP[f.Fingerprint] = is
			order = append(order, f.Fingerprint)
		}
		if f.AdvisoryID != "" {
			is.keys = append(is.keys, issueKey{f.AdvisoryID, f.PurlBase, f.Version})
		}
		if len(f.FixedVersions) > 0 || f.FixState == string(findings.FixFixed) {
			is.fixed = true
		}
	}
	return byFP, order
}

// coveringBranches is the first branch, by name, with an open pull
// request that fixes one of keys, and the first without one.
func coveringBranches(keys []issueKey, covering map[issueKey][]*Update) (open, waiting string) {
	for _, k := range keys {
		for _, u := range covering[k] {
			switch {
			case u.PRNumber > 0 && (u.PRState == "" || u.PRState == "open"):
				open = minBranch(open, u.Branch)
			case u.PRNumber == 0:
				waiting = minBranch(waiting, u.Branch)
			}
		}
	}
	return open, waiting
}

func minBranch(cur, b string) string {
	if cur == "" || b < cur {
		return b
	}
	return cur
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func compareKey(a, b *UpdateKey) int {
	return cmp.Or(cmp.Compare(a.Branch, b.Branch), cmp.Compare(a.PackageFile, b.PackageFile),
		cmp.Compare(a.PackageName, b.PackageName))
}

func sortResult(r *Result) {
	slices.SortFunc(r.Updates, func(a, b UpdateState) int { return compareKey(&a.UpdateKey, &b.UpdateKey) })
	slices.SortFunc(r.Effects, func(a, b Effect) int {
		return cmp.Or(compareKey(&a.UpdateKey, &b.UpdateKey), cmp.Compare(a.Subject, b.Subject),
			cmp.Compare(a.AdvisoryID, b.AdvisoryID), cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(severityRank(a.Severity), severityRank(b.Severity)))
	})
	slices.SortFunc(r.Buckets, func(a, b Bucket) int { return cmp.Compare(a.Fingerprint, b.Fingerprint) })
}

// Digest identifies a result at a database build: a pass that computes
// the same digest as the last one applied changes nothing.
func (r *Result) Digest(dbVersion string) string {
	b, err := json.Marshal(struct {
		DB      string
		Updates []UpdateState
		Effects []Effect
		Buckets []Bucket
	}{dbVersion, r.Updates, r.Effects, r.Buckets})
	if err != nil {
		// The fields are strings; Marshal cannot fail on them.
		panic(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// SeverityCounts counts by severity, as the API reports fixes and
// introductions.
type SeverityCounts struct {
	Critical int `json:"critical"`
	High     int `json:"high"`
	Medium   int `json:"medium"`
	Low      int `json:"low"`
	Unknown  int `json:"unknown"`
}

// Add counts one advisory of severity s.
func (c *SeverityCounts) Add(s findings.Severity) {
	switch findings.ParseSeverity(string(s)) {
	case findings.SeverityCritical:
		c.Critical++
	case findings.SeverityHigh:
		c.High++
	case findings.SeverityMedium:
		c.Medium++
	case findings.SeverityLow:
		c.Low++
	default:
		c.Unknown++
	}
}

// Total is the sum.
func (c *SeverityCounts) Total() int { return c.Critical + c.High + c.Medium + c.Low + c.Unknown }

// Tally counts the distinct advisories of kind among the package
// effects, by severity: a grouped branch's effect is the union of its
// updates' (DESIGN-0009 § Limits). TallyImage counts the image rows.
func Tally(es []Effect, kind Kind) SeverityCounts {
	var out SeverityCounts
	seen := make(map[string]bool)
	for i := range es {
		e := &es[i]
		if e.Kind != kind || e.Image() || seen[e.AdvisoryID] {
			continue
		}
		seen[e.AdvisoryID] = true
		out.Add(e.Severity)
	}
	return out
}
