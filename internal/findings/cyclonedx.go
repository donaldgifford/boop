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

package findings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrNotCycloneDX is returned for a document that is not a CycloneDX
// BOM.
var ErrNotCycloneDX = errors.New("not a CycloneDX BOM")

// BOMComponent is the part of a CycloneDX component the component set
// reads. internal/imports/decode, which decodes CycloneDX with the
// upstream library for boopd-scan, fills it from the library's type, so
// no package but decode imports the library (IMPL-0007 10.2).
type BOMComponent struct {
	BOMRef     string        `json:"bom-ref"`
	PURL       string        `json:"purl"`
	Properties []BOMProperty `json:"properties"`
}

// BOMProperty is a CycloneDX name and value property.
type BOMProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// BOMDependency is one entry of a CycloneDX dependency graph. DependsOn
// is nil when the entry has no dependsOn list at all.
type BOMDependency struct {
	Ref       string    `json:"ref"`
	DependsOn *[]string `json:"dependsOn"`
}

// bom is the subset of a CycloneDX JSON BOM ComponentsFromCycloneDX
// reads.
type bom struct {
	BOMFormat    string          `json:"bomFormat"`
	Components   []BOMComponent  `json:"components"`
	Dependencies []BOMDependency `json:"dependencies"`
}

// ComponentsFromCycloneDX reads the component set of a CycloneDX JSON
// BOM, the format SBOMs are stored in (DESIGN-0006 OQ4); store rebuild
// reads stored SBOMs with it. Only components with a purl are kept; the
// purl is as the BOM gives it, and the store canonicalizes it.
func ComponentsFromCycloneDX(data []byte) ([]Component, error) {
	var b bom
	if err := json.NewDecoder(bytes.NewReader(data)).Decode(&b); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotCycloneDX, err)
	}
	if b.BOMFormat != "CycloneDX" {
		return nil, fmt.Errorf("%w: bomFormat %q", ErrNotCycloneDX, b.BOMFormat)
	}
	return ComponentsFromBOM(b.Components, b.Dependencies), nil
}

// ComponentsFromBOM is the component set of a BOM's components and
// dependency graph.
//
// Scope comes from the dependency graph: a component a root depends on
// (a root being one nothing depends on, such as the project itself) is
// direct, any other depended-on component is transitive, and the rest
// are unknown. Locations are Syft's syft:location:<n>:path properties.
func ComponentsFromBOM(components []BOMComponent, deps []BOMDependency) []Component {
	scopes := graphScopes(deps)
	var out []Component
	for i := range components {
		c := &components[i]
		if c.PURL == "" {
			continue
		}
		scope, ok := scopes[c.BOMRef]
		if !ok {
			scope = ScopeUnknown
		}
		out = append(out, Component{PURL: c.PURL, Scope: scope, Locations: locations(c.Properties)})
	}

	return out
}

// graphScopes classifies every ref the dependency graph names.
func graphScopes(deps []BOMDependency) map[string]Scope {
	out := make(map[string]Scope)

	dependedOn := make(map[string]bool)
	for _, d := range deps {
		if d.DependsOn != nil {
			for _, ref := range *d.DependsOn {
				dependedOn[ref] = true
			}
		}
	}
	for _, d := range deps {
		if dependedOn[d.Ref] || d.DependsOn == nil {
			continue
		}
		// d is a root: what it depends on is direct.
		for _, ref := range *d.DependsOn {
			out[ref] = ScopeDirect
		}
	}
	for ref := range dependedOn {
		if _, ok := out[ref]; !ok {
			out[ref] = ScopeTransitive
		}
	}

	return out
}

// locations reads Syft's location properties, sorted.
func locations(props []BOMProperty) []string {
	var out []string
	for _, p := range props {
		if strings.HasPrefix(p.Name, "syft:location:") && strings.HasSuffix(p.Name, ":path") {
			out = append(out, p.Value)
		}
	}
	slices.Sort(out)

	return slices.Compact(out)
}
