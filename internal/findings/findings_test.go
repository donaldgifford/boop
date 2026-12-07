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

package findings_test

import (
	"slices"
	"testing"

	"github.com/donaldgifford/boop/internal/findings"
)

func TestParseSeverity(t *testing.T) {
	t.Parallel()

	tests := map[string]findings.Severity{
		"CRITICAL":   findings.SeverityCritical,
		"High":       findings.SeverityHigh,
		"important":  findings.SeverityHigh,
		"medium":     findings.SeverityMedium,
		"Moderate":   findings.SeverityMedium,
		"low":        findings.SeverityLow,
		"Negligible": findings.SeverityLow,
		"info":       findings.SeverityLow,
		"":           findings.SeverityUnknown,
		"Unknown":    findings.SeverityUnknown,
		"severe":     findings.SeverityUnknown,
	}
	for in, want := range tests {
		if got := findings.ParseSeverity(in); got != want {
			t.Errorf("ParseSeverity(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMax(t *testing.T) {
	t.Parallel()

	tests := []struct{ a, b, want findings.Severity }{
		{findings.SeverityLow, findings.SeverityHigh, findings.SeverityHigh},
		{findings.SeverityCritical, findings.SeverityMedium, findings.SeverityCritical},
		{findings.SeverityUnknown, findings.SeverityLow, findings.SeverityLow},
		{"", "", findings.SeverityUnknown},
		{"", findings.SeverityHigh, findings.SeverityHigh},
	}
	for _, tt := range tests {
		if got := findings.Max(tt.a, tt.b); got != tt.want {
			t.Errorf("Max(%q, %q) = %q, want %q", tt.a, tt.b, got, tt.want)
		}
	}
}

func TestCanonicalID(t *testing.T) {
	t.Parallel()

	tests := []struct {
		names   []string
		id      string
		aliases []string
	}{
		{[]string{"GHSA-AAAA-bbbb-cccc", "cve-2024-1"}, "CVE-2024-1", []string{"GHSA-aaaa-bbbb-cccc"}},
		{[]string{"GO-2024-1", "GHSA-xxxx-yyyy-zzzz"}, "GHSA-xxxx-yyyy-zzzz", []string{"GO-2024-1"}},
		{[]string{"DSA-5000-1"}, "DSA-5000-1", nil},
		{[]string{"CVE-2024-2", "CVE-2024-1", "CVE-2024-2", " "}, "CVE-2024-2", []string{"CVE-2024-1"}},
		{nil, "", nil},
	}
	for _, tt := range tests {
		id, aliases := findings.CanonicalID(tt.names...)
		if id != tt.id || !slices.Equal(aliases, tt.aliases) {
			t.Errorf("CanonicalID(%q) = %q, %q; want %q, %q", tt.names, id, aliases, tt.id, tt.aliases)
		}
	}
}

func TestFingerprint(t *testing.T) {
	t.Parallel()

	vuln := findings.Finding{
		Kind: findings.KindVulnerability, AdvisoryID: "CVE-2024-1",
		PURLBase: "pkg:npm/lodash", Version: "4.17.15",
		Severity: findings.SeverityHigh, FixedVersions: []string{"4.17.21"},
	}
	fp := findings.Fingerprint(&vuln, "")
	if len(fp) != 64 {
		t.Fatalf("fingerprint %q is not a hex SHA-256", fp)
	}

	// What changes between scans does not change the identity.
	moved := vuln
	moved.Severity = findings.SeverityCritical
	moved.FixedVersions = nil
	moved.Location.StartLine = 9
	if got := findings.Fingerprint(&moved, "ignored"); got != fp {
		t.Errorf("fingerprint changed with severity, fixes or lines")
	}

	// What says which issue it is does.
	other := vuln
	other.Version = "4.17.16"
	if findings.Fingerprint(&other, "") == fp {
		t.Error("fingerprint did not change with the version")
	}

	// A secret's redacted match is part of its identity; the same rule
	// and file with another match is another finding.
	secret := findings.Finding{Kind: findings.KindSecret, RuleID: "aws-access-key-id", Location: findings.Location{File: "a.env"}}
	if findings.Fingerprint(&secret, "AKIA****1") == findings.Fingerprint(&secret, "AKIA****2") {
		t.Error("secret fingerprint ignores the redacted match")
	}

	// The kind separates otherwise equal fields.
	mis := findings.Finding{Kind: findings.KindMisconfig, RuleID: "r", Location: findings.Location{File: "f"}}
	lic := findings.Finding{Kind: findings.KindLicense, RuleID: "r", Location: findings.Location{File: "f"}}
	if findings.Fingerprint(&mis, "") == findings.Fingerprint(&lic, "") {
		t.Error("misconfig and license with the same rule and file share a fingerprint")
	}
}
