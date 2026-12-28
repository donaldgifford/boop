// The security policy's words and its repository card (DESIGN-0010,
// DESIGN-0013 § Repository, § Waiting). Every enum here is open: a value
// boop does not know is shown as itself.
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { List, ListRow } from "@donaldgifford/design-system/blocks/list-row";
import { SlotMeter } from "@donaldgifford/design-system/blocks/slot-meter";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { Link } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { useRepositoryPolicy } from "../api/queries";
import { PolicyModeBadge, TierBadge } from "./badges";
import { clip } from "./untrusted";

type Words = Readonly<Record<string, string>>;

// FALLBACK_REASONS say why a run fell back to annotate (DESIGN-0010 §
// Failing open).
export const FALLBACK_REASONS: Words = {
  "store-unreachable": "the store was unreachable when the run was planned",
  "findings-stale": "no scan or import within max_findings_age",
  "db-stale": "effects were not computed against a database newer than max_db_age",
  "rule-cap": "the release rules would pass the rule cap",
};

// NOT_ENFORCED say why a gate policy ran as prioritize (DESIGN-0010 §
// Telling Renovate).
export const NOT_ENFORCED: Words = {
  "top-level": "the repository's own config sets dependencyDashboardApproval",
  "package-rule": "a package rule in the repository's own config sets dependencyDashboardApproval",
};

// HELD_REASONS say why a held branch waits.
export const HELD_REASONS: Words = {
  "no-slot": "waits for a free slot",
  "overflow-full": "a kev or critical fix with the overflow spent",
  introduces: "would introduce a finding at or above its tier, so a person decides",
  "no-matcher": "boopd cannot write a release rule for one of its upgrades yet",
};

// VIA say how a released branch got its place.
export const VIA: Words = {
  open: "keeps the slot of its open pull request",
  slot: "took a free slot",
  overflow: "released over the slots, as overflow",
  priority: "prioritized",
};

// RELEASED_BY say what released a pull request.
export const RELEASED_BY: Words = {
  policy: "released by the policy",
  tick: "released by a person's tick in the Dependency Dashboard",
  "renovate-alert": "raised by Renovate's vulnerability alerts",
  none: "opened without a release",
};

// words is a value in words, else the value itself.
export function words(map: Words, value: string): string {
  return Object.hasOwn(map, value) ? (map[value] ?? value) : value;
}

const plural = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

// positionText is a held branch's place: "3 ahead in tier high, 0 slots
// free" (DESIGN-0010 § Explaining a decision).
export function positionText({ ahead, tier, free }: { ahead: number; tier: string; free?: number | undefined }): string {
  const place = `${ahead} ahead in tier ${tier}`;
  return free === undefined ? place : `${place}, ${plural(free, "slot", "slots")} free`;
}

// HeldPosition is a waiting item's place in its repository's held queue:
// why it waits and how many are ahead of it.
export function HeldPosition({ held }: { held: Schemas["HeldPosition"] }) {
  return (
    <span data-slot="held-position" className="block text-xs">
      <Badge variant="pending" className="mr-1.5">
        held
      </Badge>
      <span className="text-foreground">{words(HELD_REASONS, held.reason)}</span>
      {" · "}
      {positionText(held)}
    </span>
  );
}

// ReleaseInfo is a pull request's tier and what released it, for a
// detail grid; null when it has neither (a released_by of none still
// reads "opened without a release").
export function ReleaseInfo({ pr }: { pr: Pick<Schemas["PullRequest"], "tier" | "released_by"> }) {
  if (!pr.tier && !pr.released_by) return null;
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      {pr.tier ? <TierBadge tier={pr.tier} /> : null}
      {pr.released_by ? <span className="text-xs">{words(RELEASED_BY, pr.released_by)}</span> : null}
    </span>
  );
}

// TierCell is a pull request row's Tier: the badge, with what released it
// as its title and to a screen reader; a pull request the plan did not
// name shows what raised it, and one nothing released is empty.
export function TierCell({ pr }: { pr: Pick<Schemas["PullRequest"], "tier" | "released_by"> }) {
  const by = pr.released_by ? words(RELEASED_BY, pr.released_by) : undefined;
  if (pr.tier)
    return (
      <span title={by}>
        <TierBadge tier={pr.tier} />
        {by ? <span className="sr-only">, {by}</span> : null}
      </span>
    );
  if (pr.released_by && pr.released_by !== "none")
    return (
      <Badge variant="muted" title={by}>
        {pr.released_by}
      </Badge>
    );
  return null;
}

// slotFigures are a gate plan's meter: every released branch fills a
// slot, and those past the slot count are over.
export function slotFigures(plan: Pick<Schemas["PolicyPlan"], "slots" | "reserved" | "released">): { filled: number; slots: number; reserved: number; overflow: number } {
  const filled = plan.released.length;
  return { filled, slots: plan.slots, reserved: plan.reserved, overflow: Math.max(0, filled - plan.slots) };
}

// PolicyCard is the repository Security tab's policy card (DESIGN-0013 §
// Repository): the mode, the slots, the release set, the held queue and
// any fallback reason, from the newest plan.
export function PolicyCard({ id }: { id: number }) {
  const q = useRepositoryPolicy(id);
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />} className="flex flex-wrap items-center gap-2">
          Security policy
          {q.data?.policy ? <span className="font-mono text-sm">{q.data.policy.name}</span> : null}
          {q.data?.plan ? <PolicyModeBadge mode={q.data.plan.effective_mode} /> : q.data?.policy ? <PolicyModeBadge mode={q.data.policy.mode} /> : null}
        </CardTitle>
        <CardDescription>
          {q.data?.plan ? (
            <>
              planned <Time iso={q.data.plan.planned_at} style="relative" /> under <span className="font-mono">{q.data.plan.policy}</span>
            </>
          ) : (
            "which updates the policy releases, and which wait"
          )}
        </CardDescription>
      </CardHeader>
      <CardContent>{q.isError ? <ErrorState error={q.error} onRetry={() => void q.refetch()} /> : q.data ? <PolicyBody rp={q.data} /> : <InlineLoading />}</CardContent>
    </Card>
  );
}

function PolicyBody({ rp }: { rp: Schemas["RepositoryPolicy"] }) {
  if (!rp.policy && !rp.plan) return <InlineEmpty>No security policy covers this repository.</InlineEmpty>;
  const plan = rp.plan;
  if (!plan) return <InlineEmpty>Not planned yet: the next run under the policy records a plan.</InlineEmpty>;
  const gate = plan.effective_mode === "gate";
  return (
    <div className="grid gap-4">
      {plan.fallback_reason ? (
        <p role="note" className="flex flex-wrap items-center gap-1.5 text-sm">
          <PolicyModeBadge mode="fallback" />
          Ran as annotate because {words(FALLBACK_REASONS, plan.fallback_reason)}. Renovate behaved as configured: nothing was held.
        </p>
      ) : null}
      {plan.not_enforced ? (
        <p role="note" className="flex flex-wrap items-center gap-1.5 text-sm">
          <Badge variant="warning">not enforced</Badge>
          The gate is not enforced because {words(NOT_ENFORCED, plan.not_enforced)}; the run was prioritized instead.
        </p>
      ) : null}
      {gate ? (
        <div className="flex flex-wrap items-center gap-3 text-xs">
          <SlotMeter {...slotFigures(plan)} reservedLabel="reserved for routine" label="Pull request slots" />
          <span className="text-muted-foreground">
            {plural(plan.open, "open pull request", "open pull requests")}, {plan.open_security} security; {plural(plan.free, "slot", "slots")} free
          </span>
        </div>
      ) : null}
      {plan.released.length > 0 ? (
        <section aria-labelledby={`released-${rp.repo_id}`} className="grid gap-2">
          <h4 id={`released-${rp.repo_id}`} className="font-medium text-sm">
            {gate ? "Release set" : "Prioritized"} <Badge variant="muted">{plan.released.length}</Badge>
          </h4>
          <List>
            {plan.released.map((e) => (
              <EntryRow key={e.branch} entry={e} detail={e.via ? words(VIA, e.via) : undefined} />
            ))}
          </List>
        </section>
      ) : gate && !plan.fallback_reason ? (
        <InlineEmpty>The plan released nothing.</InlineEmpty>
      ) : null}
      {plan.held_total > 0 ? (
        <section aria-labelledby={`held-${rp.repo_id}`} className="grid gap-2">
          <h4 id={`held-${rp.repo_id}`} className="font-medium text-sm">
            Held <Badge variant="muted">{plan.held_total}</Badge>
          </h4>
          <ol aria-label="Held updates, in rank order" className="grid gap-3">
            {plan.held.map((e) => (
              <li key={e.branch}>
                <EntryRow entry={e} detail={heldDetail(e, plan.free)} />
              </li>
            ))}
          </ol>
          {plan.held_total > plan.held.length ? <p className="text-muted-foreground text-xs">and {plan.held_total - plan.held.length} more, past the first {plan.held.length}</p> : null}
        </section>
      ) : null}
      {plan.unplanned.length > 0 ? (
        <section aria-labelledby={`unplanned-${rp.repo_id}`} className="grid gap-1">
          <h4 id={`unplanned-${rp.repo_id}`} className="font-medium text-sm">
            Opened without a release
          </h4>
          <p className="text-muted-foreground text-xs">Pull requests opened since the previous plan that nothing released: an approval setting the gate did not see, perhaps from a preset.</p>
          <ul className="grid gap-1 font-mono text-xs">
            {plan.unplanned.map((b) => (
              <li key={b}>{clip(b, 200)}</li>
            ))}
          </ul>
        </section>
      ) : null}
    </div>
  );
}

// heldDetail is why a held branch waits and its place in the queue.
function heldDetail(e: Schemas["PolicyEntry"], free: number): string {
  const why = e.reason ? words(HELD_REASONS, e.reason) : "held";
  return e.ahead === undefined ? why : `${why} · ${positionText({ ahead: e.ahead, tier: e.tier, free })}`;
}

function EntryRow({ entry, detail }: { entry: Schemas["PolicyEntry"]; detail: string | undefined }) {
  const advisories = entry.advisories ?? [];
  return (
    <ListRow
      title={<span className="font-mono">{clip(entry.branch, 200)}</span>}
      subtitle={
        <>
          {detail}
          {advisories.length > 0 ? (
            <>
              {detail ? " · " : null}
              {advisories.map((a, i) => (
                <span key={a}>
                  {i > 0 ? ", " : null}
                  <Link to="/advisories/$id" params={{ id: a }} className="relative z-10 font-mono underline-offset-2 hover:underline">
                    {clip(a, 80)}
                  </Link>
                </span>
              ))}
            </>
          ) : null}
        </>
      }
      trailing={<TierBadge tier={entry.tier} />}
    />
  );
}
