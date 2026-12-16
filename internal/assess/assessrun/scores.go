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

package assessrun

import (
	"context"
	"fmt"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// The scores a decided pull request puts on each of its lead update's
// classifications (DESIGN-0014 § Outcomes as scores).
const (
	ScoreOutcome     = "outcome"
	ScoreRiskCorrect = "breaking_risk_correct"
)

// ScoreStore is what PushScores reads; *store.Store is one.
type ScoreStore interface {
	LeadClassifications(ctx context.Context, prs []store.PRRef) ([]store.LeadClassification, error)
}

// ScoreClient is the Langfuse API PushScores posts to; *langfuse.Client
// is one.
type ScoreClient interface {
	CreateScore(ctx context.Context, s *langfuse.Score) error
}

// Scoring pushes pull request outcomes to Langfuse as scores, while
// assessment.langfuse and its scores are on. Nil pushes none, and
// RecordAssessment then reports no decided pull requests.
type Scoring struct {
	Store  ScoreStore
	Client ScoreClient
	// Environment is langfuse.environment on each score.
	Environment string
	// Metrics counts the scores; nil counts none.
	Metrics ScoreMetrics
}

// ScoreMetrics counts the outcome scores under
// boopd_langfuse_scores_total; *observability.Metrics is one.
type ScoreMetrics interface {
	LangfuseScore(outcome string)
}

func (s *Scoring) count(outcome string) {
	if s.Metrics != nil {
		s.Metrics.LangfuseScore(outcome)
	}
}

// PushScores pushes each decided pull request's outcome onto the traces
// of its lead update's classifications: outcome, categorical, on every
// one, and breaking_risk_correct, the eval's rule, on each in the schema
// with a risk other than unknown (DESIGN-0014 § Outcomes as scores). A
// score's ID is fixed by its trace and name, so a retry updates it. A
// failed post fails the activity, which Temporal retries.
func (a *Activities) PushScores(ctx context.Context, in *workflows.PushScoresInput) (*workflows.PushScoresResult, error) {
	sc := a.d.Scores
	res := &workflows.PushScoresResult{}
	if sc == nil || len(in.Decided) == 0 {
		return res, nil
	}
	refs := make([]store.PRRef, len(in.Decided))
	outcomes := make(map[store.PRRef]string, len(in.Decided))
	for i, d := range in.Decided {
		refs[i] = store.PRRef{RepoID: d.RepoID, Number: d.Number}
		outcomes[refs[i]] = d.Outcome
	}
	rows, err := sc.Store.LeadClassifications(ctx, refs)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		r := &rows[i]
		for _, s := range outcomeScores(r, outcomes[r.PR], sc.Environment) {
			if err := sc.Client.CreateScore(ctx, s); err != nil {
				sc.count(observability.ExportFailed)
				return nil, fmt.Errorf("push %s for repository %d #%d: %w", s.Name, r.PR.RepoID, r.PR.Number, err)
			}
			sc.count(observability.ExportOK)
			res.Scores++
		}
	}
	a.d.Logger.InfoContext(ctx, "langfuse-scores", "pull_requests", len(in.Decided), "classifications", len(rows), "scores", res.Scores)
	return res, nil
}

// outcomeScores are the scores outcome puts on r's trace.
func outcomeScores(r *store.LeadClassification, outcome, env string) []*langfuse.Score {
	tid := langfuse.TraceID(&langfuse.Key{PurlFrom: r.PurlFrom, PurlTo: r.PurlTo, Classifier: r.Classifier, Version: r.PromptVersion})
	comment := fmt.Sprintf("repository %d #%d", r.PR.RepoID, r.PR.Number)
	out := []*langfuse.Score{{
		ID: langfuse.ScoreID(tid, ScoreOutcome), TraceID: tid.String(), Name: ScoreOutcome,
		Value: outcome, DataType: langfuse.ScoreCategorical, Comment: comment, Environment: env,
	}}
	if r.Status != assess.ClassClassified {
		return out
	}
	if correct, ok := assess.RiskCorrect(r.BreakingRisk, outcome); ok {
		out = append(out, &langfuse.Score{
			ID: langfuse.ScoreID(tid, ScoreRiskCorrect), TraceID: tid.String(), Name: ScoreRiskCorrect,
			Value: langfuse.BoolValue(correct), DataType: langfuse.ScoreBoolean, Comment: comment, Environment: env,
		})
	}
	return out
}
