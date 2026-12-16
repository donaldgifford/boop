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
	"errors"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/assess"
	"github.com/donaldgifford/boop/internal/classify"
	"github.com/donaldgifford/boop/internal/classify/langfuse"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// ClassifyStore is what classification reads and writes; *store.Store is
// one.
type ClassifyStore interface {
	Classifications(ctx context.Context, keys []store.UpdatePurls, promptVersion string) (map[store.UpdatePurls]map[string]string, error)
	ClassificationsUsed(ctx context.Context, at time.Time) (map[string]store.ClassifierUsage, error)
	FleetOwners(ctx context.Context) ([]string, error)
	ReleaseNotes(ctx context.Context, repoID int64, number int) (string, error)
	ReserveClassification(ctx context.Context, classifier string, at time.Time, limit int, spendCap int64) (bool, error)
	AddClassificationSpend(ctx context.Context, classifier string, at time.Time, micros int64) error
	ReleaseClassification(ctx context.Context, classifier string, at time.Time) error
	RecordClassification(ctx context.Context, c *store.NewClassification) (bool, error)
}

// Classifying is the configured classifiers and their store, and the
// Langfuse recorder when assessment.langfuse is on; a nil Recorder
// records nothing.
type Classifying struct {
	Set      *classify.Set
	Store    ClassifyStore
	Recorder *langfuse.Recorder
}

// classify decides the classification pointer of each open pull request
// whose signals the page computed, and returns the requests for the
// classifications its lead update lacks (DESIGN-0011 § Classification).
// The pointer names the shown classifier's row when it has one;
// otherwise it is pending while a request goes out, or skipped: no
// classifier may take the package, the shown one's budget is spent, or
// there are no release notes to read. A lead update without purls has no
// key and no pointer.
func (p *page) classify(ctx context.Context, xs []*assessed) ([]workflows.ClassifyRequest, error) {
	cl := p.a.d.Classify
	leads, keys := leadsOf(xs)
	if len(leads) == 0 {
		return nil, nil
	}
	cache, err := classifications(ctx, cl, keys)
	if err != nil {
		return nil, err
	}
	used, err := cl.Store.ClassificationsUsed(ctx, p.now)
	if err != nil {
		return nil, err
	}
	owners, err := cl.Store.FleetOwners(ctx)
	if err != nil {
		return nil, err
	}
	var reqs []workflows.ClassifyRequest
	for _, l := range leads {
		c, u := l.x.c, l.u
		public := cl.Set.Public(u.PurlTo, owners)
		ref, need := p.decide(u, public, cache[store.UpdatePurls{From: u.PurlFrom, To: u.PurlTo}], used)
		if need, err = p.readable(ctx, c, ref, need); err != nil {
			return nil, err
		}
		l.x.ref = ref
		if len(need) == 0 {
			continue
		}
		f := &u.Fleet
		reqs = append(reqs, workflows.ClassifyRequest{
			PurlFrom: u.PurlFrom, PurlTo: u.PurlTo, From: u.From, To: u.To, UpdateType: u.UpdateType,
			Public: public, Classifiers: need, RepoID: c.RepoID, Number: c.Number, RepoIDs: []int64{c.RepoID},
			Fixes: derefInt(l.x.sig.Fixes), Repos: 1 + f.Merged + f.Closed + f.Open,
		})
	}
	return reqs, nil
}

// classifications are keys' recorded statuses by update and classifier,
// each classifier's under the version it asks under: a row under another
// version is not its classification.
func classifications(ctx context.Context, cl *Classifying, keys []store.UpdatePurls) (map[store.UpdatePurls]map[string]string, error) {
	out := map[store.UpdatePurls]map[string]string{}
	for v, names := range cl.Set.ByVersion() {
		rows, err := cl.Store.Classifications(ctx, keys, v)
		if err != nil {
			return nil, err
		}
		for k, byName := range rows {
			for n, status := range byName {
				if !slices.Contains(names, n) {
					continue
				}
				if out[k] == nil {
					out[k] = map[string]string{}
				}
				out[k][n] = status
			}
		}
	}
	return out, nil
}

// lead is an open pull request's lead update, which is classified.
type lead struct {
	x *assessed
	u *assess.Update
}

// leadsOf are the open pull requests' lead updates with purls, and their
// keys; any other open pull request's pointer is cleared.
func leadsOf(xs []*assessed) ([]lead, []store.UpdatePurls) {
	var leads []lead
	var keys []store.UpdatePurls
	for _, x := range xs {
		if x.sig == nil || x.c.State != assess.StateOpen {
			continue
		}
		i := assess.Lead(x.sig.Updates)
		if i < 0 || x.sig.Updates[i].PurlFrom == "" || x.sig.Updates[i].PurlTo == "" {
			x.ref = nil
			continue
		}
		u := &x.sig.Updates[i]
		leads = append(leads, lead{x, u})
		keys = append(keys, store.UpdatePurls{From: u.PurlFrom, To: u.PurlTo})
	}
	return leads, keys
}

// readable is need, or none when c's newest pull_request delivery carried
// no release notes, which a pending ref is then skipped for.
func (p *page) readable(ctx context.Context, c *store.AssessCandidate, ref *assess.ClassificationRef, need []string) ([]string, error) {
	if len(need) == 0 {
		return nil, nil
	}
	notes, err := p.a.d.Classify.Store.ReleaseNotes(ctx, c.RepoID, c.Number)
	if err != nil || strings.TrimSpace(notes) != "" {
		return need, err
	}
	if ref.Status == assess.ClassPending {
		ref.Status, ref.Reason = assess.ClassSkipped, assess.SkipNoNotes
	}
	return nil, nil
}

// decide is u's pointer from what is recorded and spent, before the
// notes are read, and the classifiers to ask: those without a row under
// the prompt version and with budget left. rows is u's recorded statuses
// by classifier.
func (p *page) decide(u *assess.Update, public bool, rows map[string]string, used map[string]store.ClassifierUsage,
) (*assess.ClassificationRef, []string) {
	set := p.a.d.Classify.Set
	shown := set.Shown(public)
	ref := &assess.ClassificationRef{
		PurlFrom: u.PurlFrom, PurlTo: u.PurlTo, Classifier: shown, PromptVersion: set.Version(shown), Status: assess.ClassPending,
	}
	var need []string
	for _, n := range set.Targets(public) {
		if rows[n] == "" && set.HasBudget(n, used[n].Calls, used[n].SpentMicros) {
			need = append(need, n)
		}
	}
	switch {
	case shown == "" && public:
		ref.Status, ref.Reason = assess.ClassSkipped, assess.SkipNotShown
	case shown == "":
		ref.Status, ref.Reason = assess.ClassSkipped, assess.SkipPrivate
	case rows[shown] != "":
		ref.Status = rows[shown]
	case !set.HasBudget(shown, used[shown].Calls, used[shown].SpentMicros):
		ref.Status, ref.Reason = assess.ClassSkipped, assess.SkipBudget
	}
	return ref, need
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// ClassifyUpdate asks for a batch of updates' classifications, in the
// order given (DESIGN-0011 § Where it runs, § Budget). For each update
// and each classifier it asks: a call is reserved from the classifier's
// daily budget first, and a classifier whose budget is spent, or whose
// endpoints cannot answer, is asked nothing more in the batch. An answer
// in the schema is recorded as classified; one outside it as failed,
// which is not asked again under the prompt version. A classification
// already recorded, by a retry or another pass, is not asked again. The
// model is given the package, the versions, the update type and the
// notes, never the pull request or its repository.
func (a *Activities) ClassifyUpdate(ctx context.Context, in *workflows.ClassifyUpdateInput) (*workflows.ClassifyUpdateResult, error) {
	res := &workflows.ClassifyUpdateResult{}
	stopped, asked := map[string]bool{}, map[string]bool{}
	for i := range in.Requests {
		r := &in.Requests[i]
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, i)
		}
		moved, err := a.classifyOne(ctx, r, stopped, asked, res)
		if err != nil {
			return nil, err
		}
		if moved {
			res.RepoIDs = append(res.RepoIDs, r.RepoIDs...)
		}
	}
	res.Stop = len(asked) > 0
	for n := range asked {
		res.Stop = res.Stop && stopped[n]
	}
	a.d.Logger.InfoContext(ctx, "classify-update", "updates", len(in.Requests), "classified", res.Classified, "failed", res.Failed,
		"budget_spent", res.BudgetSpent, "stop", res.Stop)
	return res, nil
}

// classifyOne asks r's classifiers; moved reports whether a pointer of
// r's pull requests changes: a classification recorded, or found
// recorded, or the budget spent.
func (a *Activities) classifyOne(ctx context.Context, r *workflows.ClassifyRequest, stopped, asked map[string]bool,
	res *workflows.ClassifyUpdateResult,
) (bool, error) {
	cl := a.d.Classify
	for _, n := range r.Classifiers {
		asked[n] = true
	}
	key := store.UpdatePurls{From: r.PurlFrom, To: r.PurlTo}
	cached, err := classifications(ctx, cl, []store.UpdatePurls{key})
	if err != nil {
		return false, err
	}
	notes, err := cl.Store.ReleaseNotes(ctx, r.RepoID, r.Number)
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(notes) == "" {
		return false, nil
	}
	base, _, _ := purl.Base(r.PurlTo)
	in := &classify.Input{Package: base, From: r.From, To: r.To, UpdateType: r.UpdateType, Notes: notes, Private: !r.Public}
	moved := false
	for _, n := range r.Classifiers {
		c := cl.Set.Classifier(n)
		switch {
		case stopped[n] || c == nil:
			continue
		case cached[key][n] != "":
			moved = true
			continue
		}
		m, err := a.ask(ctx, n, c, r, in, stopped, res)
		if err != nil {
			return false, err
		}
		moved = moved || m
	}
	return moved, nil
}

// ask asks classifier n, c, about r once, from its budget, and records
// the answer; it reports whether a pointer moves. A classifier whose
// budget is spent, or whose endpoints cannot answer, is marked stopped.
func (a *Activities) ask(ctx context.Context, n string, c classify.Classifier, r *workflows.ClassifyRequest, in *classify.Input,
	stopped map[string]bool, res *workflows.ClassifyUpdateResult,
) (bool, error) {
	cl := a.d.Classify
	now := a.d.Now().UTC()
	ok, err := cl.Store.ReserveClassification(ctx, n, now, cl.Set.MaxPerDay(), cl.Set.SpendCap(n))
	if err != nil {
		return false, err
	}
	if !ok {
		stopped[n], res.BudgetSpent = true, true
		return true, nil
	}
	sctx, span := startClassifySpan(ctx, n, c, cl.Set.Shadow(n), r)
	start := time.Now()
	out, usage, err := c.Classify(sctx, in)
	end := time.Now()
	status := ""
	defer func() {
		cost := cl.Set.Cost(n, &usage)
		if recorded(status, err) {
			cl.Recorder.Record(sctx, &langfuse.Call{
				Key:     langfuse.Key{PurlFrom: r.PurlFrom, PurlTo: r.PurlTo, Classifier: n, Version: c.Version()},
				Package: in.Package, Provider: providerOf(c), Shadow: cl.Set.Shadow(n), UpdateType: r.UpdateType, Public: r.Public,
				Status: status, Err: err, Output: out, Usage: &usage, CostMicros: cost, Start: start, End: end,
			})
		}
		endClassifySpan(span, &usage, status, cost, err)
	}()
	row := &store.NewClassification{
		PurlFrom: r.PurlFrom, PurlTo: r.PurlTo, Classifier: n, PromptVersion: c.Version(),
		InputSHA256: usage.InputSHA256, Endpoint: usage.Endpoint, Usage: usage, CreatedAt: a.d.Now().UTC(),
	}
	switch {
	case ctx.Err() != nil:
		status = "cancelled"
		return false, errors.Join(ctx.Err(), cl.Store.ReleaseClassification(context.WithoutCancel(ctx), n, now))
	case errors.Is(err, classify.ErrOffSchema):
		row.Status, row.Error = assess.ClassFailed, err.Error()
		res.Failed++
	case err != nil:
		// No endpoint answered: the call is given back, and the
		// classifier is asked nothing more in this batch.
		stopped[n], status = true, "unavailable"
		a.d.Logger.WarnContext(ctx, "classifier unavailable", "classifier", n, "skipped", usage.Skipped, "error", err)
		return false, cl.Store.ReleaseClassification(ctx, n, now)
	default:
		row.Status, row.BreakingRisk, row.Confidence = assess.ClassClassified, out.BreakingRisk, out.Confidence
		row.BreakingChanges, row.RequiresAction, row.NotesQuality = out.BreakingChanges, out.RequiresAction, out.NotesQuality
		res.Classified++
	}
	status = row.Status
	if err := cl.Store.AddClassificationSpend(ctx, n, now, cl.Set.Cost(n, &usage)); err != nil {
		return false, err
	}
	if _, err := cl.Store.RecordClassification(ctx, row); err != nil {
		return false, err
	}
	a.d.Logger.InfoContext(ctx, "classified", "classifier", n, "endpoint", usage.Endpoint, "status", row.Status,
		"input_tokens", usage.InputTokens, "output_tokens", usage.OutputTokens)
	return true, nil
}

// tracerName is the instrumentation scope of the classify spans.
const tracerName = "github.com/donaldgifford/boop/internal/assess/assessrun"

// startClassifySpan starts the classify span for one call to classifier
// n about r (DESIGN-0014 § What is instrumented). Its attributes are
// metadata only: never release notes, a prompt, an answer or a key.
func startClassifySpan(
	ctx context.Context, n string, c classify.Classifier, shadow bool, r *workflows.ClassifyRequest,
) (context.Context, trace.Span) {
	role := "shown"
	if shadow {
		role = "shadow"
	}
	attrs := []attribute.KeyValue{
		attribute.String("boop.classifier", n),
		attribute.String("boop.classifier.version", c.Version()),
		attribute.String("boop.classifier.role", role),
		attribute.String("boop.update.key", purl.UpdateKey(r.PurlFrom, r.PurlTo)),
	}
	if p := providerOf(c); p != "" {
		attrs = append(attrs, attribute.String("boop.classifier.provider", p))
	}
	return otel.Tracer(tracerName).Start(ctx, "classify", trace.WithAttributes(attrs...))
}

// providerOf is c's provider, when it names one.
func providerOf(c classify.Classifier) string {
	if p, ok := c.(interface{ Provider() string }); ok {
		return p.Provider()
	}
	return ""
}

// recorded reports whether a call that ended with status and err goes to
// Langfuse: classified, failed or unavailable, but not a call that sent
// nothing (ErrNoEndpoint) or was cancelled.
func recorded(status string, err error) bool {
	if errors.Is(err, classify.ErrNoEndpoint) {
		return false
	}
	switch status {
	case langfuse.StatusClassified, langfuse.StatusFailed, langfuse.StatusUnavailable:
		return true
	}
	return false
}

// endClassifySpan records the call's outcome on span and ends it: the
// endpoint and model that answered, the tokens, the cost in
// micro-dollars and the status. err is the call's error; its message
// names the endpoint and the failure, never the content.
func endClassifySpan(span trace.Span, u *classify.Usage, status string, costMicros int64, err error) {
	span.SetAttributes(
		attribute.String("boop.classifier.endpoint", u.Endpoint),
		attribute.String("boop.classifier.model", u.Model),
		attribute.String("boop.classifier.status", status),
		attribute.Int("boop.classifier.input_tokens", u.InputTokens),
		attribute.Int("boop.classifier.output_tokens", u.OutputTokens),
		attribute.Int64("boop.classifier.cost_micros", costMicros),
	)
	if err != nil {
		span.SetStatus(codes.Error, status)
	}
	span.End()
}
