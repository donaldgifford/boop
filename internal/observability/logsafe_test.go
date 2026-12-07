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

package observability_test

import (
	"testing"

	"github.com/donaldgifford/boop/internal/observability"
)

func TestLogSafe(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"acme/app":                  "acme/app",
		"a\nlevel=ERROR msg=forged": "alevel=ERROR msg=forged",
		"\r\nx\r":                   "x",
		"":                          "",
	} {
		if got := observability.LogSafe(in); got != want {
			t.Errorf("LogSafe(%q) = %q, want %q", in, got, want)
		}
	}
}
