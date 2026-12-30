import { dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { FilterBar } from "@donaldgifford/design-system/blocks/filter-bar";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { ListCard } from "@donaldgifford/design-system/blocks/list-card";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { SegmentedControl } from "@donaldgifford/design-system/blocks/segmented-control";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Button } from "@donaldgifford/design-system/components/button";
import { useMediaQuery } from "@donaldgifford/design-system/hooks/use-media-query";
import { cn } from "@donaldgifford/design-system/lib/utils";
import { DETAIL_INLINE_QUERY, DetailPanel, DetailSection } from "@donaldgifford/design-system/shell/detail-panel";
import { IconArrowRight } from "@tabler/icons-react";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useMemo } from "react";

import type { Schemas } from "../api/client";
import { type PullRequestFilters, useCapabilities, usePullRequest, usePullRequests } from "../api/queries";
import { AssessmentSummary, isRisk } from "../components/assessment";
import { StateBadge } from "../components/badges";
import { AddFilter, type Preset, RemovableChip } from "../components/chips";
import { Fixes, Introduces, prEffect } from "../components/effects";
import { EventTimeline } from "../components/events";
import { PageControls, parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { ReleaseInfo, TierCell } from "../components/policy";
import { UpdateRow, UpdateSummary } from "../components/updates";
import { daysSince } from "../lib/format";
import { AdvisoryEffects, GitHubButton } from "./pull";

const STATES = ["open", "merged", "closed"] as const;

// PullsSearch is the page's URL: the scope, the filters, and the open
// pull request as "<repo id>-<number>".
export interface PullsSearch extends ScopeSearch {
  state?: string | undefined;
  manager?: string | undefined;
  update_type?: string | undefined;
  older_than?: number | undefined;
  automerge?: boolean | undefined;
  label?: string | undefined;
  purl?: string | undefined;
  // fixes_severity, introduces and sort need effects (DESIGN-0013 § Pull
  // requests list).
  fixes_severity?: string | undefined;
  introduces?: boolean | undefined;
  sort?: "severity" | undefined;
  // tier and released_by need a security policy (DESIGN-0010).
  tier?: string | undefined;
  released_by?: string | undefined;
  // risk needs assessment (DESIGN-0011): breaking_risk's values only.
  risk?: Schemas["BreakingRisk"] | undefined;
  open?: string | undefined;
}

// The filters a chip shows and removes. state and sort have their own
// controls.
const CHIP_FILTERS = ["manager", "update_type", "older_than", "automerge", "label", "purl", "fixes_severity", "introduces", "tier", "released_by", "risk"] as const;
const EFFECT_CHIPS: readonly string[] = ["fixes_severity", "introduces"];
const POLICY_CHIPS: readonly string[] = ["tier", "released_by"];
const ASSESSMENT_CHIPS: readonly string[] = ["risk"];

const str = (v: unknown) => (typeof v === "string" && v !== "" ? v : undefined);

export function parsePullsSearch(search: Record<string, unknown>): PullsSearch {
  const out: PullsSearch = parseScopeSearch(search);
  const state = str(search.state);
  if (state && (STATES as readonly string[]).includes(state)) out.state = state;
  for (const k of ["manager", "update_type", "label", "purl", "fixes_severity", "tier", "released_by", "open"] as const) {
    const v = str(search[k]);
    if (v) out[k] = v;
  }
  const older = Number(search.older_than);
  if (Number.isInteger(older) && older > 0) out.older_than = older;
  if (search.automerge === true || search.automerge === "true") out.automerge = true;
  if (search.automerge === false || search.automerge === "false") out.automerge = false;
  if (search.introduces === true || search.introduces === "true") out.introduces = true;
  if (search.introduces === false || search.introduces === "false") out.introduces = false;
  if (search.sort === "severity") out.sort = "severity";
  if (isRisk(search.risk)) out.risk = search.risk;
  return out;
}

// PRESETS are the filters "Add filter" offers.
const PRESETS: readonly Preset<Partial<PullsSearch>>[] = [
  { label: "major updates", patch: { update_type: "major" } },
  { label: "not automerged", patch: { automerge: false } },
  { label: "open over 30 days", patch: { older_than: 30 } },
  { label: "open over 90 days", patch: { older_than: 90 } },
];

// EFFECT_PRESETS are offered with effects on.
const EFFECT_PRESETS: readonly Preset<Partial<PullsSearch>>[] = [
  { label: "fixes a critical", patch: { fixes_severity: "critical" } },
  { label: "fixes high or worse", patch: { fixes_severity: "high" } },
  { label: "fixes anything", patch: { fixes_severity: "unknown" } },
  { label: "introduces an advisory", patch: { introduces: true } },
];

// POLICY_PRESETS are offered with a security policy.
const POLICY_PRESETS: readonly Preset<Partial<PullsSearch>>[] = [
  { label: "tier kev", patch: { tier: "kev" } },
  { label: "tier critical", patch: { tier: "critical" } },
  { label: "tier high", patch: { tier: "high" } },
  { label: "released by the policy", patch: { released_by: "policy" } },
  { label: "released by a tick", patch: { released_by: "tick" } },
  { label: "raised by a Renovate alert", patch: { released_by: "renovate-alert" } },
];

// ASSESSMENT_PRESETS are offered with a shown classifier (the classifier
// capability): the model's risk, for reading, never a decision.
const ASSESSMENT_PRESETS: readonly Preset<Partial<PullsSearch>>[] = [
  { label: "risk high (model)", patch: { risk: "high" } },
  { label: "risk medium (model)", patch: { risk: "medium" } },
  { label: "risk low (model)", patch: { risk: "low" } },
  { label: "risk unknown (model)", patch: { risk: "unknown" } },
];

// filtersOf is the page's query. The effect filters and the sort reach
// the API only with effects on, and tier and released_by only with a
// policy, and risk only with a shown classifier, so a stale link with
// them is today's list.
export function filtersOf(s: PullsSearch, effects = false, policy = false, classifier = false): PullRequestFilters {
  return {
    state: s.state ?? "open",
    owner: s.owner,
    manager: s.manager,
    update_type: s.update_type,
    older_than: s.older_than,
    automerge: s.automerge,
    label: s.label,
    purl: s.purl,
    ...(effects ? { fixes_severity: s.fixes_severity, introduces: s.introduces, sort: s.sort } : {}),
    ...(policy ? { tier: s.tier, released_by: s.released_by } : {}),
    // The router keeps a value parsePullsSearch dropped, so the enum is
    // checked again here: only breaking_risk's values reach the API.
    ...(classifier && isRisk(s.risk) ? { risk: s.risk } : {}),
  };
}

export const prId = (pr: Pick<Schemas["PullRequest"], "repo_id" | "number">) => `${pr.repo_id}-${pr.number}`;

function parsePrId(id: string | undefined): { repoId: number; number: number } | undefined {
  const m = id?.match(/^(\d+)-(\d+)$/);
  return m ? { repoId: Number(m[1]), number: Number(m[2]) } : undefined;
}

const helper = dataTableColumns<Schemas["PullRequest"]>();
// pullDetailColumns are what a pull request row shows after naming it.
const pullDetailColumns = [
  helper.accessor("title", { header: "Update", cell: ({ row }) => <UpdateSummary updates={row.original.updates} fallback={row.original.title} /> }),
  helper.accessor("state", { header: "State", cell: ({ getValue }) => <StateBadge state={getValue()} />, meta: { hideBelow: "compact" } }),
  helper.accessor((pr) => pr.updates[0]?.manager ?? "", { id: "manager", header: "Manager", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "lg" } }),
  helper.accessor("opened_at", { header: "Age", cell: ({ getValue }) => <AgeCell iso={getValue()} />, meta: { numeric: true } }),
];

// effectColumns are Fixes and Introduces, with effects on (DESIGN-0013 §
// Pull requests list). Fixes links to the one advisory a pull request
// fixes, else to its Security tab, which names each advisory.
const effectColumns = [
  helper.accessor((pr) => pr.fixes?.total ?? 0, { id: "fixes", header: "Fixes", cell: ({ row }) => <FixesCell pr={row.original} /> }),
  helper.accessor((pr) => pr.introduces?.total ?? 0, { id: "introduces", header: "Introduces", cell: ({ row }) => <Introduces introduces={row.original.introduces} />, meta: { hideBelow: "lg" } }),
];

const repositoryColumn = helper.accessor("slug", {
  header: "Repository",
  cell: ({ row }) => (
    <span className="font-mono text-xs">
      {row.original.slug} <span className="text-muted-foreground">#{row.original.number}</span>
    </span>
  ),
});

// pullColumns are the pull request list's: the repository and number
// first.
export const pullColumns = helper.columns([repositoryColumn, ...pullDetailColumns]);

// tierColumn is the tier the policy gave the branch, with what released
// it, with a security policy (DESIGN-0013 § Pull requests list).
const tierColumn = helper.accessor((pr) => pr.tier ?? "", { id: "tier", header: "Tier", cell: ({ row }) => <TierCell pr={row.original} />, meta: { hideBelow: "lg" } });

// assessmentColumn is the compact assessment, with assessment on
// (DESIGN-0013 § Pull requests list): size, fleet and, with a shown
// classifier, the model's risk, as schema values only; it collapses
// first on a narrow screen.
const assessmentColumn = (classifier: boolean) =>
  helper.accessor((pr) => (classifier ? (pr.assessment?.classification?.breaking_risk ?? "") : ""), {
    id: "assessment",
    header: "Assessment",
    cell: ({ row }) => <AssessmentSummary a={row.original.assessment} risk={classifier} />,
    meta: { hideBelow: "xl" },
  });

// columnsFor adds Fixes and Introduces after the update with effects on,
// Tier after them with a policy, and Assessment after that, its risk part
// only with a shown classifier.
export const columnsFor = (effects: boolean, policy: boolean, assessment = false, classifier = false) =>
  helper.columns([
    repositoryColumn,
    ...pullDetailColumns.slice(0, 1),
    ...(effects ? effectColumns : []),
    ...(policy ? [tierColumn] : []),
    ...(assessment ? [assessmentColumn(classifier)] : []),
    ...pullDetailColumns.slice(1),
  ]);

// FixesCell is a row's Fixes: the counts, or "?" with its reason, as a
// link to the advisory when the pull request fixes exactly one
// (fixes_advisory), else to its Security tab; empty when it fixes
// nothing.
function FixesCell({ pr }: { pr: Schemas["PullRequest"] }) {
  const e = prEffect(pr);
  if (!e.unknown && (e.fixes?.total ?? 0) === 0) return null;
  if (pr.fixes_advisory)
    return (
      <Link to="/advisories/$id" params={{ id: pr.fixes_advisory }} className="relative z-10 underline-offset-2 hover:underline">
        <Fixes {...e} />
        <span className="sr-only">
          {" "}
          in {pr.slug} #{pr.number}: open {pr.fixes_advisory}
        </span>
      </Link>
    );
  return (
    <Link
      to="/pulls/$repo/$number"
      params={{ repo: String(pr.repo_id), number: String(pr.number) }}
      search={{ tab: "security" }}
      className="relative z-10 underline-offset-2 hover:underline"
    >
      <Fixes {...e} />
      <span className="sr-only"> in {pr.slug} #{pr.number}: open its security tab</span>
    </Link>
  );
}

// repositoryPullColumns are a repository's tab: the page names the
// repository, so a row starts at its number.
export const repositoryPullColumns = helper.columns([
  helper.accessor("number", { header: "PR", cell: ({ getValue }) => <span className="font-mono text-xs text-muted-foreground">#{getValue()}</span> }),
  ...pullDetailColumns,
]);

function AgeCell({ iso }: { iso: string | null | undefined }) {
  const d = daysSince(iso);
  return d === undefined ? <span className="text-muted-foreground">—</span> : <>{d} d</>;
}

// SORTS are the list's orders: oldest first (the default) or the most
// severe fix first (DESIGN-0013 OQ9).
const SORTS = [
  { value: "opened", label: "Oldest" },
  { value: "severity", label: "Most severe fix" },
] as const;

export function PullsView() {
  const search = useSearch({ strict: false }) as PullsSearch;
  const navigate = useNavigate();
  const inline = useMediaQuery(DETAIL_INLINE_QUERY);
  const { effects, policy, assessment, classifier: shown } = useCapabilities();
  // The risk filter and the risk part need a shown classifier, which
  // needs assessment.
  const classifier = assessment && shown;
  const list = usePullRequests(filtersOf(search, effects, policy, classifier));
  const columns = useMemo(() => columnsFor(effects, policy, assessment, classifier), [effects, policy, assessment, classifier]);
  const selected = parsePrId(search.open);
  const patch = (next: Partial<PullsSearch>) => void navigate({ to: ".", search: (prev: PullsSearch) => ({ ...prev, ...next }) });
  const chips = CHIP_FILTERS.filter((k) => (effects || !EFFECT_CHIPS.includes(k)) && (policy || !POLICY_CHIPS.includes(k)) && (classifier || !ASSESSMENT_CHIPS.includes(k)));
  const active = chips.filter((k) => search[k] !== undefined);
  const clearAll = Object.fromEntries(chips.map((k) => [k, undefined])) as Partial<PullsSearch>;
  const bySeverity = effects && search.sort === "severity";
  const order = bySeverity ? "most severe fix first" : "oldest first";

  return (
    <>
      <PageHeader title="Pull requests" description={`Renovate's pull requests, ${order}`} actions={<PageControls range={false} />} />
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          label="State"
          value={search.state ?? "open"}
          options={STATES.map((s) => ({ value: s, label: s[0]?.toUpperCase() + s.slice(1) }))}
          onValueChange={(next) => patch({ state: next, open: undefined })}
        />
        {effects ? <SegmentedControl label="Sort" value={bySeverity ? "severity" : "opened"} options={SORTS} onValueChange={(next) => patch({ sort: next === "severity" ? "severity" : undefined })} /> : null}
        <FilterBar className="flex-1" count={list.isPending ? undefined : `${list.items.length}${list.hasNextPage ? "+" : ""} shown`} {...(active.length > 0 ? { onClear: () => patch(clearAll) } : {})}>
          {active.map((k) => (
            <RemovableChip key={k} name={k} value={String(search[k])} onRemove={() => patch({ [k]: undefined } as Partial<PullsSearch>)} />
          ))}
          <AddFilter presets={[...PRESETS, ...(effects ? EFFECT_PRESETS : []), ...(policy ? POLICY_PRESETS : []), ...(classifier ? ASSESSMENT_PRESETS : [])]} onAdd={patch} />
        </FilterBar>
      </div>

      <div className={cn("grid items-start gap-4", selected && inline && "grid-cols-[minmax(0,1fr)_minmax(0,28rem)]")}>
        <ListCard
          list={list}
          columns={columns}
          label={`Pull requests, ${order}`}
          noun="pull requests"
          empty={<InlineEmpty>No pull requests match these filters.</InlineEmpty>}
          getRowId={prId}
          onRowClick={(row) => patch({ open: prId(row) })}
          selectedId={search.open}
          compact={Boolean(selected && inline)}
        />
        <PullDrawer selected={selected} inline={inline} effects={effects} policy={policy} assessment={assessment} classifier={classifier} onClose={() => patch({ open: undefined })} />
      </div>
    </>
  );
}

function PullDrawer({
  selected,
  inline,
  effects,
  policy,
  assessment,
  classifier,
  onClose,
}: {
  selected: { repoId: number; number: number } | undefined;
  inline: boolean;
  effects: boolean;
  policy: boolean;
  assessment: boolean;
  classifier: boolean;
  onClose: () => void;
}) {
  const detail = usePullRequest(selected?.repoId, selected?.number);
  const pr = detail.data;
  return (
    <DetailPanel
      open={selected !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      inline={inline}
      subject={selected ? `${selected.repoId}-${selected.number}` : undefined}
      title={pr ? `${pr.slug} #${pr.number}` : selected ? `#${selected.number}` : ""}
      description={pr?.title}
      footer={
        selected ? (
          <span className="flex flex-wrap gap-2">
            <Button variant="outline" size="sm" nativeButton={false} render={<Link to="/pulls/$repo/$number" params={{ repo: String(selected.repoId), number: String(selected.number) }} />}>
              Open
              <IconArrowRight aria-hidden="true" className="size-3.5" />
            </Button>
            {pr ? <GitHubButton url={pr.url} /> : null}
          </span>
        ) : null
      }
    >
      {detail.isError ? <ErrorState error={detail.error} /> : pr ? <PullDetail pr={pr} effects={effects} policy={policy} assessment={assessment} classifier={classifier} /> : selected ? <InlineLoading /> : null}
    </DetailPanel>
  );
}

function PullDetail({ pr, effects, policy, assessment, classifier }: { pr: Schemas["PullRequestDetail"]; effects: boolean; policy: boolean; assessment: boolean; classifier: boolean }) {
  const age = daysSince(pr.opened_at);
  return (
    <>
      <DetailsGrid
        columns={2}
        items={[
          { label: "State", value: <StateBadge state={pr.state} /> },
          { label: "Automerge", value: pr.automerge ? <Badge variant="success">on</Badge> : <Badge variant="muted">off</Badge> },
          { label: "Opened", value: pr.opened_at ? <Time iso={pr.opened_at} /> : "—" },
          { label: "Age", value: age === undefined ? "—" : `${age} days` },
          { label: "Branch", value: <span className="font-mono text-xs">{pr.branch}</span> },
          { label: "Labels", value: pr.labels.length > 0 ? pr.labels.join(", ") : "—" },
          ...(policy && (pr.tier || pr.released_by) ? [{ label: "Tier", value: <ReleaseInfo pr={pr} /> }] : []),
          // The compact assessment: the model's statements are on the
          // page's Assessment tab, framed, never here.
          ...(assessment && pr.assessment ? [{ label: "Assessment", value: <AssessmentSummary a={pr.assessment} risk={classifier} /> }] : []),
        ]}
      />
      {effects && pr.effects ? (
        <DetailSection title="Security">
          <AdvisoryEffects pr={pr} compact />
        </DetailSection>
      ) : null}
      <DetailSection title="Updates">
        {pr.updates.length > 0 ? (
          <ul className="grid gap-2">
            {pr.updates.map((u) => (
              <UpdateRow key={`${u.package_file}:${u.package_name}`} update={u} />
            ))}
          </ul>
        ) : (
          <InlineEmpty>No updates recorded for this branch yet.</InlineEmpty>
        )}
      </DetailSection>
      <DetailSection title="Timeline">{pr.timeline.length > 0 ? <EventTimeline events={pr.timeline} /> : <InlineEmpty>No events.</InlineEmpty>}</DetailSection>
    </>
  );
}
