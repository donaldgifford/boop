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
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/imports"
	"github.com/donaldgifford/boop/internal/purl"
)

// ErrNotDependabot is returned for a document that is not Dependabot
// alerts.
var ErrNotDependabot = errors.New("not a Dependabot alerts document")

// AlertOpen is the state of an alert Dependabot still reports.
const AlertOpen = "open"

// Dependabot is a decoded Dependabot alerts document (IMPL-0007 11.4):
// the alerts GitHub's REST API lists for one repository, as the
// github-dependabot source writes them, with the repository and whether
// the list is every open alert; or a bare array of alerts, as
// `gh api repos/{owner}/{repo}/dependabot/alerts` prints, which names no
// subject and is partial. GitHub publishes no Go types for the alerts,
// so the fields read are boopd's own.
type Dependabot struct {
	Repository *DependabotRepo `json:"repository,omitempty"`
	// Complete marks Alerts as every open alert of the repository.
	Complete bool              `json:"complete,omitempty"`
	Alerts   []DependabotAlert `json:"alerts"`
}

// DependabotRepo is the repository the alerts are of.
type DependabotRepo struct {
	ID       int64  `json:"id"`
	FullName string `json:"full_name"`
}

// DependabotAlert is the part of one alert boopd reads.
type DependabotAlert struct {
	Number     int    `json:"number"`
	State      string `json:"state"`
	HTMLURL    string `json:"html_url,omitempty"`
	Dependency struct {
		Package      dependabotPackage `json:"package"`
		ManifestPath string            `json:"manifest_path,omitempty"`
	} `json:"dependency"`
	Advisory struct {
		GHSAID      string `json:"ghsa_id"`
		CVEID       string `json:"cve_id,omitempty"`
		Summary     string `json:"summary,omitempty"`
		Severity    string `json:"severity,omitempty"`
		Identifiers []struct {
			Type  string `json:"type"`
			Value string `json:"value"`
		} `json:"identifiers,omitempty"`
		References []struct {
			URL string `json:"url"`
		} `json:"references,omitempty"`
		CVSS *struct {
			Score        float64 `json:"score"`
			VectorString string  `json:"vector_string"`
		} `json:"cvss,omitempty"`
		PublishedAt *time.Time `json:"published_at,omitempty"`
		UpdatedAt   *time.Time `json:"updated_at,omitempty"`
		WithdrawnAt *time.Time `json:"withdrawn_at,omitempty"`
	} `json:"security_advisory"`
	Vulnerability struct {
		Package                dependabotPackage `json:"package"`
		Severity               string            `json:"severity,omitempty"`
		VulnerableVersionRange string            `json:"vulnerable_version_range,omitempty"`
		FirstPatchedVersion    *struct {
			Identifier string `json:"identifier"`
		} `json:"first_patched_version,omitempty"`
	} `json:"security_vulnerability"`
	// Repository is set on the organization's listing.
	Repository *DependabotRepo `json:"repository,omitempty"`
}

type dependabotPackage struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
}

// DecodeDependabot reads a Dependabot alerts document. An alert with no
// GHSA id is refused: every alert GitHub lists has one.
func DecodeDependabot(r io.Reader) (*Dependabot, error) {
	body, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotDependabot, err)
	}
	body = bytes.TrimSpace(body)
	var d Dependabot
	if bytes.HasPrefix(body, []byte("[")) {
		err = json.Unmarshal(body, &d.Alerts)
	} else {
		var env struct {
			Dependabot
			Alerts *[]DependabotAlert `json:"alerts"`
		}
		err = json.Unmarshal(body, &env)
		if err == nil && env.Alerts == nil {
			err = errors.New("no alerts")
		}
		if err == nil {
			d, d.Alerts = env.Dependabot, *env.Alerts
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotDependabot, err)
	}
	for i := range d.Alerts {
		if d.Alerts[i].Advisory.GHSAID == "" {
			return nil, fmt.Errorf("%w: alert %d has no security_advisory.ghsa_id", ErrNotDependabot, d.Alerts[i].Number)
		}
	}
	return &d, nil
}

// Document is a vulnerability finding and an advisory for each open
// alert. Dependabot names the vulnerable range and not the version in
// use, so a finding has the package's purl without a version. It is
// full only when it is every open alert of its repository.
func (d *Dependabot) Document() *imports.Document {
	doc := &imports.Document{Format: imports.FormatDependabot, Generator: "github-dependabot"}
	if repo := d.subject(); repo != nil {
		doc.SubjectRepoID, doc.SubjectRepo = repo.ID, repo.FullName
		doc.Full = d.Complete
	}
	seen := map[string]bool{}
	for i := range d.Alerts {
		a := &d.Alerts[i]
		if a.State != AlertOpen || a.Advisory.WithdrawnAt != nil {
			continue
		}
		adv := a.advisory()
		if !seen[adv.ID] {
			seen[adv.ID] = true
			doc.Advisories = append(doc.Advisories, adv)
		}
		f := findings.Finding{
			Kind: findings.KindVulnerability, AdvisoryID: adv.ID, PURL: a.purl(), Severity: adv.Severity,
			FixState: findings.FixNotFixed, Title: adv.Summary, Location: findings.Location{File: a.Dependency.ManifestPath},
		}
		if fp := a.Vulnerability.FirstPatchedVersion; fp != nil && fp.Identifier != "" {
			f.FixedVersions, f.FixState = []string{fp.Identifier}, findings.FixFixed
		}
		doc.Findings = append(doc.Findings, f)
	}
	return doc
}

// subject is the document's repository, or the one every alert of an
// organization listing shares; nil when nothing names one.
func (d *Dependabot) subject() *DependabotRepo {
	if d.Repository != nil {
		return d.Repository
	}
	var repo *DependabotRepo
	for i := range d.Alerts {
		r := d.Alerts[i].Repository
		switch {
		case r == nil:
			return nil
		case repo == nil:
			repo = r
		case r.ID != repo.ID || r.FullName != repo.FullName:
			return nil
		}
	}
	return repo
}

// advisory is the alert's advisory: GHSA and CVE identifiers, summary,
// severity, CVSS, references and dates. GitHub's EPSS is not read: an
// import cannot set it (DESIGN-0008 § Trust).
func (a *DependabotAlert) advisory() findings.Advisory {
	// No sum in the capacity: the two fixed identifiers fit on the
	// first growth.
	names := make([]string, 0, len(a.Advisory.Identifiers))
	names = append(names, a.Advisory.GHSAID, a.Advisory.CVEID)
	for _, id := range a.Advisory.Identifiers {
		names = append(names, id.Value)
	}
	id, aliases := findings.CanonicalID(names...)
	adv := findings.Advisory{
		ID: id, Aliases: aliases, Summary: a.Advisory.Summary,
		Severity:  findings.Max(findings.ParseSeverity(a.Advisory.Severity), findings.ParseSeverity(a.Vulnerability.Severity)),
		RangeText: a.Vulnerability.VulnerableVersionRange,
	}
	if c := a.Advisory.CVSS; c != nil && c.Score > 0 {
		score := c.Score
		adv.CVSS, adv.CVSSVector = &score, c.VectorString
	}
	for _, r := range a.Advisory.References {
		adv.URLs = append(adv.URLs, r.URL)
	}
	if t := a.Advisory.PublishedAt; t != nil {
		at := t.UTC()
		adv.PublishedAt = &at
	}
	if t := a.Advisory.UpdatedAt; t != nil {
		at := t.UTC()
		adv.ModifiedAt = &at
	}
	return adv
}

// dependabotEcosystems maps Dependabot's ecosystems to the Renovate
// datasources internal/purl builds purls for.
var dependabotEcosystems = map[string]string{
	"npm": dsNPM, "pip": dsPyPI, "maven": dsMaven, "nuget": dsNuGet, "rubygems": dsRubyGems,
	"rust": dsCrate, "go": dsGo, "actions": "github-actions",
}

// purl is the vulnerable package's purl, without a version; empty for an
// ecosystem boopd has no purl type for.
func (a *DependabotAlert) purl() string {
	p := a.Vulnerability.Package
	if p.Name == "" {
		p = a.Dependency.Package
	}
	eco := strings.ToLower(p.Ecosystem)
	if eco == "composer" {
		if c, err := purl.Canonical("pkg:composer/" + p.Name); err == nil {
			return c
		}
		return ""
	}
	if ds, ok := dependabotEcosystems[eco]; ok {
		if s, ok := purl.FromRenovate(ds, p.Name, ""); ok {
			return s
		}
	}
	return ""
}
