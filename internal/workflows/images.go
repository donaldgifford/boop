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

package workflows

import (
	"fmt"
	"slices"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// Image update effects (DESIGN-0012, IMPL-0007 Phase 14). EffectWorkflow
// gains an image branch behind the imageEffectsChange version: after the
// purls are matched it runs ResolveImages over the requested
// repositories' image updates, an ImageScanWorkflow per platform digest
// that has no SBOM yet, MatchImages over the referred digests with no
// match at the database, then RecordEffects as before. A new database
// asks EffectWorkflow for a pass over every repository, so the images
// still referred to are re-matched then and no others.

// imageEffectsChange is the GetVersion change ID of the image branch.
const imageEffectsChange = "image-effects"

// Image activity options.
const (
	ResolveImagesStartToClose = 30 * time.Minute
	ImageScanStartToClose     = 45 * time.Minute
	RecordImageStartToClose   = 5 * time.Minute
	// ImageScanAttempts is how many times an image Job runs before the
	// image is recorded failed (DESIGN-0012 § Budget and failure
	// handling: retried three times with backoff).
	ImageScanAttempts = 4
	// ImageScanRetryInterval is the first retry's wait; each doubles.
	ImageScanRetryInterval = time.Minute
)

// ImageScan is one platform image to scan.
type ImageScan struct {
	Digest     string
	Repository string
	Platform   string
	SizeBytes  int64 `json:",omitempty"`
	// Attempt is the image's scans so far plus this one.
	Attempt int
}

// ResolveImagesInput is ResolveImages' input: the pass's request and
// database.
type ResolveImagesInput struct {
	EffectRequest
	DBVersion string
}

// ResolveImagesResult is what an image pass does next: the images to
// scan, at most MaxConcurrent at a time, and the digests to match.
type ResolveImagesResult struct {
	// Resolved is how many references were asked of a registry.
	Resolved      int
	Scan          []ImageScan `json:",omitempty"`
	MaxConcurrent int
	// Match are the referred digests with an SBOM and no match at the
	// database.
	Match []string `json:",omitempty"`
}

// The outcomes of one image Job.
const (
	ImageScanSucceeded   = "succeeded"
	ImageScanFailed      = "failed"
	ImageScanTooLarge    = "too-large"
	ImageScanRateLimited = "rate-limited"
)

// ImageScanResult is how one image Job ended.
type ImageScanResult struct {
	Outcome string
	// SBOMKey and SHA256 name the stored SBOM of a succeeded Job.
	SBOMKey string `json:",omitempty"`
	SHA256  string `json:",omitempty"`
	// RetryAfter is a rate-limited registry's wait.
	RetryAfter time.Duration `json:",omitempty"`
	// Reason says why a Job failed.
	Reason string `json:",omitempty"`
}

// RecordImageInput is RecordImage's input.
type RecordImageInput struct {
	Image  ImageScan
	Result ImageScanResult
}

// RecordImageResult is what RecordImage recorded: the image's state and
// component count.
type RecordImageResult struct {
	State      string
	Components int `json:",omitempty"`
}

// MatchImagesInput is MatchImages' input.
type MatchImagesInput struct {
	Runner    string
	DBVersion string
	Pass      string
	Digests   []string
}

// MatchImagesResult is what MatchImages recorded.
type MatchImagesResult struct {
	Matched int
	Failed  int
}

func resolveImagesOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ResolveImagesStartToClose,
		HeartbeatTimeout:    EffectHeartbeat,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 3},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

func imageScanOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: ImageScanStartToClose,
		HeartbeatTimeout:    MatchHeartbeat,
		RetryPolicy: &temporal.RetryPolicy{
			InitialInterval: ImageScanRetryInterval, BackoffCoefficient: 2, MaximumAttempts: ImageScanAttempts,
		},
		Priority: TaskPriority(PriorityLow, 0),
	})
}

func recordImageOptions(ctx workflow.Context) workflow.Context {
	return workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: RecordImageStartToClose,
		RetryPolicy:         &temporal.RetryPolicy{MaximumAttempts: 5},
		Priority:            TaskPriority(PriorityLow, 0),
	})
}

// ImageScanWorkflow scans one platform image (DESIGN-0012 § The image
// Job), ID image/<digest>: it takes a capacity/scans lease, runs the
// image Job, retried with backoff, gives the lease back and records the
// outcome. A Job that failed every attempt is recorded failed, and is
// tried again after tag_ttl; a rate-limited registry's image is recorded
// rate-limited until the wait it stated.
func ImageScanWorkflow(ctx workflow.Context, in *ImageScan) (*RecordImageResult, error) {
	lease, err := acquireImageCapacity(ctx, in.Digest)
	if err != nil {
		return nil, err
	}
	var res ImageScanResult
	if err := workflow.ExecuteActivity(imageScanOptions(ctx), RunImageScanActivity, in).Get(ctx, &res); err != nil {
		workflow.GetLogger(ctx).Warn("image scan failed", "digest", in.Digest, "error", err)
		res = ImageScanResult{Outcome: ImageScanFailed, Reason: err.Error()}
	}
	err = workflow.SignalExternalWorkflow(ctx, ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: lease}).Get(ctx, nil)
	if err != nil {
		workflow.GetLogger(ctx).Warn("capacity report not delivered; the lease TTL will reclaim it", "lease", lease, "error", err)
	}
	var rec RecordImageResult
	err = workflow.ExecuteActivity(recordImageOptions(ctx), RecordImageActivity, &RecordImageInput{Image: *in, Result: res}).
		Get(ctx, &rec)
	return &rec, err
}

// acquireImageCapacity takes a capacity/scans lease for the image,
// backing off while denied.
func acquireImageCapacity(ctx workflow.Context, digest string) (string, error) {
	holder := ImageScanWorkflowID(digest)
	runID := workflow.GetInfo(ctx).WorkflowExecution.RunID
	for n := 0; ; n++ {
		var res AcquireResult
		err := workflow.ExecuteActivity(shortOptions(ctx, PriorityLow, 0), AcquireCapacityActivity, &AcquireInput{
			UpdateID: fmt.Sprintf("%s/%s/acquire-%d", holder, runID, n+1),
			Request:  AcquireRequest{Holder: holder, Priority: PriorityLow},
		}).Get(ctx, &res)
		if err == nil && res.Granted {
			return res.LeaseID, nil
		}
		if err != nil {
			workflow.GetLogger(ctx).Warn("acquire image capacity failed", "error", err)
		}
		if err := workflow.Sleep(ctx, capacityBackoff(n, 0)); err != nil {
			return "", err
		}
	}
}

// imagePass is an effect pass's image branch; its failures are logged,
// and the updates they leave are unknown, reason pending, until the
// next pass.
func imagePass(ctx workflow.Context, req *EffectRequest, col *CollectPurlsResult, pass string) {
	log := workflow.GetLogger(ctx)
	var res ResolveImagesResult
	if err := workflow.ExecuteActivity(resolveImagesOptions(ctx), ResolveImagesActivity,
		&ResolveImagesInput{EffectRequest: *req, DBVersion: col.DBVersion}).Get(ctx, &res); err != nil {
		log.Warn("resolve images failed", "error", err)
		return
	}
	match := append([]string(nil), res.Match...)
	match = append(match, scanImages(ctx, res.Scan, res.MaxConcurrent)...)
	slices.Sort(match)
	match = slices.Compact(match)
	if len(match) > 0 {
		var m MatchImagesResult
		if err := workflow.ExecuteActivity(matchOptions(ctx), MatchImagesActivity, &MatchImagesInput{
			Runner: col.Runner, DBVersion: col.DBVersion, Pass: pass, Digests: match,
		}).Get(ctx, &m); err != nil {
			log.Warn("match images failed; their effects stay unknown", "images", len(match), "error", err)
		}
	}
	log.Info("image-pass", "resolved", res.Resolved, "scanned", len(res.Scan), "matched", len(match))
}

// scanImages runs an ImageScanWorkflow per image, at most limit at a
// time, and returns the digests scanned.
func scanImages(ctx workflow.Context, scans []ImageScan, limit int) []string {
	limit = max(limit, 1)
	var scanned []string
	for start := 0; start < len(scans); start += limit {
		batch := scans[start:min(start+limit, len(scans))]
		futures := make([]workflow.ChildWorkflowFuture, len(batch))
		for i := range batch {
			cctx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
				WorkflowID:            ImageScanWorkflowID(batch[i].Digest),
				WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE,
				ParentClosePolicy:     enumspb.PARENT_CLOSE_POLICY_ABANDON,
			})
			futures[i] = workflow.ExecuteChildWorkflow(cctx, ImageScanWorkflowName, &batch[i])
		}
		for i, f := range futures {
			var rec RecordImageResult
			if err := f.Get(ctx, &rec); err != nil {
				workflow.GetLogger(ctx).Warn("image scan workflow failed", "digest", batch[i].Digest, "error", err)
				continue
			}
			if rec.State == ImageStateScanned {
				scanned = append(scanned, batch[i].Digest)
			}
		}
	}
	return scanned
}

// ImageStateScanned is an image with an SBOM to match; the store's
// ImageStateScanned.
const ImageStateScanned = "scanned"
