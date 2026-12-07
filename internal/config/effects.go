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

import (
	"strings"

	"github.com/donaldgifford/hclkit/pkg/hclkit/ctytypes"
)

// The effects settings (DESIGN-0009 § boopd.hcl): security.effects turns
// the effect pass on, and security.annotate says what the package rules
// generated from it put on a pull request.

// Effects and annotation defaults.
const (
	// DefaultEffectsMaxRules caps the package rules generated per run.
	DefaultEffectsMaxRules = 100
	// MaxEffectsMaxRules bounds max_rules: the rules travel in the
	// RepoWorkflow's history with each run.
	MaxEffectsMaxRules = 500
	// DefaultAnnotateLabel is the generic label of every annotation.
	DefaultAnnotateLabel = "security"
	// maxAnnotateLabel leaves room for ":critical" in GitHub's 50
	// characters.
	maxAnnotateLabel = 41
)

// Disclosure is what an annotation shows (DESIGN-0009 § What is
// disclosed).
type Disclosure string

// The three disclosures.
const (
	// AnnotateOff generates no rules.
	AnnotateOff Disclosure = "off"
	// AnnotateLabels is the generic label only: no severity, no advisory
	// identifier, no note.
	AnnotateLabels Disclosure = "labels"
	// AnnotateFull is the generic label, a severity label and a note
	// naming the advisories.
	AnnotateFull Disclosure = "full"
)

var disclosureEnum = ctytypes.Enum("security.annotate", []string{string(AnnotateOff), string(AnnotateLabels), string(AnnotateFull)})

// Effects is security.effects.
type Effects struct {
	// Enabled turns the effect pass on. It needs scans and a match
	// runner.
	Enabled bool
	// MaxRules caps the package rules generated per run, most severe
	// first.
	MaxRules int
}

// Annotate is security.annotate: the disclosure for private and for
// public repositories, and the generic label.
type Annotate struct {
	Private Disclosure
	Public  Disclosure
	Label   string
}

// For is the disclosure for a repository by its visibility.
func (a Annotate) For(private bool) Disclosure {
	if private {
		return a.Private
	}
	return a.Public
}

// On reports whether any repository gets annotations.
func (a Annotate) On() bool {
	return a.Private != AnnotateOff || a.Public != AnnotateOff
}

// security builds the security block. Without an annotate block
// nothing is annotated; with one, private repositories default to full
// and public ones to labels (DESIGN-0009 OQ4).
func (b *builder) security(in *securityBlock) Security {
	out := Security{
		Effects:  Effects{MaxRules: DefaultEffectsMaxRules},
		Annotate: Annotate{Private: AnnotateOff, Public: AnnotateOff, Label: DefaultAnnotateLabel},
	}
	if in == nil {
		out.Images = b.images(nil)
		return out
	}
	out.Images = b.images(in.Images)
	out.Enabled = derefOr(in.Enabled, false)
	if e := in.Effects; e != nil {
		out.Effects.Enabled = derefOr(e.Enabled, false)
		out.Effects.MaxRules = derefOr(e.MaxRules, DefaultEffectsMaxRules)
	}
	if a := in.Annotate; a != nil {
		out.Annotate = Annotate{
			Private: Disclosure(b.enum(disclosureEnum, a.Private, string(AnnotateFull))),
			Public:  Disclosure(b.enum(disclosureEnum, a.Public, string(AnnotateLabels))),
			Label:   derefOr(a.Label, DefaultAnnotateLabel),
		}
	}
	return out
}

// validateEffects checks the effects and annotate blocks: enabled
// effects need security and a match runner, annotations need effects,
// and the cap and the label must be usable.
func (b *builder) validateEffects(cfg *Config, raw *fileSchema) {
	in := raw.Security
	if in == nil {
		return
	}
	b.validateImages(cfg, in.Images)
	if e := in.Effects; e != nil {
		if e.MaxRules != nil && (*e.MaxRules < 1 || *e.MaxRules > MaxEffectsMaxRules) {
			b.errorf(e.MaxRulesRange, "Invalid max_rules",
				"security.effects.max_rules must be between 1 and %d.", MaxEffectsMaxRules)
		}
		if cfg.Security.Effects.Enabled {
			switch {
			case !cfg.Security.Enabled:
				b.errorf(e.DefRange, "Effects without security", "security.effects needs security { enabled = true }.")
			case !cfg.hasMatchRunner():
				b.errorf(e.DefRange, "Effects without a match runner",
					"security.effects matches purls against a match runner's database; add a runner of phase %q.", PhaseMatch)
			}
		}
	}
	a := in.Annotate
	if a == nil {
		return
	}
	if cfg.Security.Annotate.On() && !cfg.Security.Effects.Enabled {
		b.errorf(a.DefRange, "Annotations without effects",
			"security.annotate writes what security.effects computes; set effects { enabled = true } or both disclosures to %q.", AnnotateOff)
	}
	if l := cfg.Security.Annotate.Label; strings.TrimSpace(l) == "" || len(l) > maxAnnotateLabel || strings.Contains(l, ",") {
		b.errorf(a.LabelRange, "Invalid label",
			"security.annotate.label %q must be 1 to %d characters with no comma.", l, maxAnnotateLabel)
	}
}
