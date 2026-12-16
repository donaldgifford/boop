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

package scanrun

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/purl"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// The effect pass's activities (DESIGN-0009 § Computing V, IMPL-0007
// 12.4): CollectPurls, MatchPurls and RecordEffects, which
// EffectWorkflow runs in that order.

// PurlsPerFile caps the purls in one purl file; a match Job reads up to
// scan.MaxMatchBatch files.
const PurlsPerFile = 500

// EffectStore is what the effect pass reads and writes; *store.Store is
// one.
type EffectStore interface {
	LastDBVersion(ctx context.Context, runner string) (string, error)
	UnmatchedPurls(ctx context.Context, dbVersion string, repoIDs []int64) ([]string, error)
	RecordPurlMatches(ctx context.Context, dbVersion string, at time.Time, matches map[string][]string) error
	EffectRepositories(ctx context.Context) ([]int64, error)
	EffectInput(ctx context.Context, repoID int64, dbVersion string) (in *effects.Input, lastDigest string, err error)
	RecordedUrgentFixes(ctx context.Context, repoID int64) (map[effects.UrgentKey]bool, error)
}

// errNoPutter is an object store the activities cannot write to.
var errNoPutter = errors.New("the object store does not take writes")

// purlRunner is the first configured match runner that matches purl
// files, with its parser; nil when there is none.
func (a *Activities) purlRunner() (*config.Runner, scan.PurlMatcher) {
	for _, rc := range a.d.Config.Runners {
		if rc.Phase != config.PhaseMatch {
			continue
		}
		r, err := scan.Lookup(rc.Name)
		if err != nil {
			continue
		}
		if pm, ok := r.(scan.PurlMatcher); ok {
			return rc, pm
		}
	}
	return nil, nil
}

// CollectPurls writes the purls of the requested repositories' proposed
// updates that are not cached at the runner's current database to purl
// files under scan/purls/<pass>/. With no effect store, no purl runner
// or no database yet, it returns no DBVersion and the pass stops.
func (a *Activities) CollectPurls(ctx context.Context, in *workflows.CollectPurlsInput) (*workflows.CollectPurlsResult, error) {
	if a.d.Effects == nil {
		return &workflows.CollectPurlsResult{}, nil
	}
	rc, _ := a.purlRunner()
	if rc == nil {
		return &workflows.CollectPurlsResult{}, nil
	}
	v, err := a.d.Effects.LastDBVersion(ctx, rc.Name)
	if err != nil || v == "" {
		return &workflows.CollectPurlsResult{}, err
	}
	var ids []int64
	if !in.All {
		ids = in.RepoIDs
	}
	all, err := a.d.Effects.UnmatchedPurls(ctx, v, ids)
	if err != nil {
		return nil, err
	}
	purls := slices.DeleteFunc(all, func(p string) bool { return !effects.Matchable(p) })
	slices.Sort(purls)
	purls = slices.Compact(purls)
	res := &workflows.CollectPurlsResult{Runner: rc.Name, DBVersion: v, Purls: len(purls), Images: a.imagesOn()}
	if len(purls) == 0 {
		return res, nil
	}
	put, ok := a.d.Objects.(scan.Putter)
	if !ok {
		return nil, errNoPutter
	}
	for n, start := 0, 0; start < len(purls); n, start = n+1, start+PurlsPerFile {
		chunk := purls[start:min(start+PurlsPerFile, len(purls))]
		key := artifacts.PurlsKey(in.Pass, n)
		obj, err := put.Put(ctx, key, []byte(strings.Join(chunk, "\n")+"\n"))
		if err != nil {
			return nil, fmt.Errorf("write %s: %w", key, err)
		}
		res.Batches = append(res.Batches, workflows.PurlBatch{Key: key, SHA256: obj.SHA256, Count: len(chunk)})
	}
	return res, nil
}

// MatchPurls matches the purl files in match Jobs, up to
// scan.MaxMatchBatch files a Job, and caches every purl's advisories at
// the database, an empty list for none. The purls of a file the runner
// failed on stay unmatched: their effects are unknown until the next
// pass. The advisories it names are recorded with advisory.updated, so
// their severities are known.
func (a *Activities) MatchPurls(ctx context.Context, in *workflows.MatchPurlsInput) (*workflows.MatchPurlsResult, error) {
	rc, db, err := a.dbRunner(in.Runner)
	if err != nil {
		return nil, err
	}
	pm, ok := db.(scan.PurlMatcher)
	if !ok {
		return nil, fmt.Errorf("%w: %s does not match purls", errUnparseable, in.Runner)
	}
	res := &workflows.MatchPurlsResult{}
	for start := 0; start < len(in.Batches); start += scan.MaxMatchBatch {
		batch := in.Batches[start:min(start+scan.MaxMatchBatch, len(in.Batches))]
		if err := a.matchPurlBatch(ctx, rc, pm, in, batch, start, res); err != nil {
			return res, err
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, start+len(batch))
		}
	}
	return res, nil
}

// purlItem is purl file i of a pass as a match item: no repository, and
// the file's name where a commit goes, so its output lands at
// scan/0/<pass>-<i>/<runner>.json.
func purlItem(pass string, i int, b *workflows.PurlBatch) jobspec.MatchItem {
	return jobspec.MatchItem{CommitSHA: pass + "-" + strconv.Itoa(i), Key: b.Key, SHA256: b.SHA256}
}

// matchPurlBatch runs one match Job over batch, the files from first on.
func (a *Activities) matchPurlBatch(ctx context.Context, rc *config.Runner, pm scan.PurlMatcher, in *workflows.MatchPurlsInput,
	batch []workflows.PurlBatch, first int, res *workflows.MatchPurlsResult,
) error {
	started := a.d.Now().UTC()
	items := make([]jobspec.MatchItem, 0, len(batch))
	for i := range batch {
		items = append(items, purlItem(in.Pass, first+i, &batch[i]))
	}
	t := &scan.Target{SBOMPath: scan.InPlaceholder, OutputPath: scan.OutPlaceholder}
	spec := &jobspec.MatchInput{
		Namespace: a.d.Config.Scans.Namespace, Image: a.d.Image,
		Runner: jobspec.ScanRunner{Name: rc.Name, Image: rc.Image, Command: pm.Command(), Args: pm.PurlArgs(t)},
		Items:  items, InputExt: scan.PurlsExt, DBClaim: jobspec.VulnDBClaim(rc.Name),
		DBEnv:     jobspec.EnvList(pm.DBEnv(jobspec.MatchDBDir, false)),
		Artifacts: scanArtifacts(a.d.Config), Tracing: a.jobTracing(ctx), Batch: in.Pass + "-" + strconv.Itoa(first/scan.MaxMatchBatch),
	}
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		spec.WorkflowID, spec.RunID = info.WorkflowExecution.ID, info.WorkflowExecution.RunID
	}
	job, err := jobspec.BuildMatchJob(spec)
	if err != nil {
		return err
	}
	exits, err := a.runPlain(ctx, job)
	if err != nil {
		return err
	}
	var rep scan.MatchReport
	upload, _ := exits.Container(jobspec.MatchUploadContainer)
	if json.Unmarshal([]byte(upload.Message), &rep) != nil || len(rep.Exits) != len(batch) {
		rep.Exits = slices.Repeat([]int{scan.ExitMissing}, len(batch))
	}
	finished := a.d.Now().UTC()
	a.d.Metrics.MatchFinished(rc.Name, finished.Sub(started), len(batch))
	matches := map[string][]string{}
	var events []store.Event
	for i := range batch {
		b := &batch[i]
		if rep.Exits[i] != 0 {
			res.Failed += b.Count
			continue
		}
		evs, err := a.purlMatches(ctx, pm, &items[i], b, matches, finished)
		if errors.Is(err, errUnparseable) {
			res.Failed += b.Count
			continue
		}
		if err != nil {
			return err
		}
		res.Matched += b.Count
		events = append(events, evs...)
	}
	if len(events) > 0 {
		if err := a.d.Store.Append(ctx, events...); err != nil {
			return err
		}
	}
	return a.d.Effects.RecordPurlMatches(ctx, in.DBVersion, finished, matches)
}

// purlMatches reads one purl file and its output and adds each purl's
// advisories to matches; the advisories the output names come back as
// an advisory.updated, none for none. A purl the runner matched by its
// base and version, not its exact string, still gets its advisories.
func (a *Activities) purlMatches(ctx context.Context, pm scan.PurlMatcher, it *jobspec.MatchItem,
	b *workflows.PurlBatch, matches map[string][]string, at time.Time,
) ([]store.Event, error) {
	body, err := a.d.Objects.Get(ctx, b.Key, b.SHA256)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", b.Key, err)
	}
	key := artifacts.ScanKey(0, it.CommitSHA, pm.Name())
	data, err := a.d.Objects.Get(ctx, key, "")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	r, err := pm.Parse(bytes.NewReader(data), &scan.Target{})
	if err != nil {
		a.d.Logger.WarnContext(ctx, "unparseable purl match output", "runner", pm.Name(), "key", key, "error", err)
		return nil, fmt.Errorf("%w: %s: %w", errUnparseable, key, err)
	}
	byVersion := map[string][]string{}
	for i := range r.Findings {
		f := &r.Findings[i]
		k := f.PURLBase + "@" + f.Version
		byVersion[k] = append(byVersion[k], f.AdvisoryID)
	}
	sc := bufio.NewScanner(bytes.NewReader(body))
	for sc.Scan() {
		p := strings.TrimSpace(sc.Text())
		if p == "" {
			continue
		}
		ids := []string{}
		if c, err := purl.Canonical(p); err == nil {
			base, version, _ := purl.Base(c)
			ids = append(ids, byVersion[base+"@"+version]...)
		}
		matches[p] = ids
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read %s: %w", b.Key, err)
	}
	if len(r.Advisories) == 0 {
		return nil, nil
	}
	scanID := it.CommitSHA
	return []store.Event{{
		Key: store.AdvisoryUpdatedKey(pm.Name(), scanID), OccurredAt: at, Kind: store.KindAdvisoryUpdated,
		Source: store.SourceWorker, Summary: fmt.Sprintf("%s: %d advisories", pm.Name(), len(r.Advisories)),
		Data: &store.AdvisoryUpdated{V: 1, Source: pm.Name(), ObservedAt: at, Advisories: r.Advisories},
	}}, nil
}

// RecordEffects recomputes the requested repositories' effects and
// buckets at the database, every repository with proposed updates or
// open findings for a request for all, and appends effects.computed for
// each whose answer changed. It heartbeats per repository; a retry
// recomputes, and the digest skips what is already recorded.
func (a *Activities) RecordEffects(ctx context.Context, in *workflows.RecordEffectsInput) (*workflows.RecordEffectsResult, error) {
	if a.d.Effects == nil {
		return &workflows.RecordEffectsResult{}, nil
	}
	ids := in.RepoIDs
	if in.All {
		var err error
		if ids, err = a.d.Effects.EffectRepositories(ctx); err != nil {
			return nil, err
		}
	}
	res := &workflows.RecordEffectsResult{}
	for i, id := range ids {
		changed, err := a.recordEffects(ctx, id, in.DBVersion)
		if err != nil {
			return res, err
		}
		res.Repositories++
		if changed {
			res.Changed++
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, i+1)
		}
	}
	return res, nil
}

// recordEffects computes one repository; changed when it appended.
func (a *Activities) recordEffects(ctx context.Context, repoID int64, dbVersion string) (bool, error) {
	input, last, err := a.d.Effects.EffectInput(ctx, repoID, dbVersion)
	if err != nil {
		return false, err
	}
	if a.imagesOn() {
		// With image effects on, an image update's effect is its two
		// images' difference (DESIGN-0012 § The effect).
		if input.Images, err = a.d.ImageStore.ImageInputs(ctx, repoID, dbVersion, a.d.Config.Security.Images.Platform()); err != nil {
			return false, err
		}
	}
	r := effects.Compute(input)
	digest := r.Digest(dbVersion)
	if digest == last {
		return false, nil
	}
	var prior map[effects.UrgentKey]bool
	if a.d.Repos != nil {
		// Read before the append replaces them.
		if prior, err = a.d.Effects.RecordedUrgentFixes(ctx, repoID); err != nil {
			return false, err
		}
	}
	at := a.d.Now().UTC()
	e := store.Event{
		Key: store.EffectsComputedKey(repoID, digest, at), OccurredAt: at, Kind: store.KindEffectsComputed,
		Source: store.SourceWorker, RepoID: repoID,
		Summary: fmt.Sprintf("effects: %d updates, %d effects", len(r.Updates), len(r.Effects)),
		Data: &store.EffectsComputed{
			V: 1, DBVersion: dbVersion, ComputedAt: at, Digest: digest,
			Updates: r.Updates, Effects: r.Effects, Buckets: r.Buckets, Counts: r.Counts,
		},
	}
	if err := a.d.Store.Append(ctx, e); err != nil {
		return false, fmt.Errorf("record effects of %d: %w", repoID, err)
	}
	if a.d.Repos != nil && effects.NewUrgent(prior, effects.UrgentFixes(r.Effects, input.KEV)) {
		a.signalUrgent(ctx, repoID)
	}
	return true, nil
}

// signalUrgent asks the repository's RepoWorkflow for a run at raised
// priority: a new critical or known-exploited fix is annotated on that
// run rather than the cadence's (IMPL-0007 13.5). A failure is logged;
// the cadence's run annotates it.
func (a *Activities) signalUrgent(ctx context.Context, repoID int64) {
	ev := &workflows.Event{Reason: workflows.EventReasonEffects, Priority: workflows.PriorityHigh}
	if err := a.d.Repos.SignalRepo(ctx, repoID, ev); err != nil {
		a.d.Logger.WarnContext(ctx, "ask for a run on a new urgent fix", "repo_id", repoID, "error", err)
		return
	}
	a.d.Logger.InfoContext(ctx, "new urgent fix; asked for a run", "repo_id", repoID)
}

// notifyEffects asks EffectWorkflow for a pass; a failure is logged, as
// the next request or database recomputes.
func (a *Activities) notifyEffects(ctx context.Context, req *workflows.EffectRequest) {
	if a.d.Notify == nil || req.Empty() {
		return
	}
	if err := a.d.Notify.NotifyEffects(ctx, req); err != nil {
		a.d.Logger.WarnContext(ctx, "ask for effects", "all", req.All, "repositories", len(req.RepoIDs), "error", err)
	}
}

// syncedRepos is the repositories events record a findings set for.
func syncedRepos(events []store.Event) []int64 {
	var ids []int64
	for i := range events {
		if events[i].Kind == store.KindFindingsSynced && events[i].RepoID != 0 {
			ids = append(ids, events[i].RepoID)
		}
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}
