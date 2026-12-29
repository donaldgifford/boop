import { dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { ListCard } from "@donaldgifford/design-system/blocks/list-card";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { StatStrip } from "@donaldgifford/design-system/blocks/stat-strip";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Card, CardContent, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { useNavigate, useParams } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { useAdvisory, useCapabilitiesQuery } from "../api/queries";
import { FindingStateBadge, KevBadge, SeverityBadge } from "../components/badges";
import { CapabilityOff } from "../components/capability";
import { clip, ExternalLinks, UntrustedText } from "../components/untrusted";

type Affected = Schemas["AffectedRepository"];

const helper = dataTableColumns<Affected>();
const columns = helper.columns([
  helper.accessor("slug", { header: "Repository", cell: ({ getValue }) => <span className="font-mono text-xs">{getValue()}</span> }),
  helper.accessor("purls", {
    header: "Packages",
    cell: ({ getValue }) => (
      <span className="block max-w-[40ch] truncate font-mono text-xs" title={getValue().join(", ")}>
        {clip(getValue().join(", "), 300)}
      </span>
    ),
    meta: { hideBelow: "compact" },
  }),
  helper.accessor("severity", { header: "Severity", cell: ({ getValue }) => <SeverityBadge severity={getValue()} /> }),
  helper.accessor("state", { header: "State", cell: ({ getValue }) => <FindingStateBadge state={getValue()} /> }),
]);

// AdvisoryView is one advisory and the repositories it affects that the
// caller can see (DESIGN-0013 § Advisory). The table is owner-filtered
// by the API, so two users see different rows.
export function AdvisoryView() {
  const { id } = useParams({ strict: false }) as { id: string };
  const caps = useCapabilitiesQuery();
  if (caps.isPending) return <InlineLoading />;
  if (!caps.data?.findings)
    return (
      <>
        <PageHeader title={<span className="font-mono">{clip(id, 120)}</span>} />
        <CapabilityOff capability="findings" />
      </>
    );
  return <AdvisoryPage id={id} />;
}

function AdvisoryPage({ id }: { id: string }) {
  const advisory = useAdvisory(id);
  if (advisory.isError)
    return (
      <>
        <PageHeader title={<span className="font-mono">{clip(id, 120)}</span>} />
        <ErrorState error={advisory.error} onRetry={() => void advisory.refetch()} />
      </>
    );
  if (!advisory.data) return <InlineLoading />;
  return <Advisory a={advisory.data} />;
}

const score = (n: number | null | undefined, digits = 1) => (n === null || n === undefined ? "—" : n.toFixed(digits));
const percent = (n: number | null | undefined) => (n === null || n === undefined ? "—" : `${(n * 100).toFixed(1)}%`);

function Advisory({ a }: { a: Schemas["AdvisoryDetail"] }) {
  const navigate = useNavigate();
  const list = { items: a.repositories, isPending: false, isError: false, error: null, hasNextPage: false, isFetchingNextPage: false, fetchNextPage: () => {}, refetch: () => {} };
  return (
    <>
      <PageHeader
        title={
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-mono">{clip(a.id, 120)}</span>
            <SeverityBadge severity={a.severity} />
            {a.kev ? <KevBadge /> : null}
          </span>
        }
        description={a.aliases.length > 0 ? <span className="font-mono text-xs">also {clip(a.aliases.join(", "), 400)}</span> : undefined}
      />
      <Card className="py-0">
        <StatStrip
          items={[
            { label: "Severity", value: a.severity },
            { label: "CVSS", value: score(a.cvss) },
            { label: "EPSS", value: percent(a.epss), sub: "chance of exploitation" },
            { label: "KEV", value: a.kev ? "yes" : "no" },
            { label: "Published", value: a.published_at ? <Time iso={a.published_at} /> : "—" },
            { label: "Modified", value: a.modified_at ? <Time iso={a.modified_at} /> : "—" },
          ]}
        />
      </Card>
      <Card>
        <CardHeader>
          <CardTitle render={<h2 />}>Summary</CardTitle>
        </CardHeader>
        <CardContent className="grid gap-4">
          {a.summary ? <UntrustedText text={a.summary} className="text-sm" /> : <InlineEmpty>No summary.</InlineEmpty>}
          <DetailsGrid
            layout="list"
            items={[
              { label: "Affected range", value: a.range_text ? <span className="font-mono text-xs">{clip(a.range_text, 500)}</span> : "—" },
              { label: "CVSS vector", value: a.cvss_vector ? <span className="break-all font-mono text-xs">{clip(a.cvss_vector, 200)}</span> : "—" },
              { label: "References", value: <ExternalLinks urls={a.urls} /> },
            ]}
          />
        </CardContent>
      </Card>
      <ListCard
        list={list}
        columns={columns}
        label={`Repositories affected by ${a.id}`}
        noun="repositories"
        getRowId={(r) => String(r.repo_id)}
        onRowClick={(r) => void navigate({ to: "/findings", search: { open: String(r.finding_id) } })}
        empty={<InlineEmpty>No repository you can see is affected.</InlineEmpty>}
      />
    </>
  );
}
