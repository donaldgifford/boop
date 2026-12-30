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

package kube

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/embedded"
	"k8s.io/client-go/rest"

	"github.com/donaldgifford/boop/internal/observability"
)

// RequestRecorder counts API server requests. Phase 6's metrics registry
// implements it as boopd_kube_requests_total{verb,resource,code}.
type RequestRecorder interface {
	RecordRequest(verb, resource, code string)
}

// Instrument returns a copy of cfg whose transport reports every request
// to rec. code is the HTTP status, or "error" when no response arrived.
// Each request is also a client span (DESIGN-0014), named by verb and
// resource as the metric is, on the global tracer provider. A 404 the
// caller asked for with expectNotFound is not that span's error.
func Instrument(cfg *rest.Config, rec RequestRecorder) *rest.Config {
	out := rest.CopyConfig(cfg)
	prev := out.WrapTransport
	out.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if prev != nil {
			rt = prev(rt)
		}
		return observability.HTTPTransport(&instrumented{base: rt, rec: rec},
			otelhttp.WithSpanNameFormatter(spanName), otelhttp.WithTracerProvider(expectingProvider{}))
	}
	return out
}

type expectNotFoundKey struct{}

// expectNotFound marks ctx's requests as ones a 404 answers correctly,
// as the poll after a delete is: their spans keep the status code and
// leave the status unset. Any other failure is still the span's error.
func expectNotFound(ctx context.Context) context.Context {
	return context.WithValue(ctx, expectNotFoundKey{}, true)
}

// expectingProvider is the global tracer provider, read at each span's
// start, whose spans honour expectNotFound. otelhttp sets a client
// span's status itself and has no option for it, so the span is
// wrapped.
type expectingProvider struct{ embedded.TracerProvider }

func (expectingProvider) Tracer(name string, opts ...trace.TracerOption) trace.Tracer {
	return expectingTracer{name: name, opts: opts}
}

type expectingTracer struct {
	embedded.Tracer

	name string
	opts []trace.TracerOption
}

func (t expectingTracer) Start(
	ctx context.Context, name string, opts ...trace.SpanStartOption,
) (context.Context, trace.Span) {
	ctx, span := otel.GetTracerProvider().Tracer(t.name, t.opts...).Start(ctx, name, opts...)
	if ctx.Value(expectNotFoundKey{}) == nil {
		return ctx, span
	}
	return ctx, &expectingSpan{Span: span}
}

// expectingSpan drops the error status that follows a 404 response.
type expectingSpan struct {
	trace.Span

	notFound bool
}

func (s *expectingSpan) SetAttributes(kv ...attribute.KeyValue) {
	for _, a := range kv {
		if a.Key == "http.response.status_code" {
			s.notFound = a.Value.AsInt64() == http.StatusNotFound
		}
	}
	s.Span.SetAttributes(kv...)
}

func (s *expectingSpan) SetStatus(code codes.Code, description string) {
	if s.notFound && code == codes.Error {
		return
	}
	s.Span.SetStatus(code, description)
}

// spanName is "kube <verb> <resource>", say "kube create jobs".
func spanName(_ string, req *http.Request) string {
	verb, resource := classify(req)
	return "kube " + verb + " " + resource
}

type instrumented struct {
	base http.RoundTripper
	rec  RequestRecorder
}

func (t *instrumented) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	code := "error"
	if resp != nil {
		code = strconv.Itoa(resp.StatusCode)
	}
	verb, resource := classify(req)
	t.rec.RecordRequest(verb, resource, code)
	return resp, err
}

// classify maps a request to the Kubernetes verb and resource, with the
// subresource appended ("pods/log"). It reads the path shape only:
// /api/v1/... or /apis/<group>/<version>/..., namespaced or not.
func classify(req *http.Request) (verb, resource string) {
	segs := strings.Split(strings.Trim(req.URL.Path, "/"), "/")
	switch {
	case len(segs) >= 2 && segs[0] == "api":
		segs = segs[2:]
	case len(segs) >= 3 && segs[0] == "apis":
		segs = segs[3:]
	default:
		return strings.ToLower(req.Method), "other"
	}
	if len(segs) >= 3 && segs[0] == "namespaces" {
		segs = segs[2:]
	}
	if len(segs) == 0 {
		return strings.ToLower(req.Method), "other"
	}
	resource = segs[0]
	named := len(segs) >= 2
	if len(segs) >= 3 {
		resource += "/" + segs[2]
	}
	return verbOf(req, named), resource
}

func verbOf(req *http.Request, named bool) string {
	switch req.Method {
	case http.MethodGet:
		switch {
		case req.URL.Query().Get("watch") == "true":
			return "watch"
		case named:
			return "get"
		default:
			return "list"
		}
	case http.MethodPost:
		return "create"
	case http.MethodPut:
		return "update"
	case http.MethodPatch:
		return "patch"
	case http.MethodDelete:
		if named {
			return "delete"
		}
		return "deletecollection"
	default:
		return strings.ToLower(req.Method)
	}
}
