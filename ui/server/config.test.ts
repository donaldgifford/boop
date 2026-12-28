import { describe, expect, test } from "bun:test";

import { ConfigError } from "@donaldgifford/ui-server/config";

import { publicConfig, readConfig } from "./config";
import { testKey as key, validEnv } from "./testing/env";

function problems(env: Record<string, string | undefined>): readonly string[] {
  try {
    readConfig(env);
  } catch (e) {
    if (e instanceof ConfigError) {
      return e.problems;
    }
    throw e;
  }
  return [];
}

describe("readConfig", () => {
  test("every problem is reported at once, boop's own with the package's", () => {
    const got = problems({ UI_LINKS: "{}" });
    for (const name of ["OIDC_ISSUER", "OIDC_CLIENT_ID", "OIDC_CLIENT_SECRET", "API_UPSTREAM", "PUBLIC_URL", "UI_SESSION_KEYS", "UI_LINKS"]) {
      expect(got.some((p) => p.startsWith(name))).toBe(true);
    }
  });

  test("UI_LINKS is an optional array of https links", () => {
    const links = '[{"label":"Grafana","url":"https://grafana.example.com/d/boop"},{"label":"Temporal","url":"https://temporal.example.com"}]';
    expect(readConfig({ ...validEnv, UI_LINKS: links }).links).toEqual([
      { label: "Grafana", url: "https://grafana.example.com/d/boop" },
      { label: "Temporal", url: "https://temporal.example.com/" },
    ]);
    expect(readConfig({ ...validEnv, UI_LINKS: "" }).links).toEqual([]);
    expect(problems({ ...validEnv, UI_LINKS: '{"label":"x"}' })).toEqual(['UI_LINKS must be a JSON array of {"label", "url"} objects']);
    expect(problems({ ...validEnv, UI_LINKS: '[{"label":"x","url":"http://x.example.com"}]' })).toEqual([
      'UI_LINKS entry 1 url must be https, got "http://x.example.com"',
    ]);
    expect(problems({ ...validEnv, UI_LINKS: '[{"label":"x","url":"javascript:alert(1)"}]' })).toHaveLength(1);
    expect(problems({ ...validEnv, UI_LINKS: '[{"url":"https://x.example.com"}]' })).toEqual(['UI_LINKS entry 1 needs a non-empty "label" and a "url"']);
  });
});

describe("publicConfig", () => {
  test("holds no secret, key, client or upstream", () => {
    const out = JSON.stringify(publicConfig(readConfig(validEnv)));
    for (const secret of ["client-secret", key, "boopd-api", "boopd-ui"]) {
      expect(out).not.toContain(secret);
    }
  });

  test("carries the links", () => {
    const cfg = readConfig({ ...validEnv, UI_LINKS: '[{"label":"Docs","url":"https://docs.example.com/boop/"}]' });
    expect(publicConfig(cfg).links).toEqual([{ label: "Docs", url: "https://docs.example.com/boop/" }]);
  });
});
