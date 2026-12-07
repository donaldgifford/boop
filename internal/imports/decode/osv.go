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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/ossf/osv-schema/bindings/go/osvschema"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/purl"
)

// ErrNotOSV is returned for a document that is neither OSV records nor
// osv-scanner's JSON results.
var ErrNotOSV = errors.New("not an OSV document")

// OSV is a decoded OSV document (DESIGN-0008 § Formats): osv-scanner's
// JSON results, the packages found with the OSV records that affect
// them, which the osv pull source also writes; or OSV records alone, an
// object or an array, which are advisories with no package.
type OSV struct {
	Packages []OSVPackage
	// Records are records tied to no package.
	Records []*osvschema.Vulnerability
}

// OSVPackage is one package found, at a version, and the records that
// affect it.
type OSVPackage struct {
	Name      string
	Version   string
	Ecosystem string
	// PURL is the package's purl, which osv-scanner may leave out; the
	// osv pull source always sets it.
	PURL    string
	Records []*osvschema.Vulnerability
}

// osvResults is osv-scanner's JSON output, with the purl boopd adds.
type osvResults struct {
	Results *[]struct {
		Packages []struct {
			Package struct {
				Name      string `json:"name"`
				Version   string `json:"version"`
				Ecosystem string `json:"ecosystem"`
				PURL      string `json:"purl"`
			} `json:"package"`
			Vulnerabilities []json.RawMessage `json:"vulnerabilities"`
		} `json:"packages"`
	} `json:"results"`
	ID string `json:"id"`
}

// DecodeOSV reads an OSV document. Each record is decoded by the OSV
// schema's bindings; a record the bindings accept with no id is refused.
func DecodeOSV(r io.Reader) (*OSV, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotOSV, err)
	}
	body = bytes.TrimSpace(body)
	var d OSV
	if bytes.HasPrefix(body, []byte("[")) {
		var raws []json.RawMessage
		if err := json.Unmarshal(body, &raws); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotOSV, err)
		}
		if d.Records, err = osvRecords(raws); err != nil {
			return nil, err
		}
		return &d, nil
	}
	var env osvResults
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotOSV, err)
	}
	switch {
	case env.Results != nil:
		for _, res := range *env.Results {
			for _, p := range res.Packages {
				recs, err := osvRecords(p.Vulnerabilities)
				if err != nil {
					return nil, err
				}
				d.Packages = append(d.Packages, OSVPackage{
					Name: p.Package.Name, Version: p.Package.Version, Ecosystem: p.Package.Ecosystem,
					PURL: p.Package.PURL, Records: recs,
				})
			}
		}
	case env.ID != "":
		if d.Records, err = osvRecords([]json.RawMessage{body}); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("%w: neither results nor a record", ErrNotOSV)
	}
	return &d, nil
}

func osvRecords(raws []json.RawMessage) ([]*osvschema.Vulnerability, error) {
	out := make([]*osvschema.Vulnerability, 0, len(raws))
	for _, raw := range raws {
		v := &osvschema.Vulnerability{}
		if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(raw, v); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrNotOSV, err)
		}
		if v.GetId() == "" {
			return nil, fmt.Errorf("%w: a record with no id", ErrNotOSV)
		}
		out = append(out, v)
	}
	return out, nil
}

// Document is the document's advisories, and a vulnerability finding
// for each package and record that affects it. A withdrawn record is
// left out. OSV results are partial: a query answers for the packages it
// asked about, and resolves nothing.
func (d *OSV) Document() *imports.Document {
	doc := &imports.Document{Format: imports.FormatOSV}
	seen := map[string]bool{}
	add := func(a findings.Advisory) {
		if !seen[a.ID] {
			seen[a.ID] = true
			doc.Advisories = append(doc.Advisories, a)
		}
	}
	for _, v := range d.Records {
		if v.GetWithdrawn() == nil {
			add(osvAdvisory(v, nil))
		}
	}
	for i := range d.Packages {
		p := &d.Packages[i]
		pkgPURL := p.purl()
		for _, v := range p.Records {
			if v.GetWithdrawn() != nil {
				continue
			}
			affected := p.affected(v)
			adv := osvAdvisory(v, affected)
			add(adv)
			f := findings.Finding{
				Kind: findings.KindVulnerability, AdvisoryID: adv.ID, PURL: pkgPURL, Version: p.Version,
				Severity: adv.Severity, FixState: findings.FixUnknown, Title: adv.Summary,
			}
			f.FixedVersions, f.FixState = osvFix(affected)
			doc.Findings = append(doc.Findings, f)
		}
	}
	return doc
}

// osvEcosystems maps OSV ecosystems to the Renovate datasources
// internal/purl builds purls for.
var osvEcosystems = map[string]string{
	"Go": dsGo, "npm": dsNPM, "PyPI": dsPyPI, "Maven": dsMaven, "crates.io": dsCrate,
	"RubyGems": dsRubyGems, "NuGet": dsNuGet,
}

// The Renovate datasources the OSV and Dependabot ecosystems map to.
const (
	dsGo       = "go"
	dsNPM      = "npm"
	dsPyPI     = "pypi"
	dsMaven    = "maven"
	dsCrate    = "crate"
	dsRubyGems = "rubygems"
	dsNuGet    = "nuget"
)

// purl is the package's purl at its version: as given, or built from
// its ecosystem and name.
func (p *OSVPackage) purl() string {
	if p.PURL != "" {
		if !strings.Contains(p.PURL, "@") && p.Version != "" {
			return p.PURL + "@" + p.Version
		}
		return p.PURL
	}
	if ds, ok := osvEcosystems[p.Ecosystem]; ok {
		if s, ok := purl.FromRenovate(ds, p.Name, p.Version); ok {
			return s
		}
	}
	return ""
}

// affected is the record's entries for this package: by purl, else by
// ecosystem and name; every entry when none matches.
func (p *OSVPackage) affected(v *osvschema.Vulnerability) []*osvschema.Affected {
	base := ""
	if c, err := purl.Canonical(p.purl()); err == nil {
		base, _, _ = purl.Base(c)
	}
	var out []*osvschema.Affected
	for _, a := range v.GetAffected() {
		pkg := a.GetPackage()
		if c, err := purl.Canonical(pkg.GetPurl()); err == nil && base != "" {
			if b, _, _ := purl.Base(c); b == base {
				out = append(out, a)
				continue
			}
		}
		if pkg.GetName() == p.Name && strings.EqualFold(pkg.GetEcosystem(), p.Ecosystem) {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return v.GetAffected()
	}
	return out
}

// osvAdvisory is a record's advisory: its id and aliases, summary,
// severity, references and dates, and the affected range as text.
func osvAdvisory(v *osvschema.Vulnerability, affected []*osvschema.Affected) findings.Advisory {
	id, aliases := findings.CanonicalID(append([]string{v.GetId()}, v.GetAliases()...)...)
	a := findings.Advisory{ID: id, Aliases: aliases, Summary: v.GetSummary(), Severity: osvSeverity(v, affected)}
	if a.Summary == "" {
		a.Summary = firstLine(v.GetDetails())
	}
	for _, r := range v.GetReferences() {
		a.URLs = append(a.URLs, r.GetUrl())
	}
	if t := v.GetPublished(); t != nil {
		at := t.AsTime().UTC()
		a.PublishedAt = &at
	}
	if t := v.GetModified(); t != nil {
		at := t.AsTime().UTC()
		a.ModifiedAt = &at
	}
	a.RangeText = rangeText(affected)
	return a
}

// osvSeverity is the record's own rating: database_specific.severity, as
// GitHub's advisories carry it, on the record or its affected entries,
// or an Ubuntu priority; else unknown. Scores are vectors in OSV, and
// boopd does not compute them.
func osvSeverity(v *osvschema.Vulnerability, affected []*osvschema.Affected) findings.Severity {
	s := findings.SeverityUnknown
	if f := v.GetDatabaseSpecific().GetFields()["severity"]; f != nil {
		s = findings.Max(s, findings.ParseSeverity(f.GetStringValue()))
	}
	for _, a := range affected {
		if f := a.GetDatabaseSpecific().GetFields()["severity"]; f != nil {
			s = findings.Max(s, findings.ParseSeverity(f.GetStringValue()))
		}
	}
	for _, sev := range v.GetSeverity() {
		if sev.GetType() == osvschema.Severity_Ubuntu {
			s = findings.Max(s, findings.ParseSeverity(sev.GetScore()))
		}
	}
	return s
}

// osvFix reads the fixed events of the package's ranges: fixed with
// them, not fixed when the ranges have none.
func osvFix(affected []*osvschema.Affected) ([]string, findings.FixState) {
	var fixed []string
	ranges := false
	for _, a := range affected {
		for _, r := range a.GetRanges() {
			if r.GetType() == osvschema.Range_GIT {
				continue
			}
			ranges = true
			for _, e := range r.GetEvents() {
				if e.GetFixed() != "" {
					fixed = append(fixed, e.GetFixed())
				}
			}
		}
	}
	switch {
	case len(fixed) > 0:
		return fixed, findings.FixFixed
	case ranges:
		return nil, findings.FixNotFixed
	default:
		return nil, findings.FixUnknown
	}
}

// rangeText writes the first non-git range as its events.
func rangeText(affected []*osvschema.Affected) string {
	for _, a := range affected {
		for _, r := range a.GetRanges() {
			if r.GetType() == osvschema.Range_GIT {
				continue
			}
			var parts []string
			for _, e := range r.GetEvents() {
				switch {
				case e.GetIntroduced() != "":
					parts = append(parts, "introduced "+e.GetIntroduced())
				case e.GetFixed() != "":
					parts = append(parts, "fixed "+e.GetFixed())
				case e.GetLastAffected() != "":
					parts = append(parts, "last affected "+e.GetLastAffected())
				case e.GetLimit() != "":
					parts = append(parts, "limit "+e.GetLimit())
				}
			}
			return strings.Join(parts, ", ")
		}
	}
	return ""
}
