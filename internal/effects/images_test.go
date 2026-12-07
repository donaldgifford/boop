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

package effects_test

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
)

const (
	zlib    = "pkg:deb/debian/zlib1g"
	libc    = "pkg:deb/debian/libc6"
	openssl = "pkg:deb/debian/openssl"
	gostd   = "pkg:golang/stdlib"
)

func m(advisory, component, version string, sev findings.Severity) effects.ImageMatch {
	return effects.ImageMatch{AdvisoryID: advisory, PurlBase: component, Version: version, Severity: sev}
}

// TestImageDiff is the keyed difference of DESIGN-0012 § The effect.
func TestImageDiff(t *testing.T) {
	t.Parallel()
	crit, high, low := findings.SeverityCritical, findings.SeverityHigh, findings.SeverityLow
	tests := []struct {
		name                       string
		from, to                   []effects.ImageMatch
		fixes, introduces, remains int
	}{
		{
			// The component is part of the key: an update can fix a CVE in
			// one package and leave it in another.
			name:  "one CVE in two components, one fixed",
			from:  []effects.ImageMatch{m("CVE-1", zlib, "1.2", crit), m("CVE-1", gostd, "1.22", crit)},
			to:    []effects.ImageMatch{m("CVE-1", gostd, "1.22", crit)},
			fixes: 1, remains: 1,
		},
		{
			name:  "a component removed",
			from:  []effects.ImageMatch{m("CVE-2", openssl, "3.0", high), m("CVE-3", libc, "2.36", low)},
			to:    []effects.ImageMatch{m("CVE-3", libc, "2.36", low)},
			fixes: 1, remains: 1,
		},
		{
			// No version is compared: a bump that keeps the advisory fixes
			// nothing.
			name:    "a version changed without fixing anything",
			from:    []effects.ImageMatch{m("CVE-3", libc, "2.36-1", low)},
			to:      []effects.ImageMatch{m("CVE-3", libc, "2.36-9", low)},
			remains: 1,
		},
		{
			name:       "a new advisory introduced",
			from:       nil,
			to:         []effects.ImageMatch{m("CVE-4", zlib, "1.3", high)},
			introduces: 1,
		},
		{
			name:  "a key twice on one side counts once",
			from:  []effects.ImageMatch{m("CVE-1", zlib, "1.2", crit), m("CVE-1", zlib, "1.2", crit)},
			fixes: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f, i, r := effects.ImageDiff(tt.from, tt.to)
			if len(f) != tt.fixes || len(i) != tt.introduces || len(r) != tt.remains {
				t.Errorf("ImageDiff = %d fixes, %d introduces, %d remains; want %d, %d, %d",
					len(f), len(i), len(r), tt.fixes, tt.introduces, tt.remains)
			}
		})
	}
}

// TestCompute_Images: an image update is one row per effect and
// severity with counts, the base-image share and what remains; equal
// digests are no change; a reason is unknown; and with no image input
// the update stays unknown as before (DESIGN-0012 § The effect, § When
// the effect is unknown).
func TestCompute_Images(t *testing.T) {
	t.Parallel()
	dk := effects.UpdateKey{Branch: "renovate/debian", PackageFile: "Dockerfile", PackageName: "debian"}
	pin := effects.UpdateKey{Branch: "renovate/pin", PackageFile: "Dockerfile", PackageName: "alpine"}
	chart := effects.UpdateKey{Branch: "renovate/chart", PackageFile: "kustomization.yaml", PackageName: "charts/x"}
	plain := effects.UpdateKey{Branch: "renovate/nginx", PackageFile: "compose.yaml", PackageName: "nginx"}
	crit, high, low := findings.SeverityCritical, findings.SeverityHigh, findings.SeverityLow
	in := &effects.Input{
		Updates: []effects.Update{
			{UpdateKey: dk, PurlFrom: "pkg:docker/library/debian@12", PurlTo: "pkg:docker/library/debian@12-slim"},
			{UpdateKey: pin, PurlFrom: "pkg:docker/library/alpine@3.22", PurlTo: "pkg:docker/library/alpine@3.22"},
			{UpdateKey: chart, PurlFrom: "pkg:docker/charts/x@1", PurlTo: "pkg:docker/charts/x@2"},
			{UpdateKey: plain, PurlFrom: "pkg:docker/library/nginx@1.30.0", PurlTo: "pkg:docker/library/nginx@1.31.10"},
		},
		Images: map[effects.UpdateKey]*effects.ImageUpdate{
			dk: {
				DigestFrom: "sha256:f", DigestTo: "sha256:t",
				From: []effects.ImageMatch{
					m("CVE-1", zlib, "1.2", crit), m("CVE-2", zlib, "1.2", crit), m("CVE-3", gostd, "1.22", high),
					m("CVE-4", libc, "2.36", low),
				},
				To: []effects.ImageMatch{m("CVE-4", libc, "2.36", low), m("CVE-5", openssl, "3.1", high)},
			},
			pin:   {DigestFrom: "sha256:a", DigestTo: "sha256:a"},
			chart: {Reason: effects.ReasonNotAnImage},
		},
	}
	res := effects.Compute(in)
	wantStates := []effects.UpdateState{
		{UpdateKey: chart, State: effects.Unknown, Subject: effects.SubjectImage, Reason: effects.ReasonNotAnImage},
		{UpdateKey: dk, State: effects.Known, Subject: effects.SubjectImage, DigestFrom: "sha256:f", DigestTo: "sha256:t"},
		{UpdateKey: plain, State: effects.Unknown},
		{UpdateKey: pin, State: effects.Known, Subject: effects.SubjectImage, DigestFrom: "sha256:a", DigestTo: "sha256:a"},
	}
	if d := cmp.Diff(wantStates, res.Updates); d != "" {
		t.Errorf("Updates (-want +got):\n%s", d)
	}
	img := effects.SubjectImage
	wantEffects := []effects.Effect{
		{UpdateKey: dk, Kind: effects.Fixes, Severity: crit, Subject: img, Count: 2, Base: 2},
		{UpdateKey: dk, Kind: effects.Fixes, Severity: high, Subject: img, Count: 1},
		{UpdateKey: dk, Kind: effects.Fixes, Severity: low, Subject: img, Remains: 1},
		{UpdateKey: dk, Kind: effects.Introduces, Severity: high, Subject: img, Count: 1, Base: 1},
	}
	if d := cmp.Diff(wantEffects, res.Effects); d != "" {
		t.Errorf("Effects (-want +got):\n%s", d)
	}
	tally := effects.TallyImage(res.Effects)
	if tally.Fixes.Total() != 3 || tally.FixesBase != 2 || tally.Remains.Total() != 1 || tally.Introduces.Total() != 1 {
		t.Errorf("TallyImage = %+v, want 3 fixes (2 in the base), 1 introduced, 1 remaining", tally)
	}
	// Image rows are not package advisories: Tally and urgent fixes skip
	// them (DESIGN-0012 § Image effects and policy tiers).
	if pkg := effects.Tally(res.Effects, effects.Fixes); pkg.Total() != 0 {
		n := pkg.Total()
		t.Errorf("Tally(fixes) = %d, want 0 package fixes", n)
	}
	if u := effects.UrgentFixes(res.Effects, nil); len(u) != 0 {
		t.Errorf("UrgentFixes = %v, want none from an image", u)
	}
}

// TestCompute_ImagesOffDigest: with no image input, the result and its
// digest are what they were before images, so turning images on or off
// is the only thing that changes a recorded pass.
func TestCompute_ImagesOffDigest(t *testing.T) {
	t.Parallel()
	k := effects.UpdateKey{Branch: "renovate/x", PackageFile: "go.mod", PackageName: "golang.org/x/crypto"}
	in := &effects.Input{
		Updates: []effects.Update{{UpdateKey: k, PurlFrom: crypto31, PurlTo: crypto35}},
		Matches: map[string][]string{crypto31: {"GHSA-1"}, crypto35: {}},
	}
	got := effects.Compute(in).Digest("db")
	in.Images = map[effects.UpdateKey]*effects.ImageUpdate{}
	if again := effects.Compute(in).Digest("db"); again != got {
		t.Errorf("digest with an empty image map = %s, want %s", again, got)
	}
}
