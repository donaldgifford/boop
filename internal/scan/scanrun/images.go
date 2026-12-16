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
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	"github.com/donaldgifford/boop/internal/artifacts"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/effects"
	"github.com/donaldgifford/boop/internal/findings"
	"github.com/donaldgifford/boop/internal/images"
	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/scan"
	"github.com/donaldgifford/boop/internal/scan/registry"
	"github.com/donaldgifford/boop/internal/store"
	"github.com/donaldgifford/boop/internal/store/db"
	"github.com/donaldgifford/boop/internal/workflows"
)

// The image activities (DESIGN-0012, IMPL-0007 14.4 to 14.7):
// ResolveImages, RunImageScan, RecordImage and MatchImages, which the
// effect pass's image branch runs in that order.

// ImageStore is what the image activities read; *store.Store is one.
type ImageStore interface {
	ImageUpdates(ctx context.Context, repoIDs []int64) ([]store.ImageUpdate, error)
	ImageRefs(ctx context.Context, platform string, keys []store.RefKey) (map[store.RefKey]db.ImageRef, error)
	Images(ctx context.Context, digests []string) (map[string]db.Image, error)
	ImageMatchesAt(ctx context.Context, dbVersion string, digests []string) (map[string][]effects.ImageMatch, error)
	TouchImages(ctx context.Context, digests []string, at time.Time) error
	ImageInputs(ctx context.Context, repoID int64, dbVersion, platform string) (map[effects.UpdateKey]*effects.ImageUpdate, error)
	DeleteUnreferredImages(ctx context.Context, before time.Time) (int64, error)
}

// ImageResolver resolves a reference at a registry; *registry.Client is
// one.
type ImageResolver interface {
	Resolve(ctx context.Context, repository, reference, platform string) (*registry.Result, error)
}

// NewImageResolver is the registry client for security.images: its
// allowlist, each registry block's mirror and credential, read by
// config.ReadImageSecrets, and the hosts declared private.
func NewImageResolver(im *config.Images) *registry.Client {
	eps := make(map[string]registry.Endpoint, len(im.Registries))
	for _, r := range im.Registries {
		eps[r.Host] = registry.Endpoint{Mirror: r.Mirror, Credential: r.Credential.Bytes()}
	}
	return registry.New(&registry.Options{Allow: im.Allow, Endpoints: eps, Private: im.PrivateHosts()})
}

// refsPerEvent caps the references one image.resolved carries.
const refsPerEvent = 200

// ErrTypeNoSyft is RunImageScan's non-retryable error for a config with
// no syft runner.
const ErrTypeNoSyft = "NoSyftRunner"

// imagesOn reports whether the image branch runs.
func (a *Activities) imagesOn() bool {
	return a.d.Images != nil && a.d.ImageStore != nil && a.d.Config.Security.Images.Enabled
}

// ResolveImages resolves the requested repositories' image updates, every
// one's for a request for all, with or without a pull request
// (DESIGN-0012 § From an update to two digests). A reference is asked
// of its registry when it has no answer yet, a tag's answer is older
// than tag_ttl, or a rate-limited answer's retry time has passed; a
// digest's answer is kept. A registry that answers 429 is not asked
// again in the pass: its other references are rate-limited until the
// time it stated. New answers are appended as image.resolved. Of the
// platform digests updates now refer to, those with no image row, or
// whose failed or rate-limited scan is due again, are returned to scan;
// one over max_image_size is recorded too-large with no Job. The
// referred digests with an SBOM and no match at the database are
// returned to match. Images no update has referred to for retention go.
func (a *Activities) ResolveImages(ctx context.Context, in *workflows.ResolveImagesInput) (*workflows.ResolveImagesResult, error) {
	im := &a.d.Config.Security.Images
	res := &workflows.ResolveImagesResult{MaxConcurrent: im.MaxConcurrent}
	if !a.imagesOn() {
		return res, nil
	}
	var ids []int64
	if !in.All {
		ids = in.RepoIDs
	}
	ups, err := a.d.ImageStore.ImageUpdates(ctx, ids)
	if err != nil {
		return nil, err
	}
	platform, now := im.Platform(), a.d.Now().UTC()
	keys := sideKeys(ups)
	refs, err := a.d.ImageStore.ImageRefs(ctx, platform, keys)
	if err != nil {
		return nil, err
	}
	if res.Resolved, err = a.resolveRefs(ctx, keys, refs, platform, now); err != nil {
		return res, err
	}
	referred := referredDigests(ups, refs)
	digests := make([]string, 0, len(referred))
	for d := range referred {
		digests = append(digests, d)
	}
	slices.Sort(digests)
	if err := a.d.ImageStore.TouchImages(ctx, digests, now); err != nil {
		return res, err
	}
	if err := a.plan(ctx, res, referred, digests, in.DBVersion, now); err != nil {
		return res, err
	}
	if n, err := a.d.ImageStore.DeleteUnreferredImages(ctx, now.Add(-im.Retention)); err != nil {
		a.d.Logger.WarnContext(ctx, "image retention", "error", err)
	} else if n > 0 {
		a.d.Logger.InfoContext(ctx, "images no update refers to deleted", "images", n)
	}
	return res, nil
}

// sideKeys are the references the updates' sides name, once each, in
// order.
func sideKeys(ups []store.ImageUpdate) []store.RefKey {
	var keys []store.RefKey
	for i := range ups {
		from, to := ups[i].Sides()
		for _, sd := range []images.Side{from, to} {
			if sd.Reason == "" {
				keys = append(keys, store.RefKey{Repository: sd.Repository, Reference: sd.Reference})
			}
		}
	}
	slices.SortFunc(keys, func(x, y store.RefKey) int {
		if c := strings.Compare(x.Repository, y.Repository); c != 0 {
			return c
		}
		return strings.Compare(x.Reference, y.Reference)
	})
	return slices.Compact(keys)
}

// due reports whether a recorded answer is to be asked again.
func due(r *db.ImageRef, ttl time.Duration, now time.Time) bool {
	switch {
	case r.UnknownReason == string(effects.ReasonRateLimited):
		return r.RetryAt == nil || !now.Before(*r.RetryAt)
	case strings.HasPrefix(r.Reference, "sha256:") && r.Digest != "":
		return false
	default:
		return now.Sub(r.ResolvedAt) >= ttl
	}
}

// resolveRefs asks the registries for the references with no answer or
// a due one, appends the answers, and adds them to refs. It returns how
// many were asked.
func (a *Activities) resolveRefs(ctx context.Context, keys []store.RefKey, refs map[store.RefKey]db.ImageRef, platform string,
	now time.Time,
) (int, error) {
	ttl := a.d.Config.Security.Images.TagTTL
	backoff := map[string]time.Time{}
	var fresh []store.ImageRef
	asked := 0
	for _, k := range keys {
		if r, ok := refs[k]; ok && !due(&r, ttl, now) {
			continue
		}
		ref := store.ImageRef{Repository: k.Repository, Reference: k.Reference, Platform: platform}
		if at, ok := backoff[images.Host(k.Repository)]; ok {
			ref.UnknownReason, ref.RetryAt = string(effects.ReasonRateLimited), &at
		} else {
			got, err := a.d.Images.Resolve(ctx, k.Repository, k.Reference, platform)
			asked++
			if err != nil {
				// Not an answer: the reference keeps what it had, and the
				// next pass asks again.
				a.d.Logger.WarnContext(ctx, "resolve image", "repository", k.Repository, "reference", k.Reference, "error", err)
				continue
			}
			ref.IndexDigest, ref.Digest, ref.SizeBytes = got.IndexDigest, got.Digest, got.SizeBytes
			ref.UnknownReason, ref.RetryAt = string(got.Reason), got.RetryAt
			if got.Reason == effects.ReasonRateLimited && got.RetryAt != nil {
				backoff[images.Host(k.Repository)] = *got.RetryAt
			}
		}
		fresh = append(fresh, ref)
		refs[k] = db.ImageRef{
			Repository: ref.Repository, Reference: ref.Reference, Platform: ref.Platform, IndexDigest: ref.IndexDigest,
			Digest: ref.Digest, SizeBytes: ref.SizeBytes, UnknownReason: ref.UnknownReason, RetryAt: ref.RetryAt, ResolvedAt: now,
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, asked)
		}
	}
	for start := 0; start < len(fresh); start += refsPerEvent {
		chunk := fresh[start:min(start+refsPerEvent, len(fresh))]
		e := store.Event{
			Key: store.ImageResolvedKey(chunk, now), OccurredAt: now, Kind: store.KindImageResolved, Source: store.SourceWorker,
			Summary: fmt.Sprintf("images: %d references resolved", len(chunk)),
			Data:    &store.ImageResolved{V: 1, ResolvedAt: now, Refs: chunk},
		}
		if err := a.d.Store.Append(ctx, e); err != nil {
			return asked, fmt.Errorf("record resolved images: %w", err)
		}
	}
	return asked, nil
}

// referred is a digest an update refers to: its repository and size.
type referred struct {
	repository string
	size       int64
}

// referredDigests are the platform digests of updates whose two sides
// resolved to different images.
func referredDigests(ups []store.ImageUpdate, refs map[store.RefKey]db.ImageRef) map[string]referred {
	out := map[string]referred{}
	for i := range ups {
		from, to := ups[i].Sides()
		rf, okf := resolvedRef(from, refs)
		rt, okt := resolvedRef(to, refs)
		if !okf || !okt || rf.Digest == rt.Digest {
			continue
		}
		for _, r := range []*db.ImageRef{&rf, &rt} {
			if _, seen := out[r.Digest]; !seen {
				out[r.Digest] = referred{repository: r.Repository, size: r.SizeBytes}
			}
		}
	}
	return out
}

func resolvedRef(sd images.Side, refs map[store.RefKey]db.ImageRef) (db.ImageRef, bool) {
	if sd.Reason != "" {
		return db.ImageRef{}, false
	}
	r, ok := refs[store.RefKey{Repository: sd.Repository, Reference: sd.Reference}]
	return r, ok && r.Digest != "" && r.UnknownReason == ""
}

// plan fills the images to scan and the digests to match, and records
// a new image over the size limit as too-large.
func (a *Activities) plan(ctx context.Context, res *workflows.ResolveImagesResult, refd map[string]referred, digests []string,
	dbVersion string, now time.Time,
) error {
	im := &a.d.Config.Security.Images
	imgs, err := a.d.ImageStore.Images(ctx, digests)
	if err != nil {
		return err
	}
	var scanned []string
	var tooLarge []store.Event
	for _, d := range digests {
		img, ok := imgs[d]
		r := refd[d]
		switch {
		case !ok && im.MaxImageSize > 0 && r.size > im.MaxImageSize:
			tooLarge = append(tooLarge, imageScannedEvent(&store.ImageScanned{
				V: 1, Digest: d, Repository: r.repository, Platform: im.Platform(), SizeBytes: r.size,
				State: store.ImageStateTooLarge, Attempts: 1, ScannedAt: now,
			}))
		case !ok:
			res.Scan = append(res.Scan, workflows.ImageScan{
				Digest: d, Repository: r.repository, Platform: im.Platform(), SizeBytes: r.size, Attempt: 1,
			})
		case img.State == store.ImageStateScanned:
			scanned = append(scanned, d)
		case rescanDue(&img, now):
			res.Scan = append(res.Scan, workflows.ImageScan{
				Digest: d, Repository: img.Repository, Platform: img.Platform, SizeBytes: img.SizeBytes, Attempt: int(img.Attempts) + 1,
			})
		default:
		}
	}
	if err := a.appendAll(ctx, tooLarge); err != nil {
		return err
	}
	if len(scanned) == 0 || dbVersion == "" {
		return nil
	}
	matched, err := a.d.ImageStore.ImageMatchesAt(ctx, dbVersion, scanned)
	if err != nil {
		return err
	}
	for _, d := range scanned {
		if _, ok := matched[d]; !ok {
			res.Match = append(res.Match, d)
		}
	}
	return nil
}

// rescanDue reports whether a failed or rate-limited image is due a
// scan again.
func rescanDue(img *db.Image, now time.Time) bool {
	return (img.State == store.ImageStateFailed || img.State == store.ImageStateRateLimited) &&
		img.RetryAt != nil && !now.Before(*img.RetryAt)
}

// appendAll appends events, none for none.
func (a *Activities) appendAll(ctx context.Context, events []store.Event) error {
	if len(events) == 0 {
		return nil
	}
	return a.d.Store.Append(ctx, events...)
}

func imageScannedEvent(d *store.ImageScanned) store.Event {
	summary := fmt.Sprintf("image %s: %s", d.Digest, d.State)
	if d.State == store.ImageStateScanned {
		summary += fmt.Sprintf(", %d components", d.ComponentCount)
	}
	return store.Event{
		Key: store.ImageScannedKey(d.Digest, d.Attempts), OccurredAt: d.ScannedAt, Kind: store.KindImageScanned,
		Source: store.SourceWorker, Summary: summary, Data: d,
	}
}

// syftRunner is the configured syft runner, which the image Job runs.
func (a *Activities) syftRunner() (*config.Runner, scan.Runner, error) {
	rc := a.runnerConfig("syft")
	if rc == nil {
		return nil, nil, temporal.NewNonRetryableApplicationError("image scans need a syft runner block", ErrTypeNoSyft, nil)
	}
	r, err := scan.Lookup(rc.Name)
	if err != nil {
		return nil, nil, err
	}
	return rc, r, nil
}

// imageSource sets where the image Job fetches from: the repository's
// registry block's mirror and credential Secret, and the private hosts
// when the target, the mirror or the host, is declared private; a fetch
// from any other registry dials public addresses alone. It returns the
// credential, nil for an anonymous pull.
func imageSource(im *config.Images, spec *jobspec.ImageInput) []byte {
	var credential []byte
	target := images.Host(spec.Repository)
	if reg := im.Registry(target); reg != nil {
		spec.Mirror = reg.Mirror
		if reg.Mirror != "" {
			target = images.Host(reg.Mirror)
		}
		if !reg.Credential.IsZero() {
			credential = reg.Credential.Bytes()
			spec.CredentialSecret = jobspec.ImageJobName(spec.Digest, spec.Attempt)
		}
	}
	if im.IsPrivate(target) {
		spec.Private = im.PrivateHosts()
	}
	return credential
}

// RunImageScan runs one image Job (DESIGN-0012 § The image Job) and
// says how it ended: succeeded with its SBOM, too-large, rate-limited
// with the registry's wait, or failed for a manifest that is not an
// image. Any other failure is an error, which the workflow retries.
func (a *Activities) RunImageScan(ctx context.Context, in *workflows.ImageScan) (*workflows.ImageScanResult, error) {
	rc, syft, err := a.syftRunner()
	if err != nil {
		return nil, err
	}
	im := &a.d.Config.Security.Images
	attempt := 1
	spec := &jobspec.ImageInput{
		Namespace: a.d.Runner.Namespace(), Image: a.d.Image, Digest: in.Digest, Repository: in.Repository,
		MaxImageSize: im.MaxImageSize, Artifacts: scanArtifacts(a.d.Config), Tracing: a.jobTracing(ctx),
		Syft: jobspec.ScanRunner{Name: rc.Name, Image: rc.Image, Command: syft.Command(), Args: jobspec.ImageSyftArgs()},
	}
	if activity.IsActivity(ctx) {
		info := activity.GetInfo(ctx)
		spec.WorkflowID, spec.RunID, attempt = info.WorkflowExecution.ID, info.WorkflowExecution.RunID, int(info.Attempt)
	}
	spec.Attempt = attempt
	credential := imageSource(im, spec)
	job, err := jobspec.BuildImageJob(spec)
	if err != nil {
		return nil, err
	}
	created, err := a.d.Runner.CreateSuspended(ctx, job)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := a.d.Runner.Delete(context.WithoutCancel(ctx), created.Name); err != nil {
			a.d.Logger.WarnContext(ctx, "delete the image job", "job", created.Name, "error", err)
		}
	}()
	if credential != nil {
		secret, err := jobspec.BuildImageCredentialSecret(created, credential)
		if err != nil {
			return nil, err
		}
		if _, err := a.d.Runner.CreateSecret(ctx, secret); err != nil {
			return nil, err
		}
	}
	if err := a.d.Runner.Unsuspend(ctx, created.Name); err != nil {
		return nil, err
	}
	stop := a.heartbeat(ctx)
	defer stop()
	if _, err := a.d.Runner.WaitRunning(ctx, created.Name, a.pendingTimeout()); err != nil {
		return nil, err
	}
	exits, err := a.d.Runner.Exits(ctx, created.Name)
	if err != nil {
		return nil, err
	}
	return classifyImage(exits, rc.Name)
}

// errImageJob is an image Job that failed; the workflow retries it.
var errImageJob = errors.New("image job failed")

// classifyImage reads the image Job's exits: fetch's own exit codes
// first, then the runner's, then the upload's report.
func classifyImage(exits *kube.JobExits, runner string) (*workflows.ImageScanResult, error) {
	fetch, _ := exits.Container(jobspec.ScanFetchContainer)
	upload, _ := exits.Container(jobspec.ScanUploadContainer)
	if res := fetchAnswer(&fetch); res != nil {
		return res, nil
	}
	switch {
	case exits.Deadline:
		return nil, fmt.Errorf("%w: deadline", errImageJob)
	case !fetch.Terminated || fetch.Code != 0:
		return nil, fmt.Errorf("%w: fetch exited %d", errImageJob, fetch.Code)
	case !upload.Terminated || upload.Code != 0:
		return nil, fmt.Errorf("%w: upload exited %d", errImageJob, upload.Code)
	}
	var rep scan.Report
	if json.Unmarshal([]byte(upload.Message), &rep) != nil {
		return nil, fmt.Errorf("%w: no upload report", errImageJob)
	}
	if code := rep.Exits[runner]; code != 0 {
		return nil, fmt.Errorf("%w: %s exited %d", errImageJob, runner, code)
	}
	for _, o := range rep.Objects {
		if o.Runner == runner {
			return &workflows.ImageScanResult{Outcome: workflows.ImageScanSucceeded, SBOMKey: o.Key, SHA256: o.SHA256}, nil
		}
	}
	return nil, fmt.Errorf("%w: %s stored no SBOM", errImageJob, runner)
}

// fetchAnswer is the outcome fetch's own exit codes name: answers, not
// failures; nil for any other exit.
func fetchAnswer(fetch *kube.ContainerExit) *workflows.ImageScanResult {
	if !fetch.Terminated {
		return nil
	}
	switch fetch.Code {
	case jobspec.ExitTooLarge:
		return &workflows.ImageScanResult{Outcome: workflows.ImageScanTooLarge}
	case jobspec.ExitRateLimited:
		wait := registry.DefaultRetryAfter
		if n, err := strconv.ParseInt(strings.TrimSpace(fetch.Message), 10, 64); err == nil && n > 0 {
			wait = time.Duration(n) * time.Second
		}
		return &workflows.ImageScanResult{Outcome: workflows.ImageScanRateLimited, RetryAfter: wait}
	case jobspec.ExitNotAnImage:
		return &workflows.ImageScanResult{Outcome: workflows.ImageScanFailed, Reason: string(effects.ReasonNotAnImage)}
	default:
		return nil
	}
}

// RecordImage appends image.scanned for an image Job: scanned with the
// SBOM's component count and distribution, empty for an SBOM with no
// component, too-large, rate-limited until the registry's wait, or
// failed, tried again after tag_ttl.
func (a *Activities) RecordImage(ctx context.Context, in *workflows.RecordImageInput) (*workflows.RecordImageResult, error) {
	now := a.d.Now().UTC()
	im := &a.d.Config.Security.Images
	d := &store.ImageScanned{
		V: 1, Digest: in.Image.Digest, Repository: in.Image.Repository, Platform: in.Image.Platform,
		SizeBytes: in.Image.SizeBytes, Attempts: max(in.Image.Attempt, 1), ScannedAt: now,
	}
	retry := func(after time.Duration) {
		at := now.Add(after)
		d.RetryAt = &at
	}
	switch in.Result.Outcome {
	case workflows.ImageScanSucceeded:
		if err := a.readImageSBOM(ctx, d, in.Result.SBOMKey, in.Result.SHA256); err != nil {
			if !errors.Is(err, errUnparseable) {
				return nil, err
			}
			d.State = store.ImageStateFailed
			retry(im.TagTTL)
		}
	case workflows.ImageScanTooLarge:
		d.State = store.ImageStateTooLarge
	case workflows.ImageScanRateLimited:
		d.State = store.ImageStateRateLimited
		retry(in.Result.RetryAfter)
	default:
		d.State = store.ImageStateFailed
		retry(im.TagTTL)
	}
	if err := a.d.Store.Append(ctx, imageScannedEvent(d)); err != nil {
		return nil, fmt.Errorf("record image %s: %w", d.Digest, err)
	}
	return &workflows.RecordImageResult{State: d.State, Components: d.ComponentCount}, nil
}

// readImageSBOM reads and parses a stored image SBOM into d: scanned
// with its components, or empty with none.
func (a *Activities) readImageSBOM(ctx context.Context, d *store.ImageScanned, key, sum string) error {
	_, syft, err := a.syftRunner()
	if err != nil {
		return err
	}
	data, err := a.d.Objects.Get(ctx, key, sum)
	if err != nil {
		return fmt.Errorf("read %s: %w", key, err)
	}
	r, err := syft.Parse(bytes.NewReader(data), &scan.Target{CommitSHA: d.Digest})
	if err != nil {
		a.d.Logger.WarnContext(ctx, "unparseable image SBOM", "key", key, "error", err)
		return fmt.Errorf("%w: %s: %w", errUnparseable, key, err)
	}
	d.SBOMKey, d.SHA256, d.ComponentCount = key, sum, len(r.Components)
	d.Distro = distro(r.Components)
	d.State = store.ImageStateScanned
	if d.ComponentCount == 0 {
		d.State = store.ImageStateEmpty
	}
	return nil
}

// distro is the distribution an image's OS packages name in their purls'
// distro qualifier, such as debian-12; empty for none.
func distro(cs []findings.Component) string {
	for i := range cs {
		_, q, ok := strings.Cut(cs[i].PURL, "?")
		if !ok || !effects.BasePurl(cs[i].PURL) {
			continue
		}
		v, err := url.ParseQuery(q)
		if err == nil && v.Get("distro") != "" {
			return v.Get("distro")
		}
	}
	return ""
}

// imageCommit is a digest as a match item's commit: its output lands at
// scan/0/image-<hex>/<runner>.json.
func imageCommit(digest string) string { return "image-" + strings.TrimPrefix(digest, "sha256:") }

// MatchImages matches the scanned images' SBOMs at the runner's
// database in match Jobs, up to scan.MaxMatchBatch a Job, and appends
// image.matched per image, the matches keyed by advisory and component,
// and advisory.updated for the advisories they name. An image the
// runner failed on stays unmatched: its effects are pending until the
// next pass.
func (a *Activities) MatchImages(ctx context.Context, in *workflows.MatchImagesInput) (*workflows.MatchImagesResult, error) {
	res := &workflows.MatchImagesResult{}
	if a.d.ImageStore == nil || len(in.Digests) == 0 {
		return res, nil
	}
	rc, dbr, err := a.dbRunner(in.Runner)
	if err != nil {
		return nil, err
	}
	imgs, err := a.d.ImageStore.Images(ctx, in.Digests)
	if err != nil {
		return nil, err
	}
	var items []jobspec.MatchItem
	var digests []string
	for _, d := range in.Digests {
		img, ok := imgs[d]
		if !ok || img.State != store.ImageStateScanned || img.SbomKey == nil {
			continue
		}
		items = append(items, jobspec.MatchItem{CommitSHA: imageCommit(d), Key: *img.SbomKey, SHA256: deref(img.Sha256)})
		digests = append(digests, d)
	}
	for start := 0; start < len(items); start += scan.MaxMatchBatch {
		end := min(start+scan.MaxMatchBatch, len(items))
		if err := a.matchImageBatch(ctx, rc, dbr, in, items[start:end], digests[start:end], start/scan.MaxMatchBatch, res); err != nil {
			return res, err
		}
		if activity.IsActivity(ctx) {
			activity.RecordHeartbeat(ctx, end)
		}
	}
	return res, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// matchImageBatch runs one match Job over items and records each image
// it matched.
func (a *Activities) matchImageBatch(ctx context.Context, rc *config.Runner, dbr scan.DBRunner, in *workflows.MatchImagesInput,
	items []jobspec.MatchItem, digests []string, n int, res *workflows.MatchImagesResult,
) error {
	started := a.d.Now().UTC()
	t := &scan.Target{SBOMPath: scan.InPlaceholder, OutputPath: scan.OutPlaceholder}
	spec := &jobspec.MatchInput{
		Namespace: a.d.Config.Scans.Namespace, Image: a.d.Image,
		Runner: jobspec.ScanRunner{Name: rc.Name, Image: rc.Image, Command: dbr.Command(), Args: dbr.Args(t)},
		Items:  items, DBClaim: jobspec.VulnDBClaim(rc.Name),
		DBEnv:     jobspec.EnvList(dbr.DBEnv(jobspec.MatchDBDir, false)),
		Artifacts: scanArtifacts(a.d.Config), Tracing: a.jobTracing(ctx), Batch: in.Pass + "-img-" + strconv.Itoa(n),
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
	if json.Unmarshal([]byte(upload.Message), &rep) != nil || len(rep.Exits) != len(items) {
		rep.Exits = slices.Repeat([]int{scan.ExitMissing}, len(items))
	}
	finished := a.d.Now().UTC()
	a.d.Metrics.MatchFinished(rc.Name, finished.Sub(started), len(items))
	var events []store.Event
	for i := range items {
		if rep.Exits[i] != 0 {
			res.Failed++
			continue
		}
		evs, err := a.imageMatched(ctx, dbr, &items[i], digests[i], in.DBVersion, finished)
		if errors.Is(err, errUnparseable) {
			res.Failed++
			continue
		}
		if err != nil {
			return err
		}
		res.Matched++
		events = append(events, evs...)
	}
	if len(events) == 0 {
		return nil
	}
	return a.d.Store.Append(ctx, events...)
}

// imageMatched reads one image's match output into image.matched and,
// for the advisories it names, advisory.updated.
func (a *Activities) imageMatched(ctx context.Context, dbr scan.DBRunner, it *jobspec.MatchItem, digest, dbVersion string,
	at time.Time,
) ([]store.Event, error) {
	key := artifacts.ScanKey(0, it.CommitSHA, dbr.Name())
	data, err := a.d.Objects.Get(ctx, key, "")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", key, err)
	}
	r, err := dbr.Parse(bytes.NewReader(data), &scan.Target{CommitSHA: it.CommitSHA})
	if err != nil {
		a.d.Logger.WarnContext(ctx, "unparseable image match output", "runner", dbr.Name(), "key", key, "error", err)
		return nil, fmt.Errorf("%w: %s: %w", errUnparseable, key, err)
	}
	ms := ImageMatches(r.Findings)
	events := []store.Event{{
		Key: store.ImageMatchedKey(digest, dbVersion), OccurredAt: at, Kind: store.KindImageMatched, Source: store.SourceWorker,
		Summary: fmt.Sprintf("image %s: %d matches", digest, len(ms)),
		Data: &store.ImageMatched{
			V: 1, Digest: digest, DBVersion: dbVersion, MatchedAt: at, Matches: ms, Counts: store.CountMatches(ms),
		},
	}}
	if len(r.Advisories) > 0 {
		events = append(events, store.Event{
			Key: store.AdvisoryUpdatedKey(dbr.Name(), it.CommitSHA+"-"+dbVersion), OccurredAt: at, Kind: store.KindAdvisoryUpdated,
			Source: store.SourceWorker, Summary: fmt.Sprintf("%s: %d advisories", dbr.Name(), len(r.Advisories)),
			Data: &store.AdvisoryUpdated{V: 1, Source: dbr.Name(), ObservedAt: at, Advisories: r.Advisories},
		})
	}
	return events, nil
}

// ImageMatches are a match runner's findings as an image's match rows,
// one per advisory and component, in order.
func ImageMatches(fs []findings.Finding) []effects.ImageMatch {
	seen := map[[2]string]bool{}
	out := make([]effects.ImageMatch, 0, len(fs))
	for i := range fs {
		f := &fs[i]
		if f.AdvisoryID == "" || f.PURLBase == "" {
			continue
		}
		k := [2]string{f.AdvisoryID, f.PURLBase}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, effects.ImageMatch{
			AdvisoryID: f.AdvisoryID, PurlBase: f.PURLBase, Version: f.Version, Severity: f.Severity,
			FixState: string(f.FixState), FixedVersions: f.FixedVersions,
		})
	}
	slices.SortFunc(out, func(x, y effects.ImageMatch) int {
		if c := strings.Compare(x.PurlBase, y.PurlBase); c != 0 {
			return c
		}
		return strings.Compare(x.AdvisoryID, y.AdvisoryID)
	})
	return out
}
