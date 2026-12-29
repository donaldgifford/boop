import { BarList } from "@donaldgifford/design-system/blocks/bar-list";
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { ListCard } from "@donaldgifford/design-system/blocks/list-card";
import { SegmentedControl } from "@donaldgifford/design-system/blocks/segmented-control";
import { List, ListRow } from "@donaldgifford/design-system/blocks/list-row";
import { LoadMore } from "@donaldgifford/design-system/blocks/load-more";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { SeverityCounts, tally } from "@donaldgifford/design-system/blocks/severity-counts";
import { StatStrip } from "@donaldgifford/design-system/blocks/stat-strip";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Button } from "@donaldgifford/design-system/components/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { Input } from "@donaldgifford/design-system/components/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@donaldgifford/design-system/components/tabs";
import { isApiError } from "@donaldgifford/design-system/lib/errors";
import { IconDownload, IconExternalLink, IconRadar, IconRefresh } from "@tabler/icons-react";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useEffect, useState } from "react";

import type { Schemas } from "../api/client";
import {
  type Capabilities,
  inProgress,
  sbomPath,
  scanning,
  useCapabilities,
  useDashboardItems,
  useMe,
  usePullRequests,
  useRecheck,
  useRepository,
  useRepositoryComponents,
  useRepositoryDependencies,
  useRepositoryEvents,
  useRepositoryRuns,
  useRepositoryScans,
  useRepositorySecurity,
  useRescan,
} from "../api/queries";
import { BucketBadge, KevBadge, SeverityBadge, StateBadge, stateVariant } from "../components/badges";
import { CapabilityOff } from "../components/capability";
import { bucketLabel, BUCKETS, FixedBy, severityTally } from "../components/effects";
import { EventTimeline } from "../components/events";
import { PolicyCard } from "../components/policy";
import { Endpoint, parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { repositoryRunColumns } from "../components/runs";
import { oneOf, text } from "../components/search";
import { clip } from "../components/untrusted";
import { dashboardURL, WaitingSections } from "../components/waiting";
import { duration } from "../lib/format";
import { prId, repositoryPullColumns } from "./pulls";

const TABS = ["timeline", "security", "runs", "pulls", "waiting", "dependencies", "scans", "config"] as const;
type Tab = (typeof TABS)[number];

// SCOPES are a component's scope in the SBOM view.
const SCOPES = ["direct", "transitive", "unknown"] as const;

export interface RepositorySearch extends ScopeSearch {
  tab?: Tab | undefined;
  // view, scope and q are the Dependencies tab's: "components" is the
  // SBOM view (DESIGN-0013 § Repository), filtered by scope and text.
  view?: "components" | undefined;
  scope?: string | undefined;
  q?: string | undefined;
}

export function parseRepositorySearch(search: Record<string, unknown>): RepositorySearch {
  const out: RepositorySearch = parseScopeSearch(search);
  const tab = search.tab;
  if (typeof tab === "string" && (TABS as readonly string[]).includes(tab) && tab !== "timeline") out.tab = tab as Tab;
  if (search.view === "components") out.view = "components";
  const scope = oneOf(search.scope, SCOPES);
  if (scope) out.scope = scope;
  const q = text(search.q);
  if (q) out.q = q;
  return out;
}

export function RepositoryView() {
  const { id: raw } = useParams({ strict: false }) as { id: string };
  const id = Number(raw);
  const repo = useRepository(id);
  if (repo.isError) return <ErrorState error={repo.error} onRetry={() => void repo.refetch()} />;
  if (!repo.data) return <InlineLoading />;
  return <Repository repo={repo.data} />;
}

function Repository({ repo }: { repo: Schemas["RepositoryDetail"] }) {
  const search = useSearch({ strict: false }) as RepositorySearch;
  const navigate = useNavigate();
  const caps = useCapabilities();
  const scans = useRepositoryScans(repo.id, showScans(caps));
  const lastScan = caps.scans ? scans.items[0] : undefined;
  const live = inProgress(repo);
  const tab = search.tab ?? "timeline";
  return (
    <>
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            <span className="font-mono">{repo.slug}</span>
            <StateBadge state={repo.state} />
            {lastScan ? <ScanStateBadge scan={lastScan} prefix /> : null}
          </span>
        }
        description={<Endpoint path={`/api/v1/repositories/${repo.id}`} />}
        actions={
          <span className="flex items-center gap-2">
            <DashboardButton repo={repo} />
            <RecheckButton id={repo.id} />
            {caps.scans ? <RescanButton id={repo.id} /> : null}
          </span>
        }
      />
      <Card className="py-0">
        <StatStrip
          items={[
            { label: "Live phase", value: repo.live ? (repo.phase ?? "—") : "unknown", sub: phaseSub(repo) },
            { label: "Profile", value: repo.profile },
            { label: "Last run", value: repo.last_outcome ?? "—", sub: repo.last_run_at ? <Time iso={repo.last_run_at} /> : undefined },
            ...(caps.scans ? [{ label: "Last scan", value: lastScan ? scanLabel(lastScan) : "—", sub: lastScan ? scanSub(lastScan) : undefined }] : []),
            // Relative, with the time under it: a date and time is wider
            // than a stat's value has room for.
            { label: "Next due", value: repo.next_due ? <Time iso={repo.next_due} style="relative" /> : "—", sub: repo.next_due ? <Time iso={repo.next_due} /> : undefined },
            { label: "Open pull requests", value: repo.open_prs },
            { label: "Waiting", value: repo.waiting },
          ]}
        />
      </Card>
      <Tabs value={tab} onValueChange={(next) => void navigate({ to: ".", search: (prev) => ({ ...prev, tab: next === "timeline" ? undefined : (next as Tab) }) })}>
        <TabsList variant="line">
          <TabsTrigger value="timeline">Timeline</TabsTrigger>
          {caps.effects ? <TabsTrigger value="security">Security</TabsTrigger> : null}
          <TabsTrigger value="runs">Runs</TabsTrigger>
          <TabsTrigger value="pulls">Pull requests</TabsTrigger>
          <TabsTrigger value="waiting">Waiting</TabsTrigger>
          <TabsTrigger value="dependencies">Dependencies</TabsTrigger>
          {showScans(caps) ? <TabsTrigger value="scans">Scans</TabsTrigger> : null}
          <TabsTrigger value="config">Config</TabsTrigger>
        </TabsList>
        <TabsContent value="timeline">
          <TimelineTab id={repo.id} live={live} />
        </TabsContent>
        {tab === "security" ? <TabsContent value="security">{caps.effects ? <SecurityTab id={repo.id} policy={caps.policy} /> : <CapabilityOff capability="effects" />}</TabsContent> : null}
        <TabsContent value="runs">
          <RunsTab id={repo.id} live={live} />
        </TabsContent>
        <TabsContent value="pulls">
          <PullsTab id={repo.id} />
        </TabsContent>
        <TabsContent value="waiting">
          <WaitingTab id={repo.id} effects={caps.effects} policy={caps.policy} />
        </TabsContent>
        <TabsContent value="dependencies">{caps.findings ? <SecureDependenciesTab id={repo.id} /> : <DependenciesTab id={repo.id} />}</TabsContent>
        {tab === "scans" ? <TabsContent value="scans">{showScans(caps) ? <ScansTab list={scans} /> : <CapabilityOff capability="scans" />}</TabsContent> : null}
        <TabsContent value="config">
          <ConfigTab repo={repo} />
        </TabsContent>
      </Tabs>
    </>
  );
}

// showScans is whether the Scans tab is offered: a repository's scans
// are boopd's own and its imports (DESIGN-0007, DESIGN-0008).
const showScans = (caps: Capabilities) => caps.scans || caps.imports;

// scanLabel is a scan's state: its outcome, or "running" until it has
// one.
const scanLabel = (s: Schemas["Scan"]) => (scanning(s) ? "running" : s.outcome);

function scanSub(s: Schemas["Scan"]) {
  if (scanning(s)) return <>since <Time iso={s.started_at} /></>;
  return s.finished_at ? <Time iso={s.finished_at} /> : undefined;
}

// ScanStateBadge is a scan's state; in the header it says "scan" so it
// does not read as the run state beside it.
function ScanStateBadge({ scan, prefix = false }: { scan: Schemas["Scan"]; prefix?: boolean }) {
  const label = scanLabel(scan);
  return <Badge variant={stateVariant(label)}>{prefix ? `scan ${label}` : label}</Badge>;
}

function phaseSub(repo: Schemas["RepositoryDetail"]) {
  if (!repo.live) return "Temporal did not answer";
  if (repo.running_since) return <>since <Time iso={repo.running_since} /></>;
  if (repo.budget_wait_until) return <>until <Time iso={repo.budget_wait_until} /></>;
  return undefined;
}

// DashboardButton opens the repository's Dependency Dashboard on GitHub,
// for everyone who can see the repository.
function DashboardButton({ repo }: { repo: Schemas["RepositoryDetail"] }) {
  return (
    <Button
      variant="outline"
      size="sm"
      nativeButton={false}
      render={<a href={dashboardURL(repo.slug, repo.dashboard_url)} target="_blank" rel="noopener noreferrer" />}
    >
      <IconExternalLink aria-hidden="true" className="size-3.5" />
      Dashboard
    </Button>
  );
}

// RecheckButton is for operators only; a viewer never sees it (the API
// would answer 403 anyway).
function RecheckButton({ id }: { id: number }) {
  const me = useMe();
  const recheck = useRecheck(id);
  if (!me.data?.operator) return null;
  return (
    <span className="flex items-center gap-2">
      <span role="status" className="text-xs text-muted-foreground">
        {recheck.isSuccess ? (recheck.data.deduplicated ? "Already requested in the last minute" : "Recheck requested") : null}
        {recheck.isError ? "Recheck failed" : null}
      </span>
      <Button variant="outline" size="sm" disabled={recheck.isPending} onClick={() => recheck.mutate()}>
        <IconRefresh aria-hidden="true" className="size-3.5" />
        Recheck
      </Button>
    </span>
  );
}

// rescanMessage is the outcome of a rescan, as the status line says it.
function rescanMessage(rescan: ReturnType<typeof useRescan>): string | null {
  if (rescan.isSuccess) return rescan.data.deduplicated ? "Already requested in the last minute" : "Rescan requested";
  if (rescan.isError) {
    const e = rescan.error;
    if (isApiError(e) && e.status === 409) return "Rescan failed: no scan workflow for this repository";
    if (isApiError(e) && e.status === 503) return "Rescan failed: Temporal is unavailable";
    return "Rescan failed";
  }
  return null;
}

// RescanButton is for operators only, with scans on; a viewer never sees
// it (the API would answer 403 anyway).
function RescanButton({ id }: { id: number }) {
  const me = useMe();
  const rescan = useRescan(id);
  if (!me.data?.operator) return null;
  return (
    <span className="flex items-center gap-2">
      <span role="status" className="text-xs text-muted-foreground">
        {rescanMessage(rescan)}
      </span>
      <Button variant="outline" size="sm" disabled={rescan.isPending} onClick={() => rescan.mutate()}>
        <IconRadar aria-hidden="true" className="size-3.5" />
        Rescan
      </Button>
    </span>
  );
}

function TimelineTab({ id, live }: { id: number; live: boolean }) {
  const list = useRepositoryEvents(id, live);
  if (list.isError) return <ErrorState error={list.error} onRetry={() => void list.refetch()} />;
  return (
    <Card>
      <CardContent>
        {list.isPending ? (
          <InlineLoading />
        ) : list.items.length === 0 ? (
          <InlineEmpty>No events yet.</InlineEmpty>
        ) : (
          <>
            <EventTimeline events={list.items} />
            <LoadMore loaded={list.items.length} hasMore={list.hasNextPage} loading={list.isFetchingNextPage} onMore={() => void list.fetchNextPage()} noun="events" />
          </>
        )}
      </CardContent>
    </Card>
  );
}

function RunsTab({ id, live }: { id: number; live: boolean }) {
  const list = useRepositoryRuns(id, live);
  return <ListCard list={list} columns={repositoryRunColumns} label="Runs, newest first" noun="runs" getRowId={(r) => r.id} empty={<InlineEmpty>No runs yet.</InlineEmpty>} />;
}

function PullsTab({ id }: { id: number }) {
  const list = usePullRequests({ repo: id, state: "open" });
  const navigate = useNavigate();
  return (
    <ListCard
      list={list}
      columns={repositoryPullColumns}
      label="Open pull requests, oldest first"
      noun="pull requests"
      getRowId={prId}
      onRowClick={(pr) => void navigate({ to: "/pulls", search: { open: prId(pr) } })}
      empty={<InlineEmpty>No open pull requests.</InlineEmpty>}
    />
  );
}

function WaitingTab({ id, effects, policy }: { id: number; effects: boolean; policy: boolean }) {
  return <WaitingSections list={useDashboardItems({ repo: id })} showRepo={false} effects={effects} policy={policy} />;
}

// SecurityTab is the repository's open findings in the four buckets
// (DESIGN-0013 § Repository): their counts as a bar list and each
// bucket's most severe items, every one linking to the findings list.
// With a security policy, its card comes first.
function SecurityTab({ id, policy }: { id: number; policy: boolean }) {
  return (
    <div className="grid gap-3">
      {policy ? <PolicyCard id={id} /> : null}
      <Buckets id={id} />
    </div>
  );
}

function Buckets({ id }: { id: number }) {
  const sec = useRepositorySecurity(id);
  if (sec.isError) return <ErrorState error={sec.error} onRetry={() => void sec.refetch()} />;
  if (!sec.data) return <InlineLoading />;
  const { buckets, computed_at, db_version } = sec.data;
  const items = buckets.map((b) => ({
    label: b.bucket,
    value: b.counts.total,
    sub: tally(severityTally(b.counts)).short || undefined,
    render: () => (
      <Link to="/findings" search={{ repo: id, bucket: b.bucket }} className="underline-offset-2 hover:underline">
        {bucketLabel(b.bucket)}
      </Link>
    ),
  }));
  return (
    <div className="grid gap-3">
      <Card>
        <CardHeader>
          <CardTitle render={<h3 />}>Open findings by bucket</CardTitle>
          <CardDescription>
            {computed_at ? (
              <>
                where each open vulnerability's fix stands, computed <Time iso={computed_at} style="relative" />
                {db_version ? (
                  <>
                    {" "}
                    at database <span className="font-mono">{db_version}</span>
                  </>
                ) : null}
              </>
            ) : (
              "not computed yet: buckets come with the first effects pass"
            )}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <BarList items={items} share={false} label="Open findings by bucket" />
        </CardContent>
      </Card>
      <div className="grid gap-3 lg:grid-cols-2">
        {buckets.map((b) => (
          <BucketCard key={b.bucket} id={id} bucket={b} />
        ))}
      </div>
    </div>
  );
}

function BucketCard({ id, bucket }: { id: number; bucket: Schemas["SecurityBucket"] }) {
  const about = BUCKETS.find((b) => b.key === bucket.bucket);
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />} className="flex items-center gap-2">
          <BucketBadge bucket={bucket.bucket} />
          <SeverityCounts counts={severityTally(bucket.counts)} />
        </CardTitle>
        {about ? <CardDescription>{about.description}</CardDescription> : null}
      </CardHeader>
      <CardContent>
        {bucket.top.length === 0 ? (
          <InlineEmpty>None.</InlineEmpty>
        ) : (
          <List>
            {bucket.top.map((f) => (
              <ListRow
                key={f.id}
                title={
                  <Link to="/findings" search={{ repo: id, open: String(f.id) }} className="font-mono underline-offset-2 hover:underline">
                    {clip(f.advisory_id ?? f.rule_id ?? f.title, 80)}
                  </Link>
                }
                subtitle={
                  <span className="font-mono">
                    {clip(f.purl_base ?? f.purl ?? "", 200)}
                    {f.version ? `@${clip(f.version, 60)}` : ""}
                  </span>
                }
                trailing={
                  <>
                    <FixedBy f={f} />
                    <SeverityBadge severity={f.severity} />
                    {f.kev ? <KevBadge /> : null}
                  </>
                }
              />
            ))}
          </List>
        )}
        {bucket.counts.total > bucket.top.length ? (
          <Link to="/findings" search={{ repo: id, bucket: bucket.bucket }} className="mt-2 inline-block text-xs underline-offset-2 hover:underline">
            All {bucket.counts.total} in Findings
          </Link>
        ) : null}
      </CardContent>
    </Card>
  );
}

const depHelper = dataTableColumns<Schemas["Dependency"]>();
const dependencyColumns = depHelper.columns([
  depHelper.accessor("package_name", { header: "Package", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  depHelper.accessor("current_version", {
    header: "Version",
    cell: ({ row }) => <span className="font-mono text-xs">{row.original.current_version || row.original.current_value}</span>,
  }),
  depHelper.accessor("manager", { header: "Manager", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  depHelper.accessor("package_file", { header: "File", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "lg" } }),
  depHelper.accessor("purl", {
    header: "Package URL",
    cell: ({ getValue }) => {
      const purl = getValue();
      return purl ? (
        <Link to="/packages/$purl" params={{ purl }} className="font-mono text-xs underline-offset-2 hover:underline">
          {purl}
        </Link>
      ) : (
        <span className="text-muted-foreground">—</span>
      );
    },
    meta: { hideBelow: "compact" },
  }),
]);

function DependenciesTab({ id }: { id: number }) {
  const list = useRepositoryDependencies(id);
  return (
    <ListCard
      list={list}
      columns={dependencyColumns}
      label="Dependencies from the last report"
      noun="dependencies"
      getRowId={(d) => `${d.package_file}:${d.manager}:${d.package_name}`}
      empty={<InlineEmpty>No report yet.</InlineEmpty>}
    />
  );
}

// SecureDependenciesTab is the Dependencies tab with findings on: Renovate's
// declared dependencies, or every component of the current SBOM, and the
// SBOM's download.
function SecureDependenciesTab({ id }: { id: number }) {
  const search = useSearch({ strict: false }) as RepositorySearch;
  const navigate = useNavigate();
  const patch = (next: Partial<RepositorySearch>) => void navigate({ to: ".", search: (prev) => ({ ...prev, ...next }) });
  const view = search.view ?? "declared";
  return (
    <div className="grid gap-3">
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          label="Dependencies view"
          value={view}
          options={[
            { value: "declared", label: "Declared" },
            { value: "components", label: "All components" },
          ]}
          onValueChange={(next) => patch({ view: next === "components" ? "components" : undefined, scope: undefined, q: undefined })}
        />
        <Button variant="outline" size="sm" className="ml-auto" nativeButton={false} render={<a href={sbomPath(id)} download />}>
          <IconDownload aria-hidden="true" className="size-3.5" />
          Download SBOM
        </Button>
      </div>
      {view === "components" ? <ComponentsView id={id} scope={search.scope} q={search.q} onChange={patch} /> : <DependenciesTab id={id} />}
    </div>
  );
}

const compHelper = dataTableColumns<Schemas["Component"]>();
const componentColumns = compHelper.columns([
  compHelper.accessor("purl_base", {
    header: "Package",
    cell: ({ row }) => (
      <Link to="/packages/$purl" params={{ purl: row.original.purl_base }} className="font-mono text-xs underline-offset-2 hover:underline">
        {row.original.purl_base}
      </Link>
    ),
  }),
  compHelper.accessor("version", { header: "Version", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue() || "—"}</span> }),
  compHelper.accessor("scope", { header: "Scope", cell: ({ getValue }) => <Badge variant="muted">{getValue()}</Badge> }),
  compHelper.accessor("source", { header: "Source", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "compact" } }),
  compHelper.accessor("locations", {
    header: "Found in",
    cell: ({ getValue }) => <span className="block max-w-[32ch] truncate font-mono text-xs" title={getValue().join(", ")}>{getValue().join(", ") || "—"}</span>,
    meta: { hideBelow: "lg" },
  }),
]);

function ComponentsView({ id, scope, q, onChange }: { id: number; scope: string | undefined; q: string | undefined; onChange: (p: Partial<RepositorySearch>) => void }) {
  const list = useRepositoryComponents(id, { scope, q });
  const [typed, setTyped] = useState(q ?? "");
  // The text filter reaches the URL, and so the query, once typing pauses.
  useEffect(() => {
    if (typed === (q ?? "")) return;
    const t = setTimeout(() => onChange({ q: typed === "" ? undefined : typed }), 300);
    return () => clearTimeout(t);
  }, [typed, q, onChange]);
  return (
    <>
      <div className="flex flex-wrap items-center gap-3">
        <SegmentedControl
          label="Scope"
          value={scope ?? "all"}
          options={[{ value: "all", label: "All" }, ...SCOPES.map((s) => ({ value: s, label: s }))]}
          onValueChange={(next) => onChange({ scope: next === "all" ? undefined : next })}
        />
        <Input aria-label="Filter components by package URL" placeholder="Filter by package URL…" value={typed} onChange={(e) => setTyped(e.target.value)} className="max-w-xs" />
      </div>
      <ListCard
        list={list}
        columns={componentColumns}
        label="Components from the current SBOM"
        noun="components"
        getRowId={(c) => `${c.source}:${c.purl}`}
        empty={<InlineEmpty>No components match. A repository has none until its first scan.</InlineEmpty>}
      />
    </>
  );
}

const scanHelper = dataTableColumns<Schemas["Scan"]>();
const scanColumns = scanHelper.columns([
  scanHelper.accessor("started_at", { header: "Started", cell: ({ getValue }) => <Time iso={getValue()} /> }),
  scanHelper.accessor("source", {
    header: "Source",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {row.original.source}
        {row.original.source_version ? <span className="text-muted-foreground"> {row.original.source_version}</span> : null}
      </span>
    ),
  }),
  scanHelper.accessor("commit_sha", { header: "Commit", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue() ? getValue().slice(0, 7) : "—"}</span>, meta: { hideBelow: "compact" } }),
  scanHelper.accessor("db_version", { header: "Database", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue() || "—"}</span>, meta: { hideBelow: "lg" } }),
  scanHelper.accessor("outcome", { header: "Outcome", cell: ({ row }) => <ScanStateBadge scan={row.original} /> }),
  scanHelper.accessor((s) => (s.finished_at ? Date.parse(s.finished_at) - Date.parse(s.started_at) : null), {
    id: "duration",
    header: "Duration",
    cell: ({ getValue }) => duration(getValue()),
    meta: { numeric: true },
  }),
]);

function ScansTab({ list }: { list: ReturnType<typeof useRepositoryScans> }) {
  return <ListCard list={list} columns={scanColumns} label="Scans and imports, newest first" noun="scans" getRowId={(s) => s.id} empty={<InlineEmpty>No scans yet.</InlineEmpty>} />;
}

function ConfigTab({ repo }: { repo: Schemas["RepositoryDetail"] }) {
  const at = (iso: string | null | undefined) => (iso ? <Time iso={iso} /> : "—");
  return (
    <Card>
      <CardContent>
        <DetailsGrid
          columns={2}
          items={[
            { label: "Profile", value: repo.profile },
            { label: "State", value: <StateBadge state={repo.state} /> },
            { label: "Repository ID", value: <span className="font-mono text-xs">{repo.id}</span> },
            { label: "Installation", value: <span className="font-mono text-xs">{repo.installation_id}</span> },
            { label: "Onboarded", value: at(repo.onboarded_at) },
            { label: "Offboarded", value: at(repo.offboarded_at) },
            { label: "Last run", value: repo.last_run_id ? <span className="font-mono text-xs">{repo.last_run_id}</span> : "—" },
            { label: "Workflow", value: <span className="font-mono text-xs">repo/github/{repo.id}</span> },
          ]}
        />
      </CardContent>
    </Card>
  );
}
