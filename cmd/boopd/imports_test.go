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

package main

import (
	"os/exec"
	"strings"
	"testing"
)

// scanOnly are the packages that belong to boopd-scan (ADR-0010 as
// amended 2026-12-02): the scanners, the importer and the classifier.
var scanOnly = []string{
	"github.com/donaldgifford/boop/internal/scan",
	"github.com/donaldgifford/boop/internal/imports",
	"github.com/donaldgifford/boop/internal/classify",
	// AssessWorkflow's activities (IMPL-0007 16.6).
	"github.com/donaldgifford/boop/internal/assess/assessrun",
	// The registry client's (DESIGN-0012), which only boopd-scan needs.
	"github.com/google/go-containerregistry",
}

// TestBoopdImportsNoScanPackage fails when boopd comes to depend on a
// package that belongs to boopd-scan (IMPL-0007 5.2).
func TestBoopdImportsNoScanPackage(t *testing.T) {
	t.Parallel()
	out, err := exec.CommandContext(t.Context(), "go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatalf("go list -deps: %v", err)
	}
	for dep := range strings.FieldsSeq(string(out)) {
		for _, p := range scanOnly {
			if dep == p || strings.HasPrefix(dep, p+"/") {
				t.Errorf("boopd imports %s, which belongs to boopd-scan", dep)
			}
		}
	}
}
