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

import (
	"math"
	"testing"
)

func near(p *float64, want float64) bool { return p != nil && math.Abs(*p-want) < 1e-9 }

// The eval scores breaking_risk high, and update_type major, as
// predictions of not clean, per classifier, endpoint and prompt version
// (IMPL-0007 17.10).
func TestEval(t *testing.T) {
	t.Parallel()
	s := func(c, e, risk string, conf float64, ut, outcome string) EvalSample {
		return EvalSample{
			Classifier:    c,
			Endpoint:      e,
			PromptVersion: "v1",
			Status:        ClassClassified,
			Risk:          risk,
			Confidence:    conf,
			UpdateType:    ut,
			Outcome:       outcome,
		}
	}
	rows := Eval([]EvalSample{
		s("jev", "a", "high", 0.9, "minor", OutcomeReverted),
		s("jev", "a", "high", 0.8, "major", OutcomeFixedUp),
		s("jev", "a", "high", 0.6, "major", OutcomeClean),
		s("jev", "a", "low", 0.9, "major", OutcomeClean),
		s("jev", "a", "low", 0.3, "patch", OutcomeAbandoned),
		s("jev", "a", "unknown", 0, "major", OutcomeClean),
		{Classifier: "jev", Endpoint: "a", PromptVersion: "v1", Status: ClassFailed, Outcome: OutcomeClean},
		s("jev", "b", "low", 0.5, "patch", OutcomeClean),
		s("haiku", "haiku", "medium", 0.7, "minor", OutcomeReverted),
	})
	if len(rows) != 3 || rows[0].Classifier != "haiku" || rows[1].Endpoint != "a" || rows[2].Endpoint != "b" {
		t.Fatalf("rows = %+v", rows)
	}
	r := rows[1]
	if r.Outcomes != 6 || r.NotClean != 3 || r.Unknown != 1 || r.Failed != 1 || !near(r.UnknownRate, 1.0/6) {
		t.Errorf("counts = %+v", r)
	}
	// high: 3 predicted, 2 not clean; major: 4 predicted, 1 not clean.
	if r.High.Predicted != 3 || !near(r.High.Precision, 2.0/3) || !near(r.High.Recall, 2.0/3) {
		t.Errorf("high = %+v", r.High)
	}
	if r.Baseline.Predicted != 4 || !near(r.Baseline.Precision, 1.0/4) || !near(r.Baseline.Recall, 1.0/3) {
		t.Errorf("baseline = %+v", r.Baseline)
	}
	if r.BeatsBaseline == nil || !*r.BeatsBaseline {
		t.Errorf("beats = %v", r.BeatsBaseline)
	}
	// 0.3 in [0.25, 0.5): low on abandoned, wrong. [0.5, 0.75): 0.6 high
	// on clean, wrong. [0.75, 1]: 0.9 high reverted, 0.8 high fixed-up,
	// 0.9 low clean, all right.
	c := r.Calibration
	if c[0].Count != 0 || c[0].Stated != nil || c[1].Count != 1 || !near(c[1].Observed, 0) ||
		c[2].Count != 1 || !near(c[2].Observed, 0) || c[3].Count != 3 || !near(c[3].Observed, 1) || !near(c[3].Stated, (0.9+0.8+0.9)/3) {
		t.Errorf("calibration = %+v", c)
	}
	if b := rows[2]; b.High.Precision != nil || b.High.Recall != nil || b.BeatsBaseline != nil {
		t.Errorf("an undefined score = %+v", b)
	}
	if len(Eval(nil)) != 0 {
		t.Error("no samples made a row")
	}
}

func TestConflict(t *testing.T) {
	t.Parallel()
	major := &Signals{UpdateType: "major"}
	if Conflict("low", major) == "" || Conflict("high", major) != "" || Conflict("unknown", major) != "" {
		t.Error("major")
	}
	if Conflict("low", &Signals{UpdateType: "minor", Distance: &Distance{Majors: 1}}) == "" {
		t.Error("a major distance")
	}
	lock := &Signals{UpdateType: "patch", DiffShape: ShapeLockfile}
	if Conflict("high", lock) == "" || Conflict("high", &Signals{UpdateType: "patch", DiffShape: ShapeOther}) != "" {
		t.Error("lockfile patch")
	}
	if Conflict("low", nil) != "" {
		t.Error("no signals")
	}
}

func TestClassificationRef_Equal(t *testing.T) {
	t.Parallel()
	a := &ClassificationRef{PurlFrom: "a", Status: ClassPending}
	b := *a
	if !a.Equal(&b) || a.Equal(nil) || !(*ClassificationRef)(nil).Equal(nil) {
		t.Error("equal")
	}
	b.Status = ClassClassified
	if a.Equal(&b) {
		t.Error("a status change is equal")
	}
}
