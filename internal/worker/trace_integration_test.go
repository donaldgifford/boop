//go:build integration

package worker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	sdkworker "go.temporal.io/sdk/worker"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/donaldgifford/boop/internal/config"
	"github.com/donaldgifford/boop/internal/ingest"
	"github.com/donaldgifford/boop/internal/kube"
	"github.com/donaldgifford/boop/internal/observability"
	ghclient "github.com/donaldgifford/boop/internal/platform/github"
	"github.com/donaldgifford/boop/internal/temporal"
	"github.com/donaldgifford/boop/internal/temporal/temporaltest"
	"github.com/donaldgifford/boop/internal/workflows"
	"github.com/donaldgifford/boop/test/fakegithub"
)

// The delivery's App: its webhook secret and bot.
const (
	traceSecret = "trace-secret"
	traceBot    = "boop-bot[bot]"
)

// traceConfig is ingest's config for the delivery: one webhook App.
func traceConfig() *config.Config {
	return &config.Config{
		Ingest: config.Ingest{Path: config.DefaultIngestPath},
		Apps: []*config.App{{
			Name: "boop-bot", AppID: 1, Discovery: config.Discovery{Every: 6 * time.Hour},
			Webhook: &config.Webhook{Bot: traceBot, Secret: config.NewSecret([]byte(traceSecret))},
		}},
	}
}

// noKubeRequests counts nothing; the test reads the spans.
type noKubeRequests struct{}

func (noKubeRequests) RecordRequest(_, _, _ string) {}

// TestTrace_DeliveryToRun is IMPL-0009 Phase 3's trace against the dev
// server and test/fakegithub: a dashboard delivery to ingest is a
// server span named by its route, whose child signals the RepoWorkflow;
// the run that settles from it is its own trace, linking the delivery,
// and its RunRenovate activity's GitHub and Kubernetes calls are client
// spans under it. RunRenovate is a stub that makes one call of each
// through the traced clients, as the real activity does. It sets the
// global tracer provider, so it is not parallel.
func TestTrace_DeliveryToRun(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	exp := tracetest.NewInMemoryExporter()
	sampler := sdktrace.AlwaysSample()
	tp := sdktrace.NewTracerProvider(
		sdktrace.WithSyncer(exp), sdktrace.WithSampler(sampler), sdktrace.WithIDGenerator(observability.IDGenerator()))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	srv := temporaltest.Start(t)
	if err := temporal.EnsureSearchAttributes(ctx, srv.Client, srv.Config.Namespace, workflows.SearchAttributes); err != nil {
		t.Fatal(err)
	}
	c, err := temporal.Dial(ctx, &srv.Config, temporal.DialOptions{Tracing: &temporal.Tracing{Provider: tp, Sampler: sampler}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)

	gh := fakegithub.New(t)
	gh.SetInstallations(fakegithub.Installation{ID: 1, Account: "acme"})
	app, err := ghclient.NewAppClient(1, gh.PEM, gh.BaseURL())
	if err != nil {
		t.Fatal(err)
	}
	kubeAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(kubeAPI.Close)
	cs, err := kubernetes.NewForConfig(kube.Instrument(&rest.Config{Host: kubeAPI.URL}, noKubeRequests{}))
	if err != nil {
		t.Fatal(err)
	}

	w := sdkworker.New(c, srv.Config.TaskQueue, sdkworker.Options{})
	workflows.Register(w)
	register := func(name string, fn any) { w.RegisterActivityWithOptions(fn, activity.RegisterOptions{Name: name}) }
	register(workflows.PlanRunActivity, func(context.Context, *workflows.PlanRunInput) (*workflows.RunPlan, error) {
		return &workflows.RunPlan{Profile: "default", Cadence: 24 * time.Hour, Settle: time.Second}, nil
	})
	register(workflows.AcquireBudgetActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: in.UpdateID}, nil
	})
	register(workflows.AcquireCapacityActivity, func(_ context.Context, in *workflows.AcquireInput) (*workflows.AcquireResult, error) {
		return &workflows.AcquireResult{Granted: true, LeaseID: "capacity/" + in.UpdateID}, nil
	})
	register(workflows.RunRenovateActivity, func(ctx context.Context, _ *workflows.RunInput) (*workflows.RunResult, error) {
		if _, err := app.ListInstallations(ctx); err != nil {
			return nil, err
		}
		_, _ = cs.BatchV1().Jobs("boopd").Get(ctx, "run-7-1", metav1.GetOptions{})
		return &workflows.RunResult{Outcome: workflows.OutcomeSucceeded, RepositoryResult: "done"}, nil
	})
	if err := w.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Stop)

	repo := fakegithub.Repo{ID: 7, Slug: "acme/api", DefaultBranch: "main"}
	now := time.Now()
	if _, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: workflows.RepoWorkflowID(repo.ID), TaskQueue: srv.Config.TaskQueue},
		workflows.RepoWorkflowName, &workflows.RepoState{
			RepoID: repo.ID, Slug: repo.Slug, DefaultBranch: "main", InstallationID: 1,
			DiscoveryInterval: time.Hour, LastSeen: now, NextDue: now.Add(24 * time.Hour),
		}); err != nil {
		t.Fatal(err)
	}

	cfg := traceConfig()
	h := ingest.NewHandler(&ingest.Options{
		Config: cfg, Temporal: c, TaskQueue: srv.Config.TaskQueue, Deadline: 10 * time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	mux := http.NewServeMux()
	mux.Handle(cfg.Ingest.Path, observability.HTTPHandler(h, "ingest"))
	ingestSrv := httptest.NewServer(mux)
	t.Cleanup(ingestSrv.Close)
	body, err := json.Marshal(fakegithub.IssuesEdited(&repo, 1, traceBot, "alice"))
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ingestSrv.URL+config.DefaultIngestPath, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ingest.HeaderEvent, "issues")
	req.Header.Set(ingest.HeaderDelivery, "d-trace")
	req.Header.Set(ingest.HeaderTargetID, "1")
	req.Header.Set(ingest.HeaderSignature, fakegithub.Sign(traceSecret, body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("delivery status = %d, want 202", resp.StatusCode)
	}
	waitForRun(ctx, t, c, repo.ID)

	assertDeliveryTrace(t, exp.GetSpans())
}

// waitForRun waits until the RepoWorkflow has a last run.
func waitForRun(ctx context.Context, t *testing.T, c client.Client, repoID int64) {
	t.Helper()
	for ctx.Err() == nil {
		if v, err := c.QueryWorkflow(ctx, workflows.RepoWorkflowID(repoID), "", workflows.StateQuery); err == nil {
			var s workflows.RepoState
			if v.Get(&s) == nil && s.LastRun != nil {
				return
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the run never finished")
}

// assertDeliveryTrace checks the delivery's trace and the run's.
func assertDeliveryTrace(t *testing.T, spans tracetest.SpanStubs) {
	t.Helper()
	byID := make(map[trace.SpanID]*tracetest.SpanStub, len(spans))
	var server, signal, root, runActivity *tracetest.SpanStub
	for i := range spans {
		s := &spans[i]
		byID[s.SpanContext.SpanID()] = s
		switch {
		// The interceptor's RunActivity and Handle* spans are server
		// spans too; the delivery's is named by its route.
		case s.SpanKind == trace.SpanKindServer && s.Name == config.DefaultIngestPath:
			server = s
		case s.Name == "SignalWorkflow:"+workflows.EventSignal:
			signal = s
		case s.Name == workflows.UnitRun:
			root = s
		case s.Name == "RunActivity:"+workflows.RunRenovateActivity:
			runActivity = s
		}
	}
	if server == nil || signal == nil || root == nil || runActivity == nil {
		for i := range spans {
			t.Logf("span %s trace %s parent %s", spans[i].Name, spans[i].SpanContext.TraceID(), spans[i].Parent.SpanID())
		}
		t.Fatalf("server %v, signal %v, run root %v, RunActivity %v: want all four", server != nil, signal != nil, root != nil, runActivity != nil)
	}
	if server.Name != config.DefaultIngestPath {
		t.Errorf("server span name = %q, want the route %s", server.Name, config.DefaultIngestPath)
	}
	if signal.Parent.SpanID() != server.SpanContext.SpanID() {
		t.Error("the signal is not the delivery's server span's child")
	}
	if len(root.Links) != 1 || root.Links[0].SpanContext.SpanID() != server.SpanContext.SpanID() {
		t.Errorf("run links = %v, want the delivery's server span", root.Links)
	}
	if root.SpanContext.TraceID() == server.SpanContext.TraceID() {
		t.Error("the run shares the delivery's trace; want its own")
	}
	if !descendsFrom(runActivity, root, byID) {
		t.Error("RunRenovate does not descend from the run's root")
	}
	var github, kubeSpan bool
	for i := range spans {
		s := &spans[i]
		if s.SpanKind != trace.SpanKindClient || s.Parent.SpanID() != runActivity.SpanContext.SpanID() {
			continue
		}
		github = github || strings.HasPrefix(s.Name, "HTTP ")
		kubeSpan = kubeSpan || s.Name == "kube get jobs"
	}
	if !github || !kubeSpan {
		t.Errorf("RunRenovate's client spans: GitHub %v, Kubernetes %v; want both", github, kubeSpan)
	}
}

// descendsFrom reports whether s's parent chain reaches root.
func descendsFrom(s, root *tracetest.SpanStub, byID map[trace.SpanID]*tracetest.SpanStub) bool {
	for p := s.Parent.SpanID(); p.IsValid(); {
		if p == root.SpanContext.SpanID() {
			return true
		}
		next, ok := byID[p]
		if !ok {
			return false
		}
		p = next.Parent.SpanID()
	}
	return false
}
