import { createApp } from "./app";
import { type Config, ConfigError, loadConfig } from "./config";
import { jsonLogger } from "./log";
import { startTelemetry, type Telemetry, TelemetryError } from "./telemetry";

// shutdownFlushMs bounds the span flush on SIGTERM, well inside the
// pod's grace period.
const shutdownFlushMs = 5000;

function main(): void {
  let config: Config;
  let telemetry: Telemetry;
  try {
    config = loadConfig(process.env);
    telemetry = startTelemetry(process.env);
  } catch (e) {
    if (e instanceof ConfigError) {
      jsonLogger("error", "invalid configuration", { problems: e.problems });
      process.exit(1);
    }
    if (e instanceof TelemetryError) {
      jsonLogger("error", "invalid tracing configuration", { error: e.message });
      process.exit(1);
    }
    throw e;
  }
  const server = Bun.serve({ port: config.port, fetch: createApp({ config }).fetch });
  jsonLogger("info", "boopd-ui listening", { port: config.port });

  const stop = async (signal: string) => {
    jsonLogger("info", "boopd-ui stopping", { signal });
    await server.stop();
    const timeout = new Promise<void>((resolve) => setTimeout(resolve, shutdownFlushMs));
    await Promise.race([telemetry.shutdown(), timeout]).catch((err: unknown) => {
      jsonLogger("warn", "span flush failed", { error: String(err) });
    });
    process.exit(0);
  };
  process.once("SIGTERM", () => void stop("SIGTERM"));
  process.once("SIGINT", () => void stop("SIGINT"));
}

main();
