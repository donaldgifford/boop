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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// MatchSBOMs is a match pass (DESIGN-0007 § Matching steps 2 to 4): it
// finds the current SBOMs not yet matched against the database, runs
// match Jobs over them in batches and records, per repository,
// findings.synced, advisory.updated and a scan row carrying db_version.
// With nothing pending it does nothing: neither the database nor any
// SBOM changed. A stale database's sets are partial, so they resolve
// nothing (IMPL-0007 7.7). Matching makes no GitHub request.
func (a *Activities) MatchSBOMs(ctx context.Context, in *workflows.MatchSBOMsInput) (*workflows.MatchResult, error) {
	if a.d.Matches == nil {
		return &workflows.MatchResult{}, nil
	}
	rc, db, err := a.dbRunner(in.Runner)
	if err != nil {
		return nil, err
	}
	res, err := a.matchDB(ctx, rc, in.DB)
	if err != nil || res.DBVersion == "" {
		return res, err
	}
	prior, err := a.d.Matches.LastDBVersion(ctx, rc.Name)
	if err != nil {
		return nil, err
	}
	pending, err := a.d.Matches.PendingMatches(ctx, rc.Name, res.DBVersion, in.RepoID)
	if err != nil {
		return nil, err
	}
	res.Pending = len(pending)
	var synced []int64
	for start := 0; start < len(pending); start += scan.MaxMatchBatch {
		batch := pending[start:min(start+scan.MaxMatchBatch, len(pending))]
		ids, err := a.matchBatch(ctx, rc, db, in, res, batch, start/scan.MaxMatchBatch)
		if err != nil {
			return res, err
		}
		synced = append(synced, ids...)
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, start+len(batch))
		}
	}
	// A new database changes every proposed update's match, so every
	// repository's effects are recomputed; otherwise only those whose
	// findings were synced (IMPL-0007 12.5).
	req := &workflows.EffectRequest{RepoIDs: synced}
	if prior != res.DBVersion {
		req = &workflows.EffectRequest{All: true}
	}
	a.notifyEffects(ctx, req)
	return res, nil
}

// matchDB is the database a pass matches against: CheckVulnDB's, or the
// last recorded match's, stale past the runner's max_age. With neither
// there is nothing to match against yet.
func (a *Activities) matchDB(ctx context.Context, rc *config.Runner, db *workflows.VulnDB) (*workflows.MatchResult, error) {
	if db != nil {
		return &workflows.MatchResult{DBVersion: db.Version(), Stale: db.Stale}, nil
	}
	v, err := a.d.Matches.LastDBVersion(ctx, rc.Name)
	if err != nil || v == "" {
		return &workflows.MatchResult{}, err
	}
	res := &workflows.MatchResult{DBVersion: v}
	if built, err := time.Parse(time.RFC3339, v); err == nil && rc.DB != nil && rc.DB.MaxAge > 0 {
		res.Stale = a.d.Now().Sub(built) > rc.DB.MaxAge
	}
	return res, nil
}

// matchBatch runs one match Job and records its items; it returns the
// repositories it recorded a findings set for.
func (a *Activities) matchBatch(ctx context.Context, rc *config.Runner, db scan.DBRunner, in *workflows.MatchSBOMsInput,
	res *workflows.MatchResult, batch []store.PendingMatch, n int,
) ([]int64, error) {
	started := a.d.Now().UTC()
	items := make([]jobspec.MatchItem, 0, len(batch))
	for _, p := range batch {
		items = append(items, jobspec.MatchItem{RepoID: p.RepoID, CommitSHA: p.CommitSHA, Key: p.ObjectKey, SHA256: p.SHA256})
	}
	t := &scan.Target{SBOMPath: scan.InPlaceholder, OutputPath: scan.OutPlaceholder}
	spec := &jobspec.MatchInput{
		Namespace: a.d.Config.Scans.Namespace, Image: a.d.Image,
		Runner: jobspec.ScanRunner{Name: rc.Name, Image: rc.Image, Command: db.Command(), Args: db.Args(t)},
		Items:  items, DBClaim: jobspec.VulnDBClaim(rc.Name),
		DBEnv:     jobspec.EnvList(db.DBEnv(jobspec.MatchDBDir, false)),
		Artifacts: scanArtifacts(a.d.Config), Tracing: a.jobTracing(ctx), Batch: in.Pass + "-" + strconv.Itoa(n),
	}
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		spec.WorkflowID, spec.RunID = info.WorkflowExecution.ID, info.WorkflowExecution.RunID
	}
	job, err := jobspec.BuildMatchJob(spec)
	if err != nil {
		return nil, err
	}
	exits, err := a.runPlain(ctx, job)
	if err != nil {
		return nil, err
	}
	var rep scan.MatchReport
	upload, _ := exits.Container(jobspec.MatchUploadContainer)
	if json.Unmarshal([]byte(upload.Message), &rep) != nil || len(rep.Exits) != len(batch) {
		rep.Exits = make([]int, len(batch))
		for i := range rep.Exits {
			rep.Exits[i] = scan.ExitMissing
		}
	}
	finished := a.d.Now().UTC()
	a.d.Metrics.MatchFinished(rc.Name, finished.Sub(started), len(batch))
	var events []store.Event
	for i, p := range batch {
		evs, n, err := a.matchItem(ctx, db, in, res, &p, rep.Exits[i] == 0, started, finished)
		if err != nil {
			return nil, err
		}
		events = append(events, evs...)
		res.Findings += n
	}
	if err := a.d.Store.Append(ctx, events...); err != nil {
		return nil, err
	}
	return syncedRepos(events), nil
}

// matchItem parses one item's result into its events: the findings set
// and advisories when it matched, and its scan row either way.
func (a *Activities) matchItem(ctx context.Context, db scan.DBRunner, in *workflows.MatchSBOMsInput, res *workflows.MatchResult,
	p *store.PendingMatch, ok bool, started, finished time.Time,
) ([]store.Event, int, error) {
	scanID := "match-" + in.Pass + "-" + strconv.FormatInt(p.RepoID, 10)
	base := store.Event{OccurredAt: finished, Source: store.SourceWorker, RepoID: p.RepoID, CauseKey: in.CauseKey}
	var events []store.Event
	outcome, n := workflows.ScanFailed, 0
	if ok {
		r, err := a.matchOutput(ctx, db, p)
		if err != nil && !errors.Is(err, errUnparseable) {
			return nil, 0, err
		}
		if err == nil {
			outcome, n = workflows.ScanSucceeded, len(r.Findings)
			events = append(events, matchEvents(&base, db.Name(), scanID, r, !res.Stale)...)
			for i := range r.Findings {
				a.d.Metrics.Finding(db.Name(), string(r.Findings[i].Kind), string(r.Findings[i].Severity))
			}
		}
	}
	if outcome == workflows.ScanSucceeded {
		res.Matched++
	} else {
		res.Failed++
	}
	e := base
	e.Key, e.Kind = store.ScanFinishedKey(scanID), store.KindScanFinished
	e.Summary = fmt.Sprintf("%s match %s", db.Name(), outcome)
	e.Data = &store.Scan{V: 1, Scan: findings.Scan{
		ID: scanID, RepoID: p.RepoID, Source: db.Name(), CommitSHA: p.CommitSHA, DBVersion: res.DBVersion,
		Outcome: outcome, StartedAt: started, FinishedAt: &finished, CauseKey: in.CauseKey,
	}}
	return append(events, e), n, nil
}

// matchOutput reads and parses one item's stored output;
// errUnparseable when the runner's output does not parse, which fails
// the item.
func (a *Activities) matchOutput(ctx context.Context, db scan.DBRunner, p *store.PendingMatch) (*findings.Result, error) {
	key := artifacts.ScanKey(p.RepoID, p.CommitSHA, db.Name())
	data, err := a.d.Objects.Get(ctx, key, "")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	r, err := db.Parse(bytes.NewReader(data), &scan.Target{RepoID: p.RepoID, CommitSHA: p.CommitSHA})
	if err != nil {
		a.d.Logger.WarnContext(ctx, "unparseable match output", "runner", db.Name(), "key", key, "error", err)
		return nil, fmt.Errorf("%w: %s: %w", errUnparseable, key, err)
	}
	return r, nil
}

// matchEvents are one repository's match records: its findings set,
// full only when the database may resolve (not stale), and the
// advisories it names.
func matchEvents(base *store.Event, runner, scanID string, r *findings.Result, full bool) []store.Event {
	set := *base
	set.Key, set.Kind = store.FindingsSyncedKey(base.RepoID, runner, scanID), store.KindFindingsSynced
	set.Summary = fmt.Sprintf("%s: %d findings", runner, len(r.Findings))
	set.Data = &store.FindingsSynced{
		V: 1, ScanID: scanID, Source: runner, ObservedAt: base.OccurredAt, Full: r.Full && full, Findings: r.Findings,
	}
	events := []store.Event{set}
	if len(r.Advisories) > 0 {
		adv := *base
		adv.Key, adv.Kind = store.AdvisoryUpdatedKey(runner, scanID), store.KindAdvisoryUpdated
		adv.Summary = fmt.Sprintf("%s: %d advisories", runner, len(r.Advisories))
		adv.Data = &store.AdvisoryUpdated{V: 1, Source: runner, ObservedAt: base.OccurredAt, Advisories: r.Advisories}
		events = append(events, adv)
	}
	return events
}
