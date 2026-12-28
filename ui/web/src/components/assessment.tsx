// The assessment's words and parts (DESIGN-0011 § Showing it,
// DESIGN-0013 § Pull requests list, § Pull request page). The computed
// signals are boopd's own; the classification is a model's. A list row
// and a tooltip carry only schema values (a risk from the enum, a
// confidence in [0, 1], a status) and boopd's own words; the model's
// statements appear only inside ModelOutput, on the pull request page
// (§ Text that boopd did not write).
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { InlineEmpty } from "@donaldgifford/design-system/blocks/inline-state";
import { ModelOutput } from "@donaldgifford/design-system/blocks/model-output";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { IconAlertTriangle } from "@tabler/icons-react";
import type { ReactNode } from "react";

import type { Schemas } from "../api/client";
import { count } from "../lib/format";
import { CiBadge, OutcomeBadge, RiskBadge, StateBadge } from "./badges";
import { clip } from "./untrusted";

type Compact = Schemas["AssessmentCompact"];
type Classification = Schemas["Classification"];

// RISKS are breaking_risk's values. The API stores nothing else, but a
// value outside them is shown as "other", never as itself: it would be
// model text in a cell.
export const RISKS = ["high", "medium", "low", "unknown"] as const;
export type Risk = (typeof RISKS)[number];

export function isRisk(v: unknown): v is Risk {
  return typeof v === "string" && (RISKS as readonly string[]).includes(v);
}

// STATUSES are a classification's states; anything else reads "other".
const STATUSES = ["pending", "classified", "failed", "skipped"] as const;
type Status = (typeof STATUSES)[number];
const isStatus = (v: unknown): v is Status => typeof v === "string" && (STATUSES as readonly string[]).includes(v);

// SKIP_REASONS say why an update was not classified.
export const SKIP_REASONS: Readonly<Record<string, string>> = {
  budget: "the day's classifier budget is spent; asked again tomorrow",
  "no-notes": "the pull request has no release notes to read",
  private: "the package is not public and no local classifier may receive it",
  "not-shown": "no classifier is shown for public packages",
};

// STATUS_WORDS say what a classification's state means.
const STATUS_WORDS: Readonly<Record<Status, string>> = {
  pending: "asked; no answer yet",
  classified: "classified",
  failed: "the answer was outside the schema and was discarded",
  skipped: "not classified",
};

const NOTES_QUALITY = ["full", "partial", "none"] as const;

// OUTCOME_WORDS are DESIGN-0011 § Measuring it's definitions.
export const OUTCOME_WORDS: Readonly<Record<string, string>> = {
  clean: "merged with no human commits, not reverted within 14 days",
  "fixed-up": "merged after human commits on the branch",
  reverted: "merged, then reverted or re-pinned within 14 days",
  abandoned: "closed unmerged, or open longer than 60 days",
};

const own = (map: Readonly<Record<string, string>>, v: string | undefined): string | undefined => (v !== undefined && Object.hasOwn(map, v) ? map[v] : undefined);

// confidenceText is a confidence in [0, 1] as a whole percentage; any
// other value is not shown.
export function confidenceText(v: unknown): string | undefined {
  return typeof v === "number" && Number.isFinite(v) && v >= 0 && v <= 1 ? `${Math.round(v * 100)}%` : undefined;
}

const nat = (v: unknown): number | undefined => (typeof v === "number" && Number.isInteger(v) && v >= 0 ? v : undefined);

// sizeText is the diff's size: "+12 −4, 2 files"; empty when unknown.
export function sizeText(a: Pick<Compact, "additions" | "deletions" | "changed_files">): string {
  const add = nat(a.additions);
  const del = nat(a.deletions);
  const files = nat(a.changed_files);
  const lines = add !== undefined && del !== undefined ? `+${count(add)} −${count(del)}` : "";
  const f = files === undefined ? "" : `${count(files)} ${files === 1 ? "file" : "files"}`;
  return [lines, f].filter(Boolean).join(", ");
}

// fleetText is what became of the same update elsewhere: "merged 11,
// reverted 0", with closed and open when any.
export function fleetText(f: Schemas["Fleet"]): string {
  const parts = [`merged ${count(f.merged)}`, `reverted ${count(f.reverted)}`];
  if (f.closed > 0) parts.push(`closed ${count(f.closed)}`);
  if (f.open > 0) parts.push(`open ${count(f.open)}`);
  return parts.join(", ");
}

const plural = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;

// distanceText is how far an update moves: "1 major", "2 minors, 3
// patches"; "past the numbers" for a suffix or pre-release.
export function distanceText(d: Schemas["Distance"] | undefined): string {
  if (!d) return "";
  const parts = [d.majors > 0 ? plural(d.majors, "major") : "", d.minors > 0 ? plural(d.minors, "minor") : "", d.patches > 0 ? plural(d.patches, "patch", "patches") : ""].filter(Boolean);
  const nums = parts.length > 0 ? parts.join(", ") : "no version change";
  return d.other ? `${nums}, past the numbers` : nums;
}

// riskOf is a classification's risk when it has one from the enum.
export function riskOf(c: Classification | undefined): Risk | undefined {
  return c?.status === "classified" && isRisk(c.breaking_risk) ? c.breaking_risk : undefined;
}

// CONFLICT_MARK is the conflict's tooltip in a row: boopd's words, never
// the conflict's own text, which the page shows in full.
export const CONFLICT_MARK = "the model and the computed signals disagree";

// ClassificationSummary is a classification in a row: the risk badge
// and confidence, with a conflict mark, or its state. Only enum values,
// a number and boopd's words; nothing from the model's statements.
export function ClassificationSummary({ c }: { c: Classification | undefined }) {
  if (!c) return null;
  const risk = riskOf(c);
  if (c.status === "classified") {
    const conf = confidenceText(c.confidence);
    return (
      <span data-slot="classification" className="inline-flex items-center gap-1">
        {risk ? <RiskBadge risk={risk} /> : <Badge variant="muted">other</Badge>}
        {conf ? <span className="font-mono text-xs text-muted-foreground">{conf}</span> : null}
        {c.conflict ? (
          <span title={CONFLICT_MARK} className="inline-flex text-warning">
            <IconAlertTriangle aria-hidden="true" className="size-3.5" />
            <span className="sr-only">, {CONFLICT_MARK}</span>
          </span>
        ) : null}
      </span>
    );
  }
  return (
    <span data-slot="classification" className="inline-flex items-center gap-1" title={isStatus(c.status) ? `risk ${STATUS_WORDS[c.status]}` : undefined}>
      <Badge variant="muted">risk {isStatus(c.status) ? c.status : "other"}</Badge>
    </span>
  );
}

// AssessmentSummary is the compact assessment in three short parts:
// size, fleet and risk (DESIGN-0013 § Pull requests list). The risk part
// needs a shown classifier (the classifier capability); without one it is
// left out.
export function AssessmentSummary({ a, risk = true }: { a: Compact | undefined; risk?: boolean }) {
  if (!a) return null;
  const size = sizeText(a);
  return (
    <span data-slot="assessment" className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs">
      {size ? <span className="font-mono">{size}</span> : null}
      <span className="text-muted-foreground">{fleetText(a.fleet)}</span>
      {risk ? <ClassificationSummary c={a.classification} /> : null}
    </span>
  );
}

// Source words: where each signal comes from (DESIGN-0011 § Signals).
const FROM = {
  report: "Renovate's report",
  versions: "parsed from the two versions",
  webhook: "the pull request's webhook",
  reconcile: "the combined check state, from the pull request reconcile",
  fleet: "this update's pull requests in other repositories",
  effects: "update effects",
  events: "boopd's events",
};

function Signal({ value, from }: { value: ReactNode; from: string }) {
  return (
    <span className="grid gap-0.5">
      <span>{value}</span>
      <span className="text-xs text-muted-foreground">from {from}</span>
    </span>
  );
}

const dash = <span className="text-muted-foreground">—</span>;
const mono = (s: string) => <span className="font-mono text-xs">{clip(s, 80)}</span>;

// SignalList is every computed signal with its source.
export function SignalList({ a }: { a: Schemas["AssessmentDetail"] }) {
  const size = sizeText(a);
  const items = [
    { label: "Update type", value: <Signal value={a.update_type ? mono(a.update_type) : dash} from={FROM.report} /> },
    { label: "Version distance", value: <Signal value={distanceText(a.distance) || dash} from={FROM.versions} /> },
    { label: "Diff size", value: <Signal value={size ? <span className="font-mono text-xs">{size}</span> : dash} from={FROM.webhook} /> },
    { label: "Diff shape", value: <Signal value={mono(a.diff_shape)} from={FROM.webhook} /> },
    { label: "CI", value: <Signal value={<CiBadge ci={a.ci} />} from={FROM.reconcile} /> },
    {
      label: "Fleet",
      value: <Signal value={`${fleetText(a.fleet)}${typeof a.fleet.open_days === "number" ? `; open a median ${Math.round(a.fleet.open_days)} days` : ""}`} from={FROM.fleet} />,
    },
    ...(nat(a.fixes) !== undefined || nat(a.introduces) !== undefined
      ? [{ label: "Fixes, introduces", value: <Signal value={`fixes ${count(a.fixes)}, introduces ${count(a.introduces)}`} from={FROM.effects} /> }]
      : []),
  ];
  return <DetailsGrid columns={1} items={items} />;
}

// ConflictNotice is the disagreement between the model and the signals,
// shown and not averaged away (DESIGN-0011 § Untrusted input). The text
// is boopd's, written from the risk and the signals.
export function ConflictNotice({ c }: { c: Classification | undefined }) {
  if (!c?.conflict || c.status !== "classified") return null;
  return (
    <p role="note" className="m-0 flex items-start gap-2 rounded-md border border-warning/40 bg-warning/10 px-3 py-2 text-sm">
      <IconAlertTriangle aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-warning" />
      <span>
        <span className="font-medium">The model and the signals disagree.</span> {clip(c.conflict, 200)} The signals are boopd's own; the risk is the model's reading of
        the release notes.
      </span>
    </p>
  );
}

// STATEMENT_CAP is the API's cap on a statement.
const STATEMENT_CAP = 200;

// ClassificationCard is the model's reading: who answered, the risk and
// confidence, and its statements, framed as model output.
export function ClassificationCard({ c }: { c: Classification | undefined }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />}>Classification</CardTitle>
        <CardDescription>A model's reading of the release notes. It is shown, never acted on.</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        {c ? <ClassificationBody c={c} /> : <InlineEmpty>No classifier has decided this update yet.</InlineEmpty>}
      </CardContent>
    </Card>
  );
}

function ClassificationBody({ c }: { c: Classification }) {
  const status = isStatus(c.status) ? c.status : undefined;
  const risk = riskOf(c);
  const conf = confidenceText(c.confidence);
  const quality = (NOTES_QUALITY as readonly string[]).includes(c.notes_quality ?? "") ? c.notes_quality : undefined;
  const model = clip(c.model ?? "unknown model", 80);
  const prompt = clip(c.prompt_version ?? "unknown", 40);
  const reason = own(SKIP_REASONS, c.reason);
  return (
    <>
      <ConflictNotice c={c} />
      <DetailsGrid
        columns={2}
        items={[
          { label: "State", value: <StateBadge state={status ?? "other"} /> },
          ...(status && status !== "classified" ? [{ label: "Why", value: reason ?? STATUS_WORDS[status] }] : []),
          ...(status === "classified" ? [{ label: "Breaking risk", value: risk ? <RiskBadge risk={risk} /> : <Badge variant="muted">other</Badge> }] : []),
          ...(conf ? [{ label: "Confidence", value: <span className="font-mono text-xs">{conf}</span> }] : []),
          ...(quality ? [{ label: "Notes", value: mono(quality) }] : []),
          ...(c.classifier ? [{ label: "Classifier", value: mono(c.classifier) }] : []),
          ...(c.endpoint ? [{ label: "Endpoint", value: mono(c.endpoint) }] : []),
          ...(c.created_at ? [{ label: "Answered", value: <Time iso={c.created_at} /> }] : []),
        ]}
      />
      {status === "classified" ? (
        <div className="grid items-start gap-3 lg:grid-cols-2">
          <div className="flex min-w-0 flex-col gap-1">
            <h4 className="m-0 text-sm font-medium">Breaking changes</h4>
            <ModelOutput model={model} promptVersion={prompt} text={c.breaking_changes ?? []} maxLength={STATEMENT_CAP} />
          </div>
          <div className="flex min-w-0 flex-col gap-1">
            <h4 className="m-0 text-sm font-medium">Requires action</h4>
            <ModelOutput model={model} promptVersion={prompt} text={c.requires_action ?? []} maxLength={STATEMENT_CAP} />
          </div>
        </div>
      ) : null}
    </>
  );
}

// OutcomeCard is what became of the pull request, once known.
export function OutcomeCard({ o }: { o: Schemas["AssessmentOutcome"] | undefined }) {
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />}>Outcome</CardTitle>
        <CardDescription>What became of it, from boopd's events; the eval's label.</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        {o ? (
          <>
            <DetailsGrid
              columns={2}
              items={[
                {
                  label: "Outcome",
                  value: (
                    <span className="flex flex-wrap items-center gap-1.5">
                      <OutcomeBadge outcome={o.outcome} />
                      <Badge variant={o.final ? "muted" : "pending"}>{o.final ? "final" : "provisional"}</Badge>
                    </span>
                  ),
                },
                { label: "Decided", value: <Time iso={o.decided_at} /> },
                ...(nat(o.human_commits) !== undefined ? [{ label: "Human commits", value: <span className="font-mono text-xs">{count(o.human_commits)}</span> }] : []),
              ]}
            />
            {own(OUTCOME_WORDS, o.outcome) ? <p className="m-0 text-sm text-muted-foreground">{own(OUTCOME_WORDS, o.outcome)}.</p> : null}
            {o.evidence && o.evidence.length > 0 ? (
              <div className="grid gap-1">
                <h4 className="m-0 text-sm font-medium">Evidence</h4>
                <ul className="grid gap-0.5">
                  {o.evidence.slice(0, 20).map((k) => (
                    <li key={k} className="font-mono text-xs break-all text-muted-foreground">
                      {clip(k, 160)}
                    </li>
                  ))}
                </ul>
              </div>
            ) : null}
          </>
        ) : (
          <InlineEmpty>Not decided yet: it is still open, or merged too recently to tell.</InlineEmpty>
        )}
      </CardContent>
    </Card>
  );
}
