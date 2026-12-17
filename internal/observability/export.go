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
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// TraceSpansExported counts each pipeline's spans by outcome
// (DESIGN-0014 § Metrics).
const TraceSpansExported = "boopd_trace_spans_exported_total"

// Pipelines and export outcomes, the metric's labels.
const (
	PipelineTracing  = "tracing"
	PipelineLangfuse = "langfuse"

	ExportOK      = "ok"
	ExportFailed  = "failed"
	ExportDropped = "dropped"
)

// exportLogEvery bounds how often a failing exporter is logged.
const exportLogEvery = time.Minute

// NewBatchProcessor is a pipeline's span processor: the SDK's batch
// processor behind a bound of SpanQueueSize pending spans, with every
// span counted under boopd_trace_spans_exported_total. The bound is
// boopd's, not the SDK's, so a dropped span is counted when it is
// dropped; it never blocks the caller. A failed export is logged at
// most once a minute. mp and log may be nil.
func NewBatchProcessor(exp sdktrace.SpanExporter, pipeline string, mp metric.MeterProvider, log *slog.Logger) sdktrace.SpanProcessor {
	c := newExportCounter(pipeline, mp, log)
	ce := &countingExporter{SpanExporter: exp, counter: c}
	return &boundedProcessor{
		next:    sdktrace.NewBatchSpanProcessor(ce, sdktrace.WithMaxQueueSize(SpanQueueSize), sdktrace.WithExportTimeout(SpanExportTimeout)),
		counter: c,
	}
}

// exportCounter is one pipeline's counter, pending spans and failure
// log throttle.
type exportCounter struct {
	spans   metric.Int64Counter
	attrs   map[string]metric.AddOption
	pending atomic.Int64
	log     *slog.Logger

	mu         sync.Mutex
	lastLogged time.Time
	pipeline   string
}

func newExportCounter(pipeline string, mp metric.MeterProvider, log *slog.Logger) *exportCounter {
	c := &exportCounter{pipeline: pipeline, log: log, attrs: make(map[string]metric.AddOption, 3)}
	for _, o := range []string{ExportOK, ExportFailed, ExportDropped} {
		c.attrs[o] = metric.WithAttributeSet(attribute.NewSet(attribute.String("pipeline", pipeline), attribute.String("outcome", o)))
	}
	if mp != nil {
		// A failure to create the instrument leaves the no-op counter the
		// SDK returns with it: spans are still exported.
		c.spans, _ = mp.Meter(MeterName).Int64Counter(TraceSpansExported, //nolint:errcheck // see above
			metric.WithDescription("Spans each trace pipeline exported, failed to export, or dropped on a full queue."))
	}
	return c
}

func (c *exportCounter) add(ctx context.Context, outcome string, n int) {
	if c.spans != nil && n > 0 {
		c.spans.Add(ctx, int64(n), c.attrs[outcome])
	}
}

// failed logs err unless the pipeline logged one in the last minute.
func (c *exportCounter) failed(ctx context.Context, err error) {
	if c.log == nil {
		return
	}
	c.mu.Lock()
	now := time.Now()
	if now.Sub(c.lastLogged) < exportLogEvery {
		c.mu.Unlock()
		return
	}
	c.lastLogged = now
	c.mu.Unlock()
	c.log.WarnContext(ctx, "export spans; spans are dropped until it recovers", "pipeline", c.pipeline, "error", err)
}

// countingExporter counts each export's spans as ok or failed and
// releases them from the pending bound.
type countingExporter struct {
	sdktrace.SpanExporter
	counter *exportCounter
}

func (e *countingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	err := e.SpanExporter.ExportSpans(ctx, spans)
	e.counter.pending.Add(-int64(len(spans)))
	if err != nil {
		e.counter.add(ctx, ExportFailed, len(spans))
		e.counter.failed(ctx, err)
		return err
	}
	e.counter.add(ctx, ExportOK, len(spans))
	return nil
}

// boundedProcessor drops a sampled span once SpanQueueSize are pending
// export, counting it, and passes the rest to the batch processor.
type boundedProcessor struct {
	next    sdktrace.SpanProcessor
	counter *exportCounter
}

func (p *boundedProcessor) OnStart(ctx context.Context, s sdktrace.ReadWriteSpan) {
	p.next.OnStart(ctx, s)
}

func (p *boundedProcessor) OnEnd(s sdktrace.ReadOnlySpan) {
	if !s.SpanContext().IsSampled() {
		return
	}
	if p.counter.pending.Add(1) > SpanQueueSize {
		p.counter.pending.Add(-1)
		p.counter.add(context.Background(), ExportDropped, 1)
		return
	}
	p.next.OnEnd(s)
}

func (p *boundedProcessor) Shutdown(ctx context.Context) error   { return p.next.Shutdown(ctx) }
func (p *boundedProcessor) ForceFlush(ctx context.Context) error { return p.next.ForceFlush(ctx) }
