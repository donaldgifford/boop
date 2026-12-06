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

package store

import (
	"time"

	"github.com/donaldgifford/boop/internal/assess"
)

// UpdateAssessed is update.assessed (DESIGN-0011 § Data Model): one pull
// request's computed signals. Classification points at the model's
// reading of its lead update, once a classifier has one (IMPL-0007
// Phase 17); without a model it is nil.
type UpdateAssessed struct {
	V      int    `json:"v"`
	Number int    `json:"number"`
	Branch string `json:"branch"`
	// ComputedAt is when the pass computed it: the order guard.
	ComputedAt     time.Time               `json:"computed_at"`
	Digest         string                  `json:"digest"`
	Signals        assess.Signals          `json:"signals"`
	Classification *AssessedClassification `json:"classification,omitempty"`
}

// AssessedClassification points at an update_classifications row.
type AssessedClassification struct {
	PurlFrom      string `json:"purl_from"`
	PurlTo        string `json:"purl_to"`
	Classifier    string `json:"classifier"`
	PromptVersion string `json:"prompt_version"`
}

// Version implements Data.
func (d *UpdateAssessed) Version() int { return d.V }

// UpdateOutcome is update.outcome (DESIGN-0011 § Measuring it): what
// became of one pull request, from the events boopd records.
type UpdateOutcome struct {
	V      int `json:"v"`
	Number int `json:"number"`
	assess.Outcome
	// RecordedAt is when the pass decided it: the order guard.
	RecordedAt time.Time `json:"recorded_at"`
}

// Version implements Data.
func (d *UpdateOutcome) Version() int { return d.V }
