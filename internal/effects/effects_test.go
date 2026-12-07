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
	cryptoBase = "pkg:golang/golang.org/x/crypto"
	crypto31   = cryptoBase + "@v0.31.0"
	crypto35   = cryptoBase + "@v0.35.0"
	textBase   = "pkg:golang/golang.org/x/text"
	text35     = textBase + "@v0.3.5"
	text38     = textBase + "@v0.3.8"
)

func key(branch, name string) effects.UpdateKey {
	return effects.UpdateKey{Branch: branch, PackageFile: "go.mod", PackageName: name}
}

func update(branch, name, from, to string, pr int, state string) effects.Update {
	return effects.Update{UpdateKey: key(branch, name), PRNumber: pr, PRState: state, PurlFrom: from, PurlTo: to}
}

func vuln(fp, advisory, base, version string, fixed ...string) effects.Finding {
	return effects.Finding{Fingerprint: fp, AdvisoryID: advisory, PurlBase: base, Version: version, FixedVersions: fixed}
}

func TestCompute_SetArithmetic(t *testing.T) {
	t.Parallel()
	sev := map[string]findings.Severity{"CVE-1": findings.SeverityHigh, "CVE-2": findings.SeverityCritical}
	tests := []struct {
		name     string
		updates  []effects.Update
		findings []effects.Finding
		matches  map[string][]string
		canon    map[string]string
		want     []effects.Effect
		states   []effects.UpdateState
	}{
		{
			name:     "fixes: the to side drops an advisory the repository reports",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 1, "open")},
			findings: []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0")},
			matches:  map[string][]string{crypto31: {"CVE-1"}, crypto35: {}},
			want: []effects.Effect{
				{UpdateKey: key("renovate/crypto", "golang.org/x/crypto"), AdvisoryID: "CVE-1", Kind: effects.Fixes, Severity: findings.SeverityHigh},
			},
		},
		{
			name:    "fixes-unreported: no open finding of it",
			updates: []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 1, "open")},
			matches: map[string][]string{crypto31: {"CVE-1"}, crypto35: {}},
			want: []effects.Effect{
				{
					UpdateKey:  key("renovate/crypto", "golang.org/x/crypto"),
					AdvisoryID: "CVE-1",
					Kind:       effects.FixesUnreported,
					Severity:   findings.SeverityHigh,
				},
			},
		},
		{
			name:     "a finding at another version is not this update's",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 1, "open")},
			findings: []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.30.0", "v0.35.0")},
			matches:  map[string][]string{crypto31: {"CVE-1"}, crypto35: {}},
			want: []effects.Effect{
				{
					UpdateKey:  key("renovate/crypto", "golang.org/x/crypto"),
					AdvisoryID: "CVE-1",
					Kind:       effects.FixesUnreported,
					Severity:   findings.SeverityHigh,
				},
			},
		},
		{
			name:     "introduces and remains: the to version has one more",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 0, "")},
			findings: []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.31.0")},
			matches:  map[string][]string{crypto31: {"CVE-1"}, crypto35: {"CVE-1", "CVE-2"}},
			want: []effects.Effect{
				{
					UpdateKey:  key("renovate/crypto", "golang.org/x/crypto"),
					AdvisoryID: "CVE-1",
					Kind:       effects.Remains,
					Severity:   findings.SeverityHigh,
				},
				{
					UpdateKey:  key("renovate/crypto", "golang.org/x/crypto"),
					AdvisoryID: "CVE-2",
					Kind:       effects.Introduces,
					Severity:   findings.SeverityCritical,
				},
			},
		},
		{
			name:     "an alias meets the finding's identifier",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 1, "open")},
			findings: []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.31.0")},
			matches:  map[string][]string{crypto31: {"GHSA-aaaa-bbbb-cccc"}, crypto35: {}},
			canon:    map[string]string{"GHSA-aaaa-bbbb-cccc": "CVE-1"},
			want: []effects.Effect{
				{UpdateKey: key("renovate/crypto", "golang.org/x/crypto"), AdvisoryID: "CVE-1", Kind: effects.Fixes, Severity: findings.SeverityHigh},
			},
		},
		{
			name: "a grouped branch: each upgrade has its own effect",
			updates: []effects.Update{
				update("renovate/x", "golang.org/x/crypto", crypto31, crypto35, 7, "open"),
				update("renovate/x", "golang.org/x/text", text35, text38, 7, "open"),
			},
			findings: []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.31.0"), vuln("fp2", "CVE-3", textBase, "v0.3.5")},
			matches:  map[string][]string{crypto31: {"CVE-1"}, crypto35: {}, text35: {"CVE-3"}, text38: {}},
			want: []effects.Effect{
				{UpdateKey: key("renovate/x", "golang.org/x/crypto"), AdvisoryID: "CVE-1", Kind: effects.Fixes, Severity: findings.SeverityHigh},
				{UpdateKey: key("renovate/x", "golang.org/x/text"), AdvisoryID: "CVE-3", Kind: effects.Fixes, Severity: findings.SeverityUnknown},
			},
		},
		{
			name: "unknown: no purl, an image, or not matched",
			updates: []effects.Update{
				update("renovate/a", "a", "", crypto35, 1, "open"),
				update("renovate/b", "nginx", "pkg:docker/nginx@1.27", "pkg:docker/nginx@1.29", 2, "open"),
				update("renovate/c", "golang.org/x/crypto", crypto31, crypto35, 3, "open"),
			},
			matches: map[string][]string{crypto31: {"CVE-1"}},
			states: []effects.UpdateState{
				{UpdateKey: key("renovate/a", "a"), State: effects.Unknown},
				{UpdateKey: key("renovate/b", "nginx"), State: effects.Unknown},
				{UpdateKey: key("renovate/c", "golang.org/x/crypto"), State: effects.Unknown},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := effects.Compute(&effects.Input{
				Updates: tt.updates, Findings: tt.findings, Matches: tt.matches, Canonical: tt.canon, Severity: sev,
			})
			if diff := cmp.Diff(tt.want, res.Effects); diff != "" {
				t.Errorf("effects (-want +got):\n%s", diff)
			}
			if tt.states != nil {
				if diff := cmp.Diff(tt.states, res.Updates); diff != "" {
					t.Errorf("states (-want +got):\n%s", diff)
				}
			}
		})
	}
}

// TestCompute_Buckets is one fixture per bucket (IMPL-0007 12.9).
func TestCompute_Buckets(t *testing.T) {
	t.Parallel()
	matches := map[string][]string{crypto31: {"CVE-1"}, crypto35: {}}
	tests := []struct {
		name     string
		updates  []effects.Update
		finding  effects.Finding
		want     effects.BucketName
		byBranch string
	}{
		{
			name:     "fixed-by-open-pr",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 12, "open")},
			finding:  vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0"),
			want:     effects.FixedByOpenPR,
			byBranch: "renovate/crypto",
		},
		{
			name:     "fixed-by-open-pr: a pull request the store has not seen",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 12, "")},
			finding:  vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0"),
			want:     effects.FixedByOpenPR,
			byBranch: "renovate/crypto",
		},
		{
			name:     "fixed-by-waiting-update",
			updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, 0, "")},
			finding:  vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0"),
			want:     effects.FixedByWaitingUpdate,
			byBranch: "renovate/crypto",
		},
		{
			name:    "fix-not-proposed",
			finding: vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0"),
			want:    effects.FixNotProposed,
		},
		{
			name:    "fix-not-proposed: the fix state says fixed",
			finding: effects.Finding{Fingerprint: "fp1", AdvisoryID: "CVE-1", PurlBase: cryptoBase, Version: "v0.31.0", FixState: "fixed"},
			want:    effects.FixNotProposed,
		},
		{
			name:    "no-fix",
			finding: vuln("fp1", "CVE-1", cryptoBase, "v0.31.0"),
			want:    effects.NoFix,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			res := effects.Compute(&effects.Input{Updates: tt.updates, Findings: []effects.Finding{tt.finding}, Matches: matches})
			want := []effects.Bucket{{Fingerprint: "fp1", Bucket: tt.want, FixedByBranch: tt.byBranch}}
			if diff := cmp.Diff(want, res.Buckets); diff != "" {
				t.Errorf("buckets (-want +got):\n%s", diff)
			}
			if res.Counts[tt.want] != 1 || len(res.Counts) != len(effects.Buckets) {
				t.Errorf("counts = %v", res.Counts)
			}
		})
	}
}

// TestCompute_BucketMoves follows one finding as its pull request
// opens, merges, and as another closes unmerged (IMPL-0007 12.9).
func TestCompute_BucketMoves(t *testing.T) {
	t.Parallel()
	f := []effects.Finding{vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0")}
	matches := map[string][]string{crypto31: {"CVE-1"}, crypto35: {}}
	steps := []struct {
		name string
		pr   int
		st   string
		want effects.BucketName
	}{
		{"waiting in the dashboard", 0, "", effects.FixedByWaitingUpdate},
		{"the pull request opens", 5, "open", effects.FixedByOpenPR},
		{"it merges: covered by nothing until the scan resolves the finding", 5, "merged", effects.FixNotProposed},
		{"closed unmerged", 5, "closed", effects.FixNotProposed},
	}
	for _, s := range steps {
		res := effects.Compute(&effects.Input{
			Updates:  []effects.Update{update("renovate/crypto", "golang.org/x/crypto", crypto31, crypto35, s.pr, s.st)},
			Findings: f, Matches: matches,
		})
		if got := res.Buckets[0].Bucket; got != s.want {
			t.Errorf("%s: bucket = %s, want %s", s.name, got, s.want)
		}
	}
}

func TestCompute_OpenPRWinsAndSourcesShareABucket(t *testing.T) {
	t.Parallel()
	res := effects.Compute(&effects.Input{
		Updates: []effects.Update{
			update("renovate/b-waiting", "golang.org/x/crypto", crypto31, crypto35, 0, ""),
			update("renovate/a-open", "golang.org/x/crypto", crypto31, crypto35, 9, "open"),
		},
		// Two sources, one issue: one bucket, and only grype's report
		// carries a fixed version.
		Findings: []effects.Finding{
			vuln("fp1", "CVE-1", cryptoBase, "v0.31.0"),
			vuln("fp1", "CVE-1", cryptoBase, "v0.31.0", "v0.35.0"),
		},
		Matches: map[string][]string{crypto31: {"CVE-1"}, crypto35: {}},
	})
	want := []effects.Bucket{{Fingerprint: "fp1", Bucket: effects.FixedByOpenPR, FixedByBranch: "renovate/a-open"}}
	if diff := cmp.Diff(want, res.Buckets); diff != "" {
		t.Errorf("buckets (-want +got):\n%s", diff)
	}
}

func TestMatchable(t *testing.T) {
	t.Parallel()
	for p, want := range map[string]bool{
		crypto31:                     true,
		cryptoBase:                   false,
		"":                           false,
		"pkg:docker/library/nginx@1": false,
		"pkg:oci/nginx@sha256%3Aabc": false,
		"pkg:npm/lodash@4.17.21":     true,
	} {
		if got := effects.Matchable(p); got != want {
			t.Errorf("Matchable(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestTallyAndDigest(t *testing.T) {
	t.Parallel()
	es := []effects.Effect{
		{UpdateKey: key("b", "x"), AdvisoryID: "CVE-1", Kind: effects.Fixes, Severity: findings.SeverityHigh},
		{UpdateKey: key("b", "y"), AdvisoryID: "CVE-1", Kind: effects.Fixes, Severity: findings.SeverityHigh},
		{UpdateKey: key("b", "y"), AdvisoryID: "CVE-2", Kind: effects.Fixes, Severity: findings.SeverityCritical},
		{UpdateKey: key("b", "y"), AdvisoryID: "CVE-3", Kind: effects.Introduces, Severity: findings.SeverityLow},
	}
	got := effects.Tally(es, effects.Fixes)
	if want := (effects.SeverityCounts{Critical: 1, High: 1}); got != want {
		t.Errorf("Tally = %+v, want %+v", got, want)
	}
	r, same := &effects.Result{Effects: es}, &effects.Result{Effects: append([]effects.Effect(nil), es...)}
	if r.Digest("v1") == r.Digest("v2") {
		t.Error("Digest must depend on the database")
	}
	if r.Digest("v1") != same.Digest("v1") {
		t.Error("Digest must be the same for the same effects")
	}
}
