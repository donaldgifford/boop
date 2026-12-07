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

// Package findings holds the records of DESIGN-0006: scans, SBOMs,
// components, advisories and findings, with the severity scale, the
// advisory identity rule and the finding fingerprint. Scanners and
// importers build these types; only internal/store writes them. The
// JSON form is the one events carry.
package findings

import (
	"time"
)

// Kind is what a finding is about.
type Kind string

// The finding kinds.
const (
	KindVulnerability Kind = "vulnerability"
	KindMisconfig     Kind = "misconfig"
	KindSecret        Kind = "secret"
	KindLicense       Kind = "license"
)

// FixState is whether the source knows of a fixed version.
type FixState string

// The fix states.
const (
	FixFixed    FixState = "fixed"
	FixNotFixed FixState = "not-fixed"
	FixWontFix  FixState = "wont-fix"
	FixUnknown  FixState = "unknown"
)

// State is a finding's lifecycle state.
type State string

// The finding states. Suppressed exists, and nothing writes it yet
// (DESIGN-0006 OQ8).
const (
	StateOpen       State = "open"
	StateResolved   State = "resolved"
	StateSuppressed State = "suppressed"
)

// Scope is how a component reached the repository.
type Scope string

// The component scopes.
const (
	ScopeDirect     Scope = "direct"
	ScopeTransitive Scope = "transitive"
	ScopeUnknown    Scope = "unknown"
)

// Scan is one scanner execution or import.
type Scan struct {
	ID            string `json:"id"`
	RepoID        int64  `json:"repo_id,omitempty"`
	Source        string `json:"source"`
	SourceVersion string `json:"source_version,omitempty"`
	CommitSHA     string `json:"commit_sha,omitempty"`
	// DBVersion is the vulnerability database build, when there is one.
	DBVersion  string     `json:"db_version,omitempty"`
	Outcome    string     `json:"outcome,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	CauseKey   string     `json:"cause_key,omitempty"`
}

// SBOM is a stored SBOM object: one current per repository and source.
type SBOM struct {
	RepoID         int64     `json:"repo_id"`
	CommitSHA      string    `json:"commit_sha"`
	Source         string    `json:"source"`
	Format         string    `json:"format"`
	ObjectKey      string    `json:"object_key"`
	SHA256         string    `json:"sha256"`
	ComponentCount int       `json:"component_count"`
	GeneratedAt    time.Time `json:"generated_at"`
}

// Component is one package in a repository's current component set.
type Component struct {
	PURL     string `json:"purl"`
	PURLBase string `json:"purl_base"`
	Version  string `json:"version,omitempty"`
	Distro   string `json:"distro,omitempty"`
	Scope    Scope  `json:"scope"`
	// Locations are the files it was found in.
	Locations []string `json:"locations,omitempty"`
}

// Advisory is one vulnerability, shared by every finding of it.
type Advisory struct {
	// ID is the canonical identifier: CVE, then GHSA, then the
	// source's own (CanonicalID).
	ID       string   `json:"id"`
	Aliases  []string `json:"aliases,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Severity Severity `json:"severity"`
	// CVSS is the highest base score reported, and its vector.
	CVSS       *float64 `json:"cvss,omitempty"`
	CVSSVector string   `json:"cvss_vector,omitempty"`
	// EPSS is the exploit prediction score, 0 to 1.
	EPSS *float64 `json:"epss,omitempty"`
	// KEV is set when the advisory is on CISA's known-exploited list.
	KEV         bool       `json:"kev,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	ModifiedAt  *time.Time `json:"modified_at,omitempty"`
	URLs        []string   `json:"urls,omitempty"`
	// RangeText is the affected range as the source wrote it, for
	// display only.
	RangeText string `json:"range_text,omitempty"`
}

// Location is where a finding sits.
type Location struct {
	File      string `json:"file,omitempty"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
	// Resource is the configuration resource a misconfiguration is on.
	Resource string `json:"resource,omitempty"`
	// Path is the component path to a transitive package.
	Path []string `json:"path,omitempty"`
}

// Finding is one issue in one repository from one source.
type Finding struct {
	Fingerprint string `json:"fingerprint"`
	Kind        Kind   `json:"kind"`
	// AdvisoryID is the vulnerability as the source named it; the store
	// attaches the finding to the canonical advisory through aliases.
	AdvisoryID string `json:"advisory_id,omitempty"`
	// RuleID is the scanner's rule for the other kinds.
	RuleID        string   `json:"rule_id,omitempty"`
	PURL          string   `json:"purl,omitempty"`
	PURLBase      string   `json:"purl_base,omitempty"`
	Version       string   `json:"version,omitempty"`
	Distro        string   `json:"distro,omitempty"`
	FixedVersions []string `json:"fixed_versions,omitempty"`
	FixState      FixState `json:"fix_state"`
	Severity      Severity `json:"severity"`
	Location      Location `json:"location"`
	// Title is one line for display: the rule's or advisory's.
	Title string `json:"title,omitempty"`
}

// Result is what one runner or import produced for a repository.
type Result struct {
	// SBOM is set when the runner produced one.
	SBOM       *SBOM       `json:"sbom,omitempty"`
	Components []Component `json:"components,omitempty"`
	Findings   []Finding   `json:"findings,omitempty"`
	Advisories []Advisory  `json:"advisories,omitempty"`
	// Full marks Findings as the source's whole set for the repository:
	// applying it resolves every open finding of the source it omits.
	// A partial set resolves nothing (DESIGN-0006 § Lifecycle).
	Full bool `json:"full"`
}
