import { BarBuckets } from "@donaldgifford/design-system/blocks/bar-buckets";
import { ChartCard, type ChartTable } from "@donaldgifford/design-system/blocks/chart-card";
import { DataTable, dataTableColumns } from "@donaldgifford/design-system/blocks/data-table";
import { EmptyState } from "@donaldgifford/design-system/blocks/empty-state";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Card, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { IconLock } from "@tabler/icons-react";
import type { ReactNode } from "react";

import type { Schemas } from "../api/client";
import { useAssessmentEval, useMe } from "../api/queries";
import { RequireCapability } from "../components/capability";
import { clip } from "../components/untrusted";
import { count } from "../lib/format";

type Row = Schemas["EvalRow"];
type Bucket = Schemas["EvalBucket"];

// pct is a rate in [0, 1] as a percentage with one decimal; "—" when the
// rate is undefined (nothing predicted, nothing to recall).
export function pct(v: number | null | undefined): string {
  return typeof v === "number" && Number.isFinite(v) ? `${(v * 100).toFixed(1)}%` : "—";
}

// scoreText is precision and recall: "75.0% / 60.0% of 4".
export function scoreText(s: Schemas["EvalScore"]): string {
  return `${pct(s.precision)} / ${pct(s.recall)} of ${count(s.predicted)}`;
}

// beatsText is whether high's precision is over the baseline's.
export function beatsText(v: boolean | null | undefined): string {
  return v === true ? "yes" : v === false ? "no" : "not yet";
}

// bucketLabel is a confidence bucket: "50–75%".
export function bucketLabel(b: Pick<Bucket, "lower" | "upper">): string {
  return `${Math.round(b.lower * 100)}–${Math.round(b.upper * 100)}%`;
}

// rowName is a row's classifier, endpoint and prompt version, from
// boopd.hcl: never the model's text.
const rowName = (r: Pick<Row, "classifier" | "endpoint" | "prompt_version">) => `${clip(r.classifier, 60)} · ${clip(r.endpoint, 60)} · prompt ${clip(r.prompt_version, 20)}`;
const rowId = (r: Row) => `${r.classifier}/${r.endpoint}/${r.prompt_version}`;

const helper = dataTableColumns<Row>();
const columns = helper.columns([
  helper.accessor("classifier", {
    header: "Classifier",
    cell: ({ row }) => (
      <span className="flex flex-wrap items-center gap-1.5">
        <span className="font-mono text-xs">{clip(row.original.classifier, 60)}</span>
        {row.original.shown ? <Badge variant="info">shown</Badge> : null}
        {row.original.shadow ? <Badge variant="muted">shadow</Badge> : null}
      </span>
    ),
  }),
  helper.accessor("endpoint", { header: "Endpoint", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue(), 60)}</span>, meta: { hideBelow: "lg" } }),
  helper.accessor("prompt_version", { header: "Prompt", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue(), 20)}</span>, meta: { hideBelow: "compact" } }),
  helper.accessor("outcomes", {
    header: "Outcomes",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {count(row.original.outcomes)} <span className="text-muted-foreground">({count(row.original.not_clean)} not clean)</span>
      </span>
    ),
    meta: { numeric: true },
  }),
  helper.accessor((r) => r.high.precision ?? -1, { id: "high", header: "High: precision / recall", cell: ({ row }) => <span className="font-mono text-xs">{scoreText(row.original.high)}</span>, meta: { numeric: true } }),
  helper.accessor((r) => r.baseline.precision ?? -1, {
    id: "baseline",
    header: "Major baseline",
    cell: ({ row }) => <span className="font-mono text-xs">{scoreText(row.original.baseline)}</span>,
    meta: { numeric: true },
  }),
  helper.accessor((r) => (r.beats_baseline === true ? 1 : r.beats_baseline === false ? 0 : -1), {
    id: "beats",
    header: "Beats baseline",
    cell: ({ row }) => {
      const v = row.original.beats_baseline;
      return <Badge variant={v === true ? "success" : v === false ? "warning" : "muted"}>{beatsText(v)}</Badge>;
    },
  }),
  helper.accessor((r) => r.unknown_rate ?? -1, { id: "unknown", header: "Unknown", cell: ({ row }) => <span className="font-mono text-xs">{pct(row.original.unknown_rate)}</span>, meta: { numeric: true, hideBelow: "lg" } }),
  helper.accessor("failed", { header: "Failed", cell: ({ getValue }) => <span className="font-mono text-xs">{count(getValue())}</span>, meta: { numeric: true, hideBelow: "lg" } }),
]);

// calibrationTable is a row's buckets as the chart card's table.
export function calibrationTable(buckets: readonly Bucket[]): ChartTable {
  return {
    head: ["Stated confidence", "Answers", "Mean stated", "Observed"],
    numeric: [1, 2, 3],
    rows: buckets.map((b) => [bucketLabel(b), count(b.count), pct(b.stated), pct(b.observed)]),
  };
}

// AssessmentView is the classifier eval (DESIGN-0013 § Assessment eval):
// per classifier, endpoint and prompt version, against the update_type
// baseline, with calibration. Operators only: anyone else sees why, and
// the eval is not asked for.
export function AssessmentView() {
  return (
    <>
      <PageHeader title="Assessment eval" description="Does the model's breaking_risk predict a pull request that was not clean better than update_type alone?" />
      <RequireCapability capability="assessment">
        <OperatorsOnly>
          <Eval />
        </OperatorsOnly>
      </RequireCapability>
    </>
  );
}

function OperatorsOnly({ children }: { children: ReactNode }) {
  const me = useMe();
  if (me.isPending) return <InlineLoading />;
  if (me.data?.operator !== true)
    return <EmptyState icon={IconLock} title="Operators only" description="The eval is fleet-wide, so only an operator may read it." />;
  return <>{children}</>;
}

function Eval() {
  const q = useAssessmentEval();
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />;
  const rows = q.data?.items ?? [];
  return (
    <>
      <Card className="gap-0 pb-0">
        <CardHeader className="pb-3">
          <CardTitle render={<h2 />}>Classifiers</CardTitle>
          <CardDescription>
            Over decided pull requests whose lead update a classifier answered. Precision and recall of predicting &quot;not clean&quot;: the model by a high risk, the
            baseline by a major update. Outcomes are noisy labels; this is evidence for showing the assessment, not for acting on it.
          </CardDescription>
        </CardHeader>
        <DataTable
          columns={columns}
          data={rows}
          isLoading={q.isPending}
          label="Classifiers against the baseline"
          bare
          sortable={false}
          getRowId={rowId}
          empty={<InlineEmpty>No classifier has answered for a decided pull request yet.</InlineEmpty>}
        />
      </Card>
      {rows.length > 0 ? (
        <div className="grid gap-3 lg:grid-cols-2">
          {rows.map((r) => (
            <Calibration key={rowId(r)} row={r} />
          ))}
        </div>
      ) : null}
    </>
  );
}

// Calibration is stated confidence against the observed rate, per
// bucket: a calibrated classifier's bars climb with the buckets.
function Calibration({ row }: { row: Row }) {
  const buckets = row.calibration.map((b) => ({ label: bucketLabel(b), value: typeof b.observed === "number" ? Math.round(b.observed * 100) : 0 }));
  return (
    <ChartCard
      title={`Calibration: ${rowName(row)}`}
      description={`observed rate (%) by stated confidence${row.shadow ? "; in shadow, not shown" : ""}`}
      table={calibrationTable(row.calibration)}
    >
      {row.calibration.some((b) => b.count > 0) ? (
        <BarBuckets buckets={buckets} series="Observed %" label={`Calibration of ${rowName(row)}: observed rate by stated confidence`} />
      ) : (
        <InlineEmpty>No answers with a confidence yet.</InlineEmpty>
      )}
    </ChartCard>
  );
}
