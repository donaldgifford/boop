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
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/store/db"
)

// UpdatePurls is an update's classification key without the classifier
// and prompt version: its two purls.
type UpdatePurls struct {
	From, To string
}

// Classifications are the recorded classifications of some updates under
// one prompt version: by update, each classifier's status.
func (s *Store) Classifications(ctx context.Context, keys []UpdatePurls, promptVersion string) (map[UpdatePurls]map[string]string, error) {
	out := map[UpdatePurls]map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	from, to := make([]string, 0, len(keys)), make([]string, 0, len(keys))
	for _, k := range keys {
		from, to = append(from, k.From), append(to, k.To)
	}
	rows, err := db.New(s.pool).ClassificationsFor(ctx, db.ClassificationsForParams{PurlsFrom: from, PurlsTo: to, PromptVersion: promptVersion})
	if err != nil {
		return nil, fmt.Errorf("read classifications: %w", err)
	}
	for i := range rows {
		k := UpdatePurls{rows[i].PurlFrom, rows[i].PurlTo}
		if out[k] == nil {
			out[k] = map[string]string{}
		}
		out[k][rows[i].Classifier] = rows[i].Status
	}
	return out, nil
}

// NewClassification is one classification to record: an answer in the
// schema (assess.ClassClassified) or one discarded as off it
// (assess.ClassFailed, with Error).
type NewClassification struct {
	PurlFrom, PurlTo, Classifier, PromptVersion string
	Status, Error                               string
	BreakingRisk                                string
	Confidence                                  float64
	BreakingChanges, RequiresAction             []string
	NotesQuality                                string
	InputSHA256, Endpoint                       string
	// Usage is the call's usage, stored as JSON.
	Usage     any
	CreatedAt time.Time
}

// RecordClassification records c; one already recorded for the update,
// classifier and prompt version stays. It reports whether c was new.
func (s *Store) RecordClassification(ctx context.Context, c *NewClassification) (bool, error) {
	usage, err := json.Marshal(c.Usage)
	if err != nil {
		return false, err
	}
	n, err := db.New(s.pool).InsertClassification(ctx, db.InsertClassificationParams{
		PurlFrom: c.PurlFrom, PurlTo: c.PurlTo, Classifier: c.Classifier, PromptVersion: c.PromptVersion,
		Status: c.Status, Error: c.Error, BreakingRisk: c.BreakingRisk, Confidence: float32(c.Confidence),
		BreakingChanges: orEmpty(c.BreakingChanges), RequiresAction: orEmpty(c.RequiresAction), NotesQuality: c.NotesQuality,
		InputSha256: c.InputSHA256, Endpoint: c.Endpoint, Usage: usage, CreatedAt: c.CreatedAt,
	})
	if err != nil {
		return false, fmt.Errorf("record classification of %s by %s: %w", c.PurlTo, c.Classifier, err)
	}
	return n == 1, nil
}

// confidenceOf is a stored confidence, a real, to four places: 0.8 reads
// back as 0.8, not as the float32 nearest it.
func confidenceOf(f float32) float64 {
	return math.Round(float64(f)*1e4) / 1e4
}

func dayOf(t time.Time) pgtype.Date {
	y, m, d := t.UTC().Date()
	return pgtype.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

// ReserveClassification takes one of a classifier's calls for the UTC
// day of at, while fewer than limit are taken (DESIGN-0011 § Budget). It
// reports false with the budget spent. One upsert does it, so the cap
// holds under any number of concurrent callers.
func (s *Store) ReserveClassification(ctx context.Context, classifier string, at time.Time, limit int) (bool, error) {
	rows, err := db.New(s.pool).ReserveClassifierBudget(ctx, db.ReserveClassifierBudgetParams{
		Classifier: classifier, Day: dayOf(at), Cap: i32(limit),
	})
	if err != nil {
		return false, fmt.Errorf("reserve a call of %s: %w", classifier, err)
	}
	return len(rows) == 1, nil
}

// ReleaseClassification gives back a call that reached no endpoint.
func (s *Store) ReleaseClassification(ctx context.Context, classifier string, at time.Time) error {
	if err := db.New(s.pool).ReleaseClassifierBudget(ctx, db.ReleaseClassifierBudgetParams{Classifier: classifier, Day: dayOf(at)}); err != nil {
		return fmt.Errorf("release a call of %s: %w", classifier, err)
	}
	return nil
}

// ClassificationsUsed is each classifier's calls on the UTC day of at.
func (s *Store) ClassificationsUsed(ctx context.Context, at time.Time) (map[string]int, error) {
	rows, err := db.New(s.pool).ClassifierBudgetUsed(ctx, dayOf(at))
	if err != nil {
		return nil, fmt.Errorf("read the classifier budget: %w", err)
	}
	out := make(map[string]int, len(rows))
	for _, r := range rows {
		out[r.Classifier] = int(r.Used)
	}
	return out, nil
}

// FleetOwners are the owners of the fleet's repositories, lower case.
func (s *Store) FleetOwners(ctx context.Context) ([]string, error) {
	out, err := db.New(s.pool).FleetOwners(ctx)
	if err != nil {
		return nil, fmt.Errorf("read owners: %w", err)
	}
	return out, nil
}

// EvalSamples are the decided pull requests with a classification of
// their lead update, for GET /assessments/eval (DESIGN-0011 § Measuring
// it). The eval is fleet-wide and an operator's.
func (s *Store) EvalSamples(ctx context.Context) ([]assess.EvalSample, error) {
	rows, err := db.New(s.pool).EvalSamples(ctx)
	if err != nil {
		return nil, fmt.Errorf("read eval samples: %w", err)
	}
	out := make([]assess.EvalSample, 0, len(rows))
	for i := range rows {
		r := &rows[i]
		out = append(out, assess.EvalSample{
			Classifier: r.Classifier, Endpoint: r.Endpoint, PromptVersion: r.PromptVersion, Status: r.Status,
			Risk: r.BreakingRisk, Confidence: confidenceOf(r.Confidence), UpdateType: r.UpdateType, Outcome: r.Outcome,
		})
	}
	return out, nil
}
