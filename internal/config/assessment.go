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

package config

// Assessment is the assessment block (DESIGN-0011 § boopd.hcl): each
// proposed update's signals and, once a pull request is decided, its
// outcome, computed by boopd-scan from the store. Off by default. The
// classifiers, their endpoints and the budget come with IMPL-0007
// Phase 17; without them nothing is sent to a model.
type Assessment struct {
	// Enabled runs AssessWorkflow on boopd-scan and shows the
	// assessment in the API.
	Enabled bool
}

func buildAssessment(in *assessmentBlock) Assessment {
	if in == nil {
		return Assessment{}
	}
	return Assessment{Enabled: derefOr(in.Enabled, false)}
}

// validateAssessment checks an enabled assessment has boopd-scan to run
// it: security on and scans, as the effects need.
func (b *builder) validateAssessment(cfg *Config, in *assessmentBlock) {
	if in == nil || !cfg.Assessment.Enabled {
		return
	}
	switch {
	case !cfg.Security.Enabled:
		b.errorf(in.DefRange, "Assessment without security", "assessment needs security { enabled = true }.")
	case !cfg.Capabilities().Scans:
		b.errorf(in.DefRange, "Assessment without scans",
			"assessment runs on boopd-scan; it needs an app of role %q, the scans block and a runner of phase %q.", RoleScan, PhaseTree)
	}
}
