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
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/log"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

// imageEnv is EffectWorkflow with images on, its child and every
// activity of both.
type imageEnv struct {
	*effectEnv
	mu       sync.Mutex
	resolved []ResolveImagesInput
	scans    map[string]int
	recorded map[string]ImageScanResult
	matched  []MatchImagesInput
	acquires int
}

func newImageEnv(t *testing.T, resolve *ResolveImagesResult, run func(*ImageScan, int32) (*ImageScanResult, error)) *imageEnv {
	t.Helper()
	e := &imageEnv{scans: map[string]int{}, recorded: map[string]ImageScanResult{}}
	e.effectEnv = newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
		return &CollectPurlsResult{Runner: "grype", DBVersion: "2026-12-05T06:20:24Z", Images: true}, nil
	}, nil)
	env := e.env
	env.RegisterWorkflowWithOptions(ImageScanWorkflow, workflow.RegisterOptions{Name: ImageScanWorkflowName})
	env.RegisterActivityWithOptions(func(_ context.Context, in *ResolveImagesInput) (*ResolveImagesResult, error) {
		e.resolved = append(e.resolved, *in)
		return resolve, nil
	}, activity.RegisterOptions{Name: ResolveImagesActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *AcquireInput) (*AcquireResult, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.acquires++
		return &AcquireResult{Granted: true, LeaseID: "capacity/" + in.Request.Holder}, nil
	}, activity.RegisterOptions{Name: AcquireCapacityActivity})
	env.RegisterActivityWithOptions(func(ctx context.Context, in *ImageScan) (*ImageScanResult, error) {
		e.mu.Lock()
		e.scans[in.Digest]++
		e.mu.Unlock()
		return run(in, activity.GetInfo(ctx).Attempt)
	}, activity.RegisterOptions{Name: RunImageScanActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *RecordImageInput) (*RecordImageResult, error) {
		e.mu.Lock()
		defer e.mu.Unlock()
		e.recorded[in.Image.Digest] = in.Result
		state := in.Result.Outcome
		if state == ImageScanSucceeded {
			state = ImageStateScanned
		}
		return &RecordImageResult{State: state, Components: 3}, nil
	}, activity.RegisterOptions{Name: RecordImageActivity})
	env.RegisterActivityWithOptions(func(_ context.Context, in *MatchImagesInput) (*MatchImagesResult, error) {
		e.matched = append(e.matched, *in)
		return &MatchImagesResult{Matched: len(in.Digests)}, nil
	}, activity.RegisterOptions{Name: MatchImagesActivity})
	env.OnSignalExternalWorkflow("default-test-namespace", ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: "capacity/image/sha256:a"}).
		Return(nil).Maybe()
	env.OnSignalExternalWorkflow("default-test-namespace", ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: "capacity/image/sha256:b"}).
		Return(nil).Maybe()
	env.OnSignalExternalWorkflow("default-test-namespace", ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: "capacity/image/sha256:c"}).
		Return(nil).Maybe()
	return e
}

// The image branch (IMPL-0007 14.6, 14.7): resolve, one ImageScanWorkflow
// per new digest, a match over what was scanned and what still needs a
// match, then RecordEffects.
func TestEffectWorkflow_ImageBranch(t *testing.T) {
	t.Parallel()
	e := newImageEnv(t, &ResolveImagesResult{
		Resolved: 4, MaxConcurrent: 2, Match: []string{"sha256:old"},
		Scan: []ImageScan{
			{Digest: "sha256:a", Repository: "docker.io/library/debian", Platform: "linux/amd64", Attempt: 1},
			{Digest: "sha256:b", Repository: "docker.io/library/debian", Platform: "linux/amd64", Attempt: 1},
			{Digest: "sha256:c", Repository: "ghcr.io/x/y", Platform: "linux/amd64", Attempt: 1},
		},
	}, func(in *ImageScan, attempt int32) (*ImageScanResult, error) {
		switch in.Digest {
		case "sha256:b":
			// Fails every attempt: recorded failed after ImageScanAttempts.
			return nil, errors.New("job failed")
		case "sha256:c":
			if attempt == 1 {
				return nil, errors.New("job failed once")
			}
		}
		return &ImageScanResult{Outcome: ImageScanSucceeded, SBOMKey: "sbom/image/" + in.Digest + "/syft.cyclonedx-json.json"}, nil
	})
	e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{7}}})
	if err := e.env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if len(e.resolved) != 1 || !slices.Equal(e.resolved[0].RepoIDs, []int64{7}) || e.resolved[0].DBVersion != "2026-12-05T06:20:24Z" {
		t.Errorf("resolved %+v", e.resolved)
	}
	if e.scans["sha256:a"] != 1 || e.scans["sha256:b"] != ImageScanAttempts || e.scans["sha256:c"] != 2 {
		t.Errorf("scans %v, want a once, b %d times, c twice", e.scans, ImageScanAttempts)
	}
	if e.recorded["sha256:b"].Outcome != ImageScanFailed || e.recorded["sha256:a"].Outcome != ImageScanSucceeded {
		t.Errorf("recorded %+v", e.recorded)
	}
	if e.acquires != 3 {
		t.Errorf("%d capacity leases, want one per image", e.acquires)
	}
	if len(e.matched) != 1 || !slices.Equal(e.matched[0].Digests, []string{"sha256:a", "sha256:c", "sha256:old"}) ||
		e.matched[0].Runner != "grype" {
		t.Errorf("matched %+v, want the scanned and the unmatched", e.matched)
	}
	if len(e.recorded) == 0 || len(e.effectEnv.recorded) != 1 {
		t.Errorf("RecordEffects ran %d times, want once after the images", len(e.effectEnv.recorded))
	}
}

// With images off CollectPurls says so and no image activity runs.
func TestEffectWorkflow_ImagesOff(t *testing.T) {
	t.Parallel()
	e := newEffectEnv(t, func(*CollectPurlsInput) (*CollectPurlsResult, error) {
		return &CollectPurlsResult{Runner: "grype", DBVersion: "2026-12-05T06:20:24Z"}, nil
	}, nil)
	e.env.ExecuteWorkflow(EffectWorkflowName, &EffectWorkflowInput{Pending: EffectRequest{RepoIDs: []int64{7}}})
	if err := e.env.GetWorkflowError(); err != nil {
		t.Fatalf("workflow error: %v", err)
	}
	if len(e.recorded) != 1 {
		t.Errorf("recorded %+v", e.recorded)
	}
}

// A denied lease waits and asks again; the Job runs once granted.
func TestImageScanWorkflow_WaitsForCapacity(t *testing.T) {
	t.Parallel()
	var suite testsuite.WorkflowTestSuite
	suite.SetLogger(log.NewStructuredLogger(slog.New(slog.DiscardHandler)))
	env := suite.NewTestWorkflowEnvironment()
	env.SetStartTime(scanT0)
	env.RegisterWorkflowWithOptions(ImageScanWorkflow, workflow.RegisterOptions{Name: ImageScanWorkflowName})
	asks := 0
	env.RegisterActivityWithOptions(func(_ context.Context, in *AcquireInput) (*AcquireResult, error) {
		asks++
		if in.Request.Holder != ImageScanWorkflowID("sha256:a") {
			t.Errorf("holder %q", in.Request.Holder)
		}
		return &AcquireResult{Granted: asks > 2, LeaseID: "lease"}, nil
	}, activity.RegisterOptions{Name: AcquireCapacityActivity})
	env.RegisterActivityWithOptions(func(context.Context, *ImageScan) (*ImageScanResult, error) {
		return &ImageScanResult{Outcome: ImageScanRateLimited, RetryAfter: time.Minute}, nil
	}, activity.RegisterOptions{Name: RunImageScanActivity})
	var got RecordImageInput
	env.RegisterActivityWithOptions(func(_ context.Context, in *RecordImageInput) (*RecordImageResult, error) {
		got = *in
		return &RecordImageResult{State: in.Result.Outcome}, nil
	}, activity.RegisterOptions{Name: RecordImageActivity})
	env.OnSignalExternalWorkflow("default-test-namespace", ScanCapacityWorkflowID, "", ReportSignal, Report{LeaseID: "lease"}).Return(nil).Once()
	env.ExecuteWorkflow(ImageScanWorkflowName, &ImageScan{Digest: "sha256:a", Attempt: 1})
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	env.AssertExpectations(t)
	if asks != 3 || got.Result.Outcome != ImageScanRateLimited || got.Result.RetryAfter != time.Minute {
		t.Errorf("asks %d, recorded %+v", asks, got)
	}
}
