//go:build integration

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

package worker_test

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"
	authv1 "k8s.io/api/authorization/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/temporal/temporaltest"
	"github.com/donaldgifford/boop/internal/worker"
	"github.com/donaldgifford/boop/internal/workflows"
)

const scanConfigBase = `
renovate {
  image = "ghcr.io/renovatebot/renovate:44@sha256:0f5b1a9e4c3d2b1a0f9e8d7c6b5a4938271605f4e3d2c1b0a9f8e7d6c5b4a392"
}
runs {
  namespace = "boopd"
}
profile "baseline" {}
order           = ["baseline"]
default_profile = "baseline"
unknown_profile = "baseline"
store {
  enabled = true
  dsn_secret_ref {
    name = "boopd-store"
    key  = "worker"
  }
  artifacts {
    bucket = "boopd-artifacts"
  }
}
security {
  enabled = true
}
scans {
  namespace = "boopd-scan"
}
runner "syft" {
  image = "ghcr.io/anchore/syft:v1@sha256:00"
}
app "boop-bot" {
  app_id = 1
  private_key_secret_ref {
    name = "boop-bot"
    key  = "key"
  }
}
`

const scanApp = `
app "boop-scan" {
  role   = "scan"
  app_id = 2
  private_key_secret_ref {
    name = "boop-scan"
    key  = "key"
  }
}
`

func scanConfig(t *testing.T, src string) *config.Config {
	t.Helper()
	cfg, diags := config.Parse("scan.hcl", []byte(src))
	if diags.HasErrors() {
		var b strings.Builder
		_, _ = diags.WriteTo(&b)
		t.Fatalf("Parse:\n%s", b.String())
	}
	return cfg.ForRole(config.RoleScan)
}

// allowJobs answers every SelfSubjectAccessReview allowed.
func allowJobs() *fake.Clientset {
	cs := fake.NewClientset()
	cs.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.SelfSubjectAccessReview{Status: authv1.SubjectAccessReviewStatus{Allowed: true}}, nil
	})
	return cs
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// startScan runs RunScan until the test ends and waits for /readyz.
func startScan(t *testing.T, srv *temporaltest.Server, cfg *config.Config) {
	t.Helper()
	addr := freeAddr(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- worker.RunScan(ctx, &worker.ScanOptions{
			Config: cfg, Temporal: srv.Client, Namespace: srv.Config.Namespace,
			// A task queue and deployment of boopd's own are overridden.
			Worker:    temporal.WorkerConfig{TaskQueue: temporal.DefaultTaskQueue, BuildID: "0.1.0", StopTimeout: time.Second},
			Clientset: allowJobs(), Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), ListenAddr: addr,
		})
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("RunScan: %v", err)
		}
	})

	deadline := time.Now().Add(time.Minute)
	for {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/readyz", http.NoBody)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("scan worker not ready: %v", err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func pollers(t *testing.T, srv *temporaltest.Server, queue string) int {
	t.Helper()
	resp, err := srv.Client.DescribeTaskQueue(t.Context(), queue, enumspb.TASK_QUEUE_TYPE_WORKFLOW)
	if err != nil {
		t.Fatalf("DescribeTaskQueue(%s): %v", queue, err)
	}
	return len(resp.GetPollers())
}

// TestRunScan_NoScanApp: with no App of role scan the scan worker
// starts, registers nothing and stays ready (IMPL-0007 Phase 5).
func TestRunScan_NoScanApp(t *testing.T) {
	srv := temporaltest.Start(t)
	cfg := scanConfig(t, scanConfigBase)
	if len(cfg.Apps) != 0 {
		t.Fatalf("ForRole(scan) apps = %d, want none", len(cfg.Apps))
	}
	startScan(t, srv, cfg)
	if n := pollers(t, srv, workflows.ScanTaskQueue); n != 0 {
		t.Errorf("%s pollers = %d, want none", workflows.ScanTaskQueue, n)
	}
}

// TestRunScan_ScanApp: with a scan App the worker polls boopd-scan
// only, in its own deployment, never boopd's.
func TestRunScan_ScanApp(t *testing.T) {
	srv := temporaltest.Start(t)
	cfg := scanConfig(t, scanConfigBase+scanApp)
	startScan(t, srv, cfg)

	if n := pollers(t, srv, workflows.ScanTaskQueue); n == 0 {
		t.Errorf("%s has no poller", workflows.ScanTaskQueue)
	}
	if n := pollers(t, srv, temporal.DefaultTaskQueue); n != 0 {
		t.Errorf("%s pollers = %d, want none from the scan worker", temporal.DefaultTaskQueue, n)
	}
	if err := temporal.RequireCurrentVersion(t.Context(), srv.Client, workflows.ScanTaskQueue, "0.1.0"); err != nil {
		t.Errorf("scan deployment: %v", err)
	}
	if err := temporal.RequireCurrentVersion(t.Context(), srv.Client, temporal.DefaultDeployment, "0.1.0"); err == nil {
		t.Error("the scan worker promoted a build in boopd's deployment")
	}
	desc, err := srv.Client.ScheduleClient().GetHandle(t.Context(), workflows.DiscoveryScheduleID("boop-scan")).Describe(t.Context())
	if err != nil {
		t.Fatalf("scan discovery schedule: %v", err)
	}
	if act, ok := desc.Schedule.Action.(*client.ScheduleWorkflowAction); !ok || act.TaskQueue != workflows.ScanTaskQueue {
		t.Errorf("schedule action = %+v, want %s", desc.Schedule.Action, workflows.ScanTaskQueue)
	}
	if _, err := srv.Client.ScheduleClient().GetHandle(t.Context(), workflows.DiscoveryScheduleID("boop-bot")).Describe(t.Context()); err == nil {
		t.Error("the scan worker ensured the Renovate App's schedule")
	}
	d, err := srv.Client.DescribeWorkflowExecution(t.Context(), workflows.ScanCapacityWorkflowID, "")
	if err != nil || d.GetExecutionConfig().GetTaskQueue().GetName() != workflows.ScanTaskQueue {
		t.Errorf("capacity/scans = %v, %v; want it running on %s", d, err, workflows.ScanTaskQueue)
	}
	if _, err := srv.Client.DescribeWorkflowExecution(t.Context(), workflows.CapacityWorkflowID, ""); err == nil {
		t.Error("the scan worker started capacity/runs")
	}
}
