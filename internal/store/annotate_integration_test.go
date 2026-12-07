//go:build integration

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

package store_test

import (
	"testing"

	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/store"
)

// The worker reads a repository's proposed updates with the values a
// generated rule matches by and the advisories each fixes; boopd-scan
// reads the recorded urgent fixes before a pass (IMPL-0007 13.2, 13.5).
func TestEffects_AnnotationUpdates(t *testing.T) {
	f := newEffectFixture(t)
	const repo, db = 501, "2026-12-05T06:20:24Z"
	on := ev(store.KindRepoOnboarded, "on/501", setupAt, repo, &store.Repository{V: 1, Owner: "acme", Slug: "acme/r501"})
	run := ev(store.KindRunFinished, "run/501", base, repo, &store.RunFinished{
		V: 1, RunID: "run-501", Owner: "acme", Slug: "acme/r501", StartedAt: base, FinishedAt: base, Outcome: store.RunSucceeded,
		Updates: []store.BranchUpdate{
			{
				Branch: "renovate/crypto", PRNumber: 3, PackageFile: "go.mod", PackageName: "golang.org/x/crypto",
				Manager: "gomod", Datasource: "go", UpdateType: "minor", FromVersion: "v0.31.0", ToVersion: "v0.35.0",
				CurrentValue: "v0.31.0", NewValue: "v0.35.0",
			},
			{
				Branch: "renovate/express", PackageFile: "package.json", PackageName: "express",
				Manager: "npm", Datasource: "npm", UpdateType: "minor", FromVersion: "4.0.0", ToVersion: "4.21.0",
				CurrentValue: "^4.0.0", NewValue: "^4.21.0",
			},
		},
	})
	if err := f.worker.Append(t.Context(), on, run); err != nil {
		t.Fatal(err)
	}
	seen := ev(store.KindFindingsSynced, "seen/501", base, repo, &store.FindingsSynced{
		V: 1, ScanID: "s", Source: "grype", ObservedAt: base, Full: true,
		Findings: []findings.Finding{cryptoFinding("fp-crypto")},
	})
	if err := f.scan.Append(t.Context(), seen); err != nil {
		t.Fatal(err)
	}
	adv := ev(store.KindAdvisoryUpdated, "adv/high", base, 0, &store.AdvisoryUpdated{
		V: 1, Source: "grype", ObservedAt: base,
		Advisories: []findings.Advisory{{ID: "CVE-2025-22869", Severity: findings.SeverityHigh}},
	})
	if err := f.scan.Append(t.Context(), adv); err != nil {
		t.Fatal(err)
	}
	if err := f.scan.RecordPurlMatches(t.Context(), db, base, map[string][]string{cryptoFrom: {"CVE-2025-22869"}, cryptoTo: nil}); err != nil {
		t.Fatal(err)
	}

	// Nothing recorded yet: no urgent fixes.
	if urgent, err := f.scan.RecordedUrgentFixes(t.Context(), repo); err != nil || len(urgent) != 0 {
		t.Fatalf("RecordedUrgentFixes before a pass = %v, %v", urgent, err)
	}
	f.pass(t, repo, db, base)

	got, err := f.worker.AnnotationUpdates(t.Context(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("AnnotationUpdates = %+v, want both updates", got)
	}
	crypto, express := got[0], got[1]
	if crypto.PackageName != "golang.org/x/crypto" || crypto.UpdateType != "minor" || crypto.CurrentVersion != "v0.31.0" ||
		crypto.CurrentValue != "v0.31.0" || crypto.NewValue != "v0.35.0" ||
		len(crypto.Fixes) != 1 || crypto.Fixes[0] != (effects.Fix{AdvisoryID: "CVE-2025-22869", Severity: findings.SeverityHigh}) {
		t.Errorf("crypto = %+v", crypto)
	}
	if express.PackageName != "express" || express.CurrentValue != "^4.0.0" || express.NewValue != "^4.21.0" || len(express.Fixes) != 0 {
		t.Errorf("express = %+v", express)
	}

	// A high fix is not urgent; once the advisory is known exploited it is.
	if urgent, err := f.scan.RecordedUrgentFixes(t.Context(), repo); err != nil || len(urgent) != 0 {
		t.Errorf("RecordedUrgentFixes of a high fix = %v, %v; want none", urgent, err)
	}
	kev := ev(store.KindAdvisoryUpdated, "adv/kev", base, 0, &store.AdvisoryUpdated{
		V: 1, Source: "grype", ObservedAt: base,
		Advisories: []findings.Advisory{{ID: "CVE-2025-22869", Severity: findings.SeverityHigh, KEV: true}},
	})
	if err := f.scan.Append(t.Context(), kev); err != nil {
		t.Fatal(err)
	}
	urgent, err := f.scan.RecordedUrgentFixes(t.Context(), repo)
	want := effects.UrgentKey{
		UpdateKey:  effects.UpdateKey{Branch: "renovate/crypto", PackageFile: "go.mod", PackageName: "golang.org/x/crypto"},
		AdvisoryID: "CVE-2025-22869",
	}
	if err != nil || len(urgent) != 1 || !urgent[want] {
		t.Errorf("RecordedUrgentFixes after KEV = %v, %v; want %+v", urgent, err, want)
	}
	if got, _ := f.worker.AnnotationUpdates(t.Context(), repo); len(got) == 0 || len(got[0].Fixes) != 1 || !got[0].Fixes[0].KEV {
		t.Errorf("AnnotationUpdates after KEV = %+v, want the fix known exploited", got)
	}
	in, _, err := f.scan.EffectInput(t.Context(), repo, db)
	if err != nil || !in.KEV["CVE-2025-22869"] {
		t.Errorf("EffectInput KEV = %v, %v", in.KEV, err)
	}
}
