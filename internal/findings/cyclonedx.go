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
	"errors"
	"fmt"
	"slices"
	"strings"

	cdx "github.com/CycloneDX/cyclonedx-go"
)

// ErrNotCycloneDX is returned for a document that is not a CycloneDX
// BOM.
var ErrNotCycloneDX = errors.New("not a CycloneDX BOM")

// ComponentsFromCycloneDX reads the component set of a CycloneDX JSON
// BOM, the format SBOMs are stored in (DESIGN-0006 OQ4). Only components
// with a purl are kept; the purl is as the BOM gives it, and the store
// canonicalizes it.
//
// Scope comes from the dependency graph: a component a root depends on
// (a root being one nothing depends on, such as the project itself) is
// direct, any other depended-on component is transitive, and the rest
// are unknown. Locations are Syft's syft:location:<n>:path properties.
func ComponentsFromCycloneDX(data []byte) ([]Component, error) {
	var bom cdx.BOM
	if err := cdx.NewBOMDecoder(bytes.NewReader(data), cdx.BOMFileFormatJSON).Decode(&bom); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotCycloneDX, err)
	}
	if bom.BOMFormat != cdx.BOMFormat {
		return nil, fmt.Errorf("%w: bomFormat %q", ErrNotCycloneDX, bom.BOMFormat)
	}
	return ComponentsFromBOM(&bom), nil
}

// ComponentsFromBOM is ComponentsFromCycloneDX over a decoded BOM, for
// internal/imports/decode, which owns the decoding for boopd-scan.
func ComponentsFromBOM(bom *cdx.BOM) []Component {
	scopes := graphScopes(bom.Dependencies)
	var out []Component
	if bom.Components != nil {
		for i := range *bom.Components {
			c := &(*bom.Components)[i]
			if c.PackageURL == "" {
				continue
			}
			scope, ok := scopes[c.BOMRef]
			if !ok {
				scope = ScopeUnknown
			}
			out = append(out, Component{PURL: c.PackageURL, Scope: scope, Locations: locations(c.Properties)})
		}
	}

	return out
}

// graphScopes classifies every ref the dependency graph names.
func graphScopes(deps *[]cdx.Dependency) map[string]Scope {
	out := make(map[string]Scope)
	if deps == nil {
		return out
	}

	dependedOn := make(map[string]bool)
	for _, d := range *deps {
		if d.Dependencies != nil {
			for _, ref := range *d.Dependencies {
				dependedOn[ref] = true
			}
		}
	}
	for _, d := range *deps {
		if dependedOn[d.Ref] || d.Dependencies == nil {
			continue
		}
		// d is a root: what it depends on is direct.
		for _, ref := range *d.Dependencies {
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
func locations(props *[]cdx.Property) []string {
	if props == nil {
		return nil
	}
	var out []string
	for _, p := range *props {
		if strings.HasPrefix(p.Name, "syft:location:") && strings.HasSuffix(p.Name, ":path") {
			out = append(out, p.Value)
		}
	}
	slices.Sort(out)

	return slices.Compact(out)
}
