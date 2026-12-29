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
import { useMediaQuery } from "@donaldgifford/design-system/hooks/use-media-query";
import { cn } from "@donaldgifford/design-system/lib/utils";
import { DETAIL_INLINE_QUERY, DetailPanel, DetailSection } from "@donaldgifford/design-system/shell/detail-panel";
import { Link, useSearch } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { type ImportFilters, useImport, useImports } from "../api/queries";
import { ImportOutcomeBadge } from "../components/badges";
import { RequireCapability } from "../components/capability";
import { RemovableChip } from "../components/chips";
import { parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { ALL, allOr, oneOf, text, useSearchPatch } from "../components/search";
import { clip, TITLE_CAP, UntrustedText } from "../components/untrusted";
import { count } from "../lib/format";

const OUTCOMES = ["applied", "rejected"] as const;

// ImportsSearch is the page's URL: the source chip, the outcome control
// and the open import (DESIGN-0013 § Routes).
export interface ImportsSearch extends ScopeSearch {
  source?: string | undefined;
  outcome?: (typeof OUTCOMES)[number] | undefined;
  open?: string | undefined;
}

export function parseImportsSearch(s: Record<string, unknown>): ImportsSearch {
  return { ...parseScopeSearch(s), source: text(s.source), outcome: oneOf(s.outcome, OUTCOMES), open: text(s.open) };
}

export const importFiltersOf = (s: ImportsSearch): ImportFilters => ({ source: s.source, outcome: s.outcome });

type Import = Schemas["Import"];

// Subject is what an import was about: its repository, or "unattached"
// with the name the document gave when boopd knows no such repository.
function Subject({ i }: { i: Import }) {
  if (i.repo_id && i.slug)
    return (
      <Link to="/repositories/$id" params={{ id: String(i.repo_id) }} className="font-mono text-xs underline-offset-2 hover:underline">
        {i.slug}
      </Link>
    );
  return <span className="text-muted-foreground">unattached</span>;
}

const helper = dataTableColumns<Import>();
const columns = helper.columns([
  helper.accessor("received_at", { header: "Received", cell: ({ getValue }) => <Time iso={getValue()} /> }),
  helper.accessor("source", { header: "Source", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  helper.accessor("format", { header: "Format", cell: ({ getValue }) => <Badge variant="muted">{getValue()}</Badge>, meta: { hideBelow: "compact" } }),
  helper.accessor((i) => i.slug ?? "", { id: "repository", header: "Repository", cell: ({ row }) => <Subject i={row.original} /> }),
  helper.accessor("outcome", { header: "Outcome", cell: ({ getValue }) => <ImportOutcomeBadge outcome={getValue()} /> }),
  helper.accessor("findings", { header: "Findings", cell: ({ getValue }) => count(getValue()), meta: { numeric: true } }),
  helper.accessor("components", { header: "Components", cell: ({ getValue }) => count(getValue()), meta: { numeric: true, hideBelow: "lg" } }),
  helper.accessor("advisories", { header: "Advisories", cell: ({ getValue }) => count(getValue()), meta: { numeric: true, hideBelow: "lg" } }),
]);

// ImportsView is every document an import source received, newest
// first, with what came of it (DESIGN-0013 § Sources and imports). An
// owner sees the imports of their repositories; an import tied to none
// is an operator's only (the API's rule).
export function ImportsView() {
  return (
    <>
      <PageHeader title="Imports" description="Documents import sources sent, newest first, and what came of each" />
      <RequireCapability capability="imports">
        <Imports />
      </RequireCapability>
    </>
  );
}

function Imports() {
  const search = useSearch({ strict: false }) as ImportsSearch;
  const patch = useSearchPatch<ImportsSearch>();
  const inline = useMediaQuery(DETAIL_INLINE_QUERY);
  const list = useImports(importFiltersOf(search));
  const selected = search.open;
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          label="Outcome"
          value={search.outcome ?? ALL}
          options={[
            { value: ALL, label: "All" },
            { value: "applied", label: "Applied" },
            { value: "rejected", label: "Rejected" },
          ]}
          onValueChange={(next) => patch({ outcome: oneOf(allOr(next), OUTCOMES), open: undefined })}
        />
        <FilterBar className="flex-1" count={list.isPending ? undefined : `${list.items.length}${list.hasNextPage ? "+" : ""} shown`} {...(search.source ? { onClear: () => patch({ source: undefined }) } : {})}>
          {search.source ? <RemovableChip name="source" value={search.source} onRemove={() => patch({ source: undefined })} /> : null}
        </FilterBar>
      </div>
      <div className={cn("grid items-start gap-4", selected && inline && "grid-cols-[minmax(0,1fr)_minmax(0,28rem)]")}>
        <ListCard
          list={list}
          columns={columns}
          label="Imports, newest first"
          noun="imports"
          empty={<InlineEmpty>No imports match these filters.</InlineEmpty>}
          getRowId={(i) => i.id}
          onRowClick={(i) => patch({ open: i.id })}
          selectedId={selected}
          compact={Boolean(selected && inline)}
        />
        <ImportPanel id={selected} inline={inline} onClose={() => patch({ open: undefined })} />
      </div>
    </>
  );
}

function ImportPanel({ id, inline, onClose }: { id: string | undefined; inline: boolean; onClose: () => void }) {
  const detail = useImport(id);
  const i = detail.data;
  return (
    <DetailPanel
      open={id !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      inline={inline}
      subject={id}
      title={i ? `${i.source} import` : "Import"}
      description={i ? <span className="font-mono text-xs">{i.id}</span> : undefined}
    >
      {detail.isError ? <ErrorState error={detail.error} /> : i ? <ImportDetail i={i} /> : id !== undefined ? <InlineLoading /> : null}
    </DetailPanel>
  );
}

function ImportDetail({ i }: { i: Import }) {
  return (
    <>
      <DetailsGrid
        columns={2}
        items={[
          { label: "Outcome", value: <ImportOutcomeBadge outcome={i.outcome} /> },
          { label: "Repository", value: <Subject i={i} /> },
          { label: "Source", value: <span className="font-mono text-xs">{i.source}</span> },
          { label: "Mode", value: i.mode },
          { label: "Format", value: <span className="font-mono text-xs">{i.format}</span> },
          { label: "Whole view", value: i.full ? "yes: it resolved what it left out" : "no" },
          { label: "Received", value: <Time iso={i.received_at} /> },
          { label: "Applied", value: i.applied_at ? <Time iso={i.applied_at} /> : "—" },
          { label: "Findings", value: count(i.findings) },
          { label: "Components", value: count(i.components) },
          { label: "Advisories", value: count(i.advisories) },
          { label: "Size", value: `${count(i.size)} bytes` },
        ]}
      />
      {i.reject_reason ? (
        <DetailSection title="Rejected because">
          <UntrustedText text={i.reject_reason} max={TITLE_CAP * 2} className="text-sm" />
          <span className="text-xs text-muted-foreground">Nothing of it was applied.</span>
        </DetailSection>
      ) : null}
      {i.subject ? (
        <DetailSection title={i.unmatched ? "Unmatched subject" : "Subject"}>
          <span className="block break-all font-mono text-xs">{clip(i.subject, TITLE_CAP)}</span>
          {i.unmatched ? <span className="text-xs text-muted-foreground">The document named a repository boopd does not know.</span> : null}
        </DetailSection>
      ) : null}
      <DetailSection title="SHA-256">
        <span className="block break-all font-mono text-xs">{i.sha256}</span>
      </DetailSection>
    </>
  );
}
