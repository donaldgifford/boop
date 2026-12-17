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
	"cmp"
	"slices"
)

// EvalSample is one decided pull request and one classification of its
// lead update (DESIGN-0011 § Measuring it).
type EvalSample struct {
	Classifier, Endpoint, PromptVersion string
	// Status is the classification's: classified or failed.
	Status     string
	Risk       string
	Confidence float64
	// UpdateType is the lead update's, the baseline's only input.
	UpdateType string
	Outcome    string
}

// EvalRow is the eval of one classifier, endpoint and prompt version.
type EvalRow struct {
	Classifier, Endpoint, PromptVersion string
	// Outcomes are the decided pull requests classified in the schema;
	// NotClean of them were not clean, Unknown were answered unknown;
	// Failed classifications are counted apart.
	Outcomes, NotClean, Unknown, Failed int
	// UnknownRate is Unknown of Outcomes; nil with none.
	UnknownRate *float64
	// High is breaking_risk high as a prediction of not clean; Baseline
	// is update_type major as one, on the same pull requests.
	High, Baseline Score
	// BeatsBaseline is High's precision over Baseline's (DESIGN-0011
	// OQ5); nil while either is undefined.
	BeatsBaseline *bool
	// Calibration buckets the answers that are not unknown by stated
	// confidence.
	Calibration []Bucket
}

// Score is a prediction of not clean.
type Score struct {
	Predicted, TruePositives int
	// Precision and Recall are nil when undefined (nothing predicted,
	// nothing not clean).
	Precision, Recall *float64
}

// Bucket is one confidence range: how many answers stated it, their mean
// stated confidence, and how often they were right, an answer of high or
// medium being right when the pull request was not clean and one of low
// when it was.
type Bucket struct {
	Lower, Upper float64
	Count        int
	Stated       *float64
	Observed     *float64
}

// calibrationEdges are the buckets' lower bounds; the last runs to 1.
var calibrationEdges = []float64{0, 0.25, 0.5, 0.75}

// Eval groups samples by classifier, endpoint and prompt version and
// scores each against the update_type baseline (DESIGN-0011 § Measuring
// it), in that order.
func Eval(samples []EvalSample) []EvalRow {
	type key struct{ c, e, p string }
	groups := map[key][]EvalSample{}
	for _, s := range samples {
		k := key{s.Classifier, s.Endpoint, s.PromptVersion}
		groups[k] = append(groups[k], s)
	}
	out := make([]EvalRow, 0, len(groups))
	for k, ss := range groups {
		out = append(out, evalRow(k.c, k.e, k.p, ss))
	}
	slices.SortFunc(out, func(a, b EvalRow) int {
		return cmp.Or(cmp.Compare(a.Classifier, b.Classifier), cmp.Compare(a.PromptVersion, b.PromptVersion), cmp.Compare(a.Endpoint, b.Endpoint))
	})
	return out
}

func evalRow(classifier, endpoint, prompt string, ss []EvalSample) EvalRow {
	r := EvalRow{Classifier: classifier, Endpoint: endpoint, PromptVersion: prompt}
	sums := make([]float64, len(calibrationEdges))
	right := make([]int, len(calibrationEdges))
	r.Calibration = make([]Bucket, len(calibrationEdges))
	for i, lo := range calibrationEdges {
		r.Calibration[i].Lower, r.Calibration[i].Upper = lo, 1
		if i+1 < len(calibrationEdges) {
			r.Calibration[i].Upper = calibrationEdges[i+1]
		}
	}
	for i := range ss {
		s := &ss[i]
		if s.Status != ClassClassified {
			r.Failed++
			continue
		}
		r.Outcomes++
		notClean := s.Outcome != OutcomeClean
		if notClean {
			r.NotClean++
		}
		r.High.count(s.Risk == riskHigh, notClean)
		r.Baseline.count(s.UpdateType == updateMajor, notClean)
		if s.Risk == riskUnknown {
			r.Unknown++
			continue
		}
		b := bucketOf(s.Confidence)
		r.Calibration[b].Count++
		sums[b] += s.Confidence
		if correct, _ := RiskCorrect(s.Risk, s.Outcome); correct {
			right[b]++
		}
	}
	r.UnknownRate = ratio(r.Unknown, r.Outcomes)
	r.High.finish(r.NotClean)
	r.Baseline.finish(r.NotClean)
	if r.High.Precision != nil && r.Baseline.Precision != nil {
		beats := *r.High.Precision > *r.Baseline.Precision
		r.BeatsBaseline = &beats
	}
	for i := range r.Calibration {
		c := &r.Calibration[i]
		if c.Count > 0 {
			stated := sums[i] / float64(c.Count)
			c.Stated, c.Observed = &stated, ratio(right[i], c.Count)
		}
	}
	return r
}

// RiskCorrect is the eval's rule for one classification and its pull
// request's outcome: a high or medium breaking_risk predicts an outcome
// that is not clean, a low one a clean one. An unknown risk predicts
// nothing, and ok is false.
func RiskCorrect(risk, outcome string) (correct, ok bool) {
	if risk == riskUnknown {
		return false, false
	}
	return (risk == riskHigh || risk == riskMedium) == (outcome != OutcomeClean), true
}

func bucketOf(confidence float64) int {
	for i := len(calibrationEdges) - 1; i > 0; i-- {
		if confidence >= calibrationEdges[i] {
			return i
		}
	}
	return 0
}

func (s *Score) count(predicted, notClean bool) {
	if predicted {
		s.Predicted++
		if notClean {
			s.TruePositives++
		}
	}
}

func (s *Score) finish(notClean int) {
	s.Precision, s.Recall = ratio(s.TruePositives, s.Predicted), ratio(s.TruePositives, notClean)
}

func ratio(n, d int) *float64 {
	if d == 0 {
		return nil
	}
	v := float64(n) / float64(d)
	return &v
}
