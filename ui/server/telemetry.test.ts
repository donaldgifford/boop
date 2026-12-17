import { afterAll, beforeAll, describe, expect, test } from "bun:test";

import { SpanKind } from "@opentelemetry/api";
import { type ExportResult, ExportResultCode } from "@opentelemetry/core";
import type { ReadableSpan, SpanExporter } from "@opentelemetry/sdk-trace";

import { discardLogger } from "./log";
import type { UpstreamFetch } from "./proxy";
import { samplerFromEnv, startTelemetry, TelemetryError } from "./telemetry";
import { type MockIssuer, startMockIssuer } from "./testing/mock-issuer";
import { harness } from "./testing/signin";

// recorder keeps what it exports; the SDK's InMemorySpanExporter drops
// its spans on shutdown, which is what flushes the batch.
function recorder(): SpanExporter & { spans: ReadableSpan[] } {
  const spans: ReadableSpan[] = [];
  return {
    spans,
    export(batch: ReadableSpan[], done: (result: ExportResult) => void) {
      spans.push(...batch);
      done({ code: ExportResultCode.SUCCESS });
    },
    shutdown: () => Promise.resolve(),
  };
}

const endpoint = { OTEL_EXPORTER_OTLP_ENDPOINT: "http://collector.example:4318" };

let issuer: MockIssuer;

beforeAll(async () => {
  issuer = await startMockIssuer();
});

afterAll(() => {
  issuer.stop();
});

describe("telemetry", () => {
  test("with no endpoint, no exporter is built", () => {
    let built = 0;
    const t = startTelemetry({}, { log: discardLogger, newExporter: () => (built++, recorder()) });
    expect(t.enabled).toBe(false);
    expect(built).toBe(0);
  });

  test("with grpc, which the BFF does not export, no exporter is built", () => {
    let built = 0;
    const t = startTelemetry(
      { ...endpoint, OTEL_EXPORTER_OTLP_PROTOCOL: "grpc" },
      { log: discardLogger, newExporter: () => (built++, recorder()) },
    );
    expect(t.enabled).toBe(false);
    expect(built).toBe(0);
  });

  test("a proxied /api call carries the BFF span's traceparent", async () => {
    const exporter = recorder();
    const t = startTelemetry({ ...endpoint, OTEL_TRACES_SAMPLER: "always_on" }, { log: discardLogger, newExporter: () => exporter });
    const sent: (string | null)[] = [];
    const upstreamFetch: UpstreamFetch = (_url, init) => {
      sent.push(new Headers(init.headers).get("traceparent"));
      return Promise.resolve(Response.json({ ok: true }));
    };
    try {
      const { browser } = harness(issuer, { upstreamFetch });
      // A caller's own trace context is not what reaches the API.
      const res = await browser.request("/api/v1/status?probe=1", {
        headers: { tracestate: "caller=1", baggage: "caller=1" },
      });
      expect(res.status).toBe(200);
    } finally {
      await t.shutdown();
    }

    expect(t.enabled).toBe(true);
    const server = exporter.spans.find((s) => s.kind === SpanKind.SERVER);
    expect(server).toBeDefined();
    if (!server) return;
    const { traceId, spanId } = server.spanContext();
    expect(sent).toEqual([`00-${traceId}-${spanId}-01`]);
    expect(server.name).toBe("GET /api/*");
    expect(server.resource.attributes["service.name"]).toBe("boopd-ui");
    // No header, cookie or query reaches the span.
    expect(server.attributes["url.full"]).toBe("https://boop.example.com/api/v1/status");
    expect(Object.keys(server.attributes).filter((k) => /header|cookie/.test(k))).toEqual([]);
  });
});

describe("samplerFromEnv", () => {
  test.each([
    ["always_on", "AlwaysOnSampler"],
    ["always_off", "AlwaysOffSampler"],
    ["traceidratio", "TraceIdRatioBased{0.1}"],
    ["parentbased_traceidratio", "ParentBased{root=TraceIdRatioBased{0.1}"],
    ["", "ParentBased{root=TraceIdRatioBased{0.1}"],
  ])("%s", (name, want) => {
    expect(samplerFromEnv({ OTEL_TRACES_SAMPLER: name }).toString()).toStartWith(want);
  });

  test("takes the ratio from OTEL_TRACES_SAMPLER_ARG", () => {
    expect(samplerFromEnv({ OTEL_TRACES_SAMPLER: "traceidratio", OTEL_TRACES_SAMPLER_ARG: "0.5" }).toString()).toBe(
      "TraceIdRatioBased{0.5}",
    );
  });

  test.each([
    [{ OTEL_TRACES_SAMPLER: "sometimes" }],
    [{ OTEL_TRACES_SAMPLER: "traceidratio", OTEL_TRACES_SAMPLER_ARG: "2" }],
    [{ OTEL_TRACES_SAMPLER: "traceidratio", OTEL_TRACES_SAMPLER_ARG: "half" }],
  ])("refuses %o", (env) => {
    expect(() => samplerFromEnv(env)).toThrow(TelemetryError);
  });
});
