import { dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { FilterBar } from "@donaldgifford/design-system/blocks/filter-bar";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { ListCard } from "@donaldgifford/design-system/blocks/list-card";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { SegmentedControl } from "@donaldgifford/design-system/blocks/segmented-control";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Button } from "@donaldgifford/design-system/components/button";
import { useMediaQuery } from "@donaldgifford/design-system/hooks/use-media-query";
import { cn } from "@donaldgifford/design-system/lib/utils";
import { DETAIL_INLINE_QUERY, DetailPanel, DetailSection } from "@donaldgifford/design-system/shell/detail-panel";
import { Link, useSearch } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { type FindingFilters, useCapabilities, useFinding, useFindings, useMe, useSources } from "../api/queries";
import { BucketBadge, FindingStateBadge, KevBadge, SeverityBadge, SourceBadge, StateBadge } from "../components/badges";
import { BUCKETS, FixedBy } from "../components/effects";
import { RequireCapability } from "../components/capability";
import { AddFilter, type Preset, RemovableChip } from "../components/chips";
import { PageControls, parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { flag, oneOf, text, useSearchPatch } from "../components/search";
import { clip, TITLE_CAP, UntrustedText } from "../components/untrusted";

// KINDS are the findings' kinds, Vulnerabilities first and the default
// (DESIGN-0013 § Findings).
const KINDS = [
  { value: "vulnerability", label: "Vulnerabilities" },
  { value: "misconfig", label: "Misconfiguration" },
  { value: "secret", label: "Secrets" },
  { value: "license", label: "Licences" },
] as const;
type Kind = (typeof KINDS)[number]["value"];
const KIND_VALUES = KINDS.map((k) => k.value);

export interface FindingsSearch extends ScopeSearch {
  kind?: Kind | undefined;
  repo?: number | undefined;
  severity?: string | undefined;
  state?: string | undefined;
  source?: string | undefined;
  kev?: boolean | undefined;
  fix_state?: string | undefined;
  bucket?: string | undefined;
  advisory?: string | undefined;
  purl?: string | undefined;
  unattached?: boolean | undefined;
  // open is the finding in the panel, by id (a string, as on every page).
  open?: string | undefined;
}

// The filters a chip shows and removes. kind has its own control.
const CHIP_FILTERS = ["repo", "severity", "state", "source", "kev", "fix_state", "bucket", "advisory", "purl", "unattached"] as const;

const positive = (v: unknown) => {
  const n = Number(v);
  return Number.isInteger(n) && n > 0 ? n : undefined;
};

export function parseFindingsSearch(s: Record<string, unknown>): FindingsSearch {
  return {
    ...parseScopeSearch(s),
    kind: oneOf(s.kind, KIND_VALUES),
    repo: positive(s.repo),
    severity: text(s.severity),
    state: text(s.state),
    source: text(s.source),
    kev: flag(s.kev),
    fix_state: text(s.fix_state),
    bucket: text(s.bucket),
    advisory: text(s.advisory),
    purl: text(s.purl),
    unattached: flag(s.unattached) === true ? true : undefined,
    open: positive(s.open) === undefined ? undefined : String(positive(s.open)),
  };
}

export function findingFiltersOf(s: FindingsSearch): FindingFilters {
  return {
    owner: s.owner,
    repo: s.repo,
    kind: s.kind ?? "vulnerability",
    severity: s.severity,
    state: s.state,
    source: s.source,
    kev: s.kev,
    fix_state: s.fix_state,
    bucket: s.bucket,
    advisory: s.advisory,
    purl: s.purl,
    unattached: s.unattached,
  };
}

const PRESETS: readonly Preset<Partial<FindingsSearch>>[] = [
  { label: "critical", patch: { severity: "critical" } },
  { label: "high", patch: { severity: "high" } },
  { label: "known exploited (KEV)", patch: { kev: true } },
  { label: "open only", patch: { state: "open" } },
  { label: "a fix exists", patch: { fix_state: "fixed" } },
];
// With effects on, a finding's bucket is a filter too (DESIGN-0009).
const BUCKET_PRESETS: readonly Preset<Partial<FindingsSearch>>[] = BUCKETS.map((b) => ({ label: b.label.toLowerCase(), patch: { bucket: b.key, state: "open" } }));
// Findings tied to no repository are operators' only (DESIGN-0013).
const OPERATOR_PRESETS: readonly Preset<Partial<FindingsSearch>>[] = [{ label: "unattached", patch: { unattached: true } }];

type Finding = Schemas["Finding"];

// subject is what a finding is about: its advisory, else its rule.
const subject = (f: Pick<Finding, "advisory_id" | "rule_id">) => f.advisory_id ?? f.rule_id ?? "—";

const helper = dataTableColumns<Finding>();
const columnList = [
  helper.accessor("severity", {
    header: "Severity",
    cell: ({ row }) => (
      <span className="flex items-center gap-1">
        <SeverityBadge severity={row.original.severity} />
        {row.original.kev ? <KevBadge /> : null}
      </span>
    ),
  }),
  helper.accessor((f) => subject(f), { id: "subject", header: "Advisory or rule", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue(), 80)}</span> }),
  helper.accessor((f) => f.purl ?? "", {
    id: "package",
    header: "Package",
    cell: ({ row }) =>
      row.original.purl_base || row.original.purl ? (
        <span className="block max-w-[28ch] truncate font-mono text-xs" title={row.original.purl ?? undefined}>
          {clip(row.original.purl_base ?? row.original.purl ?? "", 200)}
          {row.original.version ? <span className="text-muted-foreground">@{clip(row.original.version, 60)}</span> : null}
        </span>
      ) : (
        <span className="text-muted-foreground">—</span>
      ),
    meta: { hideBelow: "compact" },
  }),
  helper.accessor((f) => f.slug ?? "", {
    id: "repository",
    header: "Repository",
    cell: ({ row }) => (row.original.slug ? <span className="font-mono text-xs">{row.original.slug}</span> : <span className="text-muted-foreground">unattached</span>),
  }),
  helper.accessor("sources", {
    header: "Sources",
    cell: ({ getValue }) => <span title={getValue().join(", ")}>{getValue().length}</span>,
    meta: { numeric: true, hideBelow: "lg" },
  }),
  helper.accessor("first_seen_at", { header: "First seen", cell: ({ getValue }) => <Time iso={getValue()} />, meta: { hideBelow: "lg" } }),
  helper.accessor("state", { header: "State", cell: ({ getValue }) => <FindingStateBadge state={getValue()} /> }),
];
const columns = helper.columns(columnList);

// bucketColumn is the finding's bucket and its fix, with effects on
// (DESIGN-0013 § Findings): after the repository.
const bucketColumn = helper.accessor((f) => f.bucket ?? "", {
  id: "bucket",
  header: "Bucket",
  cell: ({ row }) =>
    row.original.bucket ? (
      <span className="flex flex-wrap items-center gap-1.5">
        <BucketBadge bucket={row.original.bucket} />
        <FixedBy f={row.original} />
      </span>
    ) : (
      <span className="text-muted-foreground">—</span>
    ),
  meta: { hideBelow: "compact" },
});
const effectColumns = helper.columns([...columnList.slice(0, 4), bucketColumn, ...columnList.slice(4)]);

// FindingsView is the findings list (DESIGN-0013 § Findings): one row per
// repository and issue, however many sources reported it.
export function FindingsView() {
  return (
    <>
      <PageHeader title="Findings" description="Known issues in the fleet's repositories, most severe first" actions={<PageControls range={false} />} />
      <RequireCapability capability="findings">
        <Findings />
      </RequireCapability>
    </>
  );
}

function Findings() {
  const search = useSearch({ strict: false }) as FindingsSearch;
  const patch = useSearchPatch<FindingsSearch>();
  const operator = useMe().data?.operator === true;
  const { effects } = useCapabilities();
  const inline = useMediaQuery(DETAIL_INLINE_QUERY);
  const list = useFindings(findingFiltersOf(search));
  const active = CHIP_FILTERS.filter((k) => search[k] !== undefined);
  const clearAll = Object.fromEntries(CHIP_FILTERS.map((k) => [k, undefined])) as Partial<FindingsSearch>;
  const selected = search.open === undefined ? undefined : Number(search.open);
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl label="Kind" value={search.kind ?? "vulnerability"} options={KINDS} onValueChange={(next) => patch({ kind: next === "vulnerability" ? undefined : next, open: undefined })} />
        <FilterBar className="flex-1" count={list.isPending ? undefined : `${list.items.length}${list.hasNextPage ? "+" : ""} shown`} {...(active.length > 0 ? { onClear: () => patch(clearAll) } : {})}>
          {active.map((k) => (
            <RemovableChip key={k} name={k} value={String(search[k])} onRemove={() => patch({ [k]: undefined } as Partial<FindingsSearch>)} />
          ))}
          <AddFilter presets={[...PRESETS, ...(effects ? BUCKET_PRESETS : []), ...(operator ? OPERATOR_PRESETS : [])]} onAdd={patch} />
        </FilterBar>
      </div>
      <div className={cn("grid items-start gap-4", selected && inline && "grid-cols-[minmax(0,1fr)_minmax(0,28rem)]")}>
        <ListCard
          list={list}
          columns={effects ? effectColumns : columns}
          label="Findings, most severe first"
          noun="findings"
          empty={<InlineEmpty>No findings match these filters.</InlineEmpty>}
          getRowId={(f) => String(f.id)}
          onRowClick={(f) => patch({ open: String(f.id) })}
          selectedId={selected === undefined ? undefined : String(selected)}
          compact={Boolean(selected && inline)}
        />
        <FindingPanel id={selected} inline={inline} onClose={() => patch({ open: undefined })} />
      </div>
    </>
  );
}

function FindingPanel({ id, inline, onClose }: { id: number | undefined; inline: boolean; onClose: () => void }) {
  const detail = useFinding(id);
  const f = detail.data;
  return (
    <DetailPanel
      open={id !== undefined}
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      inline={inline}
      subject={id === undefined ? undefined : String(id)}
      title={f ? subject(f) : id === undefined ? "" : `Finding ${id}`}
      description={f ? clip(f.title, TITLE_CAP) : undefined}
      footer={
        f?.advisory_id ? (
          <Button variant="outline" size="sm" nativeButton={false} render={<Link to="/advisories/$id" params={{ id: f.advisory_id }} />}>
            Open advisory
          </Button>
        ) : null
      }
    >
      {detail.isError ? <ErrorState error={detail.error} /> : f ? <FindingDetail f={f} /> : id !== undefined ? <InlineLoading /> : null}
    </DetailPanel>
  );
}

// lines is a location's line range: "12" or "12–14".
function lines(l: Schemas["FindingLocation"]): string | undefined {
  if (l.start_line === undefined) return undefined;
  return l.end_line !== undefined && l.end_line !== l.start_line ? `${l.start_line}–${l.end_line}` : String(l.start_line);
}

// staleReport is whether an import source's report has gone unseen past
// the source's stale_after (DESIGN-0008); boopd's own scanners' reports
// are never stale this way.
export function staleReport(r: Pick<Schemas["FindingReport"], "source" | "last_seen_at">, sources: readonly Schemas["Source"][], now = Date.now()): boolean {
  const s = sources.find((x) => x.name === r.source);
  if (!s || s.stale_after_seconds <= 0) return false;
  return now - Date.parse(r.last_seen_at) > s.stale_after_seconds * 1000;
}

function FindingDetail({ f }: { f: Schemas["FindingDetail"] }) {
  const { imports } = useCapabilities();
  // Only an every-owner view reads the sources; anyone else sees no
  // stale label.
  const sources = useSources(imports).data?.items ?? [];
  return (
    <>
      <DetailsGrid
        columns={2}
        items={[
          { label: "Severity", value: <SeverityBadge severity={f.severity} /> },
          { label: "State", value: <FindingStateBadge state={f.state} /> },
          { label: "Fix", value: <StateBadge state={f.fix_state} /> },
          { label: "KEV", value: f.kev ? <KevBadge /> : "no" },
          {
            label: "Repository",
            value:
              f.repo_id && f.slug ? (
                <Link to="/repositories/$id" params={{ id: String(f.repo_id) }} className="font-mono text-xs underline-offset-2 hover:underline">
                  {f.slug}
                </Link>
              ) : (
                "unattached"
              ),
          },
          { label: "Kind", value: <span className="font-mono text-xs">{f.kind}</span> },
          { label: "First seen", value: <Time iso={f.first_seen_at} /> },
          { label: "Last seen", value: <Time iso={f.last_seen_at} /> },
          ...(f.bucket ? [{ label: "Bucket", value: <BucketBadge bucket={f.bucket} /> }] : []),
          ...(f.fixed_by ? [{ label: "Fixed by", value: <FixedBy f={f} /> }] : []),
        ]}
      />
      {f.purl ? (
        <DetailSection title="Package">
          <span className="block break-all font-mono text-xs">{clip(f.purl, 400)}</span>
          {f.distro ? <span className="font-mono text-xs text-muted-foreground">{f.distro}</span> : null}
        </DetailSection>
      ) : null}
      {f.advisory ? (
        <DetailSection title="Advisory">
          {f.advisory.summary ? <UntrustedText text={f.advisory.summary} className="text-sm" /> : <InlineEmpty>No summary.</InlineEmpty>}
        </DetailSection>
      ) : null}
      <DetailSection title="Sources">
        {f.reports.length > 0 ? (
          <ul className="grid gap-2">
            {f.reports.map((r) => (
              <Report key={r.id} r={r} kind={f.kind} stale={staleReport(r, sources)} />
            ))}
          </ul>
        ) : (
          <InlineEmpty>No reports.</InlineEmpty>
        )}
      </DetailSection>
    </>
  );
}

function Report({ r, kind, stale }: { r: Schemas["FindingReport"]; kind: string; stale: boolean }) {
  const at = lines(r.location);
  return (
    <li className="rounded-lg border px-3 py-2 text-xs">
      <div className="flex flex-wrap items-center gap-1.5">
        <SourceBadge source={r.source} stale={stale} />
        <SeverityBadge severity={r.severity} />
        <FindingStateBadge state={r.state} />
        <span className="ml-auto text-muted-foreground">
          last seen <Time iso={r.last_seen_at} />
        </span>
      </div>
      {r.fixed_versions.length > 0 ? (
        <div className="mt-1 font-mono">
          <span className="text-muted-foreground">fixed in </span>
          {clip(r.fixed_versions.join(", "), 200)}
        </div>
      ) : null}
      {r.location.file ? (
        <div className="mt-1 break-all font-mono">
          {clip(r.location.file, 300)}
          {at ? `:${at}` : ""}
        </div>
      ) : null}
      {r.location.resource ? <div className="mt-1 break-all font-mono text-muted-foreground">{clip(r.location.resource, 300)}</div> : null}
      {r.location.path && r.location.path.length > 0 ? <div className="mt-1 break-all font-mono text-muted-foreground">{clip(r.location.path.join(" → "), 400)}</div> : null}
      {kind === "secret" ? <div className="mt-1 text-muted-foreground">The match is never stored, so there is none to show.</div> : null}
    </li>
  );
}
