// Text boopd did not write (DESIGN-0013 § Text that boopd did not write):
// advisory summaries and URLs, imported finding titles, a model's
// statements. It is rendered as text nodes only (the ESLint ban list
// has no Markdown renderer and no dangerouslySetInnerHTML), a URL is a
// link only when it is https, and every string is cut at a cap so a row
// never grows for it.
import { IconExternalLink } from "@tabler/icons-react";

// The caps the UI cuts at, whatever the API sends.
export const TITLE_CAP = 300;
export const SUMMARY_CAP = 2000;
export const URL_CAP = 2048;
export const URLS_SHOWN = 20;

// clip cuts s at max characters, ending with an ellipsis.
export function clip(s: string, max: number): string {
  return s.length > max ? `${s.slice(0, Math.max(0, max - 1))}…` : s;
}

// httpsURL is raw as a URL when its scheme is https, else undefined: no
// javascript:, data:, http: or relative URL becomes a link.
export function httpsURL(raw: string): URL | undefined {
  if (raw.length > URL_CAP) return undefined;
  try {
    const u = new URL(raw);
    return u.protocol === "https:" && u.hostname !== "" ? u : undefined;
  } catch {
    return undefined;
  }
}

// ExternalLink is an https URL as a link to a new tab, its host as the
// text; anything else renders nothing.
export function ExternalLink({ href }: { href: string }) {
  const u = httpsURL(href);
  if (!u) return null;
  return (
    <a href={u.href} target="_blank" rel="noopener noreferrer" title={clip(u.href, 200)} className="inline-flex items-center gap-1 font-mono text-xs underline-offset-2 hover:underline">
      {u.host}
      <IconExternalLink aria-hidden="true" className="size-3" />
      <span className="sr-only"> (opens in a new tab)</span>
    </a>
  );
}

// ExternalLinks are a list's https URLs, deduplicated, at most URLS_SHOWN.
export function ExternalLinks({ urls }: { urls: readonly string[] }) {
  const seen = new Set<string>();
  const good = urls
    .map(httpsURL)
    .filter((u): u is URL => u !== undefined && !seen.has(u.href) && Boolean(seen.add(u.href)))
    .slice(0, URLS_SHOWN);
  if (good.length === 0) return <span className="text-muted-foreground">—</span>;
  return (
    <ul className="grid gap-1">
      {good.map((u) => (
        <li key={u.href}>
          <ExternalLink href={u.href} />
        </li>
      ))}
    </ul>
  );
}

// UntrustedText is a string from outside as one text node, cut at max,
// keeping its line breaks.
export function UntrustedText({ text, max = SUMMARY_CAP, className }: { text: string; max?: number; className?: string }) {
  return <p className={`m-0 whitespace-pre-wrap break-words ${className ?? ""}`}>{clip(text, max)}</p>;
}
