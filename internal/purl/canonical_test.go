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

package purl_test

import (
	"testing"

	"github.com/donaldgifford/boop/internal/purl"
)

func TestCanonical(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in, want string
	}{
		{"pkg:npm/%40types/node@22.1.0", "pkg:npm/%40types/node@22.1.0"},
		{"pkg:NPM/left-pad@1.3.0", "pkg:npm/left-pad@1.3.0"},
		{"pkg:pypi/Typing_Extensions@4.12.2", "pkg:pypi/typing-extensions@4.12.2"},
		{"pkg:maven/org.slf4j/slf4j-api@2.0.13", "pkg:maven/org.slf4j/slf4j-api@2.0.13"},
		{"pkg:github/Cli/Cli@v2.60.0", "pkg:github/cli/cli@v2.60.0"},
		{"pkg:deb/debian/curl@7.50.3-1?distro=jessie&arch=i386", "pkg:deb/debian/curl@7.50.3-1?arch=i386&distro=jessie"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()

			got, err := purl.Canonical(tt.in)
			if err != nil {
				t.Fatalf("Canonical(%q): %v", tt.in, err)
			}
			if got != tt.want {
				t.Errorf("Canonical(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}

	if _, err := purl.Canonical("not a purl"); err == nil {
		t.Error("Canonical(not a purl) succeeded, want an error")
	}
}

func TestBase(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in                    string
		base, version, distro string
	}{
		{"pkg:npm/%40types/node@22.1.0", "pkg:npm/%40types/node", "22.1.0", ""},
		{"pkg:maven/org.slf4j/slf4j-api@2.0.13?type=jar", "pkg:maven/org.slf4j/slf4j-api", "2.0.13", ""},
		{"pkg:github/actions/cache@v4#save", "pkg:github/actions/cache", "v4", ""},
		{"pkg:golang/golang.org/x/crypto@v0.57.0", "pkg:golang/golang.org/x/crypto", "v0.57.0", ""},
		{"pkg:golang/github.com/foo/bar@v2.0.0%2Bincompatible", "pkg:golang/github.com/foo/bar", "v2.0.0+incompatible", ""},
		{"pkg:npm/left-pad", "pkg:npm/left-pad", "", ""},

		// The distro rule: part of identity for OS packages only.
		{"pkg:deb/debian/curl@7.50.3-1?arch=i386&distro=jessie", "pkg:deb/debian/curl", "7.50.3-1", "jessie"},
		{"pkg:rpm/fedora/curl@7.50.3-1.fc25?distro=fedora-25", "pkg:rpm/fedora/curl", "7.50.3-1.fc25", "fedora-25"},
		{"pkg:apk/alpine/curl@8.5.0-r0?distro=3.19", "pkg:apk/alpine/curl", "8.5.0-r0", "3.19"},
		{"pkg:npm/left-pad@1.3.0?distro=ignored", "pkg:npm/left-pad", "1.3.0", ""},

		// Not a purl.
		{"left-pad", "", "", ""},
		{"", "", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()

			base, version, distro := purl.Base(tt.in)
			if base != tt.base || version != tt.version || distro != tt.distro {
				t.Errorf("Base(%q) = %q, %q, %q; want %q, %q, %q",
					tt.in, base, version, distro, tt.base, tt.version, tt.distro)
			}
		})
	}
}
