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

import "testing"

// The golden set, for the external tests that record it in Langfuse:
// the langfuse package imports this one, so they cannot live here.

// Golden is one case of the golden set.
type Golden = golden

// LoadGolden is the golden set.
func LoadGolden(t *testing.T) []Golden {
	t.Helper()
	return loadGolden(t)
}

// Input is the case's classify input.
func (g *golden) Input() *Input { return g.input() }

// Name is the case's name, its dataset item ID.
func (g *golden) Name() string { return g.name() }
