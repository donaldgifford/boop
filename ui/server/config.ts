import { type Env, loadConfig, type OidcConfig, readOidc, readServer, readSession, type ServerConfig, type SessionConfig, type Vars } from "@donaldgifford/ui-server/config";

// Config is the BFF's environment, validated once at start (DESIGN-0004
// § The UI). The chart sets every variable. The package reads what every
// UI has; the links are boop's own.
export interface Config extends ServerConfig, SessionConfig {
  oidc: OidcConfig;
  // links are the optional external links shown in the sidebar (INV-0005
  // OQ4). The UI knows nothing about what they point to.
  links: Link[];
}

export interface Link {
  label: string;
  url: string;
}

const maxLinks = 10;

// readConfig validates env, throwing a ConfigError that lists every
// missing or malformed variable. Changing keyLabel signs everyone out.
export function readConfig(vars: Vars): Config {
  return loadConfig(vars, (env) => ({
    ...readServer(env),
    ...readSession(env, { keyLabel: "boopd-ui session v1" }),
    oidc: readOidc(env),
    links: readLinks(env),
  }));
}

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function parseJSON(raw: string): unknown {
  try {
    return JSON.parse(raw) as unknown;
  } catch {
    return undefined;
  }
}

// readLinks reads UI_LINKS, a JSON array of {label, url}. Each URL must
// be https, since the browser follows it from the sidebar.
function readLinks(env: Env): Link[] {
  const v = env.optional("UI_LINKS");
  if (!v) {
    return [];
  }
  const parsed = parseJSON(v);
  if (!Array.isArray(parsed)) {
    env.problem('UI_LINKS must be a JSON array of {"label", "url"} objects');
    return [];
  }
  if (parsed.length > maxLinks) {
    env.problem(`UI_LINKS has ${parsed.length} entries, over the limit of ${maxLinks}`);
  }
  const links: Link[] = [];
  parsed.forEach((item: unknown, i) => {
    const n = i + 1;
    if (!isRecord(item) || typeof item.label !== "string" || !item.label.trim() || typeof item.url !== "string") {
      env.problem(`UI_LINKS entry ${n} needs a non-empty "label" and a "url"`);
      return;
    }
    let u: URL;
    try {
      u = new URL(item.url);
    } catch {
      env.problem(`UI_LINKS entry ${n} url must be an absolute https URL, got ${JSON.stringify(item.url)}`);
      return;
    }
    if (u.protocol !== "https:") {
      env.problem(`UI_LINKS entry ${n} url must be https, got ${JSON.stringify(item.url)}`);
      return;
    }
    links.push({ label: item.label.trim(), url: u.href });
  });
  return links;
}

// PublicConfig is /ui/config: display values for the browser, never a
// secret, key or upstream address.
export interface PublicConfig {
  issuer: string;
  public_url: string;
  session_ttl_seconds: number;
  links: Link[];
}

export function publicConfig(cfg: Config): PublicConfig {
  return {
    issuer: cfg.oidc.issuer.origin,
    public_url: cfg.publicUrl.origin,
    session_ttl_seconds: cfg.sessionTtlSeconds,
    links: cfg.links,
  };
}
