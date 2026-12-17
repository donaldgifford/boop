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

// Package scanrun holds boopd-scan's scan activities (IMPL-0007 6.6,
// Phase 7): RunScan drives one scan Job and RecordScan parses its
// outputs into the store's events; CheckVulnDB updates and reads a
// match runner's database in a Job, and MatchSBOMs matches batches of
// stored SBOMs in match Jobs, recording one findings set per
// repository. The effect pass (Phase 12, DESIGN-0009) is CollectPurls,
// MatchPurls and RecordEffects: the proposed updates' purls are matched
// in match Jobs as purl files, cached per database, and each
// repository's update effects and buckets recorded as effects.computed.
// RecordScan and MatchSBOMs ask EffectWorkflow for a pass after a
// findings set or a new database. When a pass records a critical or
// known-exploited fix the previous set did not have and annotations are
// on (Deps.Repos, IMPL-0007 13.5), RecordEffects signals the
// repository's RepoWorkflow so its next run, which carries the rule, is
// sooner.
//
// With image effects on (Phase 14, DESIGN-0012, images.go) the pass also
// runs ResolveImages, which asks registries for both sides' platform
// digests (tags cached for tag_ttl, a rate-limited host backed off until
// its Retry-After) and returns the images with no SBOM and the referred
// digests with no match at the database; RunImageScan and RecordImage,
// the ImageScanWorkflow's activities, drive one image Job and record its
// SBOM or why there is none; MatchImages matches image SBOMs in match
// Jobs as image.matched. RecordEffects then reads both sides' matches
// for each image update. It sits under internal/scan so boopd never
// imports it; cmd/boopd-scan registers it on the scan worker.
package scanrun

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/observability"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/workflows"
)

// DefaultAPIURL is github.com's API, for an App with no endpoint.
const DefaultAPIURL = "https://api.github.com/"

// heartbeatEvery is how often RunScan heartbeats while the Job runs.
const heartbeatEvery = 10 * time.Second

// ScanPermissions are the scan token's: the tarball and nothing else.
func ScanPermissions() map[string]string {
	return map[string]string{"contents": config.PermissionRead, "metadata": config.PermissionRead}
}

// Appender appends events; the boopd_scan store is one.
type Appender interface {
	Append(ctx context.Context, events ...store.Event) error
}

// MatchStore is what a match pass reads from the store; *store.Store is
// one.
type MatchStore interface {
	PendingMatches(ctx context.Context, runner, dbVersion string, repoID int64) ([]store.PendingMatch, error)
	LastDBVersion(ctx context.Context, runner string) (string, error)
}

// Deps are what the scan activities need. Config holds the scan Apps
// only, with ReadSecrets done.
type Deps struct {
	Config *config.Config
	GitHub activities.GitHub
	// Runner drives Jobs in scans.namespace.
	Runner *kube.Runner
	// Image is boopd-scan's own image, for fetch and upload.
	Image   string
	Store   Appender
	Objects store.Objects
	// Matches finds the SBOMs a match pass reads; nil disables matching.
	Matches MatchStore
	// Effects is the effect pass's store (IMPL-0007 12.4); nil disables
	// it. Notify asks EffectWorkflow for a pass after a findings set or
	// a new database (12.5); nil asks nothing.
	Effects EffectStore
	Notify  activities.EffectNotifier
	// Repos asks a RepoWorkflow for a run at raised priority when an
	// effect pass finds a new critical or known-exploited fix
	// (IMPL-0007 13.5); nil with security.annotate off.
	Repos activities.RepoSignaler
	// Images resolves image references and ImageStore holds what the
	// image branch knows (DESIGN-0012); both nil with image effects off.
	Images     ImageResolver
	ImageStore ImageStore
	// HTTP resolves the default branch's commit; http.DefaultClient
	// when nil.
	HTTP   *http.Client
	Logger *slog.Logger
	// Now is the clock; time.Now when nil.
	Now func() time.Time
	// Metrics records scans; none when nil.
	Metrics Metrics
}

// Activities are RunScan and RecordScan.
type Activities struct {
	d Deps
}

// Metrics is what the scan activities record (DESIGN-0007 §
// Observability); *observability.Metrics implements it.
type Metrics interface {
	// ScanRunner is boopd_scans_total{runner,outcome}.
	ScanRunner(runner, outcome string)
	// ScanFinished is boopd_scan_duration_seconds{outcome} and
	// boopd_scan_tarball_bytes; zero values are not recorded.
	ScanFinished(outcome string, duration time.Duration, tarballBytes int64)
	// SBOMStored is boopd_sbom_components{runner}.
	SBOMStored(runner string, components int)
	// VulnDBAge is boopd_vulndb_age_seconds{runner}.
	VulnDBAge(runner string, age time.Duration)
	// MatchFinished is boopd_match_duration_seconds{runner} for one
	// match Job of n SBOMs.
	MatchFinished(runner string, d time.Duration, n int)
	// Finding counts one finding a source reported in
	// boopd_findings_total{source,kind,severity}.
	Finding(source, kind, severity string)
}

type nopMetrics struct{}

func (nopMetrics) ScanRunner(string, string)                 {}
func (nopMetrics) ScanFinished(string, time.Duration, int64) {}
func (nopMetrics) SBOMStored(string, int)                    {}
func (nopMetrics) VulnDBAge(string, time.Duration)           {}
func (nopMetrics) MatchFinished(string, time.Duration, int)  {}
func (nopMetrics) Finding(string, string, string)            {}

// New returns the scan activities.
func New(d *Deps) *Activities {
	a := &Activities{d: *d}
	if a.d.HTTP == nil {
		a.d.HTTP = http.DefaultClient
	}
	if a.d.Logger == nil {
		a.d.Logger = slog.Default()
	}
	if a.d.Now == nil {
		a.d.Now = time.Now
	}
	if a.d.Metrics == nil {
		a.d.Metrics = nopMetrics{}
	}
	return a
}

// Register registers the scan, match and effect activities under their
// workflows names.
func (a *Activities) Register(r activities.Registry) {
	r.RegisterActivityWithOptions(a.RunScan, activity.RegisterOptions{Name: workflows.RunScanActivity})
	r.RegisterActivityWithOptions(a.RecordScan, activity.RegisterOptions{Name: workflows.RecordScanActivity})
	r.RegisterActivityWithOptions(a.CheckVulnDB, activity.RegisterOptions{Name: workflows.CheckVulnDBActivity})
	r.RegisterActivityWithOptions(a.MatchSBOMs, activity.RegisterOptions{Name: workflows.MatchSBOMsActivity})
	r.RegisterActivityWithOptions(a.CollectPurls, activity.RegisterOptions{Name: workflows.CollectPurlsActivity})
	r.RegisterActivityWithOptions(a.MatchPurls, activity.RegisterOptions{Name: workflows.MatchPurlsActivity})
	r.RegisterActivityWithOptions(a.RecordEffects, activity.RegisterOptions{Name: workflows.RecordEffectsActivity})
	r.RegisterActivityWithOptions(a.ResolveImages, activity.RegisterOptions{Name: workflows.ResolveImagesActivity})
	r.RegisterActivityWithOptions(a.RunImageScan, activity.RegisterOptions{Name: workflows.RunImageScanActivity})
	r.RegisterActivityWithOptions(a.RecordImage, activity.RegisterOptions{Name: workflows.RecordImageActivity})
	r.RegisterActivityWithOptions(a.MatchImages, activity.RegisterOptions{Name: workflows.MatchImagesActivity})
}

// treeRunners are the configured tree runners with their registered
// parsers, in config order.
func (a *Activities) treeRunners() ([]scan.Runner, error) {
	var out []scan.Runner
	for _, rc := range a.d.Config.Runners {
		if rc.Phase != config.PhaseTree {
			continue
		}
		r, err := scan.Lookup(rc.Name)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	if len(out) == 0 {
		return nil, jobspec.ErrNoTreeRunner
	}
	return out, nil
}

func (a *Activities) runnerImage(name string) string {
	if rc := a.runnerConfig(name); rc != nil {
		return rc.Image
	}
	return ""
}

// runnerScanners are the runner block's scanners, nil for its default.
func (a *Activities) runnerScanners(name string) []string {
	if rc := a.runnerConfig(name); rc != nil {
		return rc.Scanners
	}
	return nil
}

func (a *Activities) runnerConfig(name string) *config.Runner {
	for _, rc := range a.d.Config.Runners {
		if rc.Name == name {
			return rc
		}
	}
	return nil
}

func apiURL(app *config.App) string {
	if app.Endpoint == "" {
		return DefaultAPIURL
	}
	if !strings.HasSuffix(app.Endpoint, "/") {
		return app.Endpoint + "/"
	}
	return app.Endpoint
}

// headCommit is the branch's commit, read with the scan token.
func (a *Activities) headCommit(ctx context.Context, api, token, slug, branch string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%srepos/%s/commits/%s", api, slug, branch), http.NoBody)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github.sha")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := a.d.HTTP.Do(req)
	if err != nil {
		return "", fmt.Errorf("head commit of %s: %w", slug, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("head commit of %s: %s", slug, resp.Status)
	}
	return strings.TrimSpace(string(body)), nil
}

// RunScan mints a contents:read token for the one repository, resolves
// the default branch's commit, runs the scan Job and reports how each
// container ended. The token is revoked at the end, and the Job deleted.
func (a *Activities) RunScan(ctx context.Context, in *workflows.RunScanInput) (*workflows.ScanRunResult, error) {
	app := a.d.Config.App(in.App)
	if app == nil {
		return nil, fmt.Errorf("no scan app %q in config", in.App)
	}
	runners, err := a.treeRunners()
	if err != nil {
		return nil, err
	}
	appAPI, err := a.d.GitHub.App(app)
	if err != nil {
		return nil, err
	}
	token, _, err := appAPI.Mint(ctx, in.InstallationID, []int64{in.RepoID}, ScanPermissions())
	if err != nil {
		return nil, fmt.Errorf("mint the scan token: %w", err)
	}
	defer func() {
		if err := appAPI.Revoke(context.WithoutCancel(ctx), token); err != nil {
			a.d.Logger.WarnContext(ctx, "revoke the scan token", "repo_id", in.RepoID, "error", err)
		}
	}()
	api := apiURL(app)
	sha, err := a.headCommit(ctx, api, token, in.Slug, in.DefaultBranch)
	if err != nil {
		return nil, err
	}
	res := &workflows.ScanRunResult{ScanID: in.ScanID, CommitSHA: sha, StartedAt: a.d.Now().UTC(), Exits: map[string]int{}}
	spec := &jobspec.ScanInput{
		Namespace: a.d.Runner.Namespace(), Image: a.d.Image, APIURL: api,
		RepoID: in.RepoID, Slug: in.Slug, CommitSHA: sha, InstallationID: in.InstallationID,
		MaxTarball: a.d.Config.Scans.MaxTarball, TokenSecret: jobspec.ScanJobName(in.RepoID, in.Attempt),
		Artifacts: scanArtifacts(a.d.Config), Tracing: a.jobTracing(ctx), Attempt: in.Attempt,
	}
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		spec.WorkflowID, spec.RunID = info.WorkflowExecution.ID, info.WorkflowExecution.RunID
	}
	for _, r := range runners {
		res.Runners = append(res.Runners, r.Name())
		t := &scan.Target{
			RepoID: in.RepoID, Slug: in.Slug, CommitSHA: sha, SourceDir: jobspec.ScanSourceDir,
			OutputPath: scan.OutputFile(jobspec.ScanOutputDir, r.Name()), Scanners: a.runnerScanners(r.Name()),
		}
		spec.Runners = append(spec.Runners, jobspec.ScanRunner{
			Name: r.Name(), Image: a.runnerImage(r.Name()), Command: r.Command(), Args: r.Args(t),
		})
	}
	exits, err := a.runJob(ctx, spec, token)
	if err != nil {
		return nil, err
	}
	res.FinishedAt = a.d.Now().UTC()
	classify(res, exits)
	for _, r := range res.Runners {
		a.d.Metrics.ScanRunner(r, runnerOutcome(res, r))
	}
	a.d.Metrics.ScanFinished(res.Outcome, res.FinishedAt.Sub(res.StartedAt), res.TarballBytes)
	return res, nil
}

// runJob creates the Job suspended, its token Secret owned by it, then
// unsuspends it, waits and deletes it.
func (a *Activities) runJob(ctx context.Context, spec *jobspec.ScanInput, token string) (*kube.JobExits, error) {
	job, err := jobspec.BuildScanJob(spec)
	if err != nil {
		return nil, err
	}
	created, err := a.d.Runner.CreateSuspended(ctx, job)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := a.d.Runner.Delete(context.WithoutCancel(ctx), created.Name); err != nil {
			a.d.Logger.WarnContext(ctx, "delete the scan job", "job", created.Name, "error", err)
		}
	}()
	secret, err := jobspec.BuildTokenSecret(created, token)
	if err != nil {
		return nil, err
	}
	if _, err := a.d.Runner.CreateSecret(ctx, secret); err != nil {
		return nil, err
	}
	if err := a.d.Runner.Unsuspend(ctx, created.Name); err != nil {
		return nil, err
	}
	stop := a.heartbeat(ctx)
	defer stop()
	if _, err := a.d.Runner.WaitRunning(ctx, created.Name, a.d.Config.Scans.PendingTimeout); err != nil {
		return nil, err
	}
	return a.d.Runner.Exits(ctx, created.Name)
}

// heartbeat records a heartbeat until stopped, when ctx is an
// activity's.
func (*Activities) heartbeat(ctx context.Context) func() {
	if !activity.IsActivity(ctx) {
		return func() {}
	}
	done := make(chan struct{})
	go func() {
		t := time.NewTicker(heartbeatEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				activity.RecordHeartbeat(ctx)
			}
		}
	}()
	return func() { close(done) }
}

// classify reads the Job's exits into the outcome (DESIGN-0007 §
// Failure handling).
func classify(res *workflows.ScanRunResult, exits *kube.JobExits) {
	for _, r := range res.Runners {
		res.Exits[r] = scan.ExitMissing
	}
	fetch, _ := exits.Container(jobspec.ScanFetchContainer)
	upload, _ := exits.Container(jobspec.ScanUploadContainer)
	if n, err := strconv.ParseInt(strings.TrimSpace(fetch.Message), 10, 64); err == nil {
		res.TarballBytes = n
	}
	switch {
	case fetch.Terminated && fetch.Code == jobspec.ExitTooLarge:
		res.Outcome, res.Reason = workflows.ScanSkipped, workflows.ScanReasonTooLarge
		return
	case exits.Deadline:
		res.Outcome, res.Reason = workflows.ScanFailed, workflows.ScanReasonDeadline
	case !fetch.Terminated || fetch.Code != 0:
		res.Outcome, res.Reason = workflows.ScanFailed, workflows.ScanReasonFetch
		return
	}
	readReport(res, upload.Message)
	if res.Outcome != "" {
		return // the deadline: whatever was stored is kept
	}
	if !upload.Terminated || upload.Code != 0 {
		res.Outcome, res.Reason = workflows.ScanFailed, workflows.ScanReasonUpload
		return
	}
	res.Outcome = workflows.ScanSucceeded
	for _, r := range res.Runners {
		if res.Exits[r] != 0 {
			res.Outcome, res.Reason = workflows.ScanPartial, workflows.ScanReasonRunner
		}
	}
}

// readReport takes the runners' exits and the stored objects from the
// upload container's termination message; an empty or unreadable one
// leaves them missing.
func readReport(res *workflows.ScanRunResult, msg string) {
	var rep scan.Report
	if msg == "" || json.Unmarshal([]byte(msg), &rep) != nil {
		return
	}
	for r, code := range rep.Exits {
		res.Exits[r] = code
	}
	for _, o := range rep.Objects {
		res.Objects = append(res.Objects, workflows.ScanObject{Runner: o.Runner, Key: o.Key, SHA256: o.SHA256, Size: o.Size})
	}
}

// jobTracing is a scan, match or image Job's OTLP settings: its steps
// start their spans under the activity's, given by TRACEPARENT, and
// carry its workflow ID. nil unless Job tracing is on and the activity
// sampled (IMPL-0009 4.4).
func (a *Activities) jobTracing(ctx context.Context) *jobspec.Tracing {
	var attrs map[string]string
	if activity.IsActivity(ctx) {
		attrs = map[string]string{"boop.workflow_id": activity.GetInfo(ctx).WorkflowExecution.ID}
	}
	sampled := trace.SpanContextFromContext(ctx).IsSampled()
	return a.d.Config.JobTracing(sampled, attrs, observability.TraceParent(ctx))
}

// scanArtifacts is the upload container's object store, from
// store.artifacts. The credential's Secret must exist in scans.namespace
// under the same name: the chart creates it there with
// security.artifactsSecret.create, else the operator does.
func scanArtifacts(cfg *config.Config) jobspec.ScanArtifacts {
	a := cfg.Store.Artifacts
	if a == nil {
		return jobspec.ScanArtifacts{}
	}
	out := jobspec.ScanArtifacts{
		Endpoint: a.Endpoint, Bucket: a.Bucket, Region: a.Region, PathStyle: a.PathStyle,
		RequestChecksum: a.RequestChecksum, ResponseChecksum: a.ResponseChecksum,
	}
	if ref := a.CredentialsSecretRef; ref != nil {
		out.CredentialsSecret = ref.Name
		out.AccessKeyIDKey, out.SecretAccessKeyKey = config.ArtifactsAccessKeyIDKey, config.ArtifactsSecretAccessKeyKey
	}
	return out
}

// errUnparseable is a runner output its parser refused.
var errUnparseable = errors.New("unparseable runner output")

// RecordScan parses each stored output with its runner and appends the
// scan's events: per runner a scan.finished, and sbom.stored,
// findings.synced and advisory.updated as its result has them. A runner
// that failed has no object and records only its scan row, so nothing is
// resolved by its absence.
func (a *Activities) RecordScan(ctx context.Context, in *workflows.RecordScanInput) (*workflows.RecordScanResult, error) {
	res := &in.Result
	out := &workflows.RecordScanResult{}
	var events []store.Event
	base := store.Event{
		OccurredAt: res.FinishedAt, Source: store.SourceWorker, InstallationID: in.InstallationID,
		RepoID: in.RepoID, CauseKey: in.CauseKey,
	}
	objects := map[string]workflows.ScanObject{}
	for _, o := range res.Objects {
		objects[o.Runner] = o
	}
	for _, name := range res.Runners {
		scanID := res.ScanID + "-" + name
		outcome := runnerOutcome(res, name)
		if obj, ok := objects[name]; ok {
			evs, n, err := a.parsed(ctx, &base, in, obj, scanID)
			if errors.Is(err, errUnparseable) {
				outcome = workflows.ScanFailed
			} else if err != nil {
				return nil, err
			}
			events = append(events, evs...)
			out.Components += n.Components
			out.Findings += n.Findings
		}
		finished := res.FinishedAt
		e := base
		e.Key, e.Kind = store.ScanFinishedKey(scanID), store.KindScanFinished
		e.Summary = fmt.Sprintf("%s %s", name, strings.ToLower(outcome))
		e.Data = &store.Scan{V: 1, Scan: findings.Scan{
			ID: scanID, RepoID: in.RepoID, Source: name, CommitSHA: res.CommitSHA, Outcome: outcome,
			StartedAt: res.StartedAt, FinishedAt: &finished, CauseKey: in.CauseKey,
		}}
		events = append(events, e)
	}
	if err := a.d.Store.Append(ctx, events...); err != nil {
		return nil, fmt.Errorf("record scan %s: %w", res.ScanID, err)
	}
	a.notifyEffects(ctx, &workflows.EffectRequest{RepoIDs: syncedRepos(events)})
	return out, nil
}

// runnerOutcome is one runner's scan row outcome: the whole scan's when
// it did not get to the runners, else the runner's own.
func runnerOutcome(res *workflows.ScanRunResult, name string) string {
	switch res.Outcome {
	case workflows.ScanSkipped, workflows.ScanFailed:
		if code, ok := res.Exits[name]; ok && code == 0 && res.Reason == workflows.ScanReasonDeadline {
			return workflows.ScanSucceeded
		}
		return res.Outcome
	}
	if res.Exits[name] == 0 {
		return workflows.ScanSucceeded
	}
	return workflows.ScanFailed
}

// parsed reads one runner's object and turns its result into events.
func (a *Activities) parsed(ctx context.Context, base *store.Event, in *workflows.RecordScanInput, obj workflows.ScanObject,
	scanID string,
) ([]store.Event, workflows.RecordScanResult, error) {
	var n workflows.RecordScanResult
	runner, err := scan.Lookup(obj.Runner)
	if err != nil {
		return nil, n, err
	}
	data, err := a.d.Objects.Get(ctx, obj.Key, obj.SHA256)
	if err != nil {
		return nil, n, fmt.Errorf("read %s: %w", obj.Key, err)
	}
	t := &scan.Target{RepoID: in.RepoID, CommitSHA: in.Result.CommitSHA}
	r, err := runner.Parse(bytes.NewReader(data), t)
	if err != nil {
		// Unparseable output is a runner failure; the object is kept for
		// debugging (DESIGN-0007 § Failure handling).
		a.d.Logger.WarnContext(ctx, "unparseable runner output", "runner", obj.Runner, "key", obj.Key, "error", err)
		return nil, n, errUnparseable
	}
	// Only a successful scan's full set resolves what it omits; a
	// partial or failed scan's set is recorded as partial (DESIGN-0006 §
	// Lifecycle).
	full := r.Full && in.Result.Outcome == workflows.ScanSucceeded
	var events []store.Event
	if r.SBOM != nil {
		r.SBOM.ObjectKey, r.SBOM.SHA256 = obj.Key, obj.SHA256
		e := *base
		e.Key, e.Kind = store.SBOMStoredKey(in.RepoID, obj.Runner, obj.SHA256), store.KindSBOMStored
		e.Summary = fmt.Sprintf("%s SBOM, %d components", obj.Runner, len(r.Components))
		e.Data = &store.SBOMStored{V: 1, SBOM: *r.SBOM, Components: r.Components}
		events = append(events, e)
		n.Components = len(r.Components)
		a.d.Metrics.SBOMStored(obj.Runner, n.Components)
	}
	if len(r.Findings) > 0 || full {
		e := *base
		e.Key, e.Kind = store.FindingsSyncedKey(in.RepoID, obj.Runner, scanID), store.KindFindingsSynced
		e.Summary = fmt.Sprintf("%s: %d findings", obj.Runner, len(r.Findings))
		e.Data = &store.FindingsSynced{
			V: 1, ScanID: scanID, Source: obj.Runner, ObservedAt: in.Result.FinishedAt, Full: full, Findings: r.Findings,
		}
		events = append(events, e)
		n.Findings = len(r.Findings)
	}
	if len(r.Advisories) > 0 {
		e := *base
		e.Key, e.Kind = store.AdvisoryUpdatedKey(obj.Runner, scanID), store.KindAdvisoryUpdated
		e.Summary = fmt.Sprintf("%s: %d advisories", obj.Runner, len(r.Advisories))
		e.Data = &store.AdvisoryUpdated{V: 1, Source: obj.Runner, ObservedAt: in.Result.FinishedAt, Advisories: r.Advisories}
		events = append(events, e)
	}
	return events, n, nil
}
