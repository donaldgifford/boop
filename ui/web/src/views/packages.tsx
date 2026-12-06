import { dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { InlineEmpty } from "@donaldgifford/design-system/blocks/inline-state";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { Card, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { Link, useNavigate, useParams, useSearch } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { useCapabilities, useDependencies, useFindings, usePackages, useUpdates } from "../api/queries";
import { BucketBadge, KevBadge, SeverityBadge, UpdateTypeBadge } from "../components/badges";
import { FixedBy } from "../components/effects";
import { ListCard } from "../components/ListCard";
import { PageControls, type ScopeSearch } from "../components/PageControls";
import { clip } from "../components/untrusted";

const versions = (v: readonly string[]) => (v.length > 3 ? `${v.slice(0, 3).join(", ")} +${v.length - 3}` : v.join(", "));

const helper = dataTableColumns<Schemas["Package"]>();
const columns = helper.columns([
  helper.accessor("purl", { header: "Package", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  helper.accessor("managers", { header: "Managers", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue().join(", ")}</span>, meta: { hideBelow: "lg" } }),
  helper.accessor("from_versions", {
    header: "From → to",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {versions(row.original.from_versions)} → {versions(row.original.to_versions)}
      </span>
    ),
    meta: { hideBelow: "compact" },
  }),
  helper.accessor("repositories", { header: "Repositories", meta: { numeric: true } }),
  helper.accessor("updates", { header: "Updates", meta: { numeric: true } }),
]);

// PackagesView is every package with a pending update in scope, most
// repositories first.
export function PackagesView() {
  const search = useSearch({ strict: false }) as ScopeSearch;
  const navigate = useNavigate();
  const list = usePackages({ owner: search.owner });
  return (
    <>
      <PageHeader title="Packages" description="Packages with pending updates, by how many repositories wait on them" actions={<PageControls range={false} />} />
      <ListCard
        list={list}
        columns={columns}
        label="Packages with pending updates"
        noun="packages"
        getRowId={(p) => p.purl}
        onRowClick={(p) => void navigate({ to: "/packages/$purl", params: { purl: p.purl } })}
      />
    </>
  );
}

const repoLink = (r: { repo_id: number; slug: string }) => (
  <Link to="/repositories/$id" params={{ id: String(r.repo_id) }} className="font-mono text-xs underline-offset-2 hover:underline">
    {r.slug}
  </Link>
);

const updateHelper = dataTableColumns<Schemas["Update"]>();
const updateColumns = updateHelper.columns([
  updateHelper.accessor("slug", { header: "Repository", cell: ({ row }) => repoLink(row.original) }),
  updateHelper.accessor("from_version", {
    header: "From → to",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {row.original.from_version} → {row.original.to_version}
      </span>
    ),
  }),
  updateHelper.accessor("update_type", { header: "Type", cell: ({ getValue }) => <UpdateTypeBadge type={getValue()} /> }),
  updateHelper.accessor("pr_number", { header: "PR", cell: ({ getValue }) => (getValue() ? `#${getValue()}` : "—"), meta: { numeric: true } }),
]);

const depHelper = dataTableColumns<Schemas["Dependency"]>();
const depColumns = depHelper.columns([
  depHelper.accessor("slug", { header: "Repository", cell: ({ row }) => repoLink(row.original) }),
  depHelper.accessor("current_version", { header: "Version", cell: ({ row }) => <span className="font-mono text-xs">{row.original.current_version || row.original.current_value}</span> }),
  depHelper.accessor("package_file", { header: "File", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span>, meta: { hideBelow: "compact" } }),
]);

// PackageView is one package URL: its pending updates and where it is
// used, both across the caller's visible owners.
export function PackageView() {
  const { purl } = useParams({ strict: false }) as { purl: string };
  const updates = useUpdates(purl);
  const deps = useDependencies(purl);
  const caps = useCapabilities();
  return (
    <>
      <PageHeader title={<span className="font-mono">{purl}</span>} description="Pending updates and the repositories that use it" />
      {caps.findings ? <PackageFindings purl={purl} effects={caps.effects} /> : null}
      <Card className="gap-0 py-0">
        <CardHeader className="py-3">
          <CardTitle>Pending updates</CardTitle>
        </CardHeader>
      </Card>
      <ListCard
        list={updates}
        columns={updateColumns}
        label={`Pending updates of ${purl}`}
        noun="updates"
        getRowId={(u) => `${u.repo_id}:${u.branch}:${u.package_file}`}
        empty={<InlineEmpty>No pending updates.</InlineEmpty>}
      />
      <Card className="gap-0 py-0">
        <CardHeader className="py-3">
          <CardTitle>Used by</CardTitle>
        </CardHeader>
      </Card>
      <ListCard
        list={deps}
        columns={depColumns}
        label={`Repositories using ${purl}`}
        noun="dependencies"
        getRowId={(d) => `${d.repo_id}:${d.package_file}:${d.package_name}`}
        empty={<InlineEmpty>No repository reports this package.</InlineEmpty>}
      />
    </>
  );
}

type Finding = Schemas["Finding"];

const findingHelper = dataTableColumns<Finding>();
const findingColumnList = [
  findingHelper.accessor((f) => f.slug ?? "", {
    id: "repository",
    header: "Repository",
    cell: ({ row }) => (row.original.repo_id && row.original.slug ? repoLink({ repo_id: row.original.repo_id, slug: row.original.slug }) : <span className="text-muted-foreground">unattached</span>),
  }),
  findingHelper.accessor((f) => f.version ?? "", { id: "version", header: "Version", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue() || "—", 60)}</span> }),
  findingHelper.accessor((f) => f.advisory_id ?? "", {
    id: "advisory",
    header: "Advisory",
    cell: ({ row }) => (
      <span className="flex items-center gap-1">
        <SeverityBadge severity={row.original.severity} />
        {row.original.advisory_id ? (
          <Link to="/advisories/$id" params={{ id: row.original.advisory_id }} className="font-mono text-xs underline-offset-2 hover:underline">
            {clip(row.original.advisory_id, 80)}
          </Link>
        ) : null}
        {row.original.kev ? <KevBadge /> : null}
      </span>
    ),
  }),
];
const findingColumns = findingHelper.columns(findingColumnList);
// With effects on, the update that fixes each (DESIGN-0013 § Packages).
const findingEffectColumns = findingHelper.columns([
  ...findingColumnList,
  findingHelper.accessor((f) => f.bucket ?? "", {
    id: "fix",
    header: "Fixed by",
    cell: ({ row }) =>
      row.original.bucket ? (
        <span className="flex flex-wrap items-center gap-1.5">
          <BucketBadge bucket={row.original.bucket} />
          <FixedBy f={row.original} />
        </span>
      ) : (
        <span className="text-muted-foreground">—</span>
      ),
  }),
]);

// PackageFindings is the Findings card: the repositories this package's
// open vulnerabilities are in, at which version, and what fixes each.
function PackageFindings({ purl, effects }: { purl: string; effects: boolean }) {
  const list = useFindings({ purl, kind: "vulnerability", state: "open" });
  return (
    <>
      <Card className="gap-0 py-0">
        <CardHeader className="py-3">
          <CardTitle>Findings</CardTitle>
        </CardHeader>
      </Card>
      <ListCard
        list={list}
        columns={effects ? findingEffectColumns : findingColumns}
        label={`Open findings in ${purl}`}
        noun="findings"
        getRowId={(f) => String(f.id)}
        empty={<InlineEmpty>No open findings in this package.</InlineEmpty>}
      />
    </>
  );
}
