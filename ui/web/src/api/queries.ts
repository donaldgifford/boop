import { type QueryKey, useInfiniteQuery, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMemo } from "react";

import { ApiError } from "@donaldgifford/design-system/lib/errors";

import { api, type Schemas, unwrap } from "./client";

// Polling (DESIGN-0004 OQ10): lists every 30 s, the event stream every
// 15 s, and a repository with a run in progress every 5 s.
export const listPollMs = 30_000;
export const eventPollMs = 15_000;
export const livePollMs = 5_000;

// UIConfig is the BFF's /ui/config: display values only.
export interface UIConfig {
  issuer: string;
  public_url: string;
  session_ttl_seconds: number;
  // links are the optional external links (DESIGN-0004 § The UI).
  links: { label: string; url: string }[];
}

export function useUIConfig() {
  return useQuery({
    queryKey: ["ui-config"],
    queryFn: async (): Promise<UIConfig> => (await fetch("/ui/config")).json() as Promise<UIConfig>,
    staleTime: Infinity,
  });
}

// useMe is the signed-in caller: name, groups, visible owners and
// whether they may recheck.
export function useMe() {
  return useQuery({ queryKey: ["me"], queryFn: () => unwrap(api.GET("/me")), staleTime: 5 * 60_000 });
}

// Capabilities are the optional features the API runs (DESIGN-0013 §
// Capabilities). Read once per session; until they answer, or if they
// fail, every feature is off and the UI is as it was without them.
export type Capabilities = Schemas["Capabilities"];
export type Capability = keyof Capabilities;

export const noCapabilities: Capabilities = { findings: false, scans: false, imports: false, effects: false, images: false, policy: false, assessment: false, classifier: false };

export function useCapabilitiesQuery() {
  return useQuery({ queryKey: keys.capabilities(), queryFn: () => unwrap(api.GET("/capabilities")), staleTime: Infinity, refetchInterval: false });
}

export function useCapabilities(): Capabilities {
  return useCapabilitiesQuery().data ?? noCapabilities;
}

// --- filters, one per list, as the URL and the query key carry them ---

export interface RepositoryFilters {
  owner?: string | undefined;
  q?: string | undefined;
  state?: string | undefined;
  profile?: string | undefined;
  has_open_prs?: boolean | undefined;
}

export interface PullRequestFilters {
  state?: string | undefined;
  owner?: string | undefined;
  repo?: number | undefined;
  manager?: string | undefined;
  update_type?: string | undefined;
  older_than?: number | undefined;
  automerge?: boolean | undefined;
  label?: string | undefined;
  purl?: string | undefined;
  // With effects on (DESIGN-0009): the most severe fix at least, whether
  // it introduces an advisory, and "severity" for the most severe first.
  fixes_severity?: string | undefined;
  introduces?: boolean | undefined;
  sort?: "opened" | "severity" | undefined;
  // With a security policy (DESIGN-0010): the tier the plan gave the
  // branch, and what released it.
  tier?: string | undefined;
  released_by?: string | undefined;
  // With assessment on (DESIGN-0011): the shown classification's
  // breaking_risk. Model output: a filter for reading, never a decision.
  risk?: Schemas["BreakingRisk"] | undefined;
}

export interface DashboardItemFilters {
  section?: string | undefined;
  owner?: string | undefined;
  repo?: number | undefined;
  waiting_longer_than?: number | undefined;
  fixes_severity?: string | undefined;
}

export interface PackageFilters {
  owner?: string | undefined;
  manager?: string | undefined;
}

export interface RunFilters {
  outcome?: string | undefined;
  owner?: string | undefined;
  cause?: string | undefined;
}

export interface EventFilters {
  kind?: string | undefined;
  source?: string | undefined;
  actor?: string | undefined;
  owner?: string | undefined;
  repo?: number | undefined;
  cause_key?: string | undefined;
}

export interface FindingFilters {
  owner?: string | undefined;
  repo?: number | undefined;
  kind?: string | undefined;
  severity?: string | undefined;
  state?: string | undefined;
  source?: string | undefined;
  advisory?: string | undefined;
  purl?: string | undefined;
  kev?: boolean | undefined;
  fix_state?: string | undefined;
  bucket?: string | undefined;
  unattached?: boolean | undefined;
}

export interface ImportFilters {
  source?: string | undefined;
  outcome?: string | undefined;
}

export interface ComponentFilters {
  scope?: string | undefined;
  q?: string | undefined;
}

export interface PolicyFilters {
  owner?: string | undefined;
}

export interface DeliveryFilters {
  event?: string | undefined;
  outcome?: string | undefined;
  missed?: boolean | undefined;
}

// keys are the query keys, exported so tests seed exactly what a page
// reads. Filters drop undefined values, so equal filters are equal keys.
export const keys = {
  estate: (owner: string | undefined, range: string) => ["estate", { owner, range }] as const,
  series: (metric: string, owner: string | undefined, range: string) => ["estate-series", { metric, owner, range }] as const,
  installations: () => ["installations"] as const,
  repositories: (f: RepositoryFilters) => ["repositories", clean(f)] as const,
  repository: (id: number) => ["repository", id] as const,
  repositoryEvents: (id: number) => ["repository-events", id] as const,
  repositoryRuns: (id: number) => ["repository-runs", id] as const,
  repositoryDependencies: (id: number) => ["repository-dependencies", id] as const,
  pullRequests: (f: PullRequestFilters) => ["pull-requests", clean(f)] as const,
  pullRequest: (repoId: number, number: number) => ["pull-request", repoId, number] as const,
  dashboardItems: (f: DashboardItemFilters) => ["dashboard-items", clean(f)] as const,
  packages: (f: PackageFilters) => ["packages", clean(f)] as const,
  updates: (purl: string) => ["updates", purl] as const,
  dependencies: (purl: string) => ["dependencies", purl] as const,
  runs: (f: RunFilters) => ["runs", clean(f)] as const,
  events: (f: EventFilters) => ["events", clean(f)] as const,
  deliveries: (f: DeliveryFilters) => ["deliveries", clean(f)] as const,
  status: () => ["status"] as const,
  capabilities: () => ["capabilities"] as const,
  findings: (f: FindingFilters) => ["findings", clean(f)] as const,
  finding: (id: number) => ["finding", id] as const,
  advisory: (id: string) => ["advisory", id] as const,
  repositoryScans: (id: number) => ["repository-scans", id] as const,
  repositoryComponents: (id: number, f: ComponentFilters) => ["repository-components", id, clean(f)] as const,
  repositorySecurity: (id: number) => ["repository-security", id] as const,
  sources: () => ["sources"] as const,
  scanners: () => ["scanners"] as const,
  imports: (f: ImportFilters) => ["imports", clean(f)] as const,
  import: (id: string) => ["import", id] as const,
  image: (digest: string) => ["image", digest] as const,
  imagesOf: (purl: string) => ["images-of", purl] as const,
  policies: (f: PolicyFilters) => ["policies", clean(f)] as const,
  repositoryPolicy: (id: number) => ["repository-policy", id] as const,
  assessmentEval: () => ["assessment-eval"] as const,
};

function clean<T extends object>(f: T): Partial<T> {
  return Object.fromEntries(Object.entries(f).filter(([, v]) => v !== undefined && v !== "")) as Partial<T>;
}

// q drops undefined values from a query, which exactOptionalPropertyTypes
// requires of openapi-fetch's optional parameters.
function q<T extends object>(o: T): { [K in keyof T]?: Exclude<T[K], undefined> } {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as { [K in keyof T]?: Exclude<T[K], undefined> };
}

// Page is every list's envelope.
export interface Page<T> {
  items: T[];
  next_cursor: string | null;
}

interface ListOptions {
  refetchInterval?: number | false | undefined;
  enabled?: boolean | undefined;
}

// useList pages a list by cursor ("Load more") and flattens it. P is the
// page's own type, for an envelope that carries more than the items.
export function useList<P extends Page<unknown>>(queryKey: QueryKey, fetchPage: (cursor: string | undefined) => Promise<P>, opts: ListOptions = {}) {
  const query = useInfiniteQuery({
    queryKey,
    queryFn: ({ pageParam }) => fetchPage(pageParam),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    refetchInterval: opts.refetchInterval ?? listPollMs,
    enabled: opts.enabled ?? true,
  });
  const items = useMemo((): P["items"] => query.data?.pages.flatMap((p) => p.items) ?? [], [query.data]);
  return { ...query, items };
}

// --- estate ---

export function useEstate(owner: string | undefined, range: string) {
  return useQuery({
    queryKey: keys.estate(owner, range),
    queryFn: () => unwrap(api.GET("/estate", { params: { query: q({ owner, range }) } })),
    refetchInterval: listPollMs,
  });
}

export function useEstateSeries(metric: string, owner: string | undefined, range: string) {
  return useQuery({
    queryKey: keys.series(metric, owner, range),
    queryFn: () => unwrap(api.GET("/estate/series", { params: { query: { metric, ...q({ owner, range }) } } })),
    refetchInterval: listPollMs,
  });
}

export function useInstallations() {
  return useList(keys.installations(), (cursor) => unwrap(api.GET("/installations", { params: { query: q({ cursor }) } })));
}

// --- repositories ---

export function useRepositories(f: RepositoryFilters) {
  return useList(keys.repositories(f), (cursor) => unwrap(api.GET("/repositories", { params: { query: q({ ...f, cursor }) } })));
}

// inProgress reports whether a repository has a run going, which turns
// its page's polling up to livePollMs.
export function inProgress(r: Pick<Schemas["RepositoryDetail"], "state" | "phase"> | undefined): boolean {
  return r?.state === "running" || r?.phase === "running";
}

export function useRepository(id: number) {
  return useQuery({
    queryKey: keys.repository(id),
    queryFn: () => unwrap(api.GET("/repositories/{id}", { params: { path: { id } } })),
    refetchInterval: (q) => (inProgress(q.state.data) ? livePollMs : listPollMs),
  });
}

export function useRepositoryEvents(id: number, live: boolean) {
  return useList(keys.repositoryEvents(id), (cursor) => unwrap(api.GET("/repositories/{id}/events", { params: { path: { id }, query: q({ cursor }) } })), {
    refetchInterval: live ? livePollMs : listPollMs,
  });
}

export function useRepositoryRuns(id: number, live: boolean) {
  return useList(keys.repositoryRuns(id), (cursor) => unwrap(api.GET("/repositories/{id}/runs", { params: { path: { id }, query: q({ cursor }) } })), {
    refetchInterval: live ? livePollMs : listPollMs,
  });
}

export function useRepositoryDependencies(id: number) {
  return useList(keys.repositoryDependencies(id), (cursor) =>
    unwrap(api.GET("/repositories/{id}/dependencies", { params: { path: { id }, query: q({ cursor }) } })),
  );
}

// useRecheck signals the repository's workflow (operators only; the
// BFF checks Origin, the API checks the operator group). The repository
// and its timeline are refetched once it is accepted.
export function useRecheck(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/repositories/{id}/recheck", { params: { path: { id } } })),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: keys.repository(id) }),
        client.invalidateQueries({ queryKey: keys.repositoryEvents(id) }),
      ]);
    },
  });
}

// --- security (DESIGN-0006, DESIGN-0007) ---

// findingsPollMs is DESIGN-0013's refresh for findings: 60 s.
export const findingsPollMs = 60_000;

export function useFindings(f: FindingFilters, enabled = true) {
  return useList(keys.findings(f), (cursor) => unwrap(api.GET("/findings", { params: { query: q({ ...f, cursor }) } })), { refetchInterval: findingsPollMs, enabled });
}

export function useFinding(id: number | undefined) {
  return useQuery({
    queryKey: keys.finding(id ?? 0),
    queryFn: () => unwrap(api.GET("/findings/{id}", { params: { path: { id: id ?? 0 } } })),
    enabled: id !== undefined,
    refetchInterval: findingsPollMs,
  });
}

export function useAdvisory(id: string, enabled = true) {
  return useQuery({ queryKey: keys.advisory(id), queryFn: () => unwrap(api.GET("/advisories/{id}", { params: { path: { id } } })), enabled, refetchInterval: findingsPollMs });
}

// scanning reports whether a scan is going: its outcome is empty until
// it finishes.
export function scanning(s: Pick<Schemas["Scan"], "outcome"> | undefined): boolean {
  return s !== undefined && s.outcome === "";
}

// useRepositoryScans polls at livePollMs while the newest scan runs, as
// a repository with a run in progress does.
export function useRepositoryScans(id: number, enabled = true) {
  const query = useInfiniteQuery({
    queryKey: keys.repositoryScans(id),
    queryFn: ({ pageParam }) => unwrap(api.GET("/repositories/{id}/scans", { params: { path: { id }, query: q({ cursor: pageParam }) } })),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor ?? undefined,
    refetchInterval: (query) => (scanning(query.state.data?.pages[0]?.items[0]) ? livePollMs : listPollMs),
    enabled,
  });
  const items = useMemo(() => query.data?.pages.flatMap((p) => p.items) ?? [], [query.data]);
  return { ...query, items };
}

export function useRepositoryComponents(id: number, f: ComponentFilters, enabled = true) {
  return useList(
    keys.repositoryComponents(id, f),
    (cursor) => unwrap(api.GET("/repositories/{id}/components", { params: { path: { id }, query: q({ ...f, cursor }) } })),
    { enabled },
  );
}

// sbomPath is the repository's current SBOM: a same-origin GET through
// the proxy, which the API streams from the object store (DESIGN-0013
// OQ7), so a plain link downloads it.
export const sbomPath = (id: number) => `/api/v1/repositories/${id}/sbom`;

// useRescan signals the repository's scan workflow (operators only; the
// BFF checks Origin, the API checks the operator group). Its scans and
// timeline are refetched once it is accepted.
export function useRescan(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => unwrap(api.POST("/repositories/{id}/rescan", { params: { path: { id } } })),
    onSuccess: async () => {
      await Promise.all([
        client.invalidateQueries({ queryKey: keys.repositoryScans(id) }),
        client.invalidateQueries({ queryKey: keys.repositoryEvents(id) }),
      ]);
    },
  });
}

// --- effects (DESIGN-0009) ---

// useRepositorySecurity is the repository's four buckets with their top
// findings, and the database they were computed at; 404 with effects off.
export function useRepositorySecurity(id: number, enabled = true) {
  return useQuery({
    queryKey: keys.repositorySecurity(id),
    queryFn: () => unwrap(api.GET("/repositories/{id}/security", { params: { path: { id } } })),
    enabled,
    refetchInterval: findingsPollMs,
  });
}

// --- images (DESIGN-0012) ---

// isDigest reports whether v is a manifest digest ("sha256:<hex>" and
// the OCI spec's other algorithms), so only a digest is asked for or
// put in a link.
export function isDigest(v: unknown): v is string {
  return typeof v === "string" && v.length <= 200 && /^[a-z0-9]+(?:[+._-][a-z0-9]+)*:[a-zA-Z0-9=_-]+$/.test(v);
}

// useImage is one platform image: its scan state, size, components and
// newest match; 404 with image effects off or when it is not visible.
export function useImage(digest: string, enabled = true) {
  return useQuery({
    queryKey: keys.image(digest),
    queryFn: () => unwrap(api.GET("/images/{digest}", { params: { path: { digest } } })),
    enabled: enabled && isDigest(digest),
    refetchInterval: findingsPollMs,
    // A 404 is an answer (not scanned, not visible, or image effects off).
    retry: (n, err) => !(err instanceof ApiError && err.status === 404) && n < 3,
  });
}

// useImagesOf is the known images of an image package URL's repository
// (GET /images?purl=), newest referred to first; 404 with image effects
// off.
export function useImagesOf(purl: string, enabled = true) {
  return useQuery({
    queryKey: keys.imagesOf(purl),
    queryFn: () => unwrap(api.GET("/images", { params: { query: { purl } } })),
    enabled,
    refetchInterval: findingsPollMs,
    retry: (n, err) => !(err instanceof ApiError && (err.status === 404 || err.status === 400)) && n < 3,
  });
}

// imageSbomPath is an image's SBOM, streamed by the API as a
// repository's is, so a plain link downloads it.
export const imageSbomPath = (digest: string) => `/api/v1/images/${encodeURIComponent(digest)}/sbom`;

// --- sources, scanners and imports (DESIGN-0007, DESIGN-0008) ---

// useSources is the configured import sources and their status; an
// owner's counts and last error cover their own repositories
// (DESIGN-0013 OQ12).
export function useSources(enabled = true) {
  return useQuery({ queryKey: keys.sources(), queryFn: () => unwrap(api.GET("/sources")), enabled, refetchInterval: findingsPollMs });
}

export function useScanners(enabled = true) {
  return useQuery({ queryKey: keys.scanners(), queryFn: () => unwrap(api.GET("/scanners")), enabled, refetchInterval: findingsPollMs });
}

export function useImports(f: ImportFilters, enabled = true) {
  return useList(keys.imports(f), (cursor) => unwrap(api.GET("/imports", { params: { query: q({ ...f, cursor }) } })), { refetchInterval: findingsPollMs, enabled });
}

export function useImport(id: string | undefined) {
  return useQuery({
    queryKey: keys.import(id ?? ""),
    queryFn: () => unwrap(api.GET("/imports/{id}", { params: { path: { id: id ?? "" } } })),
    enabled: id !== undefined,
    refetchInterval: findingsPollMs,
  });
}

// --- security policy (DESIGN-0010) ---

// usePolicies is the configured policies, with how many repositories in
// scope each covers, and a page of repositories with their newest plan.
// The policies ride on every page; the first page's are the ones shown.
export function usePolicies(f: PolicyFilters, enabled = true) {
  return useList(keys.policies(f), (cursor) => unwrap(api.GET("/policies", { params: { query: q({ ...f, cursor }) } })), { refetchInterval: findingsPollMs, enabled });
}

// useRepositoryPolicy is the policy a repository resolves to and its
// newest plan: the release set, the held queue and any fallback reason.
export function useRepositoryPolicy(id: number, enabled = true) {
  return useQuery({
    queryKey: keys.repositoryPolicy(id),
    queryFn: () => unwrap(api.GET("/repositories/{id}/policy", { params: { path: { id } } })),
    enabled,
    refetchInterval: findingsPollMs,
  });
}

// --- assessment (DESIGN-0011) ---

// useAssessmentEval is the classifier eval: fleet-wide, so an operator's
// only (403 otherwise) and 404 with assessment off. Read on open, not
// polled (DESIGN-0013 § Data fetching).
export function useAssessmentEval(enabled = true) {
  return useQuery({ queryKey: keys.assessmentEval(), queryFn: () => unwrap(api.GET("/assessments/eval")), enabled, refetchInterval: false });
}

// --- pull requests, waiting, packages ---

export function usePullRequests(f: PullRequestFilters) {
  return useList(keys.pullRequests(f), (cursor) => unwrap(api.GET("/pull-requests", { params: { query: q({ ...f, cursor }) } })));
}

export function usePullRequest(repoId: number | undefined, number: number | undefined) {
  return useQuery({
    queryKey: keys.pullRequest(repoId ?? 0, number ?? 0),
    queryFn: () => unwrap(api.GET("/pull-requests/{repo_id}/{number}", { params: { path: { repo_id: repoId ?? 0, number: number ?? 0 } } })),
    enabled: repoId !== undefined && number !== undefined,
    refetchInterval: listPollMs,
  });
}

export function useDashboardItems(f: DashboardItemFilters) {
  return useList(keys.dashboardItems(f), (cursor) => unwrap(api.GET("/dashboard-items", { params: { query: q({ ...f, cursor }) } })));
}

export function usePackages(f: PackageFilters) {
  return useList(keys.packages(f), (cursor) => unwrap(api.GET("/packages", { params: { query: q({ ...f, cursor }) } })));
}

export function useUpdates(purl: string) {
  return useList(keys.updates(purl), (cursor) => unwrap(api.GET("/updates", { params: { query: q({ purl, cursor }) } })));
}

export function useDependencies(purl: string) {
  return useList(keys.dependencies(purl), (cursor) => unwrap(api.GET("/dependencies", { params: { query: q({ purl, cursor }) } })));
}

// --- activity ---

export function useRuns(f: RunFilters) {
  return useList(keys.runs(f), (cursor) => unwrap(api.GET("/runs", { params: { query: q({ ...f, cursor }) } })));
}

export function useEvents(f: EventFilters) {
  return useList(keys.events(f), (cursor) => unwrap(api.GET("/events", { params: { query: q({ ...f, cursor }) } })), { refetchInterval: eventPollMs });
}

export function useDeliveries(f: DeliveryFilters, enabled = true) {
  return useList(keys.deliveries(f), (cursor) => unwrap(api.GET("/deliveries", { params: { query: q({ ...f, cursor }) } })), { enabled });
}

// useStatus is the public status page's: 30 s, no session needed.
export function useStatus() {
  return useQuery({ queryKey: keys.status(), queryFn: () => unwrap(api.GET("/status")), refetchInterval: listPollMs });
}
