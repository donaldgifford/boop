//go:build e2e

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

package e2e

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/protobuf/proto"

	"github.com/donaldgifford/boop/internal/jobspec"
)

// otlpReceiver is an OTLP/HTTP traces endpoint that keeps every
// resource's attributes and every span's name.
type otlpReceiver struct {
	mu        sync.Mutex
	resources []map[string]string
	spans     []string
}

func (o *otlpReceiver) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil || r.URL.Path != "/v1/traces" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var req coltracepb.ExportTraceServiceRequest
	if err := proto.Unmarshal(body, &req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, rs := range req.GetResourceSpans() {
		attrs := map[string]string{}
		for _, kv := range rs.GetResource().GetAttributes() {
			attrs[kv.GetKey()] = kv.GetValue().GetStringValue()
		}
		o.resources = append(o.resources, attrs)
		for _, ss := range rs.GetScopeSpans() {
			for _, sp := range ss.GetSpans() {
				o.spans = append(o.spans, sp.GetName())
			}
		}
	}
	w.Header().Set("Content-Type", "application/x-protobuf")
	_, _ = w.Write(nil)
}

// TestRenovate_TracingDryRun (IMPL-0009 4.3, DESIGN-0014 OQ5) runs the
// chart's pinned Renovate in dry run with the OTLP environment jobspec
// gives a traced Job, against a receiver in this process, and checks
// its spans arrive with the run's join keys on their resource. It logs
// what arrived for the IMPL's findings. It pulls from the npm registry,
// so it runs only with BOOPD_E2E_RENOVATE=1 (`just e2e-renovate`).
func TestRenovate_TracingDryRun(t *testing.T) {
	if os.Getenv("BOOPD_E2E_RENOVATE") != "1" {
		t.Skip("BOOPD_E2E_RENOVATE=1 runs the pinned Renovate in dry run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	image := chartRenovateImage(t)
	repo := rulesFixture(t)

	// Every interface, so the container reaches it as host.docker.internal.
	lis, err := (&net.ListenConfig{}).Listen(ctx, "tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	recv := &otlpReceiver{}
	srv := &http.Server{Handler: recv, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { _ = srv.Close() })
	port := strconv.Itoa(lis.Addr().(*net.TCPAddr).Port)

	tracing := &jobspec.Tracing{
		Endpoint: "http://host.docker.internal:" + port,
		Protocol: "http/protobuf",
		ResourceAttributes: map[string]string{
			"boop.run_id": "e2e-run:1", "boop.repo_id": "1", "boop.workflow_id": "repo/github/1",
		},
	}
	otel := tracing.Env(jobspec.RenovateServiceName)
	args := make([]string, 0, 20+2*len(otel))
	args = append(args,
		"run", "--rm", "--add-host", "host.docker.internal:host-gateway",
		"-v", repo+":/repo", "-w", "/repo",
		"-e", "LOG_LEVEL=debug", "-e", "LOG_FORMAT=json",
		"-e", "RENOVATE_PLATFORM=local", "-e", "RENOVATE_DRY_RUN=full",
		"-e", "RENOVATE_ONBOARDING=false", "-e", "RENOVATE_REQUIRE_CONFIG=required",
	)
	for _, e := range otel {
		args = append(args, "-e", e.Name+"="+e.Value)
	}
	args = append(args, image)
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("renovate: %v\n%s", err, tail(out))
	}

	recv.mu.Lock()
	defer recv.mu.Unlock()
	// One filter span per manager: count them, name the rest.
	names := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(recv.spans))), func(n string) bool {
		return strings.HasPrefix(n, "filter packageFiles for manager=")
	})
	t.Logf("%d spans in %d resource batches; names %v and the per-manager filters",
		len(recv.spans), len(recv.resources), names)
	if len(recv.resources) == 0 {
		t.Fatal("no spans arrived from Renovate")
	}
	t.Logf("resource %v", recv.resources[0])
	for i, res := range recv.resources {
		for k, want := range map[string]string{
			"service.name": "renovate", "boop.run_id": "e2e-run:1", "boop.repo_id": "1", "boop.workflow_id": "repo/github/1",
		} {
			if res[k] != want {
				t.Errorf("resource %d %s = %q, want %q", i, k, res[k], want)
			}
		}
	}
}
