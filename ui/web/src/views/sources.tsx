import { DataTable, dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty } from "@donaldgifford/design-system/blocks/inline-state";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Card, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { isApiError } from "@donaldgifford/design-system/lib/errors";
import { Link } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { useCapabilities, useScanners, useSources } from "../api/queries";
import { StaleBadge } from "../components/badges";
import { RequireCapability } from "../components/capability";
import { clip } from "../components/untrusted";
import { count } from "../lib/format";

// age is a span of seconds as its largest unit or two: "3 d 4 h", "5 h",
// "12 min".
export function age(seconds: number | null | undefined): string {
  if (seconds === null || seconds === undefined) return "—";
  const m = Math.floor(seconds / 60);
  const h = Math.floor(m / 60);
  const d = Math.floor(h / 24);
  if (d > 0) return h % 24 > 0 ? `${d} d ${h % 24} h` : `${d} d`;
  if (h > 0) return `${h} h`;
  return `${m} min`;
}

type Source = Schemas["Source"];

const sourceHelper = dataTableColumns<Source>();
const sourceColumns = sourceHelper.columns([
  sourceHelper.accessor("name", {
    header: "Source",
    cell: ({ row }) => (
      <span className="flex items-center gap-1.5">
        <Link to="/imports" search={{ source: row.original.name }} className="font-mono text-xs underline-offset-2 hover:underline">
          {row.original.name}
        </Link>
        {row.original.stale ? <StaleBadge /> : null}
      </span>
    ),
  }),
  sourceHelper.accessor("adapter", { header: "Adapter", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "compact" } }),
  sourceHelper.accessor("mode", { header: "Mode", cell: ({ getValue }) => <Badge variant="muted">{getValue()}</Badge>, meta: { hideBelow: "lg" } }),
  sourceHelper.accessor("last_ok_at", { header: "Last import", cell: ({ getValue }) => (getValue() ? <Time iso={getValue() ?? ""} style="relative" /> : <span className="text-muted-foreground">never</span>) }),
  sourceHelper.accessor("documents", { header: "Documents, 24 h", cell: ({ getValue }) => count(getValue()), meta: { numeric: true } }),
  sourceHelper.accessor("findings", { header: "Findings, 24 h", cell: ({ getValue }) => count(getValue()), meta: { numeric: true, hideBelow: "lg" } }),
  sourceHelper.accessor("rejects", {
    header: "Rejects, 24 h",
    cell: ({ row }) =>
      row.original.rejects > 0 ? (
        <Link to="/imports" search={{ source: row.original.name, outcome: "rejected" }} className="text-destructive underline-offset-2 hover:underline">
          {count(row.original.rejects)}
        </Link>
      ) : (
        "0"
      ),
    meta: { numeric: true },
  }),
  sourceHelper.accessor("open_findings", {
    header: "Open findings",
    cell: ({ row }) => (
      <span>
        {count(row.original.open_findings)}
        {row.original.stale_findings > 0 ? <span className="text-warning"> ({count(row.original.stale_findings)} stale)</span> : null}
      </span>
    ),
    meta: { numeric: true, hideBelow: "lg" },
  }),
  sourceHelper.accessor((s) => s.last_error ?? "", {
    id: "error",
    header: "Last error",
    cell: ({ row }) =>
      row.original.last_error ? (
        <span className="block max-w-[32ch] truncate text-xs" title={clip(row.original.last_error, 300)}>
          {clip(row.original.last_error, 300)}
        </span>
      ) : (
        <span className="text-muted-foreground">—</span>
      ),
    meta: { hideBelow: "xl" },
  }),
]);

type Scanner = Schemas["Scanner"];

const scannerHelper = dataTableColumns<Scanner>();
const scannerColumns = scannerHelper.columns([
  scannerHelper.accessor("name", { header: "Runner", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  scannerHelper.accessor("phase", { header: "Phase", cell: ({ getValue }) => <Badge variant="muted">{getValue()}</Badge> }),
  scannerHelper.accessor("image", {
    header: "Image",
    cell: ({ getValue }) => (
      <span className="block max-w-[40ch] truncate font-mono text-xs" title={getValue()}>
        {getValue()}
      </span>
    ),
    meta: { hideBelow: "compact" },
  }),
  scannerHelper.accessor("dbVersion", { header: "Database", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue() ?? "—"}</span>, meta: { hideBelow: "lg" } }),
  scannerHelper.accessor("dbAgeSeconds", {
    header: "Database age",
    cell: ({ row }) =>
      row.original.dbAgeSeconds === undefined ? (
        <span className="text-muted-foreground">—</span>
      ) : (
        <span className="flex items-center justify-end gap-1.5">
          {age(row.original.dbAgeSeconds)}
          {row.original.dbStale ? <StaleBadge /> : null}
        </span>
      ),
    meta: { numeric: true },
  }),
  scannerHelper.accessor("lastSuccessAt", {
    header: "Last success",
    cell: ({ getValue }) => (getValue() ? <Time iso={getValue() ?? ""} style="relative" /> : <span className="text-muted-foreground">never</span>),
  }),
]);

// SourcesView is the import sources and boopd's scanners (DESIGN-0013 §
// Sources and imports, OQ10): each source's last import, its counts over
// the last day and a stale badge; each runner's image and database age.
export function SourcesView() {
  return (
    <>
      <PageHeader title="Sources" description="Where findings come from: import sources and boopd's scanners" />
      <RequireCapability capability={["imports", "scans"]}>
        <Sources />
      </RequireCapability>
    </>
  );
}

function Sources() {
  const caps = useCapabilities();
  return (
    <>
      {caps.imports ? <SourceList /> : null}
      {caps.scans ? <ScannerList /> : null}
    </>
  );
}

function SourceList() {
  const sources = useSources();
  // Source status needs an every-owner view (DESIGN-0013 OQ12 as the API
  // has it); anyone else sees their imports on the Imports page.
  const forbidden = sources.isError && isApiError(sources.error) && sources.error.status === 403;
  return (
    <Card className="gap-0 pb-0">
      <CardHeader className="pb-3">
        <CardTitle render={<h2 />}>Import sources</CardTitle>
        <CardDescription>A source is stale when no document was applied within its stale_after.</CardDescription>
      </CardHeader>
      {forbidden ? (
        <InlineEmpty>Source status needs a view of every owner. Your imports are on the Imports page.</InlineEmpty>
      ) : sources.isError ? (
        <ErrorState error={sources.error} onRetry={() => void sources.refetch()} />
      ) : (
        <DataTable
          columns={sourceColumns}
          data={sources.data?.items ?? []}
          isLoading={sources.isPending}
          label="Import sources"
          bare
          sortable={false}
          getRowId={(s) => s.name}
          empty={<InlineEmpty>No import sources are configured.</InlineEmpty>}
        />
      )}
    </Card>
  );
}

function ScannerList() {
  const scanners = useScanners();
  return (
    <Card className="gap-0 pb-0">
      <CardHeader className="pb-3">
        <CardTitle render={<h2 />}>Scanners</CardTitle>
        <CardDescription>boopd's own runners; a match runner's database is stale past its max_age.</CardDescription>
      </CardHeader>
      {scanners.isError ? (
        <ErrorState error={scanners.error} onRetry={() => void scanners.refetch()} />
      ) : (
        <DataTable
          columns={scannerColumns}
          data={scanners.data?.items ?? []}
          isLoading={scanners.isPending}
          label="Scanners"
          bare
          sortable={false}
          getRowId={(s) => s.name}
          empty={<InlineEmpty>No scanners are configured.</InlineEmpty>}
        />
      )}
    </Card>
  );
}
