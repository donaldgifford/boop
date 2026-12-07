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

package scan_test

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/scan"
)

type fakeRunner struct{ name string }

func (f fakeRunner) Name() string               { return f.name }
func (fakeRunner) Phase() scan.Phase            { return scan.PhaseTree }
func (fakeRunner) Command() []string            { return []string{"/fake"} }
func (fakeRunner) Args(t *scan.Target) []string { return []string{t.SourceDir} }
func (fakeRunner) Parse(io.Reader, *scan.Target) (*findings.Result, error) {
	return &findings.Result{}, nil
}

// registered numbers the fake runners, so the test registers a new name
// on each -count run.
var registered atomic.Int64

func TestRegistry(t *testing.T) {
	name := fmt.Sprintf("fake-%d", registered.Add(1))
	scan.Register(fakeRunner{name})
	r, err := scan.Lookup(name)
	if err != nil || r.Name() != name {
		t.Fatalf("Lookup = %v, %v", r, err)
	}
	if !slices.Contains(scan.Names(), name) {
		t.Errorf("Names = %v", scan.Names())
	}
	if _, err := scan.Lookup("nope"); !errors.Is(err, scan.ErrUnknownRunner) {
		t.Errorf("Lookup(nope) = %v, want ErrUnknownRunner", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("a second registration did not panic")
		}
	}()
	scan.Register(fakeRunner{name})
}

// The phases match the config's, so a runner block's phase names a
// runner phase.
func TestPhasesMatchConfig(t *testing.T) {
	t.Parallel()
	if string(scan.PhaseTree) != config.PhaseTree || string(scan.PhaseMatch) != config.PhaseMatch {
		t.Errorf("phases %q %q, config %q %q", scan.PhaseTree, scan.PhaseMatch, config.PhaseTree, config.PhaseMatch)
	}
}
