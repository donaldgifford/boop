import { afterAll, beforeAll, expect, test } from "bun:test";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

import { discardLogger } from "@donaldgifford/ui-server/log";
import type { UpstreamFetch } from "@donaldgifford/ui-server/proxy";
import { Browser, type MockIssuer, signIn, startMockIssuer } from "@donaldgifford/ui-server/testing";

import { createApp } from "./app";
import { readConfig } from "./config";
import { validEnv } from "./testing/env";

// What boop adds to @donaldgifford/ui-server, and one run through all of
// it. The package tests its own modules.

const ours = "https://boop.example.com";
const sessionName = "__Host-boop_session";

let issuer: MockIssuer;
let dist: string;

beforeAll(async () => {
  issuer = await startMockIssuer({ clientId: "boopd-ui", apiAudience: "boopd-api" });
  dist = await mkdtemp(join(tmpdir(), "boopd-ui-"));
  await writeFile(join(dist, "index.html"), "<!doctype html><title>boop</title>");
});

afterAll(async () => {
  await issuer.stop();
  await rm(dist, { recursive: true, force: true });
});

function setup(env: Record<string, string> = {}) {
  const seen: { url: string; method: string; authorization: string | null }[] = [];
  const upstreamFetch: UpstreamFetch = async (url, init) => {
    seen.push({ url: url.toString(), method: init.method ?? "GET", authorization: new Headers(init.headers).get("authorization") });
    return Response.json({ ok: true });
  };
  const config = readConfig({ ...validEnv, OIDC_ISSUER: issuer.url.toString(), ...env });
  return { seen, browser: new Browser(createApp({ config, log: discardLogger, upstreamFetch, staticDir: dist }), ours) };
}

test("sign-in, a read, an action and sign-out", async () => {
  const { browser, seen } = setup();
  const page = await browser.request("/pulls?state=open");
  expect(page.headers.get("location")).toBe(`/auth/login?return_to=${encodeURIComponent("/pulls?state=open")}`);

  const { callback } = await signIn(issuer, browser, "/pulls?state=open");
  expect(callback.headers.get("location")).toBe("/pulls?state=open");
  expect(await (await browser.request("/pulls")).text()).toContain("<title>boop</title>");

  expect((await browser.request("/api/v1/me")).status).toBe(200);
  const action = { method: "POST", headers: { origin: ours } };
  expect((await browser.request("/api/v1/repositories/42/recheck", action)).status).toBe(200);
  expect((await browser.request("/api/v1/repositories/42/rescan", action)).status).toBe(200);
  expect((await browser.request("/api/v1/repositories/42", action)).status).toBe(403);
  expect(seen.map(({ method, url }) => `${method} ${url}`)).toEqual([
    "GET http://boopd-api/api/v1/me",
    "POST http://boopd-api/api/v1/repositories/42/recheck",
    "POST http://boopd-api/api/v1/repositories/42/rescan",
  ]);
  for (const { authorization } of seen) {
    expect(authorization).toMatch(/^Bearer \S+$/);
  }

  const out = await browser.request("/auth/logout", { method: "POST", headers: { origin: ours } });
  const to = new URL(out.headers.get("location") ?? "");
  expect(to.origin).toBe(issuer.url.origin);
  expect(to.searchParams.get("id_token_hint")).toBeTruthy();
  expect(browser.cookie(sessionName)).toBeUndefined();
});

// Sealed by boopd-ui before it moved to the package, with testKey; it ends
// in 2100. If this fails, a deploy signs everyone out.
test("a session from before the package still opens", async () => {
  const { browser, seen } = setup();
  browser.jar.set(
    sessionName,
    "eyJhbGciOiJkaXIiLCJlbmMiOiJBMjU2R0NNIn0..FZSVm4NbuQ_0LzIo.MsKaljZKuATvXTLLXcYItFEPQcCYkaUGpQ7f8gNu_pvHdRHkkzkonY8x4wGQfa46U9WJ_XqF7hOn384gmDy-yQjnlVf2AR5r9S2mY5ORDxI3vAI777ap8Bcrjr1zU9cIQgvBdl3tjda4fMmdlMUYx8jAGzNhhpHlle_MQwWO_CrTCXWnXJtypdIfl2ZWz_PQPNaNnIScg-STivdb3Pyl835PwTdg3kmvl5WQRsyoY6bjw0JjsY8oUUWfW2esaF2S46SqHVqVgl-Fv3vLl-IZOAMTkroNno2EBNLPUsMijsqdtBgHDtXKM3EX7jIwCidCEvG9PBZc9L6w9MiG4ZeXleDFDaVV.dlm031cqIGsuPBs5sT8Rlg",
  );
  expect((await browser.request("/pulls")).status).toBe(200);
  await browser.request("/api/v1/me");
  expect(seen[0]?.authorization).toBe("Bearer access-from-the-old-release");
});

test("a script's own Bearer goes through untouched, without a session", async () => {
  const { browser, seen } = setup();
  const res = await browser.request("/api/v1/repositories", { headers: { authorization: "Bearer from-a-script" } });
  expect(res.status).toBe(200);
  expect(seen[0]?.authorization).toBe("Bearer from-a-script");
});

test("the status page and its data need no session", async () => {
  const { browser, seen } = setup();
  expect((await browser.request("/status")).status).toBe(200);
  expect((await browser.request("/api/v1/status")).status).toBe(200);
  expect(seen[0]?.authorization).toBeNull();
});

test("/ui/config is display-safe and carries the links", async () => {
  const res = await setup({ OIDC_ISSUER: validEnv.OIDC_ISSUER, UI_LINKS: '[{"label":"Grafana","url":"https://grafana.example.com/d/boop"}]' }).browser.request("/ui/config");
  expect(await res.json()).toEqual({
    issuer: "https://idp.example.com",
    public_url: ours,
    session_ttl_seconds: 28800,
    links: [{ label: "Grafana", url: "https://grafana.example.com/d/boop" }],
  });
});
