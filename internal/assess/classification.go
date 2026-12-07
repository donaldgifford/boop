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

package assess

// A pull request's classification state, on ClassificationRef (IMPL-0007
// Phase 17).
const (
	// ClassPending is an update a classifier has yet to answer for.
	ClassPending = "pending"
	// ClassClassified and ClassFailed name an update_classifications
	// row: an answer in the schema, or one discarded as off it.
	ClassClassified = "classified"
	ClassFailed     = "failed"
	// ClassSkipped is an update assessed with signals only; Reason says
	// why.
	ClassSkipped = "skipped"
)

// Why a classification was skipped (DESIGN-0011 § Budget, § What the
// model is given).
const (
	// SkipBudget is the shown classifier's daily cap spent.
	SkipBudget = "budget"
	// SkipNoNotes is a pull request body with no release notes to read.
	SkipNoNotes = "no-notes"
	// SkipPrivate is a package that is not public with no classifier
	// that may receive it (use_private empty, or none local).
	SkipPrivate = "private"
	// SkipNotShown is a public package with use_public empty: shadow
	// classifiers may run, and none is shown.
	SkipNotShown = "not-shown"
)

// The values Conflict and Eval compare: a breaking_risk, and the update
// type the baseline predicts with.
const (
	riskHigh    = "high"
	riskMedium  = "medium"
	riskLow     = "low"
	riskUnknown = "unknown"
	updateMajor = "major"
)

// ClassificationRef is update.assessed's pointer to the classification
// shown for a pull request's lead update: the update_classifications
// key, or why there is none yet. The row is fleet-wide; the pointer is
// the only link from a pull request to it.
type ClassificationRef struct {
	PurlFrom      string `json:"purl_from"`
	PurlTo        string `json:"purl_to"`
	Classifier    string `json:"classifier"`
	PromptVersion string `json:"prompt_version"`
	Status        string `json:"status,omitempty"`
	Reason        string `json:"reason,omitempty"`
}

// Equal reports whether r and o point at the same thing in the same
// state; two nils are equal.
func (r *ClassificationRef) Equal(o *ClassificationRef) bool {
	if r == nil || o == nil {
		return r == o
	}
	return *r == *o
}

// Conflict says why a breaking_risk disagrees with the signals beside
// it, or is empty when it does not (DESIGN-0011 § Untrusted input): a
// low risk on a major version bump, or a high one on a lockfile-only
// patch or digest. The disagreement is shown, not averaged away.
func Conflict(risk string, sig *Signals) string {
	if sig == nil {
		return ""
	}
	major := sig.UpdateType == updateMajor || (sig.Distance != nil && sig.Distance.Majors > 0)
	switch {
	case risk == riskLow && major:
		return "The model reads low risk on a major version update."
	case risk == riskHigh && !major && (sig.UpdateType == "patch" || sig.UpdateType == "digest") && sig.DiffShape == ShapeLockfile:
		return "The model reads high risk on a lockfile-only " + sig.UpdateType + " update."
	}
	return ""
}
