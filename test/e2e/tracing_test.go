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
	"encoding/json"
	"strings"
	"testing"
	"time"

	"go.temporal.io/sdk/client"
	appsv1 "k8s.io/api/apps/v1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	"github.com/donaldgifford/boop/internal/jobspec"
	"github.com/donaldgifford/boop/internal/workflows"
)

const stubOTLPImage = "ghcr.io/donaldgifford/boopd-stub-otlp:dev"

// otlpRecord is one export request as stub-otlp recorded it.
type otlpRecord struct {
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Spans   []otlpSpan        `json:"spans"`
}

type otlpSpan struct {
	TraceID      string            `json:"traceId"`
	SpanID       string            `json:"spanId"`
	ParentSpanID string            `json:"parentSpanId"`
	Name         string            `json:"name"`
	Attributes   map[string]string `json:"attributes"`
	Resource     map[string]string `json:"resource"`
}

// TestChart_Tracing (IMPL-0009 5.9): the chart installed with tracing
// pointed at stub-otlp, every trace sampled. One run through the stub
// Renovate exports its unit root, repo.run, with RunRenovate's activity
// span under it, and the run's Job carries the OTLP environment with the
// run's join keys.
func TestChart_Tracing(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var endpoint string
	h := installChart(ctx, t, func(ctx context.Context, t *testing.T, h *chartHarness, values map[string]any) {
		t.Helper()
		h.deployStubOTLP(ctx, t)
		endpoint = "http://stub-otlp." + h.env.Namespace + ".svc:4318"
		values["boopd"].(map[string]any)["telemetry"] = map[string]any{"tracing": map[string]any{
			"enabled": true, "endpoint": endpoint, "sampler": "always_on",
		}}
	})
	cs, ns := h.env.Clientset, h.env.Namespace

	// The Job is deleted once its run ends: watch for it from the start.
	w, err := cs.BatchV1().Jobs(ns).Watch(ctx, metav1.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	handle := h.srv.Client.ScheduleClient().GetHandle(ctx, workflows.DiscoveryScheduleID("e2e"))
	eventually(t, 2*time.Minute, "the discovery schedule", func() bool {
		_, err := handle.Describe(ctx)
		return err == nil
	})
	if err := handle.Trigger(ctx, client.ScheduleTriggerOptions{}); err != nil {
		t.Fatalf("trigger schedule: %v", err)
	}
	var job *batchv1.Job
	for job == nil {
		select {
		case ev := <-w.ResultChan():
			job, _ = ev.Object.(*batchv1.Job)
		case <-ctx.Done():
			t.Fatal("no Job created")
		}
	}
	env := map[string]string{}
	for _, e := range job.Spec.Template.Spec.Containers[0].Env {
		env[e.Name] = e.Value
	}
	for name, want := range map[string]string{
		jobspec.EnvOTLPEndpoint: endpoint, jobspec.EnvOTLPProtocol: "http/protobuf",
		jobspec.EnvTracesSampler: "always_on", jobspec.EnvServiceName: jobspec.RenovateServiceName,
	} {
		if env[name] != want {
			t.Errorf("Job %s = %q, want %q", name, env[name], want)
		}
	}
	if attrs := env[jobspec.EnvResourceAttributes]; !strings.Contains(attrs, "boop.run_id=") ||
		!strings.Contains(attrs, "boop.workflow_id=repo/github/") {
		t.Errorf("Job %s = %q, want the run's join keys", jobspec.EnvResourceAttributes, attrs)
	}

	var s workflows.RepoState
	eventually(t, 4*time.Minute, "the first run", func() bool {
		v, err := h.srv.Client.QueryWorkflow(ctx, workflows.RepoWorkflowID(h.repoID), "", workflows.StateQuery)
		return err == nil && v.Get(&s) == nil && s.LastRun != nil
	})
	var root, run otlpSpan
	var byID map[string]otlpSpan
	eventually(t, 2*time.Minute, "the run's unit root and RunRenovate span", func() bool {
		byID = map[string]otlpSpan{}
		root, run = otlpSpan{}, otlpSpan{}
		for _, rec := range h.otlpRecords(ctx, t) {
			for _, sp := range rec.Spans {
				byID[sp.SpanID] = sp
				switch {
				case sp.Name == workflows.UnitRun && sp.ParentSpanID == "":
					root = sp
				case sp.Name == "RunActivity:"+workflows.RunRenovateActivity:
					run = sp
				}
			}
		}
		return root.SpanID != "" && run.SpanID != ""
	})
	if run.TraceID != root.TraceID {
		t.Fatalf("RunRenovate's trace %s is not the unit's %s", run.TraceID, root.TraceID)
	}
	if !descends(byID, &run, root.SpanID) {
		t.Errorf("RunRenovate %s does not descend from the unit root %s", run.SpanID, root.SpanID)
	}
	if run.Attributes["boop.run_id"] == "" || !strings.Contains(env[jobspec.EnvResourceAttributes], run.Attributes["boop.run_id"]) {
		t.Errorf("RunRenovate boop.run_id = %q, the Job's attributes %q", run.Attributes["boop.run_id"], env[jobspec.EnvResourceAttributes])
	}
	if root.Resource["service.name"] != "boopd" {
		t.Errorf("unit root service.name = %q, want boopd", root.Resource["service.name"])
	}
}

// descends reports whether sp has the span ancestor among its parents
// in byID.
func descends(byID map[string]otlpSpan, sp *otlpSpan, ancestor string) bool {
	parent := sp.ParentSpanID
	for range len(byID) {
		if parent == ancestor {
			return true
		}
		p, ok := byID[parent]
		if !ok {
			return false
		}
		parent = p.ParentSpanID
	}
	return false
}

// otlpRecords reads stub-otlp's records through the API server's
// service proxy.
func (h *chartHarness) otlpRecords(ctx context.Context, t *testing.T) []otlpRecord {
	t.Helper()
	raw, err := h.env.Clientset.CoreV1().Services(h.env.Namespace).
		ProxyGet("http", "stub-otlp", "4318", "records", nil).DoRaw(ctx)
	if err != nil {
		t.Logf("stub-otlp records: %v", err)
		return nil
	}
	var out []otlpRecord
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode stub-otlp records %.200s: %v", raw, err)
	}
	return out
}

// deployStubOTLP runs stub-otlp at stub-otlp.<ns>.svc:4318.
func (h *chartHarness) deployStubOTLP(ctx context.Context, t *testing.T) {
	t.Helper()
	cs, ns := h.env.Clientset, h.env.Namespace
	labels := map[string]string{"app": "stub-otlp"}
	dep := &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "stub-otlp"},
		Spec: appsv1.DeploymentSpec{
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot:   ptr.To(true),
						SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
					},
					Containers: []corev1.Container{{
						Name:            "stub-otlp",
						Image:           stubOTLPImage,
						ImagePullPolicy: corev1.PullNever,
						Ports:           []corev1.ContainerPort{{Name: "otlp", ContainerPort: 4318}},
						ReadinessProbe: &corev1.Probe{ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{
							Path: "/records", Port: intstr.FromString("otlp"),
						}}},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: ptr.To(false),
							ReadOnlyRootFilesystem:   ptr.To(true),
							Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
						},
					}},
				},
			},
		},
	}
	if _, err := cs.AppsV1().Deployments(ns).Create(ctx, dep, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create stub-otlp: %v", err)
	}
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: "stub-otlp"},
		Spec: corev1.ServiceSpec{
			Selector: labels,
			Ports:    []corev1.ServicePort{{Name: "otlp", Port: 4318, TargetPort: intstr.FromString("otlp")}},
		},
	}
	if _, err := cs.CoreV1().Services(ns).Create(ctx, svc, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create stub-otlp service: %v", err)
	}
	eventually(t, 2*time.Minute, "stub-otlp to be ready", func() bool {
		d, err := cs.AppsV1().Deployments(ns).Get(ctx, "stub-otlp", metav1.GetOptions{})
		return err == nil && d.Status.ReadyReplicas == 1
	})
}
