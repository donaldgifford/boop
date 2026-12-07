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

package findings_test

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/findings"
)

func TestComponentsFromCycloneDX(t *testing.T) {
	t.Parallel()

	data, err := os.ReadFile("../scan/testdata/syft/node.cdx.json")
	if err != nil {
		t.Fatal(err)
	}
	cs, err := findings.ComponentsFromCycloneDX(data)
	if err != nil {
		t.Fatalf("ComponentsFromCycloneDX: %v", err)
	}

	got := make(map[string]findings.Component)
	for _, c := range cs {
		name, _, _ := strings.Cut(c.PURL, "@")
		got[name] = c
	}
	for _, want := range []struct {
		name  string
		scope findings.Scope
	}{
		{"pkg:npm/lodash", findings.ScopeDirect},
		{"pkg:npm/minimist", findings.ScopeDirect},
		{"pkg:npm/boop-fixture", findings.ScopeUnknown},
	} {
		c, ok := got[want.name]
		if !ok {
			t.Errorf("no component %s in %v", want.name, cs)
			continue
		}
		if c.Scope != want.scope {
			t.Errorf("%s scope = %s, want %s", want.name, c.Scope, want.scope)
		}
	}
	if l := got["pkg:npm/lodash"].Locations; !slices.Contains(l, "/package-lock.json") {
		t.Errorf("lodash locations = %q, want /package-lock.json", l)
	}
}

func TestComponentsFromCycloneDX_Transitive(t *testing.T) {
	t.Parallel()

	doc := `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
	  {"type":"library","bom-ref":"app","name":"app","purl":"pkg:npm/app@1"},
	  {"type":"library","bom-ref":"a","name":"a","purl":"pkg:npm/a@1"},
	  {"type":"library","bom-ref":"b","name":"b","purl":"pkg:npm/b@1"},
	  {"type":"library","bom-ref":"c","name":"c"}],
	  "dependencies":[{"ref":"app","dependsOn":["a"]},{"ref":"a","dependsOn":["b"]}]}`
	cs, err := findings.ComponentsFromCycloneDX([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]findings.Scope{
		"pkg:npm/app@1": findings.ScopeUnknown, "pkg:npm/a@1": findings.ScopeDirect, "pkg:npm/b@1": findings.ScopeTransitive,
	}
	if len(cs) != len(want) {
		t.Fatalf("components = %v, want the three with a purl", cs)
	}
	for _, c := range cs {
		if c.Scope != want[c.PURL] {
			t.Errorf("%s scope = %s, want %s", c.PURL, c.Scope, want[c.PURL])
		}
	}
}

func TestComponentsFromCycloneDX_NotABOM(t *testing.T) {
	t.Parallel()

	for _, doc := range []string{`{"matches":[]}`, `not json`} {
		if _, err := findings.ComponentsFromCycloneDX([]byte(doc)); !errors.Is(err, findings.ErrNotCycloneDX) {
			t.Errorf("ComponentsFromCycloneDX(%q) = %v, want ErrNotCycloneDX", doc, err)
		}
	}
}
