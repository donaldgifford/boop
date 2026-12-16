package activities_test

import (
	"strings"
	"sync"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/donaldgifford/boop/internal/activities"
	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/workflows"
)

// TestRunRenovate_JobTracing (IMPL-0009 4.1, 4.6): the Job's Renovate
// exports spans only when its activity span is sampled, and its
// resource carries the run's join keys.
func TestRunRenovate_JobTracing(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		sampler sdktrace.Sampler
		want    bool
	}{
		{name: "sampled", sampler: sdktrace.AlwaysSample(), want: true},
		{name: "unsampled", sampler: sdktrace.NeverSample()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env := runJobEnv(t, tt.sampler)
			var attrs string
			for _, e := range env {
				if e.Name == "OTEL_RESOURCE_ATTRIBUTES" {
					attrs = e.Value
				}
			}
			if got := attrs != ""; got != tt.want {
				t.Fatalf("OTEL_RESOURCE_ATTRIBUTES set = %v, want %v (%q)", got, tt.want, attrs)
			}
			if tt.want && (!strings.Contains(attrs, "boop.repo_id=1,") || !strings.Contains(attrs, "boop.run_id=")) {
				t.Errorf("OTEL_RESOURCE_ATTRIBUTES = %q, want the repo and run", attrs)
			}
		})
	}
}

// runJobEnv runs RunRenovate traced with sampler and Job tracing on, and
// returns the created Job's Renovate env; the pod never starts.
func runJobEnv(t *testing.T, sampler sdktrace.Sampler) []corev1.EnvVar {
	t.Helper()
	var (
		mu  sync.Mutex
		job *batchv1.Job
	)
	cs := fake.NewClientset()
	cs.PrependReactor("create", "jobs", func(a k8stesting.Action) (bool, runtime.Object, error) {
		j := a.(k8stesting.CreateAction).GetObject().(*batchv1.Job)
		j.UID = "job-uid"
		mu.Lock()
		job = j.DeepCopy()
		mu.Unlock()
		return false, nil, nil
	})
	acts := activities.New(&activities.Deps{
		Config: &config.Config{
			Renovate: config.Renovate{Image: "renovate:44@sha256:" + strings.Repeat("a", 64)},
			Apps:     []*config.App{{Name: "main", AppID: 7}},
			Runs:     config.Runs{Namespace: "boopd", PendingTimeout: 100 * time.Millisecond},
			Profiles: map[string]*config.Profile{"default": {Name: "default"}},
			Telemetry: config.Telemetry{Tracing: config.Tracing{
				Enabled: true, Jobs: true, Endpoint: "http://otel:4318", Protocol: config.ProtocolHTTPProtobuf,
			}},
		},
		GitHub:  &fakeGitHub{apps: map[string]*fakeApp{"main": {}}},
		Runner:  kube.NewRunner(cs, "boopd"),
		Timings: activities.RunTimings{Heartbeat: 50 * time.Millisecond, Cleanup: time.Second},
	})
	tracing := &temporal.Tracing{Provider: sdktrace.NewTracerProvider(sdktrace.WithSampler(sampler))}
	interceptors, err := tracing.WorkerInterceptors()
	if err != nil {
		t.Fatal(err)
	}
	env := (&testsuite.WorkflowTestSuite{}).NewTestActivityEnvironment()
	env.SetWorkerOptions(worker.Options{Interceptors: interceptors})
	acts.Register(env)
	// The pod never runs: the activity ends Pending, the Job created.
	_, _ = env.ExecuteActivity(workflows.RunRenovateActivity, &workflows.RunInput{
		RepoID: 1, Slug: "acme/app", InstallationID: 1, Profile: "default",
	})
	mu.Lock()
	defer mu.Unlock()
	if job == nil {
		t.Fatal("no Job created")
	}
	return job.Spec.Template.Spec.Containers[0].Env
}
