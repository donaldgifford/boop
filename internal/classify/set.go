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

package classify

import (
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"

	packageurl "github.com/package-url/packageurl-go"

	"github.com/donaldgifford/boop/internal/config"
)

// Plan is which classifiers run (DESIGN-0011 § boopd.hcl).
type Plan struct {
	// UsePublic is shown for a public package, UsePrivate for any other;
	// empty classifies none.
	UsePublic, UsePrivate string
	// Shadow run beside the shown one and are stored, not shown.
	Shadow []string
	// PublicRegistries are the purl types a package may be public in.
	PublicRegistries []string
	// MaxPerDay caps each classifier's calls a UTC day.
	MaxPerDay int
	// Spend is each classifier's spend cap and prices, by name; one not
	// named has neither.
	Spend map[string]Spend
}

// Spend is a classifier's daily spend cap and its prices, all in US
// dollars (DESIGN-0011 § Budget, amended 2026-12-08).
type Spend struct {
	// MaxPerDay is 0 for no cap.
	MaxPerDay float64
	// InputPerMtok and OutputPerMtok are dollars a million tokens.
	InputPerMtok, OutputPerMtok float64
}

// Set is the configured classifiers and the plan that picks among them.
type Set struct {
	plan        Plan
	classifiers map[string]Classifier
}

// NewSet returns the set of classifiers in cs under plan.
func NewSet(plan *Plan, cs ...Classifier) *Set {
	s := &Set{plan: *plan, classifiers: make(map[string]Classifier, len(cs))}
	for _, c := range cs {
		s.classifiers[c.Name()] = c
	}
	return s
}

// FromConfig builds the set a's classifiers describe, with their keys
// read (Config.ReadClassifierSecrets). It returns nil when a runs no
// classifier.
func FromConfig(a *config.Assessment, hc *http.Client) (*Set, error) {
	if !a.Classifying() {
		return nil, nil //nolint:nilnil // nil is "no classifier", not an error
	}
	cs := make([]Classifier, 0, len(a.Classifiers))
	for _, c := range a.Classifiers {
		eps := make([]Endpoint, 0, len(c.Endpoints))
		for _, e := range c.Endpoints {
			eps = append(eps, Endpoint{Name: e.Name, URL: e.URL, Model: e.Model, Local: e.Local, APIKey: e.APIKey.Reveal()})
		}
		cl, err := New(&Options{
			Name: c.Name, Provider: c.Provider, Endpoints: eps, MaxInputBytes: a.MaxInputBytes, HTTP: hc, AllowPrivate: c.AllowPrivate,
		})
		if err != nil {
			return nil, err
		}
		cs = append(cs, cl)
	}
	spend := make(map[string]Spend, len(a.Classifiers))
	for _, c := range a.Classifiers {
		spend[c.Name] = Spend{MaxPerDay: c.MaxSpendPerDay, InputPerMtok: c.InputPrice, OutputPerMtok: c.OutputPrice}
	}
	s := NewSet(&Plan{
		UsePublic: a.UsePublic, UsePrivate: a.UsePrivate, Shadow: a.Shadow,
		PublicRegistries: a.PublicRegistries, MaxPerDay: a.MaxPerDay, Spend: spend,
	}, cs...)
	for _, n := range s.names() {
		if s.classifiers[n] == nil {
			return nil, fmt.Errorf("classifier %q is not configured", n)
		}
	}
	return s, nil
}

// names are the classifiers the plan names.
func (s *Set) names() []string {
	var out []string
	for _, n := range append([]string{s.plan.UsePublic, s.plan.UsePrivate}, s.plan.Shadow...) {
		if n != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// MaxPerDay is each classifier's daily cap.
func (s *Set) MaxPerDay() int { return s.plan.MaxPerDay }

// SpendCap is classifier name's daily spend cap in micro-dollars; 0 is
// none.
func (s *Set) SpendCap(name string) int64 {
	return int64(math.Round(s.plan.Spend[name].MaxPerDay * 1e6))
}

// HasBudget reports whether classifier name may make another call today,
// with calls made and spentMicros spent.
func (s *Set) HasBudget(name string, calls int, spentMicros int64) bool {
	c := s.SpendCap(name)
	return calls < s.plan.MaxPerDay && (c <= 0 || spentMicros < c)
}

// Cost is what a call with usage u cost classifier name, in
// micro-dollars, rounded up: a price a million tokens is micro-dollars a
// token.
func (s *Set) Cost(name string, u *Usage) int64 {
	p := s.plan.Spend[name]
	return int64(math.Ceil(float64(u.InputTokens)*p.InputPerMtok + float64(u.OutputTokens)*p.OutputPerMtok))
}

// Classifier is the classifier named name, nil if none is.
func (s *Set) Classifier(name string) Classifier { return s.classifiers[name] }

// Version is the version classifier name asks under, part of its
// classifications' key; PromptVersion when no classifier is named name.
func (s *Set) Version(name string) string {
	if c := s.classifiers[name]; c != nil {
		return c.Version()
	}
	return PromptVersion
}

// ByVersion are the classifiers the plan names, by the version each asks
// under.
func (s *Set) ByVersion() map[string][]string {
	out := map[string][]string{}
	for _, n := range s.names() {
		v := s.Version(n)
		out[v] = append(out[v], n)
	}
	return out
}

// Shown is the classifier whose answer is shown for a public or private
// package; empty when none is. A private package's is empty unless it
// can reach a local endpoint.
func (s *Set) Shown(public bool) string {
	n := s.plan.UsePrivate
	if public {
		n = s.plan.UsePublic
	}
	if c := s.classifiers[n]; c == nil || (!public && !c.CanPrivate()) {
		return ""
	}
	return n
}

// Targets are the classifiers that run for a public or private package:
// the shown one first, then each shadow that can take it.
func (s *Set) Targets(public bool) []string {
	var out []string
	if n := s.Shown(public); n != "" {
		out = append(out, n)
	}
	for _, n := range s.plan.Shadow {
		c := s.classifiers[n]
		if c == nil || slices.Contains(out, n) || (!public && !c.CanPrivate()) {
			continue
		}
		out = append(out, n)
	}
	return out
}

// Shadow reports a classifier that runs but is not shown.
func (s *Set) Shadow(name string) bool { return slices.Contains(s.plan.Shadow, name) }

// Public reports whether a package may go to an endpoint that is not
// local (DESIGN-0011 § What the model is given): its purl type is on the
// public_registries allowlist, it names no other registry
// (repository_url), and its namespace is not one of the fleet's own
// owners, as a Go module under github.com/<owner>/ or an npm scope
// @<owner> would be. Anything that does not parse is not public.
func (s *Set) Public(purl string, owners []string) bool {
	p, err := packageurl.FromString(purl)
	if err != nil || !slices.Contains(s.plan.PublicRegistries, p.Type) {
		return false
	}
	if _, ok := p.Qualifiers.Map()["repository_url"]; ok {
		return false
	}
	var owner string
	switch p.Type {
	case "golang":
		parts := strings.Split(p.Namespace, "/")
		if len(parts) >= 2 && strings.EqualFold(parts[0], "github.com") {
			owner = parts[1]
		}
	case "npm":
		owner = strings.TrimPrefix(p.Namespace, "@")
	}
	return owner == "" || !slices.ContainsFunc(owners, func(o string) bool { return strings.EqualFold(o, owner) })
}
