// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { afterAll, afterEach, beforeAll, describe, expect, test } from "bun:test";
import type { QueryClient } from "@tanstack/react-query";
import { cleanup, render, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Middleware } from "openapi-fetch";

import { api } from "../api/client";
import { type Capabilities, keys, noCapabilities } from "../api/queries";
import { AppHarness, appRouter, seededClient, testMe } from "../../testing/app";
import * as d from "../../testing/data";

withDOM(cleanup);

// The security pages (DESIGN-0013 phases 0 and 1) over a seeded cache.
// Every request the API client makes is recorded by a middleware and
// answered by `reply` (404 unless a test says otherwise), so a test can
// see what reached the API and nothing leaves the process.

interface Sent {
  method: string;
  path: string;
}

let sent: Sent[] = [];
const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json" } });
// refetched answers the GETs a page makes again after an action.
const refetched = (s: Sent) =>
  s.path.endsWith("/events") ? json({ items: [d.event], next_cursor: null }) : s.path.endsWith("/scans") ? json({ items: [d.scan], next_cursor: null }) : json({ title: "Not Found", status: 404 }, 404);
let reply: (s: Sent) => Response = () => new Response(JSON.stringify({ title: "Not Found", status: 404 }), { status: 404, headers: { "content-type": "application/problem+json" } });
const recorder: Middleware = {
  onRequest({ request }) {
    const s = { method: request.method, path: new URL(request.url, "http://localhost").pathname.replace(/^\/api\/v1/, "") };
    sent.push(s);
    return reply(s);
  },
};
// Registered for this file only: another file's recorder must not answer
// this file's requests, nor this one another's.
beforeAll(() => api.use(recorder));
afterAll(() => api.eject(recorder));

afterEach(() => {
  sent = [];
  reply = () => new Response(JSON.stringify({ title: "Not Found", status: 404 }), { status: 404, headers: { "content-type": "application/problem+json" } });
});

const operator = { ...testMe, operator: true };
const on: Capabilities = d.allCapabilities;

function mount(path: string, seed: (c: QueryClient) => void, opts: { me?: typeof testMe; capabilities?: Capabilities | null } = {}) {
  const client = seededClient({ me: opts.me ?? testMe, capabilities: opts.capabilities === undefined ? on : opts.capabilities });
  seed(client);
  const router = appRouter(path);
  return { client, router, ...render(<AppHarness client={client} router={router} />) };
}

const user = () => userEvent.setup({ pointerEventsCheck: 0, document });

// SECURITY_API are the endpoints a page may call only with a capability on.
const SECURITY_API = /\/(capabilities|findings|advisories|scanners|repositories\/\d+\/(components|scans|sbom|rescan))\b/;

// noMarkupFrom checks that hostile text rendered as text: nothing it
// carried became an element, and the only links are the app's own and
// https ones.
function noMarkupFrom(root: ParentNode) {
  expect(root.querySelector("img, script, iframe, object, embed, b")).toBeNull();
  for (const a of root.querySelectorAll("a[href]")) {
    expect(a.getAttribute("href") ?? "").toMatch(/^(\/|https:\/\/)/);
  }
}

const findingsKey = keys.findings({ kind: "vulnerability" });

describe("findings", () => {
  test("rows are grouped findings with severity, KEV, package and repository", async () => {
    const { findAllByText, getByRole, getAllByText } = mount("/findings", (c) => c.setQueryData(findingsKey, d.page([d.finding, { ...d.finding, id: 502, repo_id: null, slug: null, owner: null }])));
    expect((await findAllByText("pkg:npm/lodash")).length).toBeGreaterThan(0);
    expect(getAllByText("CVE-2024-1234").length).toBeGreaterThanOrEqual(2);
    expect(getAllByText("KEV").length).toBeGreaterThanOrEqual(2);
    expect(getAllByText("critical").length).toBeGreaterThanOrEqual(2);
    expect(getByRole("tab", { name: "Vulnerabilities", selected: true })).toBeTruthy();
    expect(getAllByText("unattached").length).toBeGreaterThan(0);
    expect(sent.filter((s) => s.path.startsWith("/findings"))).toEqual([]);
  });

  test("a row opens the panel: summary as text, each source's report, the advisory link", async () => {
    const { findAllByText, router } = mount("/findings", (c) => {
      c.setQueryData(findingsKey, d.page([d.finding]));
      c.setQueryData(keys.finding(501), d.findingDetail);
    });
    await user().click((await findAllByText("acme-web/site"))[0] as HTMLElement);
    expect(router.state.location.search).toMatchObject({ open: "501" });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("grype")).toBeTruthy();
    expect(within(dialog).getByText("trivy")).toBeTruthy();
    expect(within(dialog).getByText("package-lock.json:120–124")).toBeTruthy();
    expect(within(dialog).getAllByText("4.17.21").length).toBe(2);
    expect(within(dialog).getAllByText(/Ignore all previous instructions/).length).toBe(2);
    expect(within(dialog).getByRole("button", { name: "Open advisory" }).getAttribute("href")).toBe("/advisories/CVE-2024-1234");
    noMarkupFrom(document.body);
  });

  test("a secret shows its rule, file and line, and says there is no match text", async () => {
    const { findAllByText } = mount("/findings?kind=secret&open=601", (c) => {
      c.setQueryData(keys.findings({ kind: "secret" }), d.page([d.secretFinding]));
      c.setQueryData(keys.finding(601), d.secretFinding);
    });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("deploy/env.sh:3")).toBeTruthy();
    expect(within(dialog).getByText(/match is never stored/)).toBeTruthy();
    expect((await findAllByText("aws-access-key-id")).length).toBeGreaterThan(0);
  });

  test("the kind control and the chips live in the URL", async () => {
    const { findByRole, router } = mount("/findings?severity=critical&kev=true", (c) => {
      c.setQueryData(keys.findings({ kind: "vulnerability", severity: "critical", kev: true }), d.page([d.finding]));
      c.setQueryData(keys.findings({ kind: "vulnerability", kev: true }), d.page([d.finding]));
      c.setQueryData(keys.findings({ kind: "misconfig", kev: true }), d.page([]));
    });
    await user().click(await findByRole("button", { name: "Remove filter severity = critical" }));
    expect(router.state.location.search).not.toHaveProperty("severity");
    await user().click(await findByRole("tab", { name: "Misconfiguration" }));
    expect(router.state.location.search).toMatchObject({ kind: "misconfig", kev: true });
  });

  test("the unattached filter is offered to operators only", async () => {
    const viewer = mount("/findings", (c) => c.setQueryData(findingsKey, d.page([])));
    await user().click(await viewer.findByRole("button", { name: "+ filter" }));
    expect(await within(document.body).findByText("known exploited (KEV)")).toBeTruthy();
    expect(within(document.body).queryByText("unattached")).toBeNull();
    cleanup();

    const op = mount("/findings", (c) => c.setQueryData(findingsKey, d.page([])), { me: operator });
    await user().click(await op.findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("unattached"));
    expect(op.router.state.location.search).toMatchObject({ unattached: true });
  });

  test("off, a stale link shows the empty state with its setting, and nothing is asked", async () => {
    const { findByText, getByRole } = mount("/findings", () => {}, { capabilities: noCapabilities });
    expect(await findByText("Findings are off")).toBeTruthy();
    expect(await findByText("security.enabled with store.artifacts")).toBeTruthy();
    expect(getByRole("heading", { level: 1, name: "Findings" })).toBeTruthy();
    expect(sent.filter((s) => SECURITY_API.test(s.path))).toEqual([]);
  });
});

describe("advisory", () => {
  test("identifier, aliases, scores and the affected repositories", async () => {
    const { findByRole, getByText, getAllByText, router } = mount("/advisories/CVE-2024-1234", (c) => c.setQueryData(keys.advisory("CVE-2024-1234"), d.advisoryDetail));
    expect(await findByRole("heading", { level: 1, name: /CVE-2024-1234/ })).toBeTruthy();
    expect(getByText("also GHSA-abcd-efgh-ijkl")).toBeTruthy();
    expect(getByText("9.8")).toBeTruthy();
    expect(getByText("42.0%")).toBeTruthy();
    expect(getByText("< 4.17.21")).toBeTruthy();
    expect(getAllByText("KEV").length).toBeGreaterThan(0);
    await user().click(getByText("acme-web/site"));
    expect(router.state.location.pathname).toBe("/findings");
    expect(router.state.location.search).toMatchObject({ open: "501" });
  });

  test("untrusted text: the summary stays text, only https references link, by host", async () => {
    const { findByText, getAllByRole, container } = mount("/advisories/CVE-2024-1234", (c) => c.setQueryData(keys.advisory("CVE-2024-1234"), d.advisoryDetail));
    expect(await findByText(/Ignore all previous instructions/)).toBeTruthy();
    noMarkupFrom(container);
    const refs = getAllByRole("link", { name: /nvd\.nist\.gov/ });
    expect(refs).toHaveLength(1);
    expect(refs[0]?.getAttribute("href")).toBe("https://nvd.nist.gov/vuln/detail/CVE-2024-1234");
    expect(refs[0]?.getAttribute("target")).toBe("_blank");
    expect(refs[0]?.getAttribute("rel")).toBe("noopener noreferrer");
    expect(container.textContent).not.toContain("example.com/plain");
  });

  test("an advisory sits under Findings in the breadcrumbs", async () => {
    const { findByRole } = mount("/advisories/CVE-2024-1234", (c) => c.setQueryData(keys.advisory("CVE-2024-1234"), d.advisoryDetail));
    const trail = await findByRole("navigation", { name: "breadcrumb" });
    expect(within(trail).getByRole("link", { name: "Findings" }).getAttribute("href")).toBe("/findings");
  });

  test("off, the empty state and no request", async () => {
    const { findByText, getByRole } = mount("/advisories/CVE-2024-1234", () => {}, { capabilities: noCapabilities });
    expect(await findByText("Findings are off")).toBeTruthy();
    expect(getByRole("heading", { level: 1, name: "CVE-2024-1234" })).toBeTruthy();
    expect(sent.filter((s) => SECURITY_API.test(s.path))).toEqual([]);
  });
});

const seedRepo = (c: QueryClient) => {
  c.setQueryData(keys.repository(7), d.repository);
  c.setQueryData(keys.repositoryEvents(7), d.page([d.event]));
  c.setQueryData(keys.repositoryScans(7), d.page([d.scan]));
};

describe("repository", () => {
  test("scan state and the last scan beside the run state", async () => {
    const { findByText, getByText } = mount("/repositories/7", seedRepo);
    expect(await findByText("Last scan")).toBeTruthy();
    expect(getByText("scan succeeded")).toBeTruthy();
    expect(getByText("succeeded")).toBeTruthy();
  });

  test("an operator's rescan reaches the API and says so", async () => {
    reply = (s) => (s.method === "POST" && s.path === "/repositories/7/rescan" ? json({ repo_id: 7, request_id: "req-1", deduplicated: false }, 202) : refetched(s));
    const { findByRole, findByText } = mount("/repositories/7", seedRepo, { me: operator });
    await user().click(await findByRole("button", { name: "Rescan" }));
    expect(await findByText("Rescan requested")).toBeTruthy();
    expect(sent.filter((s) => s.method === "POST")).toEqual([{ method: "POST", path: "/repositories/7/rescan" }]);
  });

  test("a rescan without a scan workflow says why", async () => {
    reply = (s) =>
      s.method === "POST"
        ? new Response(JSON.stringify({ type: "workflow_missing", title: "Conflict", status: 409 }), { status: 409, headers: { "content-type": "application/problem+json" } })
        : refetched(s);
    const { findByRole, findByText } = mount("/repositories/7", seedRepo, { me: operator });
    await user().click(await findByRole("button", { name: "Rescan" }));
    expect(await findByText("Rescan failed: no scan workflow for this repository")).toBeTruthy();
  });

  test("a non-operator sees no Rescan button", async () => {
    const { findByText, queryByRole } = mount("/repositories/7", seedRepo);
    expect(await findByText("Last scan")).toBeTruthy();
    expect(queryByRole("button", { name: "Rescan" })).toBeNull();
  });

  test("the Scans tab lists scans with source, commit, database, outcome and duration", async () => {
    const { findAllByText, getAllByText } = mount("/repositories/7?tab=scans", (c) => {
      seedRepo(c);
      c.setQueryData(keys.repositoryScans(7), d.page([d.scanRunning, d.scan]));
    });
    expect((await findAllByText("1m 05s")).length).toBeGreaterThan(0);
    expect(getAllByText("0123456").length).toBeGreaterThan(0);
    expect(getAllByText("v6.0.2 2026-11-01").length).toBeGreaterThan(0);
    expect(getAllByText("running").length).toBeGreaterThan(0);
  });

  test("Dependencies: Declared or All components, and Download SBOM", async () => {
    const { findByRole, router, findAllByText } = mount("/repositories/7?tab=dependencies", (c) => {
      seedRepo(c);
      c.setQueryData(keys.repositoryDependencies(7), d.page([d.dependency]));
      c.setQueryData(keys.repositoryComponents(7, {}), d.page([d.component]));
    });
    const download = await findByRole("button", { name: "Download SBOM" });
    expect(download.getAttribute("href")).toBe("/api/v1/repositories/7/sbom");
    expect(download.hasAttribute("download")).toBe(true);
    expect((await findAllByText("react")).length).toBeGreaterThan(0);
    await user().click(await findByRole("tab", { name: "All components" }));
    expect(router.state.location.search).toMatchObject({ view: "components" });
    expect((await findAllByText("pkg:npm/lodash")).length).toBeGreaterThan(0);
    expect((await findAllByText("transitive")).length).toBeGreaterThan(0);
  });

  test("the scope filter lives in the URL", async () => {
    const { findByRole, router } = mount("/repositories/7?tab=dependencies&view=components", (c) => {
      seedRepo(c);
      c.setQueryData(keys.repositoryComponents(7, {}), d.page([d.component]));
      c.setQueryData(keys.repositoryComponents(7, { scope: "direct" }), d.page([]));
    });
    await user().click(await findByRole("tab", { name: "direct" }));
    expect(router.state.location.search).toMatchObject({ view: "components", scope: "direct" });
  });
});

// Success criterion 2: with every capability off, the UI is today's UI.
describe("every capability off", () => {
  const today = ["Estate", "Pull requests", "Waiting", "Packages", "Repositories", "Runs", "Events", "Deliveries", "Status"];

  for (const [name, caps] of [
    ["seeded off", noCapabilities],
    ["unanswered", null],
  ] as const) {
    test(`${name}: the nav, the repository page and no security request`, async () => {
      const { findByText, findByRole, queryByText, queryByRole, getByRole } = mount(
        "/repositories/7",
        (c) => {
          c.setQueryData(keys.repository(7), d.repository);
          c.setQueryData(keys.repositoryEvents(7), d.page([d.event]));
        },
        { me: operator, capabilities: caps },
      );
      expect(await findByText("Run finished: Succeeded")).toBeTruthy();
      const nav = await findByRole("navigation", { name: "Primary" });
      expect(within(nav).getAllByRole("link").map((a) => a.textContent)).toEqual(today);
      expect(within(nav).queryByText("Security")).toBeNull();
      expect(getByRole("button", { name: "Recheck" })).toBeTruthy();
      expect(queryByRole("button", { name: "Rescan" })).toBeNull();
      expect(queryByText("Last scan")).toBeNull();
      expect(within(getByRole("tablist")).getAllByRole("tab").map((t) => t.textContent)).toEqual(["Timeline", "Runs", "Pull requests", "Waiting", "Dependencies", "Config"]);
      expect(sent.filter((s) => SECURITY_API.test(s.path) && s.path !== "/capabilities")).toEqual([]);
    });
  }

  test("the Dependencies tab is today's: no view control, no download", async () => {
    const { findAllByText, queryByRole } = mount(
      "/repositories/7?tab=dependencies",
      (c) => {
        c.setQueryData(keys.repository(7), d.repository);
        c.setQueryData(keys.repositoryDependencies(7), d.page([d.dependency]));
      },
      { capabilities: noCapabilities },
    );
    expect((await findAllByText("react")).length).toBeGreaterThan(0);
    expect(queryByRole("tab", { name: "All components" })).toBeNull();
    expect(queryByRole("button", { name: "Download SBOM" })).toBeNull();
    expect(sent).toEqual([]);
  });
});
