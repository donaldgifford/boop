// What an update fixes and introduces (DESIGN-0009, DESIGN-0013 § Pull
// requests list): boop's rows over the proposed SeverityCounts.
import { Badge } from "@donaldgifford/design-system/components/badge";
import { IconAlertTriangle } from "@tabler/icons-react";
import { Link } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { SeverityCounts, type SeverityTally, tally } from "./proposed/SeverityCounts";

type Counts = Schemas["EffectCounts"];
type Update = Schemas["Update"];

// severityTally is the API's counts as SeverityCounts takes them.
export function severityTally(c: Counts | undefined): SeverityTally {
  if (!c) return {};
  return { critical: c.critical, high: c.high, medium: c.medium, low: c.low, unknown: c.unknown };
}

// IMAGE_DATASOURCES are Renovate's datasources whose updates are images,
// which a purl match cannot see into (DESIGN-0009 § Limits).
const IMAGE_DATASOURCES = new Set(["docker", "oci"]);

const isImage = (u: Pick<Update, "datasource" | "purl_from">) => IMAGE_DATASOURCES.has(u.datasource) || /^pkg:(docker|oci)\//.test(u.purl_from ?? "");

// unknownReason says why an effect is unknown, from the updates it is
// of: no updates known, a side with no purl, an image, or not matched yet
// (DESIGN-0009 § Waiting updates, § Limits).
export function unknownReason(updates: readonly Update[]): string {
  if (updates.length === 0) return "boopd knows this branch only from the dashboard's text, not from Renovate's report, so it has no updates to match";
  const u = updates.find((x) => x.effect?.state === "unknown") ?? updates[0];
  if (!u) return "not matched yet";
  if (isImage(u)) return "an image update: a package URL match cannot see the packages inside an image";
  if (!u.purl_from || !u.purl_to) return `no package URL for a ${u.datasource} package, so there is nothing to match`;
  return "not matched against the vulnerability database yet";
}

// FixesProps is an effect as the API gives it: the counts, and whether
// they are all there is to know.
export interface FixesProps {
  fixes: Counts | undefined;
  unknown: boolean;
  // reason is why the effect is unknown, shown on hover and to a screen
  // reader.
  reason?: string | undefined;
  // empty is shown for a known effect that fixes nothing; nothing by
  // default.
  empty?: string | undefined;
}

// Fixes is what an update fixes: the counts, empty when it fixes nothing,
// and a "?" with its reason when the effect is unknown. An unknown effect
// is never shown as a zero: the counts it has are a floor, marked "+?".
export function Fixes({ fixes, unknown, reason, empty }: FixesProps) {
  const counts = severityTally(fixes);
  if (!unknown) return <SeverityCounts counts={counts} empty={empty} />;
  const why = `Unknown: ${reason ?? "not matched yet"}`;
  const some = tally(counts).long !== "";
  return (
    <span className="inline-flex items-center gap-1.5">
      {some ? <SeverityCounts counts={counts} /> : null}
      <span title={why} className="cursor-help font-mono text-xs text-muted-foreground">
        <span aria-hidden="true">{some ? "+?" : "?"}</span>
        <span className="sr-only">{why}</span>
      </span>
    </span>
  );
}

// Introduces is the warning mark for an update that would bring in an
// advisory; nothing when it brings none.
export function Introduces({ introduces }: { introduces: Counts | undefined }) {
  if (!introduces || introduces.total === 0) return null;
  const { short, long } = tally(severityTally(introduces));
  return (
    <Badge variant="warning" title={`Introduces ${long}`}>
      <IconAlertTriangle aria-hidden="true" className="size-3" />
      <span aria-hidden="true">{short}</span>
      <span className="sr-only">Introduces {long}</span>
    </Badge>
  );
}

// prEffect is a pull request's effect: its counts, and unknown when any
// of its updates is unknown or none is known.
export function prEffect(pr: Pick<Schemas["PullRequest"], "fixes" | "introduces" | "updates">): FixesProps & { introduces: Counts | undefined } {
  const unknown = pr.updates.length === 0 || pr.updates.some((u) => u.effect?.state !== "known");
  return { fixes: pr.fixes, introduces: pr.introduces, unknown, reason: unknown ? unknownReason(pr.updates) : undefined };
}

// ITEM_UNKNOWN is why a held branch's effect is unknown: an item carries
// no updates of its own to say which.
const ITEM_UNKNOWN = "Renovate's report did not list this branch's updates, or one of them is not matched against the vulnerability database yet";

// itemEffect is a dashboard item's effect; an item boopd knows only from
// the dashboard's text has none and is unknown.
export function itemEffect(it: Pick<Schemas["DashboardItem"], "effect" | "branch">): FixesProps & { introduces: Counts | undefined } {
  const e = it.effect;
  const unknown = !e || e.state !== "known";
  return {
    fixes: e?.fixes,
    introduces: e?.introduces,
    unknown,
    reason: unknown ? (it.branch === "" ? "a dashboard-wide box acts on no branch" : ITEM_UNKNOWN) : undefined,
  };
}

// BUCKETS are a finding's buckets in the API's order, each with what it
// means (DESIGN-0009 § Buckets for a finding).
export const BUCKETS: readonly { key: string; label: string; description: string }[] = [
  { key: "fixed-by-open-pr", label: "Fixed by an open pull request", description: "an update with an open pull request fixes it" },
  { key: "fixed-by-waiting-update", label: "Fixed by a waiting update", description: "an update waiting on the Dependency Dashboard fixes it" },
  { key: "fix-not-proposed", label: "Fix not proposed", description: "a fixed version exists, but no update proposes it" },
  { key: "no-fix", label: "No fix", description: "no fixed version is known" },
];

export const bucketLabel = (key: string) => BUCKETS.find((b) => b.key === key)?.label ?? key;

// FixedBy is where a finding's fix is: its pull request's Security tab,
// or the repository's waiting items for a held branch; nothing for the
// other buckets.
export function FixedBy({ f }: { f: Pick<Schemas["Finding"], "repo_id" | "fixed_by"> }) {
  const by = f.fixed_by;
  if (!by || !f.repo_id) return null;
  const repo = String(f.repo_id);
  if (by.pr_number)
    return (
      <Link to="/pulls/$repo/$number" params={{ repo, number: String(by.pr_number) }} search={{ tab: "security" }} className="font-mono text-xs underline-offset-2 hover:underline">
        fixed by #{by.pr_number}
      </Link>
    );
  return (
    <Link to="/repositories/$id" params={{ id: repo }} search={{ tab: "waiting" }} className="font-mono text-xs underline-offset-2 hover:underline" title={by.branch}>
      fixed by waiting {by.branch}
    </Link>
  );
}
