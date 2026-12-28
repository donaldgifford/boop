import { ConfigError } from "@donaldgifford/ui-server/config";
import { jsonLogger as log } from "@donaldgifford/ui-server/log";
import { startTelemetry, type Telemetry } from "@donaldgifford/ui-server/telemetry";

import { createApp } from "./app";
import { type Config, readConfig } from "./config";

function main(): void {
  let config: Config;
  let telemetry: Telemetry;
  try {
    config = readConfig(process.env);
    // The default boopd.hcl has (DESIGN-0014 OQ9).
    telemetry = startTelemetry(process.env, { serviceName: "boopd-ui", log, defaultSampler: { name: "parentbased_traceidratio", ratio: 0.1 } });
  } catch (e) {
    if (e instanceof ConfigError) {
      log("error", "invalid configuration", { problems: e.problems });
      process.exit(1);
    }
    throw e;
  }
  const server = Bun.serve({ port: config.port, fetch: createApp({ config, log }).fetch });
  log("info", "boopd-ui listening", { port: config.port });

  const stop = async (signal: string) => {
    log("info", "boopd-ui stopping", { signal });
    await server.stop();
    await telemetry.shutdown();
    process.exit(0);
  };
  process.once("SIGTERM", () => void stop("SIGTERM"));
  process.once("SIGINT", () => void stop("SIGINT"));
}

main();
