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

package observability

import (
	"context"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
)

// HTTPHandler wraps an application handler, never a health or metrics
// one, in a server span per request (DESIGN-0014 § What is
// instrumented). The span is named by the route that served the
// request, r.Pattern as the ServeMux set it, not by the path, so IDs in
// paths do not become span names; operation names it when no route
// matched. Spans go to the global tracer provider, a no-op one with
// tracing off. otelhttp's own metrics are off: boopd keeps its metric
// set.
func HTTPHandler(h http.Handler, operation string, opts ...otelhttp.Option) http.Handler {
	o := append([]otelhttp.Option{
		otelhttp.WithMeterProvider(metricnoop.NewMeterProvider()),
		otelhttp.WithSpanNameFormatter(routeName),
	}, opts...)
	return otelhttp.NewHandler(h, operation, o...)
}

func routeName(operation string, r *http.Request) string {
	if r.Pattern != "" {
		return r.Pattern
	}
	return operation
}

// TraceParent is the W3C traceparent of ctx's span, for a signal
// payload whose workflow links the request (DESIGN-0014 § One trace per
// unit of work); empty when ctx has no valid span, as with tracing off.
func TraceParent(ctx context.Context) string {
	carrier := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, carrier)
	return carrier.Get("traceparent")
}

// HTTPTransport wraps an outbound transport in a client span per
// request, with the propagation headers. nil wraps
// http.DefaultTransport. otelhttp records the method, URL and status,
// never a header, so a token or key sent as one stays out of the span.
func HTTPTransport(base http.RoundTripper, opts ...otelhttp.Option) http.RoundTripper {
	o := append([]otelhttp.Option{otelhttp.WithMeterProvider(metricnoop.NewMeterProvider())}, opts...)
	return otelhttp.NewTransport(base, o...)
}
