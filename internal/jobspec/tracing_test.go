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

package jobspec_test

import (
	"slices"
	"strings"
	"testing"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/donaldgifford/boop/internal/jobspec"
)

// TestBuildEnv_NoTracing: without Tracing the env holds no OTEL_*
// variable and no TRACEPARENT.
func TestBuildEnv_NoTracing(t *testing.T) {
	t.Parallel()
	env, err := jobspec.BuildEnv(baseInput())
	if err != nil {
		t.Fatalf("BuildEnv err = %v", err)
	}
	for _, e := range env {
		if strings.HasPrefix(e.Name, "OTEL_") || e.Name == jobspec.EnvTraceParent {
			t.Errorf("BuildEnv without Tracing sets %s", e.Name)
		}
	}
}

// TestBuildEnv_Tracing (IMPL-0009 4.2): with Tracing the OTLP settings
// follow TMPDIR, Renovate samples every span, and the resource carries
// the run's join keys.
func TestBuildEnv_Tracing(t *testing.T) {
	t.Parallel()
	attrs := map[string]string{
		"boop.workflow_id": "repo/github/101",
		"boop.run_id":      "0199c0de-run:2",
		"boop.repo_id":     "101",
	}
	tests := []struct {
		name     string
		tracing  jobspec.Tracing
		endpoint string
	}{
		{
			name:     "base endpoint",
			tracing:  jobspec.Tracing{Endpoint: "http://otel:4318", Protocol: "http/protobuf", ResourceAttributes: attrs},
			endpoint: jobspec.EnvOTLPEndpoint,
		},
		{
			name: "signal endpoint",
			tracing: jobspec.Tracing{
				Endpoint: "http://otel:4318/v1/traces", SignalEndpoint: true, Protocol: "http/protobuf",
				ResourceAttributes: attrs,
			},
			endpoint: jobspec.EnvOTLPTracesEndpoint,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			in := baseInput()
			in.Tracing = &tt.tracing
			env, err := jobspec.BuildEnv(in)
			if err != nil {
				t.Fatalf("BuildEnv err = %v", err)
			}
			names := envNames(env)
			wantTail := []string{
				"HOME", "TMPDIR", tt.endpoint, jobspec.EnvOTLPProtocol, jobspec.EnvTracesSampler,
				jobspec.EnvServiceName, jobspec.EnvResourceAttributes,
			}
			if got := names[len(names)-len(wantTail):]; !equalStrings(got, wantTail) {
				t.Errorf("env tail = %v, want %v", got, wantTail)
			}
			for name, want := range map[string]string{
				tt.endpoint:                   tt.tracing.Endpoint,
				jobspec.EnvOTLPProtocol:       "http/protobuf",
				jobspec.EnvTracesSampler:      "always_on",
				jobspec.EnvServiceName:        "renovate",
				jobspec.EnvResourceAttributes: "boop.repo_id=101,boop.run_id=0199c0de-run:2,boop.workflow_id=repo/github/101",
			} {
				if got := envValue(env, name); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
			if e := envEntry(env, jobspec.EnvTraceParent); e != nil {
				t.Errorf("Renovate's env sets %s", jobspec.EnvTraceParent)
			}
		})
	}
}

// TestTracing_Env: a nil Tracing gives nothing, a TraceParent is passed
// on for boopd-scan's steps.
func TestTracing_Env(t *testing.T) {
	t.Parallel()
	var none *jobspec.Tracing
	if env := none.Env("boopd-scan"); env != nil {
		t.Errorf("nil Env = %v, want nil", env)
	}
	const tp = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	env := (&jobspec.Tracing{Endpoint: "otel:4317", Protocol: "grpc", TraceParent: tp}).Env("boopd-scan")
	if got := envValue(env, jobspec.EnvTraceParent); got != tp {
		t.Errorf("%s = %q, want %q", jobspec.EnvTraceParent, got, tp)
	}
	if got := envValue(env, jobspec.EnvServiceName); got != "boopd-scan" {
		t.Errorf("%s = %q, want boopd-scan", jobspec.EnvServiceName, got)
	}
	if e := envEntry(env, jobspec.EnvResourceAttributes); e != nil {
		t.Errorf("no attributes still sets %s = %q", e.Name, e.Value)
	}
}

// TestScanJobs_Tracing (IMPL-0009 4.4, 4.6): with Tracing every
// container of the scan, match and image Jobs runs a boopd-scan step
// under the activity's TRACEPARENT; without it none has OTEL_* or
// TRACEPARENT.
func TestScanJobs_Tracing(t *testing.T) {
	t.Parallel()
	const tp = "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	builds := map[string]func(*jobspec.Tracing) (*batchv1.Job, error){
		"scan": func(tr *jobspec.Tracing) (*batchv1.Job, error) {
			in := scanInput()
			in.Tracing = tr
			return jobspec.BuildScanJob(in)
		},
		"match": func(tr *jobspec.Tracing) (*batchv1.Job, error) {
			in := matchInput()
			in.Tracing = tr
			return jobspec.BuildMatchJob(in)
		},
		"image": func(tr *jobspec.Tracing) (*batchv1.Job, error) {
			in := imageInput()
			in.Tracing = tr
			return jobspec.BuildImageJob(in)
		},
	}
	for name, build := range builds {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			traced, err := build(&jobspec.Tracing{Endpoint: "http://otel:4318", Protocol: "http/protobuf", TraceParent: tp})
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range podContainers(traced) {
				if got := envValue(c.Env, jobspec.EnvTraceParent); got != tp {
					t.Errorf("container %s %s = %q, want %q", c.Name, jobspec.EnvTraceParent, got, tp)
				}
				if got := envValue(c.Env, jobspec.EnvServiceName); got != jobspec.ScanServiceName {
					t.Errorf("container %s %s = %q, want %s", c.Name, jobspec.EnvServiceName, got, jobspec.ScanServiceName)
				}
			}
			plain, err := build(nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, c := range podContainers(plain) {
				for _, e := range c.Env {
					if strings.HasPrefix(e.Name, "OTEL_") || e.Name == jobspec.EnvTraceParent {
						t.Errorf("untraced container %s sets %s", c.Name, e.Name)
					}
				}
			}
		})
	}
}

// podContainers is a Job's init containers then its containers.
func podContainers(job *batchv1.Job) []corev1.Container {
	spec := job.Spec.Template.Spec
	return append(slices.Clone(spec.InitContainers), spec.Containers...)
}

// TestResourceAttributes: keys sort, and a value's commas, equals signs
// and spaces are percent-encoded.
func TestResourceAttributes(t *testing.T) {
	t.Parallel()
	got := jobspec.ResourceAttributes(map[string]string{"b": "x y", "a": "1,2=3"})
	if want := "a=1%2C2%3D3,b=x%20y"; got != want {
		t.Errorf("ResourceAttributes = %q, want %q", got, want)
	}
}
