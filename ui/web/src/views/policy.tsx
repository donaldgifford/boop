import { DataTable, dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty } from "@donaldgifford/design-system/blocks/inline-state";
import { ListCard } from "@donaldgifford/design-system/blocks/list-card";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { SlotMeter } from "@donaldgifford/design-system/blocks/slot-meter";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Card, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { Link, useNavigate, useSearch } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { usePolicies } from "../api/queries";
import { PolicyModeBadge, TierBadge } from "../components/badges";
import { RequireCapability } from "../components/capability";
import { PageControls, type ScopeSearch } from "../components/PageControls";
import { FALLBACK_REASONS, NOT_ENFORCED, words } from "../components/policy";
import { count } from "../lib/format";
import { age } from "./sources";

type Summary = Schemas["PolicySummary"];
type Row = Schemas["PolicyRepository"];

// slotsText is a policy's slot settings: "5 (1 routine, +2 overflow)".
export function slotsText(p: Pick<Summary, "slots" | "reserved_routine" | "overflow">): string {
  const extra = [p.reserved_routine > 0 ? `${p.reserved_routine} routine` : "", p.overflow > 0 ? `+${p.overflow} overflow` : ""].filter(Boolean);
  return extra.length > 0 ? `${p.slots} (${extra.join(", ")})` : String(p.slots);
}

const policyHelper = dataTableColumns<Summary>();
const policyColumns = (defaultPolicy: string | undefined) =>
  policyHelper.columns([
    policyHelper.accessor("name", {
      header: "Policy",
      cell: ({ row }) => (
        <span className="flex items-center gap-1.5">
          <span className="font-mono text-xs">{row.original.name}</span>
          {row.original.name === defaultPolicy ? <Badge variant="muted">default</Badge> : null}
        </span>
      ),
    }),
    policyHelper.accessor("mode", { header: "Mode", cell: ({ getValue }) => <PolicyModeBadge mode={getValue()} /> }),
    policyHelper.accessor("slots", { header: "Slots", cell: ({ row }) => <span className="font-mono text-xs">{slotsText(row.original)}</span>, meta: { numeric: true } }),
    policyHelper.accessor("min_tier", { header: "Min tier", cell: ({ getValue }) => <TierBadge tier={getValue()} />, meta: { hideBelow: "compact" } }),
    policyHelper.accessor("epss_promote", { header: "EPSS promote", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { numeric: true, hideBelow: "lg" } }),
    policyHelper.accessor("introduces_demote", { header: "Introduces demote", cell: ({ getValue }) => (getValue() ? "yes" : "no"), meta: { hideBelow: "lg" } }),
    policyHelper.accessor("renovate_alerts", { header: "Renovate alerts", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "lg" } }),
    policyHelper.accessor("max_findings_age_seconds", { header: "Max findings age", cell: ({ getValue }) => age(getValue()), meta: { numeric: true, hideBelow: "xl" } }),
    policyHelper.accessor("max_db_age_seconds", { header: "Max database age", cell: ({ getValue }) => age(getValue()), meta: { numeric: true, hideBelow: "xl" } }),
    policyHelper.accessor("repositories", { header: "Repositories", cell: ({ getValue }) => count(getValue()), meta: { numeric: true } }),
  ]);

// whyText is a repository's plan in words: why it fell back or why the
// gate is not enforced; empty when the policy applied.
export function whyText(r: Pick<Row, "fallback_reason" | "not_enforced">): string {
  if (r.fallback_reason) return `ran as annotate: ${words(FALLBACK_REASONS, r.fallback_reason)}`;
  if (r.not_enforced) return `not enforced: ${words(NOT_ENFORCED, r.not_enforced)}`;
  return "";
}

const repoHelper = dataTableColumns<Row>();
const repoColumns = repoHelper.columns([
  repoHelper.accessor("slug", {
    header: "Repository",
    cell: ({ row }) => (
      <Link
        to="/repositories/$id"
        params={{ id: String(row.original.repo_id) }}
        search={{ tab: "security" }}
        className="relative z-10 font-mono text-xs underline-offset-2 hover:underline"
      >
        {row.original.slug}
      </Link>
    ),
  }),
  repoHelper.accessor((r) => r.policy ?? "", {
    id: "policy",
    header: "Policy",
    cell: ({ row }) => (row.original.policy ? <span className="font-mono text-xs">{row.original.policy}</span> : <span className="text-muted-foreground">none</span>),
  }),
  repoHelper.accessor((r) => r.effective_mode ?? "", {
    id: "mode",
    header: "Mode",
    cell: ({ row }) => <ModeCell row={row.original} />,
  }),
  repoHelper.accessor((r) => r.slots_in_use ?? -1, {
    id: "slots",
    header: "Slots in use",
    cell: ({ row }) => <SlotsCell row={row.original} />,
    meta: { hideBelow: "compact" },
  }),
  repoHelper.accessor((r) => r.held ?? 0, {
    id: "held",
    header: "Held",
    cell: ({ row }) => (row.original.held === undefined ? <span className="text-muted-foreground">—</span> : count(row.original.held)),
    meta: { numeric: true, hideBelow: "compact" },
  }),
  repoHelper.accessor((r) => r.planned_at ?? "", {
    id: "planned",
    header: "Planned",
    cell: ({ row }) => (row.original.planned_at ? <Time iso={row.original.planned_at} style="relative" /> : <span className="text-muted-foreground">never</span>),
    meta: { hideBelow: "lg" },
  }),
]);

// ModeCell is the mode the newest plan ran under, and why when it is not
// the policy's own.
function ModeCell({ row }: { row: Row }) {
  if (!row.effective_mode) return <span className="text-muted-foreground">—</span>;
  const why = whyText(row);
  return (
    <span className="flex flex-wrap items-center gap-1.5">
      <PolicyModeBadge mode={row.effective_mode} />
      {row.fallback_reason ? <PolicyModeBadge mode="fallback" /> : null}
      {row.not_enforced ? <Badge variant="warning">not enforced</Badge> : null}
      {why ? <span className="text-xs">{why}</span> : null}
    </span>
  );
}

function SlotsCell({ row }: { row: Row }) {
  if (row.slots_in_use === undefined || row.slots === undefined) return <span className="text-muted-foreground">—</span>;
  return <SlotMeter filled={row.slots_in_use} slots={row.slots} overflow={Math.max(0, row.slots_in_use - row.slots)} label={`Slots in use in ${row.slug}`} />;
}

// PolicyView is the configured security policies and the repositories
// under them (DESIGN-0013 § Policy): read-only, each row opening the
// repository's Security tab.
export function PolicyView() {
  return (
    <>
      <PageHeader title="Policy" description="Security policies from boopd.hcl and the repositories under them" actions={<PageControls range={false} />} />
      <RequireCapability capability="policy">
        <Policies />
      </RequireCapability>
    </>
  );
}

function Policies() {
  const search = useSearch({ strict: false }) as ScopeSearch;
  const navigate = useNavigate();
  const list = usePolicies({ owner: search.owner });
  const first = list.data?.pages[0];
  return (
    <>
      <Card className="gap-0 pb-0">
        <CardHeader className="pb-3">
          <CardTitle render={<h2 />}>Policies</CardTitle>
          <CardDescription>Each security_policy block, with the onboarded repositories in your scope it covers.</CardDescription>
        </CardHeader>
        {list.isError ? (
          <ErrorState error={list.error} onRetry={() => void list.refetch()} />
        ) : (
          <DataTable
            columns={policyColumns(first?.default_policy)}
            data={first?.policies ?? []}
            isLoading={list.isPending}
            label="Policies"
            bare
            sortable={false}
            getRowId={(p) => p.name}
            empty={<InlineEmpty>No security policies are configured.</InlineEmpty>}
          />
        )}
      </Card>
      <ListCard
        list={list}
        columns={repoColumns}
        label="Repositories and their newest plan"
        noun="repositories"
        getRowId={(r) => String(r.repo_id)}
        onRowClick={(r) => void navigate({ to: "/repositories/$id", params: { id: String(r.repo_id) }, search: { tab: "security" } })}
        empty={<InlineEmpty>No onboarded repositories in scope.</InlineEmpty>}
      />
    </>
  );
}
