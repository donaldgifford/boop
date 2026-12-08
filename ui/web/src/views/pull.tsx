import { dataTableColumns, DataTable } from "@donaldgifford/design-system/blocks/data-table";
import { DetailsGrid } from "@donaldgifford/design-system/blocks/details-grid";
import { ErrorState } from "@donaldgifford/design-system/blocks/error-state";
import { InlineEmpty, InlineLoading } from "@donaldgifford/design-system/blocks/inline-state";
import { PageHeader } from "@donaldgifford/design-system/blocks/page-header";
import { Time } from "@donaldgifford/design-system/blocks/time";
import { Badge } from "@donaldgifford/design-system/components/badge";
import { Button } from "@donaldgifford/design-system/components/button";
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "@donaldgifford/design-system/components/card";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@donaldgifford/design-system/components/tabs";
import { IconBox, IconExternalLink } from "@tabler/icons-react";
import { Link, useParams, useSearch } from "@tanstack/react-router";

import type { Schemas } from "../api/client";
import { useCapabilities, usePullRequest, useRepositorySecurity } from "../api/queries";
import { AssessmentSummary, ClassificationCard, distanceText, fleetText, OutcomeCard, SignalList } from "../components/assessment";
import { KevBadge, SeverityBadge, StateBadge } from "../components/badges";
import { CapabilityOff } from "../components/capability";
import { Fixes, imageReason, Introduces, prEffect, severityTally } from "../components/effects";
import { ImageCard } from "../components/images";
import { SeverityCounts } from "../components/proposed/SeverityCounts";
import { EventTimeline } from "../components/events";
import { parseScopeSearch, type ScopeSearch } from "../components/PageControls";
import { ReleaseInfo } from "../components/policy";
import { oneOf, useSearchPatch } from "../components/search";
import { clip, httpsURL } from "../components/untrusted";
import { UpdateRow } from "../components/updates";
import { count, daysSince } from "../lib/format";

const TABS = ["overview", "security", "assessment", "timeline"] as const;
type Tab = (typeof TABS)[number];

// PullSearch is the pull request page's URL: the scope and its tab.
export interface PullSearch extends ScopeSearch {
  tab?: Exclude<Tab, "overview"> | undefined;
}

// tabOf is a tab as the URL keeps it: Overview is the default, so none.
const tabOf = (v: unknown): PullSearch["tab"] => {
  const t = oneOf(v, TABS);
  return t === "overview" ? undefined : t;
};

export function parsePullSearch(search: Record<string, unknown>): PullSearch {
  const out: PullSearch = parseScopeSearch(search);
  const tab = tabOf(search.tab);
  if (tab) out.tab = tab;
  return out;
}

const positive = (v: string | undefined) => {
  const n = Number(v);
  return Number.isInteger(n) && n > 0 ? n : undefined;
};

// GitHubButton opens the pull request on GitHub; only an https URL is a
// link.
export function GitHubButton({ url }: { url: string }) {
  const u = httpsURL(url);
  if (!u) return null;
  return (
    <Button variant="outline" size="sm" nativeButton={false} render={<a href={u.href} target="_blank" rel="noopener noreferrer" />}>
      Open on GitHub
      <IconExternalLink aria-hidden="true" className="size-3.5" />
    </Button>
  );
}

// PullView is one pull request as a page (DESIGN-0013 § Pull request
// page, OQ1): Overview, Security with effects on, Assessment with
// assessment on, and Timeline. The list's panel stays the summary and
// links here. The model's statements appear on the Assessment tab only,
// inside ModelOutput; never in the page title or a table.
export function PullView() {
  const params = useParams({ strict: false }) as { repo?: string; number?: string };
  const repoId = positive(params.repo);
  const number = positive(params.number);
  const detail = usePullRequest(repoId, number);
  const title = <span className="font-mono">#{params.number ? clip(params.number, 20) : ""}</span>;
  if (repoId === undefined || number === undefined)
    return (
      <>
        <PageHeader title={title} />
        <InlineEmpty>Not a pull request.</InlineEmpty>
      </>
    );
  if (detail.isError)
    return (
      <>
        <PageHeader title={title} />
        <ErrorState error={detail.error} onRetry={() => void detail.refetch()} />
      </>
    );
  if (!detail.data) return <InlineLoading />;
  return <Pull pr={detail.data} />;
}

function Pull({ pr }: { pr: Schemas["PullRequestDetail"] }) {
  const search = useSearch({ strict: false }) as PullSearch;
  const patch = useSearchPatch<PullSearch>();
  const { effects, policy, assessment, classifier } = useCapabilities();
  const tab = search.tab ?? "overview";
  return (
    <>
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            <span className="font-mono">
              {pr.slug} #{pr.number}
            </span>
            <StateBadge state={pr.state} />
          </span>
        }
        description={clip(pr.title, 300)}
        actions={<GitHubButton url={pr.url} />}
      />
      <Tabs value={tab} onValueChange={(next) => patch({ tab: tabOf(next) })}>
        <TabsList variant="line">
          <TabsTrigger value="overview">Overview</TabsTrigger>
          {effects ? <TabsTrigger value="security">Security</TabsTrigger> : null}
          {assessment ? <TabsTrigger value="assessment">Assessment</TabsTrigger> : null}
          <TabsTrigger value="timeline">Timeline</TabsTrigger>
        </TabsList>
        <TabsContent value="overview">
          <Overview pr={pr} effects={effects} policy={policy} assessment={assessment} classifier={assessment && classifier} />
        </TabsContent>
        {tab === "security" ? <TabsContent value="security">{effects ? <SecurityTab pr={pr} /> : <CapabilityOff capability="effects" />}</TabsContent> : null}
        {tab === "assessment" ? <TabsContent value="assessment">{assessment ? <AssessmentTab pr={pr} /> : <CapabilityOff capability="assessment" />}</TabsContent> : null}
        <TabsContent value="timeline">
          <Card>
            <CardContent>{pr.timeline.length > 0 ? <EventTimeline events={pr.timeline} /> : <InlineEmpty>No events.</InlineEmpty>}</CardContent>
          </Card>
        </TabsContent>
      </Tabs>
    </>
  );
}

function Overview({ pr, effects, policy, assessment, classifier }: { pr: Schemas["PullRequestDetail"]; effects: boolean; policy: boolean; assessment: boolean; classifier: boolean }) {
  const age = daysSince(pr.opened_at);
  const e = prEffect(pr);
  return (
    <div className="grid items-start gap-3 lg:grid-cols-[2fr_3fr]">
      <Card>
        <CardContent>
          <DetailsGrid
            columns={2}
            items={[
              {
                label: "Repository",
                value: (
                  <Link to="/repositories/$id" params={{ id: String(pr.repo_id) }} className="font-mono text-xs underline-offset-2 hover:underline">
                    {pr.slug}
                  </Link>
                ),
              },
              { label: "State", value: <StateBadge state={pr.state} /> },
              { label: "Branch", value: <span className="font-mono text-xs">{pr.branch}</span> },
              { label: "Automerge", value: pr.automerge ? <Badge variant="success">on</Badge> : <Badge variant="muted">off</Badge> },
              { label: "Opened", value: pr.opened_at ? <Time iso={pr.opened_at} /> : "—" },
              { label: "Age", value: age === undefined ? "—" : `${age} days` },
              { label: "Labels", value: pr.labels.length > 0 ? pr.labels.join(", ") : "—" },
              ...(pr.merged_at ? [{ label: "Merged", value: <Time iso={pr.merged_at} /> }] : []),
              ...(pr.closed_at && !pr.merged_at ? [{ label: "Closed", value: <Time iso={pr.closed_at} /> }] : []),
              ...(effects
                ? [
                    { label: "Fixes", value: <Fixes {...e} empty="nothing known" /> },
                    { label: "Introduces", value: (e.introduces?.total ?? 0) > 0 ? <Introduces introduces={e.introduces} /> : <span className="text-muted-foreground">nothing known</span> },
                  ]
                : []),
              // The tier and what released it, with a security policy
              // (DESIGN-0013 § Pull request page).
              ...(policy && (pr.tier || pr.released_by) ? [{ label: "Tier", value: <ReleaseInfo pr={pr} /> }] : []),
              // The compact assessment, schema values only (DESIGN-0013 §
              // Pull request page); the Assessment tab has the rest. The
              // risk part needs a shown classifier.
              ...(assessment && pr.assessment ? [{ label: "Assessment", value: <AssessmentSummary a={pr.assessment} risk={classifier} /> }] : []),
            ]}
          />
        </CardContent>
      </Card>
      <Card>
        <CardHeader>
          <CardTitle render={<h3 />}>Updates</CardTitle>
          <CardDescription>package, from and to, on the branch</CardDescription>
        </CardHeader>
        <CardContent>
          {pr.updates.length > 0 ? (
            <ul className="grid gap-2">
              {pr.updates.map((u) => (
                <UpdateRow key={`${u.package_file}:${u.package_name}`} update={u} />
              ))}
            </ul>
          ) : (
            <InlineEmpty>No updates recorded for this branch yet.</InlineEmpty>
          )}
        </CardContent>
      </Card>
    </div>
  );
}

// EFFECTS are an advisory effect's kinds in the order the tab shows them,
// with each one's heading (DESIGN-0009 § What an update does).
const EFFECTS: readonly { key: string; title: string; description: string }[] = [
  { key: "fixes", title: "Fixes", description: "open findings in this repository the update resolves" },
  { key: "fixes-unreported", title: "Fixes, not reported here", description: "advisories of the old version no source has reported in this repository" },
  { key: "introduces", title: "Introduces", description: "advisories of the new version the old one did not have" },
  { key: "remains", title: "Remains", description: "advisories of both versions: the update does not fix them" },
];

type Row = Schemas["AdvisoryEffect"] & { from?: string | undefined; to?: string | undefined };

// rowsOf is the pull request's advisory effects of one kind, each with
// its update's versions.
function rowsOf(pr: Schemas["PullRequestDetail"], kind: string): Row[] {
  return (pr.effects ?? [])
    .filter((e) => e.effect === kind)
    .map((e) => {
      const u = pr.updates.find((x) => x.package_file === e.package_file && x.package_name === e.package_name);
      return { ...e, from: u?.from_version, to: u?.to_version };
    });
}

const percent = (n: number | null | undefined) => (n === null || n === undefined ? "—" : `${(n * 100).toFixed(1)}%`);

const helper = dataTableColumns<Row>();
const columns = helper.columns([
  helper.accessor("advisory_id", { header: "Advisory", cell: ({ getValue }) => <AdvisoryLink id={getValue()} /> }),
  helper.accessor("severity", {
    header: "Severity",
    cell: ({ row }) => (
      <span className="flex items-center gap-1">
        <SeverityBadge severity={row.original.severity} />
        {row.original.kev ? <KevBadge /> : null}
      </span>
    ),
  }),
  helper.accessor("epss", { header: "EPSS", cell: ({ getValue }) => <span className="font-mono text-xs">{percent(getValue())}</span>, meta: { numeric: true, hideBelow: "lg" } }),
  helper.accessor("package_name", {
    header: "Package",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {row.original.package_name} <span className="text-muted-foreground">{row.original.package_file}</span>
      </span>
    ),
  }),
  helper.accessor("from", {
    header: "From → to",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        <span className="text-muted-foreground">{row.original.from ?? "—"} →</span> {row.original.to ?? "—"}
      </span>
    ),
    meta: { hideBelow: "compact" },
  }),
]);

// AdvisoryLink is an advisory as a link to its page with findings on,
// else its identifier.
function AdvisoryLink({ id }: { id: string }) {
  const { findings } = useCapabilities();
  const text = <span className="font-mono text-xs">{clip(id, 80)}</span>;
  if (!findings) return text;
  return (
    <Link to="/advisories/$id" params={{ id }} className="underline-offset-2 hover:underline">
      {text}
    </Link>
  );
}

// UnknownNote says why the effect is not all known, so an unknown never
// reads as a zero.
function UnknownNote({ pr }: { pr: Schemas["PullRequestDetail"] }) {
  const e = prEffect(pr);
  if (!e.unknown) return null;
  return (
    <p role="note" className="m-0 text-sm text-muted-foreground">
      <span className="font-medium text-foreground">Effect unknown:</span> {e.reason}. What is listed is what is known; there may be more.
    </p>
  );
}

// AdvisoryEffects are the advisories a pull request's updates fix,
// introduce and leave in place. compact is the list's panel: the
// advisories by kind, linked; the page's Security tab has a table each.
export function AdvisoryEffects({ pr, compact = false }: { pr: Schemas["PullRequestDetail"]; compact?: boolean }) {
  const groups = EFFECTS.map((g) => ({ ...g, rows: rowsOf(pr, g.key) })).filter((g) => g.rows.length > 0);
  const images = pr.image_effects ?? [];
  if (compact) {
    return (
      <div className="grid gap-2 text-xs">
        <UnknownNote pr={pr} />
        {groups.length === 0 && !prEffect(pr).unknown && images.length === 0 ? <InlineEmpty>Fixes and introduces nothing known.</InlineEmpty> : null}
        {images.map((ie) => (
          <ImageEffectLine key={`${ie.package_file}:${ie.package_name}`} effect={ie} />
        ))}
        {groups.map((g) => (
          <div key={g.key} className="grid gap-1">
            <span className="text-muted-foreground">{g.title}</span>
            <ul className="flex flex-wrap gap-x-3 gap-y-1">
              {g.rows.map((r) => (
                <li key={`${r.package_file}:${r.package_name}:${r.advisory_id}`} className="flex items-center gap-1">
                  <SeverityBadge severity={r.severity} />
                  <AdvisoryLink id={r.advisory_id} />
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    );
  }
  return (
    <div className="grid gap-3">
      <UnknownNote pr={pr} />
      {groups.length === 0 && !prEffect(pr).unknown && images.length === 0 ? <InlineEmpty>This pull request fixes and introduces nothing known.</InlineEmpty> : null}
      {images.map((ie) => (
        <ImageEffectCard key={`${ie.package_file}:${ie.package_name}`} effect={ie} />
      ))}
      {groups.map((g) => (
        <Card key={g.key} className="gap-0 pb-0">
          <CardHeader className="pb-3">
            <CardTitle render={<h3 />}>
              {g.title} <Badge variant="muted">{g.rows.length}</Badge>
            </CardTitle>
            <CardDescription>{g.description}</CardDescription>
          </CardHeader>
          <DataTable columns={columns} data={g.rows} label={`${g.title}: advisories`} bare sortable={false} getRowId={(r) => `${r.package_file}:${r.package_name}:${r.advisory_id}`} />
        </Card>
      ))}
    </div>
  );
}

// --- image effects (DESIGN-0012) ---

type ImageEffect = Schemas["ImageEffect"];
type Match = Schemas["ImageMatchEffect"];

// IMAGE_EFFECTS are an image update's match kinds in the order the card
// shows them.
const IMAGE_EFFECTS: readonly { key: string; title: string }[] = [
  { key: "fixes", title: "Fixes" },
  { key: "introduces", title: "Introduces" },
  { key: "remains", title: "Remains" },
];

// MAX_MATCHES bounds each kind's table: an image update can fix hundreds.
const MAX_MATCHES = 100;

const matchHelper = dataTableColumns<Match>();
const matchColumns = matchHelper.columns([
  matchHelper.accessor("advisory_id", { header: "Advisory", cell: ({ getValue }) => <AdvisoryLink id={getValue()} /> }),
  matchHelper.accessor("severity", { header: "Severity", cell: ({ getValue }) => <SeverityBadge severity={getValue()} /> }),
  matchHelper.accessor("component", { header: "Component", cell: ({ getValue }) => <span className="font-mono text-xs break-all">{clip(getValue(), 160)}</span> }),
  matchHelper.accessor("version", { header: "Version", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue() ?? "—", 60)}</span>, meta: { hideBelow: "compact" } }),
  matchHelper.accessor("base", { header: "Layer", cell: ({ getValue }) => (getValue() ? <Badge variant="muted">base image</Badge> : <span className="text-xs text-muted-foreground">application</span>), meta: { hideBelow: "lg" } }),
]);

// imageUnknown is an image effect's unknown reason in words.
const imageUnknown = (e: ImageEffect) => (e.unknown_reason ? imageReason(e.unknown_reason) : "an image update: not matched yet");

// ImageEffectLine is an image update in the list's panel: the image
// mark, its counts with what remains, and its summary or reason.
function ImageEffectLine({ effect: e }: { effect: ImageEffect }) {
  const unknown = e.state !== "known";
  return (
    <div className="grid gap-1">
      <span className="flex items-center gap-1 text-muted-foreground">
        <IconBox aria-hidden="true" className="size-3.5" />
        Image <span className="font-mono text-foreground">{clip(e.package_name, 120)}</span>
      </span>
      <span className="flex flex-wrap items-center gap-2">
        <Fixes fixes={e.fixes} unknown={unknown} reason={unknown ? imageUnknown(e) : undefined} image remains={e.remains} empty="fixes nothing known" />
        <Introduces introduces={e.introduces} />
        {!unknown && e.summary ? <span className="text-muted-foreground">{clip(e.summary, 120)}</span> : null}
      </span>
    </div>
  );
}

// ImageEffectCard is one image update on the Security tab: its counts,
// what remains and how much is in the base image, the two images, and
// the matches by component. An unknown one says why and shows no zero.
function ImageEffectCard({ effect: e }: { effect: ImageEffect }) {
  const unknown = e.state !== "known";
  const groups = IMAGE_EFFECTS.map((g) => ({ ...g, rows: e.matches.filter((m) => m.effect === g.key) })).filter((g) => g.rows.length > 0);
  return (
    <Card>
      <CardHeader>
        <CardTitle render={<h3 />} className="flex items-center gap-1.5">
          <IconBox aria-hidden="true" className="size-4 text-muted-foreground" />
          Image <span className="font-mono">{clip(e.package_name, 120)}</span> <span className="font-mono text-xs font-normal text-muted-foreground">{clip(e.package_file, 120)}</span>
        </CardTitle>
        <CardDescription>{unknown ? <>Effect unknown: {imageUnknown(e)}.</> : clip(e.summary, 200)}</CardDescription>
      </CardHeader>
      <CardContent className="grid gap-3">
        <DetailsGrid
          columns={2}
          items={[
            { label: "Fixes", value: <Fixes fixes={e.fixes} unknown={unknown} reason={unknown ? imageUnknown(e) : undefined} image empty="nothing known" /> },
            ...(unknown ? [] : [{ label: "Fixes in the base image", value: <span className="font-mono text-xs">{count(e.fixes_base)}</span> }]),
            { label: "Introduces", value: e.introduces.total > 0 ? <Introduces introduces={e.introduces} /> : <span className="text-muted-foreground">{unknown ? "not known" : "nothing known"}</span> },
            { label: "Remains", value: unknown ? <span className="text-muted-foreground">not known</span> : <SeverityCounts counts={severityTally(e.remains)} image empty="nothing known" /> },
            ...(e.db_version ? [{ label: "Database", value: <span className="font-mono text-xs">{clip(e.db_version, 60)}</span> }] : []),
          ]}
        />
        <div className="grid items-start gap-3 lg:grid-cols-2">
          <ImageCard digest={e.digest_from} title={`Current image of ${clip(e.package_name, 80)}`} />
          <ImageCard digest={e.digest_to} title={`Proposed image of ${clip(e.package_name, 80)}`} />
        </div>
        {groups.map((g) => (
          <div key={g.key} className="grid gap-1">
            <h4 className="m-0 text-sm font-medium">
              {g.title} by component <Badge variant="muted">{g.rows.length}</Badge>
            </h4>
            <DataTable
              columns={matchColumns}
              data={g.rows.slice(0, MAX_MATCHES)}
              label={`${clip(e.package_name, 80)}: ${g.title.toLowerCase()} by component`}
              bare
              sortable={false}
              getRowId={(m) => `${m.advisory_id}:${m.component}:${m.version ?? ""}`}
            />
            {g.rows.length > MAX_MATCHES ? <p className="m-0 text-xs text-muted-foreground">The first {MAX_MATCHES} of {g.rows.length}.</p> : null}
          </div>
        ))}
      </CardContent>
    </Card>
  );
}

// SecurityTab is the advisories with the database they were matched at
// and how old that match is.
function SecurityTab({ pr }: { pr: Schemas["PullRequestDetail"] }) {
  const sec = useRepositorySecurity(pr.repo_id);
  return (
    <div className="grid gap-3">
      <p className="m-0 text-xs text-muted-foreground">
        {sec.data?.db_version ? (
          <>
            Matched against the vulnerability database <span className="font-mono">{sec.data.db_version}</span>
            {sec.data.computed_at ? (
              <>
                , <Time iso={sec.data.computed_at} style="relative" />
              </>
            ) : null}
            .
          </>
        ) : sec.isPending ? null : (
          "Not matched against a vulnerability database yet."
        )}
      </p>
      <AdvisoryEffects pr={pr} />
    </div>
  );
}

// --- assessment (DESIGN-0011) ---

type Assessed = Schemas["AssessedUpdate"];

const assessedHelper = dataTableColumns<Assessed>();
// assessedColumns are each update's own signals: computed by boopd from
// Renovate's report and its events, never from the model.
const assessedColumns = assessedHelper.columns([
  assessedHelper.accessor("package_name", {
    header: "Package",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        {clip(row.original.package_name, 120)} <span className="text-muted-foreground">{clip(row.original.package_file, 120)}</span>
      </span>
    ),
  }),
  assessedHelper.accessor("from_version", {
    header: "From → to",
    cell: ({ row }) => (
      <span className="font-mono text-xs">
        <span className="text-muted-foreground">{clip(row.original.from_version, 60)} →</span> {clip(row.original.to_version, 60)}
      </span>
    ),
  }),
  assessedHelper.accessor((u) => u.update_type ?? "", { id: "type", header: "Type", cell: ({ getValue }) => <span className="font-mono text-xs">{clip(getValue(), 20)}</span>, meta: { hideBelow: "compact" } }),
  assessedHelper.accessor((u) => distanceText(u.distance), { id: "distance", header: "Distance", cell: ({ getValue }) => getValue() || "—", meta: { hideBelow: "lg" } }),
  assessedHelper.accessor((u) => u.fleet.merged, { id: "fleet", header: "Fleet", cell: ({ row }) => <span className="text-xs">{fleetText(row.original.fleet)}</span> }),
]);

// AssessmentTab is every signal with its source, the model's reading
// framed as model output with any conflict, and the outcome once known
// (DESIGN-0011 § Showing it).
function AssessmentTab({ pr }: { pr: Schemas["PullRequestDetail"] }) {
  const a = pr.assessment_detail;
  if (!a) return <InlineEmpty>Not assessed yet: boopd assesses a pull request shortly after Renovate opens or updates it.</InlineEmpty>;
  return (
    <div className="grid gap-3">
      <div className="grid items-start gap-3 lg:grid-cols-2">
        <Card>
          <CardHeader>
            <CardTitle render={<h3 />}>Signals</CardTitle>
            <CardDescription>
              Computed by boopd without a model
              {a.computed_at ? (
                <>
                  , <Time iso={a.computed_at} style="relative" />
                </>
              ) : null}
              .
            </CardDescription>
          </CardHeader>
          <CardContent>
            <SignalList a={a} />
          </CardContent>
        </Card>
        <OutcomeCard o={a.outcome} />
      </div>
      <ClassificationCard c={a.classification} />
      {a.updates.length > 0 ? (
        <Card className="gap-0 pb-0">
          <CardHeader className="pb-3">
            <CardTitle render={<h3 />}>Each update</CardTitle>
            <CardDescription>its own distance and fleet history</CardDescription>
          </CardHeader>
          <DataTable columns={assessedColumns} data={a.updates} label="Each update's signals" bare sortable={false} getRowId={(u) => `${u.package_file}:${u.package_name}`} />
        </Card>
      ) : null}
    </div>
  );
}
