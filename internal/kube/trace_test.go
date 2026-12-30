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
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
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

// The poll after a delete ends on a 404, which is its answer and not an
// error: the span keeps the status code and no status. A 500 in the
// same poll, and a 404 nobody expected, are still errors.
func TestInstrument_ExpectedNotFound(t *testing.T) { //nolint:paralleltest // sets the global tracer provider
	exp := tracetest.NewInMemoryExporter()
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	t.Cleanup(func() { otel.SetTracerProvider(prev) })
	status := func(w http.ResponseWriter, code int) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":%d}`, code)
	}
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"kind":"Job","apiVersion":"batch/v1"}`))
		case gets.Add(1) == 1:
			status(w, http.StatusInternalServerError)
		default:
			status(w, http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	cs, err := kubernetes.NewForConfig(kube.Instrument(&rest.Config{Host: srv.URL}, &recorder{}))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := kube.NewRunner(cs, "boopd", kube.WithPollInterval(10*time.Millisecond)).Delete(ctx, "run-1-0"); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if _, err := cs.BatchV1().Jobs("boopd").Get(ctx, "run-1-0", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("Get() err = %v, want not found", err)
	}

	type got struct {
		name   string
		code   int64
		status codes.Code
	}
	recorded := exp.GetSpans()
	spans := make([]got, 0, len(recorded))
	for _, s := range recorded {
		g := got{name: s.Name, status: s.Status.Code}
		for _, a := range s.Attributes {
			if a.Key == "http.response.status_code" {
				g.code = a.Value.AsInt64()
			}
		}
		spans = append(spans, g)
	}
	want := []got{
		{"kube delete jobs", http.StatusOK, codes.Unset},
		{"kube get jobs", http.StatusInternalServerError, codes.Error},
		{"kube get jobs", http.StatusNotFound, codes.Unset},
		{"kube get jobs", http.StatusNotFound, codes.Error},
	}
	if !slices.Equal(spans, want) {
		t.Errorf("spans = %+v\nwant    %+v", spans, want)
	}
}
