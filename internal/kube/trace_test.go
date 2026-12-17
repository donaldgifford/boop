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

package kube_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/donaldgifford/boop/internal/kube"
)

// An instrumented client's requests are client spans named by verb and
// resource. It sets the global tracer provider, so it is not parallel.
func TestInstrument_Spans(t *testing.T) { //nolint:paralleltest // sets the global tracer provider
	exp := tracetest.NewInMemoryExporter()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	cs, err := kubernetes.NewForConfig(kube.Instrument(&rest.Config{Host: srv.URL}, &recorder{}))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = cs.BatchV1().Jobs("boopd").Get(context.Background(), "run-1-0", metav1.GetOptions{})

	spans := exp.GetSpans()
	if len(spans) != 1 || spans[0].Name != "kube get jobs" {
		t.Errorf("spans = %v, want one named kube get jobs", spans.Snapshots())
	}
}
