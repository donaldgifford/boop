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

package config_test

import (
	"strings"
	"testing"

	"github.com/donaldgifford/boop/internal/config"
)

const assessmentOn = "assessment {\n  enabled = true\n}\n"

// Assessment is off by default and on with scans and its block
// (IMPL-0007 16.6).
func TestAssessment_Capability(t *testing.T) {
	t.Parallel()
	if cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp); cfg.Assessment.Enabled || cfg.Capabilities().Assessment {
		t.Errorf("assessment = %+v, capability %v; want off by default", cfg.Assessment, cfg.Capabilities().Assessment)
	}
	off := parseOK(t, minimalApp+securedStore+scanning+storeApp+"assessment {}\n")
	if off.Capabilities().Assessment {
		t.Error("an empty assessment block turned the capability on")
	}
	cfg := parseOK(t, minimalApp+securedStore+scanning+storeApp+assessmentOn)
	if !cfg.Assessment.Enabled || !cfg.Capabilities().Assessment {
		t.Errorf("assessment = %+v, capability %v; want on", cfg.Assessment, cfg.Capabilities().Assessment)
	}
	if caps := cfg.Capabilities(); caps.Effects || caps.Policy {
		t.Errorf("assessment turned on %+v", caps)
	}
}

func TestAssessment_NeedsScans(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ src, want string }{
		"no security": {minimalApp + securedStore + storeApp + assessmentOn, "needs security"},
		"no scans":    {minimalApp + securedStore + "security {\n  enabled = true\n}\n" + storeApp + assessmentOn, "runs on boopd-scan"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, diags := config.Parse("assessment.hcl", []byte(tt.src))
			var b strings.Builder
			_, _ = diags.WriteTo(&b)
			if !diags.HasErrors() || !strings.Contains(b.String(), tt.want) {
				t.Errorf("diagnostics = %q, want %q", b.String(), tt.want)
			}
		})
	}
}
