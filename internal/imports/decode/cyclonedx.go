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
	"strings"
	"time"

	cdx "github.com/CycloneDX/cyclonedx-go"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
)

// ErrNotCycloneDX is returned for a document that is not a CycloneDX
// JSON BOM.
var ErrNotCycloneDX = errors.New("not a CycloneDX BOM")

// CycloneDXFormat is a CycloneDX SBOM's format on its SBOM record.
const CycloneDXFormat = "cyclonedx-json"

// CycloneDX is a decoded CycloneDX JSON BOM.
type CycloneDX struct {
	cdx.BOM
}

// DecodeCycloneDX reads a CycloneDX JSON BOM. Unknown fields are
// tolerated; a document without bomFormat CycloneDX is refused.
func DecodeCycloneDX(r io.Reader) (*CycloneDX, error) {
	var d CycloneDX
	if err := cdx.NewBOMDecoder(r, cdx.BOMFileFormatJSON).Decode(&d.BOM); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotCycloneDX, err)
	}
	if d.BOMFormat != cdx.BOMFormat {
		return nil, fmt.Errorf("%w: bomFormat %q", ErrNotCycloneDX, d.BOMFormat)
	}
	return &d, nil
}

// Document is the BOM's components, its subject's VCS URL, the tool that
// wrote it and, when it has a vulnerabilities section, its findings and
// advisories. A BOM with a vulnerabilities section, even an empty one, is
// its tool's whole view of the subject, so it is Full (DESIGN-0008 §
// Full and partial results); a BOM without one says nothing of findings.
func (d *CycloneDX) Document() *imports.Document {
	doc := &imports.Document{
		Format: imports.FormatCycloneDX, SBOMFormat: CycloneDXFormat,
		Components: findings.ComponentsFromBOM(d.components(), d.dependencies()),
	}
	if m := d.Metadata; m != nil {
		if m.Tools != nil && m.Tools.Components != nil && len(*m.Tools.Components) > 0 {
			tool := (*m.Tools.Components)[0]
			doc.Generator, doc.GeneratorVersion = tool.Name, tool.Version
		}
		if at, err := time.Parse(time.RFC3339, m.Timestamp); err == nil {
			doc.GeneratedAt = at.UTC()
		}
		doc.SubjectURL = vcsURL(m.Component)
	}
	if d.Vulnerabilities != nil {
		doc.Full = true
		d.vulnerabilities(doc)
	}
	return doc
}

// vcsURL is the subject component's first VCS reference, or "".
func vcsURL(c *cdx.Component) string {
	if c == nil || c.ExternalReferences == nil {
		return ""
	}
	for _, ref := range *c.ExternalReferences {
		if ref.Type == cdx.ERTypeVCS {
			return ref.URL
		}
	}
	return ""
}

// components are the BOM's components in findings' terms.
func (d *CycloneDX) components() []findings.BOMComponent {
	if d.Components == nil {
		return nil
	}
	out := make([]findings.BOMComponent, 0, len(*d.Components))
	for i := range *d.Components {
		c := &(*d.Components)[i]
		bc := findings.BOMComponent{BOMRef: c.BOMRef, PURL: c.PackageURL}
		if c.Properties != nil {
			for _, p := range *c.Properties {
				bc.Properties = append(bc.Properties, findings.BOMProperty{Name: p.Name, Value: p.Value})
			}
		}
		out = append(out, bc)
	}
	return out
}

// dependencies is the BOM's dependency graph in findings' terms.
func (d *CycloneDX) dependencies() []findings.BOMDependency {
	if d.Dependencies == nil {
		return nil
	}
	out := make([]findings.BOMDependency, 0, len(*d.Dependencies))
	for _, dep := range *d.Dependencies {
		out = append(out, findings.BOMDependency{Ref: dep.Ref, DependsOn: dep.Dependencies})
	}
	return out
}

// vulnerabilities reads the vulnerabilities section: one advisory per
// vulnerability, one finding per affected component with a purl. A
// vulnerability the BOM's analysis rules out (not affected, a false
// positive, resolved) is left out, so applying the full set resolves it.
func (d *CycloneDX) vulnerabilities(doc *imports.Document) {
	purls := map[string]string{}
	if d.Components != nil {
		for i := range *d.Components {
			c := &(*d.Components)[i]
			if c.BOMRef != "" && c.PackageURL != "" {
				purls[c.BOMRef] = c.PackageURL
			}
		}
	}
	for i := range *d.Vulnerabilities {
		v := &(*d.Vulnerabilities)[i]
		if v.Analysis != nil && ruledOut(v.Analysis.State) {
			continue
		}
		adv := cdxAdvisory(v)
		doc.Advisories = append(doc.Advisories, adv)
		if v.Affects == nil {
			continue
		}
		for _, a := range *v.Affects {
			p := purls[a.Ref]
			if p == "" && strings.HasPrefix(a.Ref, "pkg:") {
				p = a.Ref
			}
			if p == "" {
				continue
			}
			fixed := fixedVersions(v, &a)
			f := findings.Finding{
				Kind: findings.KindVulnerability, AdvisoryID: adv.ID, PURL: p, Severity: adv.Severity,
				FixedVersions: fixed, FixState: findings.FixUnknown, Title: firstLine(v.Description),
			}
			if len(fixed) > 0 {
				f.FixState = findings.FixFixed
			}
			doc.Findings = append(doc.Findings, f)
		}
	}
}

func ruledOut(s cdx.ImpactAnalysisState) bool {
	switch s {
	case cdx.IASNotAffected, cdx.IASFalsePositive, cdx.IASResolved, cdx.IASResolvedWithPedigree:
		return true
	default:
		return false
	}
}

// cdxAdvisory is a vulnerability's advisory: its names, the highest
// rating, the highest CVSS score with its vector, and its URLs.
func cdxAdvisory(v *cdx.Vulnerability) findings.Advisory {
	names := []string{v.ID}
	if v.References != nil {
		for _, r := range *v.References {
			names = append(names, r.ID)
		}
	}
	id, aliases := findings.CanonicalID(names...)
	a := findings.Advisory{ID: id, Aliases: aliases, Severity: findings.SeverityUnknown, Summary: v.Description}
	if a.Summary == "" {
		a.Summary = v.Detail
	}
	if v.Ratings != nil {
		for _, r := range *v.Ratings {
			a.Severity = findings.Max(a.Severity, findings.ParseSeverity(string(r.Severity)))
			if r.Score != nil && strings.HasPrefix(strings.ToUpper(string(r.Method)), "CVSS") &&
				(a.CVSS == nil || *r.Score > *a.CVSS) {
				score := *r.Score
				a.CVSS, a.CVSSVector = &score, r.Vector
			}
		}
	}
	if v.Source != nil {
		a.URLs = append(a.URLs, v.Source.URL)
	}
	if v.Advisories != nil {
		for _, adv := range *v.Advisories {
			a.URLs = append(a.URLs, adv.URL)
		}
	}
	a.PublishedAt, a.ModifiedAt = parseTime(v.Published), parseTime(v.Updated)
	return a
}

// fixedVersions reads the versions that fix a: the lower bounds of its
// unaffected vers: ranges, else Trivy's "Upgrade x to version a, b".
func fixedVersions(v *cdx.Vulnerability, a *cdx.Affects) []string {
	var out []string
	if a.Range != nil {
		for _, r := range *a.Range {
			if r.Status != cdx.VulnerabilityStatusNotAffected || r.Range == "" {
				continue
			}
			_, constraints, ok := strings.Cut(r.Range, "/")
			if !ok {
				continue
			}
			for c := range strings.SplitSeq(constraints, "|") {
				if ver, ok := strings.CutPrefix(strings.TrimSpace(c), ">="); ok {
					out = append(out, ver)
				}
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	if _, list, ok := strings.Cut(v.Recommendation, " to version "); ok {
		for ver := range strings.SplitSeq(list, ",") {
			if ver = strings.TrimSpace(ver); ver != "" {
				out = append(out, ver)
			}
		}
	}
	return out
}

func parseTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
