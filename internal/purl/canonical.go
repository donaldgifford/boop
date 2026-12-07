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

package purl

import (
	"fmt"

	packageurl "github.com/package-url/packageurl-go"
)

// Canonical returns s in canonical form: parsed and re-encoded by
// packageurl-go, which applies ECMA-427's per-type case and encoding
// rules (DESIGN-0006 § Package identity).
func Canonical(s string) (string, error) {
	p, err := packageurl.FromString(s)
	if err != nil {
		return "", fmt.Errorf("parse purl %q: %w", s, err)
	}

	return p.ToString(), nil
}

// osTypes are the purl types whose distro qualifier is part of a
// package's identity: the same name and version on two distributions
// are different packages.
var osTypes = map[string]bool{
	packageurl.TypeDebian: true,
	packageurl.TypeRPM:    true,
	packageurl.TypeApk:    true,
}

// Base splits s into the join key of boopd's tables: base is the
// canonical type, namespace and name, without version, qualifiers or
// subpath; version is the version verbatim; distro is the distro
// qualifier for deb, rpm and apk, and empty for every other type. All
// three are empty when s is not a purl: no purl, no package join.
func Base(s string) (base, version, distro string) {
	p, err := packageurl.FromString(s)
	if err != nil {
		return "", "", ""
	}

	if osTypes[p.Type] {
		distro = p.Qualifiers.Map()["distro"]
	}
	version = p.Version

	p.Version, p.Qualifiers, p.Subpath = "", nil, ""

	return p.ToString(), version, distro
}
