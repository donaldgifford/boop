import { context, propagation, trace } from "@opentelemetry/api";
import { AsyncLocalStorageContextManager } from "@opentelemetry/context-async-hooks";
import { CompositePropagator, W3CBaggagePropagator, W3CTraceContextPropagator } from "@opentelemetry/core";
import { OTLPTraceExporter } from "@opentelemetry/exporter-trace-otlp-proto";
import { detectResources, envDetector, resourceFromAttributes } from "@opentelemetry/resources";
import {
  AlwaysOffSampler,
  AlwaysOnSampler,
  BatchSpanProcessor,
  ParentBasedSampler,
  type Sampler,
  type SpanExporter,
  TraceIdRatioBasedSampler,
  TracerProvider,
} from "@opentelemetry/sdk-trace";

import { jsonLogger, type Logger } from "./log";

// The BFF traces under boopd's telemetry.tracing values, which the chart
// passes as OTEL_* variables (DESIGN-0014 § The UI's BFF). The OTLP
// exporter reads its endpoint, headers and certificates from the
// environment itself; the resource reads OTEL_RESOURCE_ATTRIBUTES and
// OTEL_SERVICE_NAME. The sampler is built here: the SDK no longer reads
// OTEL_TRACES_SAMPLER.

export const serviceName = "boopd-ui";

// The BFF ships the OTLP/HTTP protobuf exporter only.
const httpProtobuf = "http/protobuf";

// The defaults boopd.hcl has (DESIGN-0014 OQ9).
const defaultSampler = "parentbased_traceidratio";
const defaultSamplerArg = 0.1;

export type TelemetryEnv = Record<string, string | undefined>;

export interface Telemetry {
  // enabled is false when there is no endpoint and nothing is exported.
  readonly enabled: boolean;
  // shutdown flushes buffered spans and unregisters the globals.
  shutdown(): Promise<void>;
}

export interface TelemetryDeps {
  log?: Logger;
  // newExporter builds the span exporter, the OTLP one by default.
  newExporter?: () => SpanExporter;
}

// TelemetryError is a tracing setting the BFF cannot run with.
export class TelemetryError extends Error {
  override name = "TelemetryError";
}

const disabled: Telemetry = { enabled: false, shutdown: () => Promise.resolve() };

// startTelemetry registers the global tracer provider, context manager
// and propagator from env. Without OTEL_EXPORTER_OTLP_ENDPOINT (or its
// traces variant), or with a protocol other than http/protobuf, nothing
// is registered and no exporter is built.
export function startTelemetry(
  env: TelemetryEnv,
  { log = jsonLogger, newExporter = () => new OTLPTraceExporter() }: TelemetryDeps = {},
): Telemetry {
  if (!env.OTEL_EXPORTER_OTLP_ENDPOINT && !env.OTEL_EXPORTER_OTLP_TRACES_ENDPOINT) {
    return disabled;
  }
  const protocol = env.OTEL_EXPORTER_OTLP_TRACES_PROTOCOL || env.OTEL_EXPORTER_OTLP_PROTOCOL || httpProtobuf;
  if (protocol !== httpProtobuf) {
    // Tracing is optional: the UI serves on with it off.
    log("warn", "tracing off: the BFF exports http/protobuf only", { protocol });
    return disabled;
  }

  const contextManager = new AsyncLocalStorageContextManager().enable();
  context.setGlobalContextManager(contextManager);
  propagation.setGlobalPropagator(
    new CompositePropagator({ propagators: [new W3CTraceContextPropagator(), new W3CBaggagePropagator()] }),
  );
  const provider = new TracerProvider({
    resource: resourceFromAttributes({ "service.name": serviceName }).merge(detectResources({ detectors: [envDetector] })),
    sampler: samplerFromEnv(env),
    spanProcessors: [new BatchSpanProcessor({ exporter: newExporter() })],
  });
  trace.setGlobalTracerProvider(provider);
  log("info", "tracing on", { protocol });

  return {
    enabled: true,
    async shutdown() {
      try {
        await provider.shutdown();
      } finally {
        trace.disable();
        propagation.disable();
        context.disable();
      }
    },
  };
}

// samplerFromEnv builds the sampler OTEL_TRACES_SAMPLER and
// OTEL_TRACES_SAMPLER_ARG name, with the names boopd.hcl accepts.
export function samplerFromEnv(env: TelemetryEnv): Sampler {
  const name = env.OTEL_TRACES_SAMPLER || defaultSampler;
  const ratio = () => new TraceIdRatioBasedSampler(samplerArg(env.OTEL_TRACES_SAMPLER_ARG));
  switch (name) {
    case "always_on":
      return new AlwaysOnSampler();
    case "always_off":
      return new AlwaysOffSampler();
    case "traceidratio":
      return ratio();
    case "parentbased_always_on":
      return new ParentBasedSampler({ root: new AlwaysOnSampler() });
    case "parentbased_always_off":
      return new ParentBasedSampler({ root: new AlwaysOffSampler() });
    case "parentbased_traceidratio":
      return new ParentBasedSampler({ root: ratio() });
    default:
      throw new TelemetryError(`OTEL_TRACES_SAMPLER ${name}: unknown sampler`);
  }
}

function samplerArg(raw: string | undefined): number {
  if (raw === undefined || raw === "") {
    return defaultSamplerArg;
  }
  const arg = Number(raw);
  if (!Number.isFinite(arg) || arg < 0 || arg > 1) {
    throw new TelemetryError(`OTEL_TRACES_SAMPLER_ARG ${raw}: want a ratio from 0 to 1`);
  }
  return arg;
}
