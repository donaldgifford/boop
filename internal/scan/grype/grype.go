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

// Package grype is the grype runner (DESIGN-0007 § Matching): a match
// runner that reads a stored SBOM, or a file of purls, and reports the
// vulnerabilities grype's database knows for each package. Parse turns
// grype's JSON into vulnerability findings and their advisories, with
// EPSS and the known-exploited flag the database carries. A match is
// the full set for its SBOM, so a vulnerability the database drops is
// resolved by the next match. Importing the package registers the
// runner.
package grype

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/scan"
)

// Name is the runner's name in boopd.hcl.
const Name = "grype"

// PURLFileSuffix marks a Target.SBOMPath that is a file of purls, one
// per line, rather than an SBOM.
const PURLFileSuffix = ".purls"

// ErrNotGrype is Parse's error for a document grype did not write.
var ErrNotGrype = errors.New("not grype JSON output")

// Runner is the grype runner.
type Runner struct{}

func init() { scan.Register(Runner{}) }

// Name is "grype".
func (Runner) Name() string { return Name }

// Phase is scan.PhaseMatch.
func (Runner) Phase() scan.Phase { return scan.PhaseMatch }

// Command is the grype image's entrypoint.
func (Runner) Command() []string { return []string{"/grype"} }

// Args matches the SBOM, or the purl file, at t.SBOMPath and writes
// JSON to the output path.
func (Runner) Args(t *scan.Target) []string {
	input := "sbom:" + t.SBOMPath
	if strings.HasSuffix(t.SBOMPath, PURLFileSuffix) {
		input = "purl:" + t.SBOMPath
	}
	return args(input, t.OutputPath)
}

// args matches input and writes JSON to out.
func args(input, out string) []string { return []string{input, "--quiet", "-o", "json", "--file", out} }

// PurlArgs matches the purl file at t.SBOMPath, whatever its name, for
// the effect pass (scan.PurlMatcher).
func (Runner) PurlArgs(t *scan.Target) []string {
	return args("purl:"+t.SBOMPath, t.OutputPath)
}

// document is the part of grype's JSON output Parse reads.
type document struct {
	Matches    []match `json:"matches"`
	Descriptor struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"descriptor"`
}

type match struct {
	Vulnerability          vulnerability   `json:"vulnerability"`
	RelatedVulnerabilities []vulnerability `json:"relatedVulnerabilities"`
	MatchDetails           []struct {
		Found struct {
			VersionConstraint string `json:"versionConstraint"`
		} `json:"found"`
	} `json:"matchDetails"`
	Artifact struct {
		Name      string `json:"name"`
		Version   string `json:"version"`
		PURL      string `json:"purl"`
		Locations []struct {
			Path string `json:"path"`
		} `json:"locations"`
	} `json:"artifact"`
}

type vulnerability struct {
	ID          string   `json:"id"`
	Severity    string   `json:"severity"`
	Description string   `json:"description"`
	URLs        []string `json:"urls"`
	CVSS        []struct {
		Type    string `json:"type"`
		Vector  string `json:"vector"`
		Metrics struct {
			BaseScore float64 `json:"baseScore"`
		} `json:"metrics"`
	} `json:"cvss"`
	EPSS []struct {
		EPSS float64 `json:"epss"`
	} `json:"epss"`
	KnownExploited []json.RawMessage `json:"knownExploited"`
	Fix            struct {
		Versions []string `json:"versions"`
		State    string   `json:"state"`
	} `json:"fix"`
}

// maxURLs caps an advisory's reference URLs.
const maxURLs = 5

// Parse reads grype's JSON into vulnerability findings, one per
// advisory and package, and the advisories they name. A document grype
// did not write fails.
func (Runner) Parse(r io.Reader, _ *scan.Target) (*findings.Result, error) {
	var doc document
	if err := json.NewDecoder(r).Decode(&doc); err != nil {
		return nil, fmt.Errorf("grype: %w: %w", ErrNotGrype, err)
	}
	if doc.Descriptor.Name != Name {
		return nil, fmt.Errorf("grype: %w: written by %q", ErrNotGrype, doc.Descriptor.Name)
	}
	res := &findings.Result{Full: true}
	advisories := map[string]int{}
	seen := map[string]bool{}
	for i := range doc.Matches {
		m := &doc.Matches[i]
		adv := advisory(m)
		if j, ok := advisories[adv.ID]; ok {
			res.Advisories[j] = merge(&res.Advisories[j], &adv)
		} else {
			advisories[adv.ID] = len(res.Advisories)
			res.Advisories = append(res.Advisories, adv)
		}
		f := finding(m, adv.ID)
		if seen[f.Fingerprint] {
			continue
		}
		seen[f.Fingerprint] = true
		res.Findings = append(res.Findings, f)
	}
	return res, nil
}

// finding is the match's finding under the canonical advisory id.
func finding(m *match, advisoryID string) findings.Finding {
	p := m.Artifact.PURL
	base, version, distro := "", m.Artifact.Version, ""
	if c, err := purl.Canonical(p); err == nil {
		p = c
		base, version, distro = purl.Base(c)
	}
	f := findings.Finding{
		Kind: findings.KindVulnerability, AdvisoryID: advisoryID,
		PURL: p, PURLBase: base, Version: version, Distro: distro,
		FixedVersions: slices.Clone(m.Vulnerability.Fix.Versions),
		FixState:      fixState(m.Vulnerability.Fix.State),
		Severity:      findings.ParseSeverity(m.Vulnerability.Severity),
		Title:         m.Vulnerability.Description,
	}
	if len(m.Artifact.Locations) > 0 {
		f.Location.File = strings.TrimPrefix(m.Artifact.Locations[0].Path, "/")
	}
	f.Fingerprint = findings.Fingerprint(&f, "")
	return f
}

// advisory is the match's advisory: the canonical id of the
// vulnerability and its related ones, the highest severity, CVSS and
// EPSS they report, and the known-exploited flag if any carries it.
func advisory(m *match) findings.Advisory {
	all := append([]vulnerability{m.Vulnerability}, m.RelatedVulnerabilities...)
	names := make([]string, 0, len(all))
	for i := range all {
		names = append(names, all[i].ID)
	}
	id, aliases := findings.CanonicalID(names...)
	a := findings.Advisory{ID: id, Aliases: aliases, Severity: findings.SeverityUnknown}
	for i := range all {
		v := &all[i]
		a.Severity = findings.Max(a.Severity, findings.ParseSeverity(v.Severity))
		if a.Summary == "" {
			a.Summary = v.Description
		}
		for _, c := range v.CVSS {
			if a.CVSS == nil || c.Metrics.BaseScore > *a.CVSS {
				score := c.Metrics.BaseScore
				a.CVSS, a.CVSSVector = &score, c.Vector
			}
		}
		for _, e := range v.EPSS {
			if a.EPSS == nil || e.EPSS > *a.EPSS {
				score := e.EPSS
				a.EPSS = &score
			}
		}
		a.KEV = a.KEV || len(v.KnownExploited) > 0
	}
	a.URLs = urls(all)
	if len(m.MatchDetails) > 0 {
		a.RangeText = m.MatchDetails[0].Found.VersionConstraint
	}
	return a
}

// merge folds b into a, for an advisory two matches name.
func merge(a, b *findings.Advisory) findings.Advisory {
	out := *a
	out.Severity = findings.Max(a.Severity, b.Severity)
	if b.CVSS != nil && (out.CVSS == nil || *b.CVSS > *out.CVSS) {
		out.CVSS, out.CVSSVector = b.CVSS, b.CVSSVector
	}
	if b.EPSS != nil && (out.EPSS == nil || *b.EPSS > *out.EPSS) {
		out.EPSS = b.EPSS
	}
	out.KEV = a.KEV || b.KEV
	for _, al := range b.Aliases {
		if !slices.Contains(out.Aliases, al) {
			out.Aliases = append(out.Aliases, al)
		}
	}
	slices.Sort(out.Aliases)
	return out
}

// urls are the first maxURLs distinct reference URLs.
func urls(vs []vulnerability) []string {
	var out []string
	for i := range vs {
		for _, u := range vs[i].URLs {
			if len(out) == maxURLs {
				return out
			}
			if !slices.Contains(out, u) {
				out = append(out, u)
			}
		}
	}
	return out
}

func fixState(s string) findings.FixState {
	switch findings.FixState(s) {
	case findings.FixFixed, findings.FixNotFixed, findings.FixWontFix:
		return findings.FixState(s)
	default:
		return findings.FixUnknown
	}
}

// DBEnv points grype at the database under dir. The match never
// updates it nor refuses it by age; CheckVulnDB updates it and judges
// its age against the runner's max_age.
func (Runner) DBEnv(dir string, update bool) map[string]string {
	const off = "false"
	env := map[string]string{
		"GRYPE_DB_CACHE_DIR":         dir,
		"GRYPE_CHECK_FOR_APP_UPDATE": off,
	}
	if !update {
		env["GRYPE_DB_AUTO_UPDATE"] = off
		env["GRYPE_DB_VALIDATE_AGE"] = off
		env["GRYPE_DB_REQUIRE_UPDATE_CHECK"] = off
	}
	return env
}

// DBUpdate updates the database.
func (Runner) DBUpdate() []string { return []string{"db", "update"} }

// DBStatus prints the database's status as JSON.
func (Runner) DBStatus() []string { return []string{"db", "status", "-o", "json"} }

// ErrNoDB is ParseDBStatus's error for a status with no build time.
var ErrNoDB = errors.New("grype: no database built")

// ParseDBStatus reads `grype db status -o json`.
func (Runner) ParseDBStatus(r io.Reader) (*scan.DBStatus, error) {
	var st struct {
		SchemaVersion string    `json:"schemaVersion"`
		Built         time.Time `json:"built"`
		Valid         bool      `json:"valid"`
	}
	if err := json.NewDecoder(r).Decode(&st); err != nil {
		return nil, fmt.Errorf("grype: db status: %w", err)
	}
	if st.Built.IsZero() {
		return nil, ErrNoDB
	}
	return &scan.DBStatus{Built: st.Built.UTC(), Schema: st.SchemaVersion, Valid: st.Valid}, nil
}
