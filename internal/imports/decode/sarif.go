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

package decode

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/owenrumney/go-sarif/v3/pkg/report/v210/sarif"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
)

// ErrNotSARIF is returned for a document that is not SARIF 2.1.0.
var ErrNotSARIF = errors.New("not a SARIF 2.1.0 log")

// SARIFVersion is the one SARIF version boopd reads.
const SARIFVersion = "2.1.0"

// SARIF is a decoded SARIF 2.1.0 log.
type SARIF struct {
	sarif.Report
}

// DecodeSARIF reads a SARIF log. A log the library reads that is not
// version 2.1.0, or has no runs array, is refused.
func DecodeSARIF(r io.Reader) (*SARIF, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSARIF, err)
	}
	if !strings.Contains(string(body), `"runs"`) {
		return nil, fmt.Errorf("%w: no runs", ErrNotSARIF)
	}
	rep, err := sarif.FromBytes(body)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSARIF, err)
	}
	if rep.Version != SARIFVersion {
		return nil, fmt.Errorf("%w: version %q", ErrNotSARIF, rep.Version)
	}
	return &SARIF{Report: *rep}, nil
}

// Document is the log's results as findings: a rule and a location, no
// package (DESIGN-0008 § Formats). A result whose rule is tagged secret
// is a secret finding; its title is the rule's, never the result's
// message, which can quote the secret. Every other result is a
// misconfiguration. Severity is the rule's security-severity when it has
// one, else the result's level. SARIF is a partial result.
func (d *SARIF) Document() *imports.Document {
	doc := &imports.Document{Format: imports.FormatSARIF}
	for _, run := range d.Runs {
		if run == nil {
			continue
		}
		if t := run.Tool; t != nil && t.Driver != nil && doc.Generator == "" {
			doc.Generator, doc.GeneratorVersion = deref(t.Driver.Name), deref(t.Driver.Version)
		}
		for _, vc := range run.VersionControlProvenance {
			if vc != nil && doc.SubjectURL == "" {
				doc.SubjectURL = deref(vc.RepositoryURI)
			}
		}
		rules := runRules(run)
		for _, res := range run.Results {
			if res == nil {
				continue
			}
			doc.Findings = append(doc.Findings, sarifFinding(res, rules))
		}
	}
	return doc
}

// runRules indexes a run's rules by ID.
func runRules(run *sarif.Run) map[string]*sarif.ReportingDescriptor {
	out := map[string]*sarif.ReportingDescriptor{}
	if run.Tool == nil || run.Tool.Driver == nil {
		return out
	}
	for _, r := range run.Tool.Driver.Rules {
		if r != nil && r.ID != nil {
			out[*r.ID] = r
		}
	}
	return out
}

func sarifFinding(res *sarif.Result, rules map[string]*sarif.ReportingDescriptor) findings.Finding {
	ruleID := deref(res.RuleID)
	if ruleID == "" && res.Rule != nil {
		ruleID = deref(res.Rule.ID)
	}
	rule := rules[ruleID]
	f := findings.Finding{
		Kind: findings.KindMisconfig, RuleID: ruleID, FixState: findings.FixUnknown,
		Severity: sarifSeverity(res, rule),
	}
	if isSecret(rule) {
		f.Kind = findings.KindSecret
		// The source's own fingerprint of the match stands in for its
		// redacted text; the importer hashes it, never stores it.
		f.Fingerprint = firstFingerprint(res)
	}
	switch {
	case rule != nil && rule.ShortDescription != nil && deref(rule.ShortDescription.Text) != "":
		f.Title = deref(rule.ShortDescription.Text)
	case f.Kind != findings.KindSecret && res.Message != nil:
		f.Title = firstLine(deref(res.Message.Text))
	default:
		f.Title = ruleID
	}
	for _, loc := range res.Locations {
		if loc == nil || loc.PhysicalLocation == nil {
			continue
		}
		pl := loc.PhysicalLocation
		if pl.ArtifactLocation != nil {
			f.Location.File = deref(pl.ArtifactLocation.URI)
		}
		if pl.Region != nil {
			f.Location.StartLine, f.Location.EndLine = derefInt(pl.Region.StartLine), derefInt(pl.Region.EndLine)
		}
		break
	}
	return f
}

// isSecret reports whether a rule is tagged as a secret rule.
func isSecret(rule *sarif.ReportingDescriptor) bool {
	if rule == nil || rule.Properties == nil {
		return false
	}
	return slices.ContainsFunc(rule.Properties.Tags, func(t string) bool { return strings.EqualFold(t, "secret") })
}

// sarifSeverity is GitHub's reading of security-severity (9 and over
// critical, 7 high, 4 medium, above 0 low), else the result's or the
// rule's level: error high, warning medium, note low.
func sarifSeverity(res *sarif.Result, rule *sarif.ReportingDescriptor) findings.Severity {
	if rule != nil && rule.Properties != nil {
		if raw, ok := rule.Properties.Properties["security-severity"]; ok {
			if score, err := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(raw)), 64); err == nil {
				switch {
				case score >= 9:
					return findings.SeverityCritical
				case score >= 7:
					return findings.SeverityHigh
				case score >= 4:
					return findings.SeverityMedium
				case score > 0:
					return findings.SeverityLow
				}
			}
		}
	}
	level := res.Level
	if level == "" && rule != nil && rule.DefaultConfiguration != nil {
		level = rule.DefaultConfiguration.Level
	}
	switch level {
	case "error":
		return findings.SeverityHigh
	case "warning":
		return findings.SeverityMedium
	case "note":
		return findings.SeverityLow
	default:
		return findings.SeverityUnknown
	}
}

func firstFingerprint(res *sarif.Result) string {
	for _, m := range []map[string]string{res.Fingerprints, res.PartialFingerprints} {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			if m[k] != "" {
				return m[k]
			}
		}
	}
	return ""
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefInt(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}
