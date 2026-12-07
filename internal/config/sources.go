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

package config

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/hcl/v2"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/donaldgifford/hclkit/pkg/hclkit/ctytypes"
)

// The import sources (DESIGN-0008 § boopd.hcl): each source block names
// where outside findings and SBOMs come from, the adapter that reads
// them and how they arrive. Sources need security enabled, and
// boopd-scan is the only binary that reads them.

// Source modes. drop is designed (a bucket of exports) and not built.
const (
	// SourcePull is a source boopd-scan polls on its Schedule.
	SourcePull = "pull"
	// SourcePush is a source a pipeline pushes to, through the push API
	// (IMPL-0007 Phase 11) or the CLI.
	SourcePush = "push"
	// SourceDrop is a bucket of exported documents; not built yet.
	SourceDrop = "drop"
)

// Source defaults.
const (
	// DefaultSourceEvery is how often a source's Schedule runs: a pull
	// for a pull source, the stale check for every source.
	DefaultSourceEvery = time.Hour
	// DefaultSourceStaleAfter is how long a source's finding goes unseen
	// before it is labelled stale, then resolved (DESIGN-0008 § Full and
	// partial results).
	DefaultSourceStaleAfter = 14 * 24 * time.Hour
	// DefaultSourceMaxDocument and the counts are a document's caps.
	DefaultSourceMaxDocument   = "50Mi"
	DefaultSourceMaxComponents = 50000
	DefaultSourceMaxFindings   = 20000
	// DefaultSourcePerHour is how many documents the push API takes for
	// a source in an hour.
	DefaultSourcePerHour = 600
)

// AdapterDependabot is the github-dependabot pull source: the open
// Dependabot alerts of every repository a scan App reaches.
const AdapterDependabot = "github-dependabot"

// PermissionDependabotAlerts is the GitHub App permission that reads
// Dependabot alerts ("Dependabot alerts" in the App's settings).
const PermissionDependabotAlerts = "vulnerability_alerts"

// sourceAdapters are the adapters boopd-scan has, and whether each can
// pull. internal/imports/decode has the format adapters and
// internal/imports/osv the osv pull; a test keeps them in step.
var sourceAdapters = map[string]bool{
	"cyclonedx": false, "spdx": false, "sarif": false, "boopd": false, "osv": true, AdapterDependabot: true,
}

// SourceAdapters are the adapter names a source block may use, sorted.
func SourceAdapters() []string { return slices.Sorted(maps.Keys(sourceAdapters)) }

var (
	sourceModeEnum = ctytypes.Enum("source.mode", []string{SourcePull, SourcePush, SourceDrop})
	sourceName     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

// sourceBlock is a source block, labelled with the source's name.
type sourceBlock struct {
	Name          string              `hcl:"name,label"`
	Adapter       string              `hcl:"adapter"`
	AdapterRange  hcl.Range           `hcl:"adapter,attr_value_range"`
	Mode          hcl.Expression      `hcl:"mode"`
	Every         hcl.Expression      `hcl:"every,optional"`
	StaleAfter    hcl.Expression      `hcl:"stale_after,optional"`
	Endpoint      *string             `hcl:"endpoint,optional"`
	EndpointRange hcl.Range           `hcl:"endpoint,attr_value_range"`
	App           *string             `hcl:"app,optional"`
	AppRange      hcl.Range           `hcl:"app,attr_value_range"`
	Writers       []sourceWriterBlock `hcl:"writer,block"`
	Limits        *sourceLimitsBlock  `hcl:"limits,block"`
	DefRange      hcl.Range           `hcl:",def_range"`
}

// sourceWriterBlock maps a push token to the source and the owners it
// may write for (DESIGN-0008 § Authentication for push).
type sourceWriterBlock struct {
	Issuer        string    `hcl:"issuer"`
	IssuerRange   hcl.Range `hcl:"issuer,attr_value_range"`
	Audience      string    `hcl:"audience"`
	AudienceRange hcl.Range `hcl:"audience,attr_value_range"`
	Claim         string    `hcl:"claim"`
	ClaimRange    hcl.Range `hcl:"claim,attr_value_range"`
	Owners        []string  `hcl:"owners"`
	OwnersRange   hcl.Range `hcl:"owners,attr_value_range"`
	Formats       []string  `hcl:"formats,optional"`
	FormatsRange  hcl.Range `hcl:"formats,attr_value_range"`
	DefRange      hcl.Range `hcl:",def_range"`
}

// sourceLimitsBlock caps one document of a source.
type sourceLimitsBlock struct {
	MaxDocument        *string   `hcl:"max_document,optional"`
	MaxDocumentRange   hcl.Range `hcl:"max_document,attr_value_range"`
	MaxComponents      *int      `hcl:"max_components,optional"`
	MaxComponentsRange hcl.Range `hcl:"max_components,attr_value_range"`
	MaxFindings        *int      `hcl:"max_findings,optional"`
	MaxFindingsRange   hcl.Range `hcl:"max_findings,attr_value_range"`
	PerHour            *int      `hcl:"per_hour,optional"`
	PerHourRange       hcl.Range `hcl:"per_hour,attr_value_range"`
}

// Source is a source block.
type Source struct {
	// Name is the source on every finding and SBOM it writes.
	Name    string
	Adapter string
	Mode    string
	// Every is the Schedule's interval: a pull and a stale check.
	Every time.Duration
	// StaleAfter is how long a finding goes unseen before it is labelled
	// stale; the next check resolves it.
	StaleAfter time.Duration
	// Endpoint overrides a pull adapter's API (osv: https://api.osv.dev).
	Endpoint string
	// App is the scan App a github-dependabot source reads alerts with.
	App string
	// Writers map push tokens to this source; empty for a source the
	// push API takes nothing for.
	Writers []*SourceWriter
	// MaxDocument, MaxComponents and MaxFindings cap one document.
	MaxDocument   int64
	MaxComponents int
	MaxFindings   int
	// PerHour caps the documents the push API takes for the source in
	// any hour.
	PerHour int
}

// SourceWriter is a writer block: a token from Issuer for Audience may
// push to the source for the owner its Claim names, when that owner is
// one of Owners, in one of Formats.
type SourceWriter struct {
	Issuer   string
	Audience string
	// Claim is the token claim that names the owner the token writes
	// for: repository_owner for a GitHub Actions token.
	Claim string
	// Owners are the owner logins a token may write for, lower-cased.
	Owners []string
	// Formats are the formats a token may push; the source's adapter
	// when the block names none.
	Formats []string
}

// Source returns the source named name, or nil.
func (c *Config) Source(name string) *Source {
	for _, s := range c.Sources {
		if s.Name == name {
			return s
		}
	}
	return nil
}

func (b *builder) sources(in []sourceBlock) []*Source {
	out := make([]*Source, 0, len(in))
	for i := range in {
		s := &in[i]
		src := &Source{
			Name: s.Name, Adapter: s.Adapter, Mode: b.enum(sourceModeEnum, s.Mode, ""),
			Every: b.duration(s.Every, DefaultSourceEvery), StaleAfter: b.duration(s.StaleAfter, DefaultSourceStaleAfter),
			Endpoint: deref(s.Endpoint), App: deref(s.App),
			MaxComponents: DefaultSourceMaxComponents, MaxFindings: DefaultSourceMaxFindings, PerHour: DefaultSourcePerHour,
		}
		for j := range s.Writers {
			w := &s.Writers[j]
			sw := &SourceWriter{Issuer: w.Issuer, Audience: w.Audience, Claim: w.Claim, Formats: slices.Clone(w.Formats)}
			for _, o := range w.Owners {
				sw.Owners = append(sw.Owners, strings.ToLower(strings.TrimSpace(o)))
			}
			if len(sw.Formats) == 0 {
				sw.Formats = []string{s.Adapter}
			}
			src.Writers = append(src.Writers, sw)
		}
		size := DefaultSourceMaxDocument
		var sizeRange hcl.Range
		if l := s.Limits; l != nil {
			size, sizeRange = derefOr(l.MaxDocument, size), l.MaxDocumentRange
			src.MaxComponents = derefOr(l.MaxComponents, src.MaxComponents)
			src.MaxFindings = derefOr(l.MaxFindings, src.MaxFindings)
			src.PerHour = derefOr(l.PerHour, src.PerHour)
		}
		if q, err := resource.ParseQuantity(size); err != nil || q.Sign() <= 0 {
			b.errorf(sizeRange, "Invalid max_document", "source %q limits.max_document %q must be a positive quantity, such as 20Mi.", s.Name, size)
		} else {
			src.MaxDocument = q.Value()
		}
		out = append(out, src)
	}
	return out
}

// validateSources checks the source blocks: security on, a unique name
// that is no scan runner's (a source writes findings under its name),
// a known adapter, a mode the adapter can serve, and positive caps.
func (b *builder) validateSources(cfg *Config, raw *fileSchema) {
	names := make(map[string]hcl.Range, len(raw.Sources))
	for i := range raw.Sources {
		s, src := &raw.Sources[i], cfg.Sources[i]
		if first, dup := names[s.Name]; dup {
			b.errorf(s.DefRange, "Duplicate source", "Source %q is already defined at %s.", s.Name, first)
		}
		names[s.Name] = s.DefRange
		if !cfg.Security.Enabled {
			b.errorf(s.DefRange, "Source without security", "source %q needs security { enabled = true }.", s.Name)
		}
		if !sourceName.MatchString(s.Name) {
			b.errorf(s.DefRange, "Invalid source name",
				"source %q: a name is lower-case letters, digits and dashes, at most 63, as it names objects and Schedules.", s.Name)
		}
		if _, runner := knownRunners[s.Name]; runner {
			b.errorf(s.DefRange, "Source named for a runner",
				"source %q has a scan runner's name; a source writes findings under its own name and cannot take a runner's.", s.Name)
		}
		pulls, known := sourceAdapters[s.Adapter]
		if !known {
			b.errorf(s.AdapterRange, "Unknown adapter", "source %q: adapter %q; boopd-scan has %s.", s.Name, s.Adapter,
				strings.Join(SourceAdapters(), ", "))
		}
		b.validateSourceMode(s, src, known && !pulls)
		if src.Endpoint != "" {
			if u, err := url.Parse(src.Endpoint); err != nil || u.Host == "" || (u.Scheme != schemeHTTPS && u.Scheme != schemeHTTP) {
				b.errorf(s.EndpointRange, "Invalid endpoint", "source %q endpoint %q must be an http or https URL.", s.Name, src.Endpoint)
			}
		}
		b.validateSourceLimits(s)
		b.validateSourceWriters(s, src)
		b.validateSourceApp(cfg, s, src)
	}
}

// validateSourceWriters checks the writer blocks: on a push source only,
// each with an issuer as api.auth's, an audience, a claim, owners and
// formats the importer decodes.
func (b *builder) validateSourceWriters(s *sourceBlock, src *Source) {
	if len(s.Writers) > 0 && src.Mode != SourcePush {
		b.errorf(s.Writers[0].DefRange, "Writer on a source that is not pushed",
			"source %q: a writer block maps push tokens, and the source's mode is %q, not %q.", s.Name, src.Mode, SourcePush)
	}
	for i := range s.Writers {
		w := &s.Writers[i]
		if !issuerURL(w.Issuer) {
			b.errorf(w.IssuerRange, "Invalid issuer", "source %q writer issuer %q must be an https URL (http only on loopback).",
				s.Name, w.Issuer)
		}
		if strings.TrimSpace(w.Audience) == "" {
			b.errorf(w.AudienceRange, "Invalid audience", "source %q writer audience must not be empty.", s.Name)
		}
		if strings.TrimSpace(w.Claim) == "" {
			b.errorf(w.ClaimRange, "Invalid claim", "source %q writer claim must name the token claim that holds the owner.", s.Name)
		}
		if len(w.Owners) == 0 || slices.ContainsFunc(w.Owners, func(o string) bool { return strings.TrimSpace(o) == "" }) {
			b.errorf(w.OwnersRange, "Invalid owners", "source %q writer owners must list at least one owner login, none empty.", s.Name)
		}
		for _, f := range w.Formats {
			if _, ok := sourceAdapters[f]; !ok {
				b.errorf(w.FormatsRange, "Unknown format", "source %q writer format %q; boopd-scan decodes %s.", s.Name, f,
					strings.Join(SourceAdapters(), ", "))
			}
		}
	}
}

// validateSourceApp checks app: a github-dependabot source names an App
// of role scan whose tokens ask for Dependabot alerts; no other adapter
// takes one.
func (b *builder) validateSourceApp(cfg *Config, s *sourceBlock, src *Source) {
	if s.Adapter != AdapterDependabot {
		if s.App != nil {
			b.errorf(s.AppRange, "App on a source that reads no App",
				"source %q: app is for adapter %q only; %q reads no GitHub App.", s.Name, AdapterDependabot, s.Adapter)
		}
		return
	}
	if src.App == "" {
		b.errorf(s.DefRange, "Missing app", "source %q: adapter %q needs app, the scan App that reads the alerts.", s.Name, AdapterDependabot)
		return
	}
	rng := s.AppRange
	var app *App
	for _, a := range cfg.Apps {
		if a.Name == src.App {
			app = a
		}
	}
	switch {
	case app == nil:
		b.errorf(rng, "Unknown app", "source %q: app %q is not in the file.", s.Name, src.App)
	case app.Role != RoleScan:
		b.errorf(rng, "App is not a scan App",
			"source %q: app %q has role %q; Dependabot alerts are read with an App of role %q, which can only read.",
			s.Name, src.App, app.Role, RoleScan)
	case app.Permissions[PermissionDependabotAlerts] != PermissionRead:
		b.errorf(rng, "App cannot read Dependabot alerts",
			"source %q: app %q's permissions need %s = %q (\"Dependabot alerts: read\" in the App's settings).",
			s.Name, src.App, PermissionDependabotAlerts, PermissionRead)
	}
}

// validateSourceMode checks the mode is set, built and one the adapter
// can serve.
func (b *builder) validateSourceMode(s *sourceBlock, src *Source, cannotPull bool) {
	switch src.Mode {
	case "":
		if isNull(s.Mode, b.ctx) {
			b.errorf(s.DefRange, "Missing mode", "source %q needs a mode: %q or %q.", s.Name, SourcePull, SourcePush)
		}
	case SourcePull:
		if cannotPull {
			b.errorf(s.Mode.Range(), "Adapter cannot pull", "source %q: adapter %q decodes documents and pulls nothing; use mode %q.",
				s.Name, s.Adapter, SourcePush)
		}
	case SourceDrop:
		b.errorf(s.Mode.Range(), "Drop sources not built", "source %q: mode %q is designed and not built yet.", s.Name, SourceDrop)
	}
}

// validateSourceLimits checks the counts are positive; build checks
// max_document.
func (b *builder) validateSourceLimits(s *sourceBlock) {
	l := s.Limits
	if l == nil {
		return
	}
	if l.MaxComponents != nil && *l.MaxComponents < 1 {
		b.errorf(l.MaxComponentsRange, "Invalid max_components", "source %q limits.max_components must be at least 1.", s.Name)
	}
	if l.MaxFindings != nil && *l.MaxFindings < 1 {
		b.errorf(l.MaxFindingsRange, "Invalid max_findings", "source %q limits.max_findings must be at least 1.", s.Name)
	}
	if l.PerHour != nil && *l.PerHour < 1 {
		b.errorf(l.PerHourRange, "Invalid per_hour", "source %q limits.per_hour must be at least 1.", s.Name)
	}
}
