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

package ingest

import (
	"strings"
	"unicode/utf8"
)

// ReleaseNotesMax caps the release notes a delivery's payload subset
// keeps. GitHub caps a body at 65536 characters, and Renovate truncates
// long changelogs before that; the classifier cuts again at its own
// max_input_bytes (DESIGN-0011 § Budget).
const ReleaseNotesMax = 32 << 10

// ReleaseNotes is the release-notes section of a Renovate pull request
// body (DESIGN-0011 § Where release notes come from): from Renovate's
// "### Release Notes" heading to its "### Configuration" heading, or to
// the end, without the rule that separates them, cut at ReleaseNotesMax
// on a character boundary. Empty when the body has no such section, as
// when Renovate could not find the package's source.
func ReleaseNotes(body string) string {
	start := -1
	lines := strings.SplitAfter(body, "\n")
	off := 0
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if start < 0 {
			if isHeading(t, "release notes") {
				start = off + len(l)
			}
			off += len(l)
			continue
		}
		if isHeading(t, "configuration") {
			return capNotes(trimRule(body[start:off]))
		}
		off += len(l)
	}
	if start < 0 {
		return ""
	}
	return capNotes(trimRule(body[start:]))
}

// isHeading reports a Markdown heading whose text is name, any level,
// any case.
func isHeading(line, name string) bool {
	if !strings.HasPrefix(line, "#") {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(strings.TrimLeft(line, "#")), name)
}

// trimRule drops the space and the "---" rule around a section.
func trimRule(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimSpace(strings.TrimSuffix(s, "---"))
	return s
}

func capNotes(s string) string {
	if len(s) <= ReleaseNotesMax {
		return s
	}
	cut := ReleaseNotesMax
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}
