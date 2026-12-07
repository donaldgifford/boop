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

package assess_test

import (
	"testing"
	"time"

	"github.com/donaldgifford/boop/internal/assess"
)

func TestVersionDistance(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, datasource, from, to string
		want                       assess.Distance
		ok                         bool
	}{
		{"npm patch", "npm", "4.17.20", "4.17.21", assess.Distance{Patches: 1}, true},
		{"npm minor resets patch", "npm", "1.2.9", "1.4.0", assess.Distance{Minors: 2}, true},
		{"npm major", "npm", "16.14.2", "18.2.0", assess.Distance{Majors: 2}, true},
		{"npm pre-release", "npm", "2.0.0-beta.1", "2.0.0", assess.Distance{Other: true}, true},
		{"go v prefix", "go", "v1.2.3", "v1.3.0", assess.Distance{Minors: 1}, true},
		{"go pseudo-version", "go", "v0.0.0-20230101000000-abcdef012345", "v0.1.0", assess.Distance{Minors: 1}, true},
		{"go incompatible", "go", "v2.0.0+incompatible", "v3.0.0+incompatible", assess.Distance{Majors: 1}, true},
		{"pypi release candidate", "pypi", "1.2rc1", "1.2", assess.Distance{Other: true}, true},
		{"pypi post release", "pypi", "2.31.0", "2.31.0.post1", assess.Distance{Other: true}, true},
		{"pypi short version", "pypi", "2.0", "2.1", assess.Distance{Minors: 1}, true},
		{"pypi epoch kept", "pypi", "1!2.0", "1!3.0", assess.Distance{Majors: 1}, true},
		{"pypi epoch change", "pypi", "2.0", "1!1.0", assess.Distance{}, false},
		{"pypi pinned value", "pypi", "==1.0.0", "==1.0.2", assess.Distance{Patches: 2}, true},
		{"maven qualifier", "maven", "5.3.20.RELEASE", "5.3.21.RELEASE", assess.Distance{Patches: 1}, true},
		{"maven snapshot to release", "maven", "1.0.0-SNAPSHOT", "1.0.0", assess.Distance{Other: true}, true},
		{"rubygems fourth part", "rubygems", "7.0.4.2", "7.0.4.3", assess.Distance{Other: true}, true},
		{"nuget four parts minor", "nuget", "6.0.0.0", "6.1.0.0", assess.Distance{Minors: 1}, true},
		{"docker variant", "docker", "1.25.3-alpine", "1.27.0-alpine", assess.Distance{Minors: 2}, true},
		{"docker variant change only", "docker", "1.25-alpine", "1.25-bookworm", assess.Distance{Other: true}, true},
		{"docker named tag", "docker", "bookworm", "trixie", assess.Distance{}, false},
		{"github action major tag", "github-tags", "v3", "v4", assess.Distance{Majors: 1}, true},
		{"calendar version", "docker", "2024.01.15", "2025.03.01", assess.Distance{Majors: 1}, true},
		{"downgrade", "npm", "2.0.0", "1.9.0", assess.Distance{Majors: -1}, true},
		{"digest pin", "docker", "1.25", "1.25", assess.Distance{}, true},
		{"empty", "npm", "", "1.0.0", assess.Distance{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, ok := assess.VersionDistance(tt.datasource, tt.from, tt.to)
			if ok != tt.ok || got != tt.want {
				t.Errorf("VersionDistance(%q, %q, %q) = %+v, %v; want %+v, %v", tt.datasource, tt.from, tt.to, got, ok, tt.want, tt.ok)
			}
		})
	}
}

func TestOlder(t *testing.T) {
	t.Parallel()
	tests := []struct {
		datasource, version, than string
		want                      bool
	}{
		{"npm", "4.17.20", "4.17.21", true},
		{"npm", "4.17.21", "4.17.21", false},
		{"npm", "5.0.0", "4.17.21", false},
		{"go", "v1.9.0", "v1.10.0", true},
		{"pypi", "1.2", "1.2.1", true},
		{"docker", "bookworm", "1.0", false},
	}
	for _, tt := range tests {
		if got := assess.Older(tt.datasource, tt.version, tt.than); got != tt.want {
			t.Errorf("Older(%q, %q, %q) = %v, want %v", tt.datasource, tt.version, tt.than, got, tt.want)
		}
	}
}

func TestDiffShape(t *testing.T) {
	t.Parallel()
	n := func(i int) *int { return &i }
	npm := func(file, typ, cur, next string) assess.ShapeUpdate {
		return assess.ShapeUpdate{Manager: "npm", PackageFile: file, UpdateType: typ, CurrentValue: cur, NewValue: next}
	}
	docker := assess.ShapeUpdate{Manager: "dockerfile", PackageFile: "Dockerfile", UpdateType: "minor", CurrentValue: "1.25", NewValue: "1.27"}
	tests := []struct {
		name    string
		updates []assess.ShapeUpdate
		changed *int
		want    string
	}{
		{"no count", []assess.ShapeUpdate{npm("package.json", "minor", "^1.0.0", "^1.1.0")}, nil, assess.ShapeUnknown},
		{"no updates", nil, n(2), assess.ShapeUnknown},
		{"manifest and lockfile", []assess.ShapeUpdate{npm("package.json", "minor", "^1.0.0", "^1.1.0")}, n(2), assess.ShapeManifestLockfile},
		{"lockfile only, value kept", []assess.ShapeUpdate{npm("package.json", "patch", "^1.0.0", "^1.0.0")}, n(1), assess.ShapeLockfile},
		{"lock file maintenance", []assess.ShapeUpdate{npm("package.json", "lockFileMaintenance", "", "")}, n(1), assess.ShapeLockfile},
		{"lock file maintenance touching more", []assess.ShapeUpdate{npm("package.json", "lockFileMaintenance", "", "")}, n(4), assess.ShapeOther},
		{"manifest only, no lockfile manager", []assess.ShapeUpdate{docker}, n(1), assess.ShapeManifest},
		{"manifest only, lockfile manager", []assess.ShapeUpdate{npm("package.json", "minor", "^1.0.0", "^1.1.0")}, n(1), assess.ShapeManifest},
		{"no lockfile manager, more files", []assess.ShapeUpdate{docker}, n(2), assess.ShapeOther},
		{"grouped across two manifests", []assess.ShapeUpdate{
			npm("a/package.json", "minor", "^1.0.0", "^1.1.0"), npm("b/package.json", "minor", "^1.0.0", "^1.1.0"),
		}, n(4), assess.ShapeManifestLockfile},
		{"generated files", []assess.ShapeUpdate{
			{Manager: "gomod", PackageFile: "go.mod", UpdateType: "minor", CurrentValue: "v1.2.0", NewValue: "v1.3.0"},
		}, n(40), assess.ShapeOther},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := assess.DiffShape(tt.updates, tt.changed); got != tt.want {
				t.Errorf("DiffShape = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestCIFromRollup(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"": assess.CINone, "SUCCESS": assess.CISuccess, "FAILURE": assess.CIFailure, "ERROR": assess.CIFailure,
		"PENDING": assess.CIPending, "EXPECTED": assess.CIPending, "SOMETHING": assess.CIUnknown,
	} {
		if got := assess.CIFromRollup(in); got != want {
			t.Errorf("CIFromRollup(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFleetOf(t *testing.T) {
	t.Parallel()
	at := func(d int) *time.Time { v := time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC); return &v }
	prs := []assess.FleetPR{
		{RepoID: 1, Number: 1, State: assess.StateOpen, OpenedAt: at(20)}, // the one assessed
		{RepoID: 2, Number: 4, State: assess.StateMerged, Outcome: assess.OutcomeClean},
		{RepoID: 2, Number: 9, State: assess.StateMerged, Outcome: assess.OutcomeReverted}, // same repository
		{RepoID: 3, Number: 2, State: assess.StateMerged, Outcome: assess.OutcomeFixedUp},
		{RepoID: 4, Number: 7, State: assess.StateClosed},
		{RepoID: 5, Number: 1, State: assess.StateOpen, OpenedAt: at(1)},
		{RepoID: 6, Number: 1, State: assess.StateOpen, OpenedAt: at(10)},
		{RepoID: 7, Number: 1, State: assess.StateOpen, OpenedAt: at(5)},
		{RepoID: 8, Number: 1, State: assess.StateOpen, OpenedAt: at(30)},
	}
	got := assess.FleetOf(prs, 1, 1)
	if got.Merged != 2 || got.Reverted != 1 || got.Closed != 1 || got.Open != 4 {
		t.Errorf("FleetOf = %+v, want 2 merged, 1 reverted, 1 closed, 4 open", got)
	}
	// Opened on the 1st, 5th, 10th and 30th: the lower middle is the 5th.
	if got.OpenSince == nil || !got.OpenSince.Equal(*at(5)) {
		t.Errorf("OpenSince = %v, want %v", got.OpenSince, at(5))
	}
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	if d := got.OpenDays(now); d == nil || *d != 10.5 {
		t.Errorf("OpenDays = %v, want 10.5", d)
	}
	if empty := assess.FleetOf(prs[:1], 1, 1); empty != (assess.Fleet{}) || empty.OpenDays(now) != nil {
		t.Errorf("FleetOf(only itself) = %+v, want zero", empty)
	}
}

func TestLead(t *testing.T) {
	t.Parallel()
	d := func(x assess.Distance) *assess.Distance { return &x }
	us := []assess.Update{
		{PackageName: "a", UpdateType: "patch", Distance: d(assess.Distance{Patches: 7})},
		{PackageName: "b", UpdateType: "minor", Distance: d(assess.Distance{Minors: 1})},
		{PackageName: "c", UpdateType: "minor", Distance: d(assess.Distance{Minors: 3})},
		{PackageName: "d", UpdateType: "digest"},
	}
	if got := assess.Lead(us); got != 2 {
		t.Errorf("Lead = %d, want 2 (the larger minor)", got)
	}
	if got := assess.Lead(nil); got != -1 {
		t.Errorf("Lead(nil) = %d, want -1", got)
	}
	tie := []assess.Update{{PackageName: "z", UpdateType: "patch"}, {PackageName: "m", UpdateType: "patch"}}
	if got := assess.Lead(tie); got != 1 {
		t.Errorf("Lead(tie) = %d, want 1 (first by name)", got)
	}
}

func TestSignalsDigest(t *testing.T) {
	t.Parallel()
	a := assess.Signals{DiffShape: assess.ShapeManifest, CI: assess.CISuccess}
	b := a
	if a.Digest() != b.Digest() || a.Digest() == "" {
		t.Fatal("equal signals must hash equal")
	}
	b.CI = assess.CIFailure
	if a.Digest() == b.Digest() {
		t.Error("a changed CI must change the digest")
	}
}
