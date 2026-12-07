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

// Package trivy is the trivy runner (DESIGN-0007 § What each tool is
// for): a tree runner for misconfiguration, secret and licence findings,
// run offline in the boop-trivy image with its checks bundle baked in.
//
// Secrets never leave the scan Job in clear (DESIGN-0006 § Secrets):
// the upload step runs Sanitize, which drops each secret's matched text
// and code lines and keeps only MatchSHA256, a digest of Trivy's own
// redacted match. Parse never reads the match; it fingerprints with the
// digest, and fails on a secret that has none (unsanitized output).
// Importing the package registers the runner.
package trivy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/scan"
)

// Name is the runner's name in boopd.hcl.
const Name = "trivy"

// DefaultScanners are the scanners trivy runs when its runner block
// names none: the three kinds syft and grype do not cover.
var DefaultScanners = []string{"misconfig", "secret", "license"}

// MatchDigestField is the field Sanitize puts in place of a secret's
// match: the hex SHA-256 of Trivy's redacted match.
const MatchDigestField = "MatchSHA256"

var (
	// ErrNotTrivy is Parse's error for a document that is not Trivy's
	// JSON report.
	ErrNotTrivy = errors.New("not a trivy report")
	// ErrUnsanitized is a secret with no match digest: the output did
	// not pass through Sanitize, and is refused.
	ErrUnsanitized = errors.New("trivy secret not sanitized")
)

// Runner is the trivy runner.
type Runner struct{}

func init() { scan.Register(Runner{}) }

// Name is "trivy".
func (Runner) Name() string { return Name }

// Phase is scan.PhaseTree.
func (Runner) Phase() scan.Phase { return scan.PhaseTree }

// Command is the trivy image's entrypoint.
func (Runner) Command() []string { return []string{"trivy"} }

// Args scans the source directory with the configured scanners, or
// DefaultScanners, offline: no database or check updates, no API calls,
// an in-memory cache. Findings never change the exit code.
func (Runner) Args(t *scan.Target) []string {
	scanners := t.Scanners
	if len(scanners) == 0 {
		scanners = DefaultScanners
	}
	return []string{
		"fs", "--quiet", "--scanners", strings.Join(scanners, ","),
		"--skip-db-update", "--skip-check-update", "--offline-scan", "--skip-version-check",
		"--disable-telemetry", "--cache-backend", "memory", "--exit-code", "0",
		"--format", "json", "--output", t.OutputPath, t.SourceDir,
	}
}

// report is the part of Trivy's JSON report Parse reads.
type report struct {
	SchemaVersion int       `json:"SchemaVersion"`
	ArtifactType  string    `json:"ArtifactType"`
	Trivy         *struct{} `json:"Trivy"`
	Results       []result  `json:"Results"`
}

type result struct {
	Target            string    `json:"Target"`
	Class             string    `json:"Class"`
	Packages          []pkg     `json:"Packages"`
	Misconfigurations []misconf `json:"Misconfigurations"`
	Secrets           []secret  `json:"Secrets"`
	Licenses          []license `json:"Licenses"`
}

type pkg struct {
	Name       string `json:"Name"`
	Version    string `json:"Version"`
	Identifier struct {
		PURL string `json:"PURL"`
	} `json:"Identifier"`
}

type misconf struct {
	ID            string `json:"ID"`
	Title         string `json:"Title"`
	Severity      string `json:"Severity"`
	Status        string `json:"Status"`
	CauseMetadata struct {
		Resource  string `json:"Resource"`
		StartLine int    `json:"StartLine"`
		EndLine   int    `json:"EndLine"`
	} `json:"CauseMetadata"`
}

// secret has no Match or Code field: Parse never decodes them.
type secret struct {
	RuleID      string `json:"RuleID"`
	Title       string `json:"Title"`
	Severity    string `json:"Severity"`
	StartLine   int    `json:"StartLine"`
	EndLine     int    `json:"EndLine"`
	MatchSHA256 string `json:"MatchSHA256"`
}

type license struct {
	Name     string `json:"Name"`
	Category string `json:"Category"`
	Severity string `json:"Severity"`
	PkgName  string `json:"PkgName"`
	FilePath string `json:"FilePath"`
}

// Parse reads a sanitized Trivy report into misconfig (failed checks
// only), secret and license findings, the whole set for the commit. A
// document that is not a Trivy report, or holds an unsanitized secret,
// fails.
func (Runner) Parse(r io.Reader, _ *scan.Target) (*findings.Result, error) {
	var rep report
	if err := json.NewDecoder(r).Decode(&rep); err != nil {
		return nil, fmt.Errorf("trivy: %w: %w", ErrNotTrivy, err)
	}
	if rep.Trivy == nil || rep.SchemaVersion == 0 || rep.ArtifactType == "" {
		return nil, fmt.Errorf("trivy: %w", ErrNotTrivy)
	}
	pkgs := packages(rep.Results)
	res := &findings.Result{Full: true}
	seen := map[string]bool{}
	add := func(f *findings.Finding, match string) {
		f.Fingerprint = findings.Fingerprint(f, match)
		if !seen[f.Fingerprint] {
			seen[f.Fingerprint] = true
			res.Findings = append(res.Findings, *f)
		}
	}
	for i := range rep.Results {
		rr := &rep.Results[i]
		for j := range rr.Misconfigurations {
			if m := &rr.Misconfigurations[j]; m.Status == "FAIL" {
				add(misconfFinding(rr.Target, m), "")
			}
		}
		for j := range rr.Secrets {
			s := &rr.Secrets[j]
			if s.MatchSHA256 == "" {
				return nil, fmt.Errorf("trivy: %w: %s in %s", ErrUnsanitized, s.RuleID, rr.Target)
			}
			add(secretFinding(rr.Target, s), s.MatchSHA256)
		}
		for j := range rr.Licenses {
			add(licenseFinding(rr.Target, &rr.Licenses[j], pkgs), "")
		}
	}
	return res, nil
}

func misconfFinding(target string, m *misconf) *findings.Finding {
	return &findings.Finding{
		Kind: findings.KindMisconfig, RuleID: m.ID, FixState: findings.FixUnknown,
		Severity: findings.ParseSeverity(m.Severity), Title: m.Title,
		Location: findings.Location{
			File: target, StartLine: m.CauseMetadata.StartLine, EndLine: m.CauseMetadata.EndLine,
			Resource: m.CauseMetadata.Resource,
		},
	}
}

func secretFinding(target string, s *secret) *findings.Finding {
	return &findings.Finding{
		Kind: findings.KindSecret, RuleID: s.RuleID, FixState: findings.FixUnknown,
		Severity: findings.ParseSeverity(s.Severity), Title: s.Title,
		Location: findings.Location{File: target, StartLine: s.StartLine, EndLine: s.EndLine},
	}
}

// licenseFinding is one package's or file's licence. A package's purl
// comes from the same target's package list.
func licenseFinding(target string, l *license, pkgs map[string]map[string]string) *findings.Finding {
	file := l.FilePath
	if file == "" {
		file = target
	}
	f := &findings.Finding{
		Kind: findings.KindLicense, RuleID: l.Name, FixState: findings.FixUnknown,
		Severity: findings.ParseSeverity(l.Severity), Location: findings.Location{File: file},
		Title: l.Name + " licence",
	}
	if l.Category != "" {
		f.Title += " (" + l.Category + ")"
	}
	if p := pkgs[target][l.PkgName]; p != "" {
		if c, err := purl.Canonical(p); err == nil {
			p = c
		}
		f.PURL = p
		f.PURLBase, f.Version, f.Distro = purl.Base(p)
	}
	return f
}

// packages maps each target's package names to their purls.
func packages(results []result) map[string]map[string]string {
	out := map[string]map[string]string{}
	for i := range results {
		for _, p := range results[i].Packages {
			if p.Identifier.PURL == "" {
				continue
			}
			if out[results[i].Target] == nil {
				out[results[i].Target] = map[string]string{}
			}
			out[results[i].Target][p.Name] = p.Identifier.PURL
		}
	}
	return out
}

// Sanitize strips every secret's matched text and code lines from a
// Trivy report, keeping MatchSHA256, the digest of the redacted match,
// in their place (DESIGN-0006 § Secrets). Every other field is kept as
// Trivy wrote it. The upload step runs it before anything is written.
func (Runner) Sanitize(data []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("trivy: %w: %w", ErrNotTrivy, err)
	}
	results, err := list(doc, "Results")
	if err != nil {
		return nil, err
	}
	for _, r := range results {
		rm, ok := r.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("trivy: %w: a result is not an object", ErrNotTrivy)
		}
		secrets, err := list(rm, "Secrets")
		if err != nil {
			return nil, err
		}
		for _, s := range secrets {
			sm, ok := s.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("trivy: %w: a secret is not an object", ErrNotTrivy)
			}
			var match string
			if m, ok := sm["Match"].(string); ok {
				match = m
			}
			sum := sha256.Sum256([]byte(match))
			for _, k := range slices.Collect(maps.Keys(sm)) {
				if !keepSecretField(k) {
					delete(sm, k)
				}
			}
			sm[MatchDigestField] = hex.EncodeToString(sum[:])
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("trivy: %w", err)
	}
	return out, nil
}

// list is m[key] as a list: nil when absent or null, an error when it
// is anything else, so nothing unexamined is stored.
func list(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok || v == nil {
		return nil, nil
	}
	l, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("trivy: %w: %s is not a list", ErrNotTrivy, key)
	}
	return l, nil
}

// keepSecretField lists the secret fields that carry no file text: an
// allowlist, so a field a later Trivy adds is dropped until it is
// reviewed.
func keepSecretField(k string) bool {
	switch k {
	case "RuleID", "Category", "Severity", "Title", "StartLine", "EndLine", "Offset":
		return true
	}
	return false
}
