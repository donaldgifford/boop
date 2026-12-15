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
	"bytes"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
)

// Classifier providers (DESIGN-0011 § Providers).
const (
	ProviderOpenAICompatible = "openai-compatible"
	ProviderAnthropic        = "anthropic"
	// ProviderSystemOne is TypeSafe's System One API, which serves Jev
	// (DESIGN-0011 § A System One classifier).
	ProviderSystemOne = "systemone"
)

// providers are the classifier providers, in the order errors name them.
var providers = []string{ProviderOpenAICompatible, ProviderAnthropic, ProviderSystemOne}

// Assessment defaults and bounds (DESIGN-0011 § Budget).
const (
	DefaultMaxPerDay     = 500
	DefaultMaxInputBytes = 16384
	// DefaultAnthropicURL is an anthropic classifier's url when it names
	// none.
	DefaultAnthropicURL = "https://api.anthropic.com"
	// DefaultSystemOneURL is a systemone classifier's url when it names
	// none.
	DefaultSystemOneURL = "https://api.typesafe.ai"
	// DefaultSystemOneInputPrice is a systemone classifier's
	// input_price_per_mtok when it names none: TypeSafe's list price for
	// jev-1.14.0 on 2026-12-08, in US dollars. Output tokens are free.
	DefaultSystemOneInputPrice = 0.042

	maxMaxPerDay     = 100000
	minMaxInputBytes = 4096
	maxMaxInputBytes = 262144
)

// DefaultPublicRegistries are the purl types a package may be public in
// when public_registries is not set.
var DefaultPublicRegistries = []string{"npm", "pypi", "golang", "cargo", "gem", "maven", "nuget"}

// Assessment is the assessment block (DESIGN-0011 § boopd.hcl): each
// proposed update's signals and, once a pull request is decided, its
// outcome, computed by boopd-scan from the store, and with classifiers
// a small model's reading of its release notes. Off by default; with no
// classifier named by use_public, use_private or shadow nothing is sent
// to a model.
type Assessment struct {
	// Enabled runs AssessWorkflow on boopd-scan and shows the
	// assessment in the API.
	Enabled bool
	// Classifiers in file order.
	Classifiers []*Classifier
	// UsePublic classifies packages from public registries and is shown;
	// UsePrivate classifies every other package, through local endpoints
	// only. Empty classifies none.
	UsePublic, UsePrivate string
	// Shadow classifiers run and are stored, not shown.
	Shadow []string
	// PublicRegistries are the purl types a package may be public in.
	PublicRegistries []string
	// MaxPerDay caps each classifier's calls in a UTC day; MaxInputBytes
	// caps one call's prompt.
	MaxPerDay     int
	MaxInputBytes int
	// Langfuse records classifier calls in Langfuse (DESIGN-0014).
	Langfuse Langfuse
}

// Classifier is one classifier block: a model and the endpoints that
// serve it, in `use` order.
type Classifier struct {
	Name      string
	Provider  string
	Model     string
	Endpoints []*ClassifierEndpoint
	// AllowPrivate sends private packages to every endpoint, local or not
	// (DESIGN-0011 OQ4, amended 2026-12-09).
	AllowPrivate bool
	// MaxSpendPerDay caps what the classifier's calls cost in a UTC day,
	// in US dollars; 0 is no cap beyond max_per_day.
	MaxSpendPerDay float64
	// InputPrice and OutputPrice are US dollars a million tokens, which
	// each call's usage is costed at.
	InputPrice, OutputPrice float64
}

// ClassifierEndpoint is one place that serves a classifier's model.
type ClassifierEndpoint struct {
	Name string
	URL  string
	// Model is the endpoint's name for the model: its own model, else
	// the classifier's.
	Model string
	// Local is true when input sent here stays inside the deployment.
	Local bool
	// APIKeySecretRef names its key, nil for none; ReadClassifierSecrets
	// reads it into APIKey.
	APIKeySecretRef *SecretRef
	APIKey          Secret
}

// Classifying reports whether the assessment runs any classifier.
func (a *Assessment) Classifying() bool {
	return a.Enabled && len(a.Classifiers) > 0 && (a.UsePublic != "" || a.UsePrivate != "" || len(a.Shadow) > 0)
}

// Classifier is the classifier named name, nil if none is.
func (a *Assessment) Classifier(name string) *Classifier {
	for _, c := range a.Classifiers {
		if c.Name == name {
			return c
		}
	}
	return nil
}

// Shown are the classifiers whose answers are shown: use_public and
// use_private, when set.
func (a *Assessment) Shown() []string {
	var out []string
	for _, n := range []string{a.UsePublic, a.UsePrivate} {
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// ReadClassifierSecrets reads each classifier endpoint's key from the
// file its api_key_secret_ref names under SecretsDir, trimmed of
// surrounding whitespace. boopd-scan calls it once at start when it
// classifies; nothing else reads the keys. Every failure is reported.
func (c *Config) ReadClassifierSecrets() error {
	var errs []error
	for _, cl := range c.Assessment.Classifiers {
		for _, e := range cl.Endpoints {
			if e.APIKeySecretRef == nil {
				continue
			}
			v, err := readSecret(e.APIKeySecretRef.Path(c.SecretsDir))
			if err != nil {
				errs = append(errs, fmt.Errorf("classifier %q endpoint %q key: %w", cl.Name, e.Name, err))
				continue
			}
			e.APIKey = Secret{value: bytes.TrimSpace(v.value)}
		}
	}
	return errors.Join(errs...)
}

func (b *builder) buildAssessment(in *assessmentBlock) Assessment {
	if in == nil {
		return Assessment{Langfuse: buildLangfuse(nil)}
	}
	out := Assessment{
		Langfuse:         buildLangfuse(in.Langfuse),
		Enabled:          derefOr(in.Enabled, false),
		UsePublic:        derefOr(in.UsePublic, ""),
		UsePrivate:       derefOr(in.UsePrivate, ""),
		Shadow:           slices.Clone(in.Shadow),
		PublicRegistries: slices.Clone(DefaultPublicRegistries),
		MaxPerDay:        derefOr(in.MaxPerDay, DefaultMaxPerDay),
		MaxInputBytes:    derefOr(in.MaxInputBytes, DefaultMaxInputBytes),
	}
	if !isNull(in.PublicRegistries, b.ctx) {
		out.PublicRegistries = b.stringList(in.PublicRegistries)
	}
	for i := range in.Classifiers {
		out.Classifiers = append(out.Classifiers, buildClassifier(&in.Classifiers[i]))
	}
	return out
}

// buildClassifier resolves a classifier's endpoints into `use` order.
// Its own url, local and api_key_secret_ref are shorthand for one
// endpoint named after it.
func buildClassifier(in *classifierBlock) *Classifier {
	out := &Classifier{
		Name:     in.Name,
		Provider: in.Provider,
		Model:    in.Model,
		AllowPrivate: derefOr(
			in.AllowPrivate,
			false,
		),
		MaxSpendPerDay: derefOr(in.MaxSpendPerDay, 0),
		InputPrice:     derefOr(in.InputPrice, 0),
		OutputPrice:    derefOr(in.OutputPrice, 0),
	}
	if in.Provider == ProviderSystemOne && in.InputPrice == nil {
		out.InputPrice = DefaultSystemOneInputPrice
	}
	if len(in.Endpoints) == 0 {
		u := derefOr(in.URL, defaultURL(in.Provider))
		out.Endpoints = []*ClassifierEndpoint{{
			Name: in.Name, URL: u, Model: in.Model, Local: derefOr(in.Local, false), APIKeySecretRef: secretRef(in.APIKeySecretRef),
		}}
		return out
	}
	byName := make(map[string]*ClassifierEndpoint, len(in.Endpoints))
	order := make([]string, 0, len(in.Endpoints))
	for i := range in.Endpoints {
		e := &in.Endpoints[i]
		byName[e.Name] = &ClassifierEndpoint{
			Name: e.Name, URL: e.URL, Model: derefOr(e.Model, in.Model), Local: derefOr(e.Local, false),
			APIKeySecretRef: secretRef(e.APIKeySecretRef),
		}
		order = append(order, e.Name)
	}
	if in.Use != nil {
		order = in.Use
	}
	for _, n := range order {
		if e := byName[n]; e != nil && !slices.Contains(out.Endpoints, e) {
			out.Endpoints = append(out.Endpoints, e)
		}
	}
	return out
}

// defaultURL is provider's url when a classifier names none: empty for
// openai-compatible, which has no default.
func defaultURL(provider string) string {
	switch provider {
	case ProviderAnthropic:
		return DefaultAnthropicURL
	case ProviderSystemOne:
		return DefaultSystemOneURL
	}
	return ""
}

// validateAssessment checks the classifiers and the plan, and that an
// enabled assessment has boopd-scan to run it: security on and scans,
// as the effects need.
func (b *builder) validateAssessment(cfg *Config, in *assessmentBlock) {
	if in == nil {
		return
	}
	b.validateClassifiers(cfg, in)
	if !cfg.Assessment.Enabled {
		return
	}
	switch {
	case !cfg.Security.Enabled:
		b.errorf(in.DefRange, "Assessment without security", "assessment needs security { enabled = true }.")
	case !cfg.Capabilities().Scans:
		b.errorf(in.DefRange, "Assessment without scans",
			"assessment runs on boopd-scan; it needs an app of role %q, the scans block and a runner of phase %q.", RoleScan, PhaseTree)
	}
}

func (b *builder) validateClassifiers(cfg *Config, in *assessmentBlock) {
	a := &cfg.Assessment
	seen := map[string]bool{}
	for i := range in.Classifiers {
		c := &in.Classifiers[i]
		if seen[c.Name] {
			b.errorf(c.DefRange, "Duplicate classifier", "classifier %q is declared twice.", c.Name)
		}
		seen[c.Name] = true
		b.validateClassifier(c)
	}
	b.validatePlan(a, in)
	if a.MaxPerDay < 1 || a.MaxPerDay > maxMaxPerDay {
		b.errorf(rangeOr(in.MaxPerDayRange, in.DefRange), "Invalid max_per_day",
			"assessment.max_per_day %d must be between 1 and %d.", a.MaxPerDay, maxMaxPerDay)
	}
	if a.MaxInputBytes < minMaxInputBytes || a.MaxInputBytes > maxMaxInputBytes {
		b.errorf(rangeOr(in.MaxInputBytesRange, in.DefRange), "Invalid max_input_bytes",
			"assessment.max_input_bytes %d must be between %d and %d.", a.MaxInputBytes, minMaxInputBytes, maxMaxInputBytes)
	}
}

// validatePlan checks the names use_public, use_private and shadow give.
func (b *builder) validatePlan(a *Assessment, in *assessmentBlock) {
	named := func(what, n string, r hcl.Range) *Classifier {
		if n == "" {
			return nil
		}
		c := a.Classifier(n)
		if c == nil {
			b.errorf(r, "Unknown classifier", "assessment.%s %q names no classifier block.", what, n)
		}
		return c
	}
	named("use_public", a.UsePublic, rangeOr(in.UsePublicRange, in.DefRange))
	if c := named("use_private", a.UsePrivate, rangeOr(in.UsePrivateRange, in.DefRange)); c != nil && !hasLocal(c) && !c.AllowPrivate {
		b.errorf(in.UsePrivateRange, "Private classifier not local",
			"assessment.use_private %q has no endpoint with local = true; private packages are sent to local endpoints only, "+
				"unless the classifier says allow_private = true.", c.Name)
	}
	for i, n := range a.Shadow {
		named("shadow", n, rangeOr(in.ShadowRange, in.DefRange))
		switch {
		case n == a.UsePublic || n == a.UsePrivate:
			b.errorf(in.ShadowRange, "Shown classifier in shadow", "classifier %q is shown (use_public or use_private) and in shadow.", n)
		case slices.Contains(a.Shadow[:i], n):
			b.errorf(in.ShadowRange, "Duplicate shadow", "assessment.shadow lists %q twice.", n)
		}
	}
	if len(a.PublicRegistries) == 0 && !isNull(in.PublicRegistries, b.ctx) && a.UsePublic != "" {
		b.warnf(in.PublicRegistries.Range(), "No public registries",
			"assessment.public_registries is empty: every package is private, and use_public classifies none.")
	}
}

func hasLocal(c *Classifier) bool {
	return slices.ContainsFunc(c.Endpoints, func(e *ClassifierEndpoint) bool { return e.Local })
}

func (b *builder) validateClassifier(c *classifierBlock) {
	what := fmt.Sprintf("classifier %q", c.Name)
	if !slices.Contains(providers, c.Provider) {
		b.errorf(c.ProviderRange, "Invalid provider", "%s provider %q must be %q, %q or %q.",
			what, c.Provider, ProviderOpenAICompatible, ProviderAnthropic, ProviderSystemOne)
	}
	if strings.TrimSpace(c.Model) == "" {
		b.errorf(rangeOr(c.ModelRange, c.DefRange), "Invalid model", "%s needs a model.", what)
	}
	b.validateSpend(what, c)
	shorthand := c.URL != nil || c.Local != nil || c.APIKeySecretRef != nil
	if len(c.Endpoints) == 0 {
		b.validateShorthand(what, c)
		return
	}
	if shorthand {
		b.errorf(
			c.DefRange,
			"Endpoint and shorthand",
			"%s has endpoint blocks and its own url, local or api_key_secret_ref; use one or the other.",
			what,
		)
	}
	b.validateEndpoints(what, c)
}

// validateSpend checks a classifier's spend cap and prices: none
// negative, and a cap only with an input price to cost calls at, which a
// systemone classifier has by default.
func (b *builder) validateSpend(what string, c *classifierBlock) {
	for _, v := range []struct {
		name string
		p    *float64
		r    hcl.Range
	}{
		{"max_spend_per_day", c.MaxSpendPerDay, c.MaxSpendRange},
		{"input_price_per_mtok", c.InputPrice, c.InputPriceRange},
		{"output_price_per_mtok", c.OutputPrice, c.OutPriceRange},
	} {
		if v.p != nil && (math.IsNaN(*v.p) || *v.p < 0) {
			b.errorf(rangeOr(v.r, c.DefRange), "Invalid "+v.name, "%s %s must be zero or more.", what, v.name)
		}
	}
	if derefOr(c.MaxSpendPerDay, 0) > 0 && c.InputPrice == nil && c.Provider != ProviderSystemOne {
		b.errorf(rangeOr(c.MaxSpendRange, c.DefRange), "Spend cap without a price",
			"%s max_spend_per_day needs input_price_per_mtok (and output_price_per_mtok when output is billed) to cost its calls.", what)
	}
}

// validateShorthand checks a classifier with no endpoint blocks: its own
// url, or its provider's default, is its one endpoint.
func (b *builder) validateShorthand(what string, c *classifierBlock) {
	if c.Use != nil {
		b.errorf(c.UseRange, "Use without endpoints", "%s.use names endpoint blocks, and it has none.", what)
	}
	if u := derefOr(c.URL, defaultURL(c.Provider)); u != "" {
		b.validateEndpoint(what, u, derefOr(c.Local, false), c.URLRange, c.APIKeySecretRef, c.DefRange)
		return
	}
	if c.Provider == ProviderOpenAICompatible {
		b.errorf(c.DefRange, "No endpoint", "%s needs a url or endpoint blocks.", what)
	}
	if c.APIKeySecretRef != nil {
		b.validateSecretRef(c.APIKeySecretRef, what+" api_key_secret_ref")
	}
}

// validateEndpoints checks a classifier's endpoint blocks and use.
func (b *builder) validateEndpoints(what string, c *classifierBlock) {
	names := map[string]bool{}
	for i := range c.Endpoints {
		e := &c.Endpoints[i]
		if names[e.Name] {
			b.errorf(e.DefRange, "Duplicate endpoint", "%s endpoint %q is declared twice.", what, e.Name)
		}
		names[e.Name] = true
		b.validateEndpoint(fmt.Sprintf("%s endpoint %q", what, e.Name), e.URL, derefOr(e.Local, false), e.URLRange, e.APIKeySecretRef, e.DefRange)
	}
	for i, n := range c.Use {
		switch {
		case !names[n]:
			b.errorf(c.UseRange, "Unknown endpoint", "%s.use names %q, which is no endpoint block.", what, n)
		case slices.Contains(c.Use[:i], n):
			b.errorf(c.UseRange, "Duplicate endpoint", "%s.use lists %q twice.", what, n)
		}
	}
	if c.Use != nil && len(c.Use) == 0 {
		b.errorf(c.UseRange, "Empty use", "%s.use is empty; leave it out to use every endpoint in file order.", what)
	}
}

// validateEndpoint checks an endpoint's URL: http or https with a host
// and nothing but a path, and https unless the endpoint is local, since
// its key and the notes cross the network.
func (b *builder) validateEndpoint(what, raw string, local bool, r hcl.Range, key *secretRefBlock, def hcl.Range) {
	if key != nil {
		b.validateSecretRef(key, what+" api_key_secret_ref")
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http"):
		b.errorf(rangeOr(r, def), "Invalid endpoint url", "%s url %q must be an absolute http or https URL.", what, raw)
	case u.User != nil || u.RawQuery != "" || u.Fragment != "":
		b.errorf(rangeOr(r, def), "Invalid endpoint url", "%s url %q must not carry credentials, a query or a fragment.", what, raw)
	case u.Scheme != "https" && !local:
		b.errorf(rangeOr(r, def), "Endpoint not https", "%s url %q must be https: only a local endpoint may use http.", what, raw)
	}
}
