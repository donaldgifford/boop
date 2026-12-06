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
	"testing"
	"unicode/utf8"
)

// renovateBody is a Renovate pull request body as its default template
// writes it.
const renovateBody = `This PR contains the following updates:

| Package | Change | Age | Confidence |
|---|---|---|---|
| [lodash](https://lodash.com/) | [` + "`4.17.20` -> `4.17.21`" + `](https://renovatebot.com/diffs/npm/lodash/4.17.20/4.17.21) | age | confidence |

---

### Release Notes

<details>
<summary>lodash/lodash (lodash)</summary>

### [` + "`v4.17.21`" + `](https://github.com/lodash/lodash/releases/tag/4.17.21)

Fixes command injection in template.

</details>

---

### Configuration

📅 **Schedule**: Branch creation - At any time.

<!--renovate-debug:abc-->
`

func TestReleaseNotes(t *testing.T) {
	t.Parallel()
	got := ReleaseNotes(renovateBody)
	if !strings.HasPrefix(got, "<details>") || !strings.HasSuffix(got, "</details>") {
		t.Errorf("ReleaseNotes = %q, want the details block alone", got)
	}
	if strings.Contains(got, "Schedule") || strings.Contains(got, "This PR contains") {
		t.Errorf("ReleaseNotes kept another section: %q", got)
	}
	if got := ReleaseNotes("This PR contains the following updates:\n\n| a | b |\n"); got != "" {
		t.Errorf("ReleaseNotes(no section) = %q, want empty", got)
	}
	tail := "x\n## release notes\nonly notes\n"
	if got := ReleaseNotes(tail); got != "only notes" {
		t.Errorf("ReleaseNotes(no configuration) = %q, want %q", got, "only notes")
	}
	long := "### Release Notes\n" + strings.Repeat("é", ReleaseNotesMax)
	got = ReleaseNotes(long)
	if len(got) > ReleaseNotesMax || !utf8.ValidString(got) {
		t.Errorf("ReleaseNotes(long) is %d bytes, valid %v; want at most %d, valid", len(got), utf8.ValidString(got), ReleaseNotesMax)
	}
}
