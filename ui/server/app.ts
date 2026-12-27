import { fileURLToPath } from "node:url";

import { mountHealth, upstreamCheck } from "@donaldgifford/ui-server/health";
import { jsonLogger, type Logger } from "@donaldgifford/ui-server/log";
import { createSignIn } from "@donaldgifford/ui-server/oidc";
import { mountProxy, type UpstreamFetch } from "@donaldgifford/ui-server/proxy";
import { mountStatic, securityHeaders } from "@donaldgifford/ui-server/static";
import { injectTraceContext, tracing } from "@donaldgifford/ui-server/telemetry";
import { Hono } from "hono";

import { type Config, publicConfig } from "./config";
import { publicReads, writes } from "./operations";

export interface AppDeps {
  config: Config;
  log?: Logger;
  // upstreamFetch stands in for fetch to the API, in tests.
  upstreamFetch?: UpstreamFetch;
  // staticDir is the SPA build, ui/dist by default.
  staticDir?: string;
}

const defaultStaticDir = fileURLToPath(new URL("../dist", import.meta.url));

// createApp builds the BFF; main.ts binds it to a port. The order matters:
// tracing sees every request, and the static files are the catch-all.
export function createApp({ config, log = jsonLogger, upstreamFetch, staticDir = defaultStaticDir }: AppDeps): Hono {
  const app = new Hono();
  const stub = upstreamFetch ? { fetch: upstreamFetch } : {};
  // Changing the cookie names signs everyone out.
  const signIn = createSignIn({ config, log, cookies: { session: "boop_session", login: "boop_login" } });

  app.use(tracing());
  app.use(securityHeaders());
  mountHealth(app, { log, checks: { issuer: signIn.ready, upstream: upstreamCheck(config.apiUpstream, { log, ...stub }) } });
  app.get("/ui/config", (c) => c.json(publicConfig(config)));
  signIn.mount(app);
  mountProxy(app, {
    log,
    upstream: config.apiUpstream,
    origins: [config.publicUrl.origin],
    token: signIn.token,
    writes,
    publicReads,
    // Scripts read the API through the UI with their own token.
    callerBearer: true,
    propagate: injectTraceContext,
    ...stub,
  });
  mountStatic(app, { dir: staticDir, signIn, publicPaths: ["/status"] });
  return app;
}
