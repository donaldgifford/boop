// What an update fixes and introduces (DESIGN-0009, DESIGN-0013 § Pull
// requests list): boop's rows over the package's SeverityCounts.
import { SeverityCounts, type SeverityTally, tally } from "@donaldgifford/design-system/blocks/severity-counts";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { IconAlertTriangle, IconBox } from "@tabler/icons-react";
import { Link } from "@tanstack/react-router";

import type { Schemas } from "../api/client";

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

// isImageEffect reports whether an effect is an image's (DESIGN-0012):
// the API marks it with subject "image".
export const isImageEffect = (e: Pick<Schemas["UpdateEffect"], "subject"> | undefined): boolean => e?.subject === "image";

// IMAGE_REASONS are the API's unknown_reason values (DESIGN-0012 § When
// the effect is unknown), each as words.
const IMAGE_REASONS: Readonly<Record<string, string>> = {
  pending: "a scan or match is still running",
  "registry-denied": "the registry is not in the allowlist",
  unauthorized: "the registry refused the credential, or there is none",
  "not-found": "the tag or digest does not exist",
  "not-an-image": "it is not an image (a Helm chart or other artifact under the docker datasource)",
  "no-reference": "the report gives neither a tag nor a digest",
  "rate-limited": "the registry answered 429 and is asked again later",
  "too-large": "the image is over max_image_size",
  "no-platform": "the image has no manifest for a configured platform",
  empty: "no packages were found in the image, so nothing could be read from it",
  failed: "the image scan failed; its scan record has the detail",
};

// imageReason is an unknown_reason in words; an open-enum value boop
// does not know yet is shown as the API gave it.
export function imageReason(code: string): string {
  return `an image update: ${Object.hasOwn(IMAGE_REASONS, code) ? (IMAGE_REASONS[code] ?? code) : code.slice(0, 80)}`;
}

// updateReason is why one update's effect is unknown: the API's
// unknown_reason where it gives one (image effects on), else what can be
// read from the update itself.
function updateReason(u: Update): string {
  const code = u.effect?.unknown_reason;
  if (code) return imageReason(code);
  if (isImageEffect(u.effect)) return "an image update: not matched yet";
  if (isImage(u)) return "an image update: a package URL match cannot see the packages inside an image";
  if (!u.purl_from || !u.purl_to) return `no package URL for a ${u.datasource} package, so there is nothing to match`;
  return "not matched against the vulnerability database yet";
}

// unknownReason says why an effect is unknown, from the updates it is
// of: no updates known, the API's reason for an image, an image with
// image effects off, a side with no purl, or not matched yet
// (DESIGN-0009 § Waiting updates, § Limits; DESIGN-0012).
export function unknownReason(updates: readonly Update[]): string {
  if (updates.length === 0) return "boopd knows this branch only from the dashboard's text, not from Renovate's report, so it has no updates to match";
  const u = updates.find((x) => x.effect?.state === "unknown" && x.effect.unknown_reason) ?? updates.find((x) => x.effect?.state === "unknown") ?? updates[0];
  if (!u) return "not matched yet";
  return updateReason(u);
}

// addCounts sums effect counts; undefined when there are none.
function addCounts(all: readonly (Counts | undefined)[]): Counts | undefined {
  const present = all.filter((c): c is Counts => c !== undefined);
  if (present.length === 0) return undefined;
  const sum = (k: keyof Counts) => present.reduce((n, c) => n + c[k], 0);
  return { critical: sum("critical"), high: sum("high"), medium: sum("medium"), low: sum("low"), unknown: sum("unknown"), total: sum("total") };
}

// EffectCountsProps are SeverityCounts' with boop's two extras, which the
// design system does not take (design-system issue 39).
export interface EffectCountsProps {
  counts: SeverityTally;
  // image marks the counts as an image's (DESIGN-0012): an icon before
  // them.
  image?: boolean | undefined;
  // remains is what the update would leave in place, after the counts.
  remains?: SeverityTally | undefined;
  // empty is shown when nothing is counted and nothing remains.
  empty?: string | undefined;
}

// EffectCounts is SeverityCounts with the image mark and the "remains"
// figure. A screen reader hears it all as one phrase, so the parts,
// which carry their own words, are hidden from it.
export function EffectCounts({ counts, image = false, remains, empty }: EffectCountsProps) {
  const { long } = tally(counts);
  const rest = remains ? tally(remains).long : "";
  if ((!image && rest === "") || (long === "" && rest === "")) return <SeverityCounts counts={counts} empty={empty} />;
  return (
    <span data-slot="effect-counts" className="inline-flex items-center gap-1.5 font-mono text-xs">
      <span className="sr-only">{`${image ? "image: " : ""}${long || "none"}${rest ? `; remains ${rest}` : ""}`}</span>
      <span aria-hidden="true" className="inline-flex items-center gap-1.5">
        {image ? <IconBox data-slot="effect-counts-image" className="size-3.5 text-muted-foreground" /> : null}
        <SeverityCounts counts={counts} />
        {rest ? (
          <span className="inline-flex items-center gap-1.5 text-muted-foreground">
            remains <SeverityCounts counts={remains ?? {}} />
          </span>
        ) : null}
      </span>
    </span>
  );
}

// FixesProps is an effect as the API gives it: the counts, and whether
// they are all there is to know.
export interface FixesProps {
  fixes: Counts | undefined;
  unknown: boolean;
  // reason is why the effect is unknown, shown on hover and to a screen
  // reader.
  reason?: string | undefined;
  // image marks the counts as (in part) an image's (DESIGN-0012).
  image?: boolean | undefined;
  // remains is what an image update leaves in place, written after the
  // counts: "fixes 12" reads differently when 143 remain.
  remains?: Counts | undefined;
  // empty is shown for a known effect that fixes nothing; nothing by
  // default.
  empty?: string | undefined;
}

// Fixes is what an update fixes: the counts, empty when it fixes nothing,
// and a "?" with its reason when the effect is unknown. An unknown effect
// is never shown as a zero: the counts it has are a floor, marked "+?".
// An image's counts carry the image mark and what remains.
export function Fixes({ fixes, unknown, reason, image, remains, empty }: FixesProps) {
  const counts = severityTally(fixes);
  const rest = remains && remains.total > 0 ? severityTally(remains) : undefined;
  if (!unknown) return <EffectCounts counts={counts} image={image} remains={rest} empty={empty} />;
  const why = `Unknown: ${reason ?? "not matched yet"}`;
  const some = tally(counts).long !== "" || rest !== undefined;
  return (
    <span className="inline-flex items-center gap-1.5">
      {some ? <EffectCounts counts={counts} image={image} remains={rest} /> : null}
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

// EffectProps is an effect as Fixes and Introduces take it.
export type EffectProps = FixesProps & { introduces: Counts | undefined };

// prEffect is a pull request's effect: its counts, and unknown when any
// of its updates is unknown or none is known. With image effects, the
// counts carry the image mark and what the image updates leave.
export function prEffect(pr: Pick<Schemas["PullRequest"], "fixes" | "introduces" | "updates">): EffectProps {
  const unknown = pr.updates.length === 0 || pr.updates.some((u) => u.effect?.state !== "known");
  const images = pr.updates.filter((u) => isImageEffect(u.effect));
  return {
    fixes: pr.fixes,
    introduces: pr.introduces,
    unknown,
    reason: unknown ? unknownReason(pr.updates) : undefined,
    image: images.length > 0,
    remains: addCounts(images.map((u) => u.effect?.remains)),
  };
}

// ITEM_UNKNOWN is why a held branch's effect is unknown: an item carries
// no updates of its own to say which.
const ITEM_UNKNOWN = "Renovate's report did not list this branch's updates, or one of them is not matched against the vulnerability database yet";

// itemReason is why a dashboard item's effect is unknown: the API's
// reason for an image, else what the item can say.
function itemReason(it: Pick<Schemas["DashboardItem"], "effect" | "branch">): string {
  if (it.branch === "") return "a dashboard-wide box acts on no branch";
  const code = it.effect?.unknown_reason;
  return code ? imageReason(code) : ITEM_UNKNOWN;
}

// itemEffect is a dashboard item's effect; an item boopd knows only from
// the dashboard's text has none and is unknown.
export function itemEffect(it: Pick<Schemas["DashboardItem"], "effect" | "branch">): EffectProps {
  const e = it.effect;
  const unknown = !e || e.state !== "known";
  return {
    fixes: e?.fixes,
    introduces: e?.introduces,
    unknown,
    reason: unknown ? itemReason(it) : undefined,
    image: isImageEffect(e),
    remains: isImageEffect(e) ? e?.remains : undefined,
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
