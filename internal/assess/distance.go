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

// Package assess computes an update's assessment without a model
// (DESIGN-0011 § Signals, § Measuring it): the version distance per
// ecosystem, the shape of the diff, the fleet's history of the same
// update, and the outcome of a pull request once it is decided. It is
// pure: boopd-scan's ComputeSignals reads the facts from the store, and
// nothing here reaches the network. Versions are parsed only to count
// the majors, minors and patches between two of them and to tell an
// older version from a newer one; no version range is read.
package assess

import (
	"strconv"
	"strings"
	"unicode"
)

// Distance is how far an update moves: the change in the first version
// component that differs, majors before minors before patches. Only
// one of the three is set; a negative one is a downgrade. Other is a
// change past the patch: a fourth component, a pre-release or a suffix.
type Distance struct {
	Majors  int  `json:"majors"`
	Minors  int  `json:"minors"`
	Patches int  `json:"patches"`
	Other   bool `json:"other,omitempty"`
}

// Zero reports no change at all.
func (d Distance) Zero() bool { return d == Distance{} }

// size orders distances: any major beats any minor beats any patch.
func (d Distance) size() int {
	switch {
	case d.Majors != 0:
		return 3_000_000 + abs(d.Majors)
	case d.Minors != 0:
		return 2_000_000 + abs(d.Minors)
	case d.Patches != 0:
		return 1_000_000 + abs(d.Patches)
	case d.Other:
		return 1
	}
	return 0
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Version is a version as far as distance needs it: its numeric
// components, in order, and whatever follows them.
type Version struct {
	// Nums are the leading dot-separated numbers; a missing minor or
	// patch reads as zero.
	Nums []int
	// Suffix is the rest: a pre-release, a build, a docker tag's
	// variant ("-alpine"), a Python ".post1".
	Suffix string
	// Epoch is a Python epoch ("1!2.0"); zero elsewhere.
	Epoch int
}

func (v Version) num(i int) int {
	if i < len(v.Nums) {
		return v.Nums[i]
	}
	return 0
}

// ParseVersion reads v as datasource's ecosystem writes versions. The
// ecosystems differ in their prefixes and suffixes, not in their
// numbers: Go and GitHub tags carry a "v", Python an epoch and
// pre-releases without a separator ("1.2rc1"), Maven and Ruby a fourth
// component or a qualifier (".Final"), a Docker tag a variant
// ("1.25-alpine"). false when v has no leading number, as a Docker tag
// such as "bookworm" or a digest has none.
func ParseVersion(datasource, v string) (Version, bool) {
	s := strings.TrimSpace(v)
	// A pinned value as some managers write it: "==1.2.3", "=1.2.3".
	s = strings.TrimLeft(s, "=")
	var out Version
	if datasource == "pypi" {
		if i := strings.IndexByte(s, '!'); i > 0 {
			e, err := strconv.Atoi(s[:i])
			if err != nil {
				return Version{}, false
			}
			out.Epoch, s = e, s[i+1:]
		}
	}
	if len(s) > 1 && (s[0] == 'v' || s[0] == 'V') && unicode.IsDigit(rune(s[1])) {
		s = s[1:]
	}
	nums, rest, ok := leadingNumbers(s)
	if !ok {
		return Version{}, false
	}
	out.Nums, out.Suffix = nums, rest
	return out, true
}

// leadingNumbers reads s's dot-separated leading numbers and returns
// them with what follows; false when s starts with none.
func leadingNumbers(s string) ([]int, string, bool) {
	var nums []int
	for s != "" {
		n := 0
		for n < len(s) && isDigit(s[n]) {
			n++
		}
		if n == 0 {
			break
		}
		x, err := strconv.Atoi(s[:n])
		if err != nil {
			return nil, "", false
		}
		nums = append(nums, x)
		s = s[n:]
		// Another component only after a dot and a digit: "1.2.post1"
		// stops at "post1".
		if len(s) > 1 && s[0] == '.' && isDigit(s[1]) {
			s = s[1:]
			continue
		}
		break
	}
	return nums, s, len(nums) > 0
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

// Compare orders a and b by their numbers, component by component, a
// missing component reading as zero; 0 when the numbers are equal,
// whatever the suffixes say.
func Compare(a, b Version) int {
	if a.Epoch != b.Epoch {
		return sign(a.Epoch - b.Epoch)
	}
	for i := range max(len(a.Nums), len(b.Nums)) {
		if c := a.num(i) - b.num(i); c != 0 {
			return sign(c)
		}
	}
	return 0
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

// VersionDistance is the distance from one version to another in
// datasource's ecosystem; false when either does not parse, or for a
// Python epoch change, which no count describes.
func VersionDistance(datasource, from, to string) (Distance, bool) {
	f, ok := ParseVersion(datasource, from)
	if !ok {
		return Distance{}, false
	}
	t, ok := ParseVersion(datasource, to)
	if !ok || f.Epoch != t.Epoch {
		return Distance{}, false
	}
	var d Distance
	switch {
	case t.num(0) != f.num(0):
		d.Majors = t.num(0) - f.num(0)
	case t.num(1) != f.num(1):
		d.Minors = t.num(1) - f.num(1)
	case t.num(2) != f.num(2):
		d.Patches = t.num(2) - f.num(2)
	default:
		d.Other = Compare(f, t) != 0 || f.Suffix != t.Suffix
	}
	return d, true
}

// Older reports whether version is older than than in datasource's
// ecosystem; false when either does not parse.
func Older(datasource, version, than string) bool {
	v, ok := ParseVersion(datasource, version)
	if !ok {
		return false
	}
	t, ok := ParseVersion(datasource, than)
	if !ok {
		return false
	}
	return Compare(v, t) < 0
}
