// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { afterAll, afterEach, beforeAll, describe, expect, test } from "bun:test";
import type { QueryClient } from "@tanstack/react-query";
import { cleanup, render, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Middleware } from "openapi-fetch";

import { api } from "../api/client";
import { type Capabilities, keys, noCapabilities } from "../api/queries";
import { Fixes, itemEffect, prEffect, unknownReason } from "../components/effects";
import { AppHarness, appRouter, seededClient, testMe } from "../../testing/app";
import * as d from "../../testing/data";

withDOM(cleanup);

// The pages of IMPL-0007 Phase 19 (DESIGN-0013 phases 2 and 3) over a
// seeded cache: sources and imports, and what each update fixes. Every
// request the API client makes is recorded and answered 404 unless a
// test says otherwise, so nothing leaves the process.

interface Sent {
  method: string;
  path: string;
}

let sent: Sent[] = [];
const notFound = () => new Response(JSON.stringify({ title: "Not Found", status: 404 }), { status: 404, headers: { "content-type": "application/problem+json" } });
let reply: (s: Sent) => Response = notFound;
const recorder: Middleware = {
  onRequest({ request }) {
    const s = { method: request.method, path: new URL(request.url, "http://localhost").pathname.replace(/^\/api\/v1/, "") };
    sent.push(s);
    return reply(s);
  },
};
// Registered first and ejected after, so another file's recorder does not
// answer this file's requests.
beforeAll(() => api.use(recorder));
afterAll(() => api.eject(recorder));

afterEach(() => {
  sent = [];
  reply = notFound;
});

const on: Capabilities = d.effectsCapabilities;
const operator = { ...testMe, operator: true, all_owners: true };

function mount(path: string, seed: (c: QueryClient) => void, opts: { me?: typeof testMe; capabilities?: Capabilities } = {}) {
  const client = seededClient({ me: opts.me ?? testMe, capabilities: opts.capabilities ?? on });
  seed(client);
  const router = appRouter(path);
  return { client, router, ...render(<AppHarness client={client} router={router} />) };
}

const user = () => userEvent.setup({ pointerEventsCheck: 0, document });

// EFFECT_API are the endpoints only effects, imports or scans call.
const EFFECT_API = /\/(sources|scanners|imports|repositories\/\d+\/security)\b/;

function noMarkupFrom(root: ParentNode) {
  expect(root.querySelector("img, script, iframe, object, embed, b")).toBeNull();
  for (const a of root.querySelectorAll("a[href]")) {
    expect(a.getAttribute("href") ?? "").toMatch(/^(\/|https:\/\/)/);
  }
}

describe("an update's effect", () => {
  test("a known effect shows its counts, and nothing when it fixes nothing", () => {
    const { container, rerender } = render(<Fixes fixes={d.counts({ critical: 2, high: 1 })} unknown={false} />);
    expect(container.textContent).toContain("2 critical, 1 high");
    expect(container.textContent).toContain("2C1H");
    rerender(<Fixes fixes={d.counts()} unknown={false} />);
    expect(container.textContent).toBe("");
  });

  test("an unknown effect shows its reason and never a zero", () => {
    const { container, rerender } = render(<Fixes fixes={d.counts()} unknown reason="not matched yet" />);
    expect(container.textContent).toContain("?");
    expect(container.textContent).toContain("Unknown: not matched yet");
    expect(container.textContent).not.toMatch(/\b0\b/);
    expect(container.querySelector("[title]")?.getAttribute("title")).toBe("Unknown: not matched yet");
    // Some counts known: they are a floor, marked "+?".
    rerender(<Fixes fixes={d.counts({ high: 1 })} unknown reason="not matched yet" />);
    expect(container.textContent).toContain("+?");
    expect(container.textContent).toContain("1 high");
  });

  test("the reason follows the update: none known, an image, no purl, not matched", () => {
    expect(unknownReason([])).toMatch(/dashboard's text/);
    expect(unknownReason(d.unknownPull.updates)).toMatch(/image update/);
    expect(unknownReason([{ ...d.update, datasource: "go", purl_to: null, effect: { state: "unknown", fixes: d.counts(), introduces: d.counts() } }])).toMatch(/no package URL for a go package/);
    expect(unknownReason([{ ...d.update, effect: { state: "unknown", fixes: d.counts(), introduces: d.counts() } }])).toMatch(/not matched/);
  });

  test("a pull request is unknown when any update is; an item without an effect is unknown", () => {
    expect(prEffect(d.fixingPull).unknown).toBe(false);
    expect(prEffect(d.unknownPull).unknown).toBe(true);
    expect(prEffect({ ...d.fixingPull, updates: [] }).unknown).toBe(true);
    expect(itemEffect(d.heldItem).unknown).toBe(false);
    expect(itemEffect(d.unknownItem)).toMatchObject({ unknown: true, reason: expect.stringMatching(/report/) });
    expect(itemEffect({ ...d.unknownItem, branch: "" }).reason).toMatch(/no branch/);
  });
});

const pullsKey = keys.pullRequests({ state: "open" });

describe("pull requests list", () => {
  test("Fixes and Introduces: counts, the introduces mark, an unknown's reason, empty for nothing", async () => {
    const { findByRole, getByText, getAllByText, container } = mount("/pulls", (c) => c.setQueryData(pullsKey, d.page([d.fixingPull, d.unknownPull, d.quietPull])));
    expect(await findByRole("columnheader", { name: "Fixes" })).toBeTruthy();
    expect(getByText("1 critical, 1 high")).toBeTruthy();
    expect(getByText("Introduces 1 medium")).toBeTruthy();
    expect(getAllByText(/Unknown: an image update/).length).toBe(1);
    const rows = container.querySelectorAll("tbody tr");
    expect(rows).toHaveLength(3);
    // The quiet pull request's Fixes cell is empty, not a zero.
    const fixesIdx = [...container.querySelectorAll("thead th")].findIndex((th) => th.textContent === "Fixes");
    expect(rows[2]?.querySelectorAll("td")[fixesIdx]?.textContent).toBe("");
  });

  test("one click on Fixes reaches the pull request's Security tab, and one more its advisory", async () => {
    const { findByRole, router } = mount("/pulls", (c) => {
      c.setQueryData(pullsKey, d.page([d.fixingPull]));
      c.setQueryData(keys.pullRequest(7, 43), d.fixingPullDetail);
      c.setQueryData(keys.repositorySecurity(7), d.repositorySecurity);
    });
    await user().click(await findByRole("link", { name: /1 critical, 1 high.*acme-web\/site #43/ }));
    expect(router.state.location.pathname).toBe("/pulls/7/43");
    expect(router.state.location.search).toMatchObject({ tab: "security" });
    await user().click(await findByRole("link", { name: "CVE-2024-1234" }));
    expect(router.state.location.pathname).toBe("/advisories/CVE-2024-1234");
  });

  test("the sort control and the effect chips live in the URL and the query", async () => {
    const { findByRole, router, client } = mount("/pulls?fixes_severity=critical", (c) => {
      c.setQueryData(keys.pullRequests({ state: "open", fixes_severity: "critical" }), d.page([d.fixingPull]));
      c.setQueryData(keys.pullRequests({ state: "open", fixes_severity: "critical", sort: "severity" }), d.page([d.fixingPull]));
    });
    expect(await findByRole("button", { name: "Remove filter fixes_severity = critical" })).toBeTruthy();
    await user().click(await findByRole("tab", { name: "Most severe fix" }));
    expect(router.state.location.search).toMatchObject({ sort: "severity", fixes_severity: "critical" });
    expect(await findByRole("table", { name: "Pull requests, most severe fix first" })).toBeTruthy();
    expect(client.getQueryState(keys.pullRequests({ state: "open", fixes_severity: "critical", sort: "severity" }))).toBeTruthy();
    await user().click(await findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("introduces an advisory"));
    expect(router.state.location.search).toMatchObject({ introduces: true });
  });

  test("the panel lists what the pull request fixes and opens the full page", async () => {
    const { findByRole, router } = mount("/pulls?open=7-43", (c) => {
      c.setQueryData(pullsKey, d.page([d.fixingPull]));
      c.setQueryData(keys.pullRequest(7, 43), d.fixingPullDetail);
    });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByRole("link", { name: "CVE-2024-1234" }).getAttribute("href")).toBe("/advisories/CVE-2024-1234");
    expect(within(dialog).getByText("Introduces")).toBeTruthy();
    await user().click(await findByRole("button", { name: "Open" }));
    expect(router.state.location.pathname).toBe("/pulls/7/43");
  });

  test("effects off: no columns, no sort, no effect chips, and a stale chip is not sent", async () => {
    const { findByText, queryByRole, client } = mount("/pulls?fixes_severity=critical&sort=severity", (c) => c.setQueryData(pullsKey, d.page([d.pull])), { capabilities: d.allCapabilities });
    expect(await findByText("acme-web/site")).toBeTruthy();
    expect(queryByRole("columnheader", { name: "Fixes" })).toBeNull();
    expect(queryByRole("tab", { name: "Most severe fix" })).toBeNull();
    expect(queryByRole("button", { name: /fixes_severity/ })).toBeNull();
    expect(client.getQueryState(pullsKey)?.status).toBe("success");
    expect(sent.filter((s) => s.path.startsWith("/pull-requests"))).toEqual([]);
  });
});

describe("pull request page", () => {
  const seedPull = (c: QueryClient) => {
    c.setQueryData(keys.pullRequest(7, 43), d.fixingPullDetail);
    c.setQueryData(keys.repositorySecurity(7), d.repositorySecurity);
  };

  test("Overview: state, branch, the updates with their effect, and the GitHub link", async () => {
    const { findByRole, getByText, getAllByText, getByRole } = mount("/pulls/7/43", seedPull);
    expect(await findByRole("heading", { level: 1, name: /acme-web\/site #43/ })).toBeTruthy();
    expect(getAllByText("renovate/lodash-4.x").length).toBeGreaterThan(0);
    expect(getAllByText("1 critical, 1 high").length).toBeGreaterThan(0);
    expect(getByText("4.17.21")).toBeTruthy();
    expect(getByRole("button", { name: /Open on GitHub/ }).getAttribute("href")).toBe("https://github.com/acme-web/site/pull/43");
    expect(within(getByRole("tablist")).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Security", "Timeline"]);
  });

  test("Security: each advisory by effect with severity, KEV, EPSS, versions, and the database", async () => {
    const { findByRole, getByRole, getByText, getAllByText } = mount("/pulls/7/43?tab=security", seedPull);
    const fixes = await findByRole("table", { name: "Fixes: advisories" });
    expect(within(fixes).getByRole("link", { name: "CVE-2024-1234" })).toBeTruthy();
    expect(within(fixes).getByText("KEV")).toBeTruthy();
    expect(within(fixes).getByText("42.0%")).toBeTruthy();
    expect(within(fixes).getAllByText("4.17.21").length).toBe(2);
    expect(getByRole("table", { name: "Introduces: advisories" })).toBeTruthy();
    expect(getByRole("table", { name: "Remains: advisories" })).toBeTruthy();
    expect(getAllByText("v6.0.2 2026-11-01").length).toBeGreaterThan(0);
    expect(getByText(/Matched against the vulnerability database/)).toBeTruthy();
  });

  test("an unknown effect says why, and never that it fixes nothing", async () => {
    const { findByRole, queryByText } = mount("/pulls/7/44?tab=security", (c) => {
      c.setQueryData(keys.pullRequest(7, 44), d.unknownPullDetail);
      c.setQueryData(keys.repositorySecurity(7), d.repositorySecurity);
    });
    const note = await findByRole("note");
    expect(note.textContent).toMatch(/Effect unknown: an image update/);
    expect(queryByText(/fixes and introduces nothing known/)).toBeNull();
  });

  test("Timeline lists the pull request's events", async () => {
    const { findByText } = mount("/pulls/7/43?tab=timeline", seedPull);
    expect(await findByText("run.finished")).toBeTruthy();
  });

  test("effects off: no Security tab, and a stale link shows the empty state", async () => {
    const { findByText, getByRole } = mount("/pulls/7/43?tab=security", (c) => c.setQueryData(keys.pullRequest(7, 43), d.pullDetail), { capabilities: noCapabilities });
    expect(await findByText("Update effects are off")).toBeTruthy();
    expect(within(getByRole("tablist")).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Overview", "Timeline"]);
    expect(sent.filter((s) => EFFECT_API.test(s.path))).toEqual([]);
  });

  test("a pull request page sits under Pull requests in the breadcrumbs", async () => {
    const { findByRole } = mount("/pulls/7/43", seedPull);
    const trail = await findByRole("navigation", { name: "breadcrumb" });
    expect(within(trail).getByRole("link", { name: "Pull requests" }).getAttribute("href")).toBe("/pulls");
  });
});

describe("waiting", () => {
  test("each held branch shows what it fixes; an unknown one its reason", async () => {
    const { findByText, getByText } = mount("/waiting", (c) => c.setQueryData(keys.dashboardItems({}), d.page([d.heldItem, d.unknownItem])));
    expect(await findByText("Update lodash to v4.17.21")).toBeTruthy();
    expect(getByText("1 critical")).toBeTruthy();
    expect(getByText(/Unknown: Renovate's report did not list/)).toBeTruthy();
  });

  test("the fixes_severity chip makes waiting criticals one click", async () => {
    const { findByRole, router, client } = mount("/waiting", (c) => {
      c.setQueryData(keys.dashboardItems({}), d.page([d.heldItem, d.unknownItem]));
      c.setQueryData(keys.dashboardItems({ fixes_severity: "critical" }), d.page([d.heldItem]));
    });
    await user().click(await findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("fixes a critical"));
    expect(router.state.location.search).toMatchObject({ fixes_severity: "critical" });
    expect(await findByRole("button", { name: "Remove filter fixes_severity = critical" })).toBeTruthy();
    expect(client.getQueryState(keys.dashboardItems({ fixes_severity: "critical" }))?.status).toBe("success");
  });

  test("effects off: no fixes and no chip", async () => {
    const { findByText, queryByText, queryByRole } = mount("/waiting?fixes_severity=critical", (c) => c.setQueryData(keys.dashboardItems({}), d.page([d.heldItem])), { capabilities: noCapabilities });
    expect(await findByText("Update lodash to v4.17.21")).toBeTruthy();
    expect(queryByText("1 critical")).toBeNull();
    expect(queryByRole("button", { name: "+ filter" })).toBeNull();
  });
});

const seedRepo = (c: QueryClient) => {
  c.setQueryData(keys.repository(7), d.repository);
  c.setQueryData(keys.repositoryEvents(7), d.page([d.event]));
  c.setQueryData(keys.repositoryScans(7), d.page([d.scan]));
  c.setQueryData(keys.repositorySecurity(7), d.repositorySecurity);
};

describe("repository Security tab", () => {
  test("the four buckets with counts, their top items and where each fix is", async () => {
    const { findByRole, getByRole, getByText } = mount("/repositories/7?tab=security", seedRepo);
    const bars = await findByRole("list", { name: "Open findings by bucket" });
    expect(within(bars).getByRole("link", { name: "Fix not proposed" }).getAttribute("href")).toBe("/findings?repo=7&bucket=fix-not-proposed");
    expect(within(bars).getByText("7M")).toBeTruthy();
    expect(getByRole("link", { name: "fixed by #43" }).getAttribute("href")).toBe("/pulls/7/43?tab=security");
    expect(getByRole("link", { name: "fixed by waiting renovate/lodash-4.x" }).getAttribute("href")).toBe("/repositories/7?tab=waiting");
    expect(getByRole("link", { name: "All 7 in Findings" })).toBeTruthy();
    expect(getByText(/at database/)).toBeTruthy();
  });

  test("a top item opens in the findings panel", async () => {
    const { findAllByRole, router } = mount("/repositories/7?tab=security", seedRepo);
    await user().click((await findAllByRole("link", { name: "CVE-2024-1234" }))[0] as HTMLElement);
    expect(router.state.location.pathname).toBe("/findings");
    expect(router.state.location.search).toMatchObject({ repo: 7, open: "501" });
  });

  test("effects off: no Security tab and no request for it", async () => {
    const { findByText, getByRole } = mount("/repositories/7", seedRepo, { capabilities: d.allCapabilities });
    expect(await findByText("Run finished: Succeeded")).toBeTruthy();
    expect(within(getByRole("tablist")).queryByRole("tab", { name: "Security" })).toBeNull();
    expect(sent.filter((s) => EFFECT_API.test(s.path))).toEqual([]);
  });
});

describe("estate", () => {
  const seedEstate = (estate: typeof d.estate) => (c: QueryClient) => {
    c.setQueryData(keys.estate(undefined, "30d"), estate);
    c.setQueryData(keys.series("open_prs", undefined, "30d"), d.series("open_prs"));
    c.setQueryData(keys.series("runs", undefined, "30d"), d.series("runs"));
    c.setQueryData(keys.series("findings_by_bucket", undefined, "30d"), d.bucketSeries);
    c.setQueryData(keys.installations(), d.page([d.installation]));
  };

  test("three KPIs after waiting, each linking to its findings", async () => {
    const { findByText, getByRole } = mount("/", seedEstate(d.securityEstate));
    expect(await findByText("Open criticals")).toBeTruthy();
    expect(getByRole("link", { name: "3" }).getAttribute("href")).toBe("/findings?severity=critical&state=open");
    expect(getByRole("link", { name: "4" }).getAttribute("href")).toBe("/findings?severity=high&state=open");
    expect(getByRole("link", { name: "5" }).getAttribute("href")).toBe("/findings?bucket=fix-not-proposed&state=open");
  });

  test("criticals and highs by bucket, and the fix-not-proposed trend", async () => {
    const { findByRole, getByText } = mount("/", seedEstate(d.securityEstate));
    const bars = await findByRole("list", { name: "Open criticals and highs by bucket" });
    expect(within(bars).getByRole("link", { name: "Fixed by an open pull request" }).getAttribute("href")).toBe("/findings?bucket=fixed-by-open-pr&state=open");
    expect(within(bars).getByText("2C 1H")).toBeTruthy();
    expect(getByText("Fix not proposed", { selector: "[data-slot=card-title], h3, div" })).toBeTruthy();
  });

  test("effects off: today's KPIs, and no bucket series asked for", async () => {
    const { findByText, queryByText } = mount("/", seedEstate(d.securityEstate), { capabilities: noCapabilities });
    expect(await findByText("Waiting updates")).toBeTruthy();
    expect(queryByText("Open criticals")).toBeNull();
    expect(sent.filter((s) => s.path.startsWith("/estate"))).toEqual([]);
  });
});

describe("package", () => {
  test("the Findings card: each repository, its version, the advisory and its fix", async () => {
    const purl = "pkg:npm/lodash";
    const { findByRole, getByRole } = mount(`/packages/${encodeURIComponent(purl)}`, (c) => {
      c.setQueryData(keys.updates(purl), d.page([]));
      c.setQueryData(keys.dependencies(purl), d.page([]));
      c.setQueryData(keys.findings({ purl, kind: "vulnerability", state: "open" }), d.page([d.bucketedFinding]));
    });
    const table = await findByRole("table", { name: `Open findings in ${purl}` });
    expect(within(table).getByText("4.17.20")).toBeTruthy();
    expect(within(table).getByRole("link", { name: "CVE-2024-1234" }).getAttribute("href")).toBe("/advisories/CVE-2024-1234");
    expect(within(table).getByRole("link", { name: "fixed by #43" })).toBeTruthy();
    expect(getByRole("columnheader", { name: "Fixed by" })).toBeTruthy();
  });

  test("findings off: no card and no request", async () => {
    const purl = "pkg:npm/react";
    const { findByText, queryByText } = mount(
      `/packages/${encodeURIComponent(purl)}`,
      (c) => {
        c.setQueryData(keys.updates(purl), d.page([d.update]));
        c.setQueryData(keys.dependencies(purl), d.page([d.dependency]));
      },
      { capabilities: noCapabilities },
    );
    expect(await findByText("Pending updates")).toBeTruthy();
    expect(queryByText("Findings")).toBeNull();
    expect(sent.filter((s) => s.path.startsWith("/findings"))).toEqual([]);
  });
});

describe("findings with effects", () => {
  test("the bucket column, and one click from a finding to its fixing pull request", async () => {
    const { findByRole, router } = mount("/findings", (c) => c.setQueryData(keys.findings({ kind: "vulnerability" }), d.page([d.bucketedFinding])));
    expect(await findByRole("columnheader", { name: "Bucket" })).toBeTruthy();
    await user().click(await findByRole("link", { name: "fixed by #43" }));
    expect(router.state.location.pathname).toBe("/pulls/7/43");
    expect(router.state.location.search).toMatchObject({ tab: "security" });
  });

  test("the panel shows the bucket, the fix, and a stale source's report as stale", async () => {
    const stale = { ...d.findingDetail, ...d.bucketedFinding, reports: [{ ...d.findingDetail.reports[0], id: 700, source: "dependabot", last_seen_at: "2026-01-01T00:00:00Z" } as (typeof d.findingDetail.reports)[number]] };
    mount("/findings?open=501", (c) => {
      c.setQueryData(keys.findings({ kind: "vulnerability" }), d.page([d.bucketedFinding]));
      c.setQueryData(keys.finding(501), stale);
      c.setQueryData(keys.sources(), { items: [d.source, d.staleSource] });
    });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("fixed-by-open-pr")).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "fixed by #43" }).getAttribute("href")).toBe("/pulls/7/43?tab=security");
    expect(within(dialog).getByText("dependabot stale")).toBeTruthy();
  });

  test("the bucket presets appear with effects on only", async () => {
    const withEffects = mount("/findings", (c) => c.setQueryData(keys.findings({ kind: "vulnerability" }), d.page([])));
    await user().click(await withEffects.findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("fix not proposed"));
    expect(withEffects.router.state.location.search).toMatchObject({ bucket: "fix-not-proposed", state: "open" });
    cleanup();

    const without = mount("/findings", (c) => c.setQueryData(keys.findings({ kind: "vulnerability" }), d.page([])), { capabilities: d.allCapabilities });
    await user().click(await without.findByRole("button", { name: "+ filter" }));
    expect(await within(document.body).findByText("critical")).toBeTruthy();
    expect(within(document.body).queryByText("fix not proposed")).toBeNull();
  });
});

describe("sources", () => {
  test("each source with its counts and stale badge, and the scanners with database age", async () => {
    const { findByRole, getByRole, getAllByText, container } = mount(
      "/sources",
      (c) => {
        c.setQueryData(keys.sources(), { items: [d.source, d.staleSource] });
        c.setQueryData(keys.scanners(), { items: [d.scanner] });
      },
      { me: operator },
    );
    const sources = await findByRole("table", { name: "Import sources" });
    expect(within(sources).getByRole("link", { name: "dependabot" }).getAttribute("href")).toBe("/imports?source=dependabot");
    expect(within(sources).getByRole("link", { name: "2" }).getAttribute("href")).toBe("/imports?source=dependabot&outcome=rejected");
    expect(within(sources).getByText("(3 stale)")).toBeTruthy();
    expect(getAllByText("stale").length).toBe(2);
    const scanners = getByRole("table", { name: "Scanners" });
    expect(within(scanners).getByText("2 d 3 h")).toBeTruthy();
    expect(within(scanners).getByText("v6.0.2 2026-11-01")).toBeTruthy();
    noMarkupFrom(container);
  });

  test("without an every-owner view, the sources say so and the scanners still show", async () => {
    reply = (s) => (s.path === "/sources" ? new Response(JSON.stringify({ title: "Forbidden", status: 403 }), { status: 403, headers: { "content-type": "application/problem+json" } }) : notFound());
    const { findByText, getByRole } = mount("/sources", (c) => c.setQueryData(keys.scanners(), { items: [d.scanner] }));
    expect(await findByText(/Source status needs a view of every owner/)).toBeTruthy();
    expect(getByRole("table", { name: "Scanners" })).toBeTruthy();
  });

  test("scans alone: only the scanners, and no sources request", async () => {
    const { findByRole, queryByRole } = mount("/sources", (c) => c.setQueryData(keys.scanners(), { items: [d.scanner] }), { capabilities: { ...noCapabilities, scans: true } });
    expect(await findByRole("table", { name: "Scanners" })).toBeTruthy();
    expect(queryByRole("table", { name: "Import sources" })).toBeNull();
    expect(sent.filter((s) => s.path === "/sources")).toEqual([]);
  });

  test("off: the empty state names the setting, and nothing is asked", async () => {
    const { findByText } = mount("/sources", () => {}, { capabilities: noCapabilities });
    expect(await findByText("Imports are off")).toBeTruthy();
    expect(sent.filter((s) => EFFECT_API.test(s.path))).toEqual([]);
  });
});

describe("imports", () => {
  test("rows with source, format, repository or unattached, outcome and counts", async () => {
    const { findByRole, getAllByText } = mount("/imports", (c) => c.setQueryData(keys.imports({}), d.page([d.importApplied, d.importRejected])), { me: operator });
    const table = await findByRole("table", { name: "Imports, newest first" });
    expect(within(table).getByRole("link", { name: "acme-web/site" })).toBeTruthy();
    expect(within(table).getByText("unattached")).toBeTruthy();
    expect(within(table).getByText("applied")).toBeTruthy();
    expect(within(table).getByText("rejected")).toBeTruthy();
    expect(getAllByText("sarif").length).toBeGreaterThan(0);
  });

  test("the panel shows the reject reason and the unmatched subject as text", async () => {
    mount(
      "/imports?open=imp-2",
      (c) => {
        c.setQueryData(keys.imports({}), d.page([d.importRejected]));
        c.setQueryData(keys.import("imp-2"), d.importRejected);
      },
      { me: operator },
    );
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("Rejected because")).toBeTruthy();
    expect(within(dialog).getByText(/not a SARIF document/)).toBeTruthy();
    expect(within(dialog).getByText("Unmatched subject")).toBeTruthy();
    expect(within(dialog).getByText(/Nothing of it was applied/)).toBeTruthy();
    noMarkupFrom(document.body);
  });

  test("the outcome control and the source chip live in the URL", async () => {
    const { findByRole, router } = mount("/imports?source=osv", (c) => {
      c.setQueryData(keys.imports({ source: "osv" }), d.page([d.importApplied]));
      c.setQueryData(keys.imports({ source: "osv", outcome: "rejected" }), d.page([]));
      c.setQueryData(keys.imports({ outcome: "rejected" }), d.page([]));
    });
    await user().click(await findByRole("tab", { name: "Rejected" }));
    expect(router.state.location.search).toMatchObject({ source: "osv", outcome: "rejected" });
    await user().click(await findByRole("button", { name: "Remove filter source = osv" }));
    expect(router.state.location.search).not.toHaveProperty("source");
  });

  test("off: the empty state and no request", async () => {
    const { findByText } = mount("/imports", () => {}, { capabilities: noCapabilities });
    expect(await findByText("Imports are off")).toBeTruthy();
    expect(sent.filter((s) => EFFECT_API.test(s.path))).toEqual([]);
  });
});

describe("the nav with effects and imports on", () => {
  test("Imports under Activity and Sources under System", async () => {
    const { findByRole } = mount("/imports", (c) => c.setQueryData(keys.imports({}), d.page([])));
    const nav = await findByRole("navigation", { name: "Primary" });
    const labels = within(nav).getAllByRole("link").map((a) => a.textContent);
    expect(labels).toContain("Imports");
    expect(labels).toContain("Sources");
    expect(labels.indexOf("Sources")).toBe(labels.indexOf("Status") - 1);
  });
});
