// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { stripBidi } from "@donaldgifford/design-system/blocks/model-output";
import { afterAll, afterEach, beforeAll, describe, expect, test } from "bun:test";
import type { QueryClient } from "@tanstack/react-query";
import { cleanup, render, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Middleware } from "openapi-fetch";

import { api } from "../api/client";
import { type Capabilities, keys } from "../api/queries";
import { ClassificationSummary, CONFLICT_MARK, confidenceText, distanceText, fleetText, isRisk, sizeText } from "../components/assessment";
import { navFor } from "../shell/nav";
import { AppHarness, appRouter, seededClient, ShellHarness, shellRouter, testMe } from "../../testing/app";
import * as d from "../../testing/data";
import { beatsText, bucketLabel, pct, scoreText } from "./assessment";
import { filtersOf, parsePullsSearch } from "./pulls";

withDOM(cleanup);

// The assessment pages of IMPL-0007 Phase 20 (DESIGN-0013 phase 6) over
// a seeded cache: the Assessment column, the pull request's Assessment
// tab, and the eval. Phase 20's criterion: model text never appears in a
// table cell, a tooltip or a page title, only inside ModelOutput. Every
// request the API client makes is recorded and answered 404, so nothing
// leaves the process.

interface Sent {
  method: string;
  path: string;
}

let sent: Sent[] = [];
const notFound = () => new Response(JSON.stringify({ title: "Not Found", status: 404 }), { status: 404, headers: { "content-type": "application/problem+json" } });
const recorder: Middleware = {
  onRequest({ request }) {
    sent.push({ method: request.method, path: new URL(request.url, "http://localhost").pathname.replace(/^\/api\/v1/, "") });
    return notFound();
  },
};
beforeAll(() => api.use(recorder));
afterAll(() => api.eject(recorder));
afterEach(() => {
  sent = [];
});

const on: Capabilities = d.assessmentCapabilities;
const operator = { ...testMe, operator: true, all_owners: true };

function mount(path: string, seed: (c: QueryClient) => void, opts: { me?: typeof testMe; capabilities?: Capabilities } = {}) {
  const client = seededClient({ me: opts.me ?? testMe, capabilities: opts.capabilities ?? on });
  seed(client);
  const router = appRouter(path);
  return { client, router, ...render(<AppHarness client={client} router={router} />) };
}

const user = () => userEvent.setup({ pointerEventsCheck: 0, document });

// fragments are pieces of every model statement long enough to be
// recognised and short enough to survive the cut at 200 characters.
// Compared as ModelOutput shows them: bidi controls stripped.
const fragments = d.modelText.map((t) => stripBidi(t).slice(0, 30));

// textNodesWith is every text node in root holding a piece of model text.
function textNodesWith(root: Node): Text[] {
  const out: Text[] = [];
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  for (let n = walk.nextNode(); n; n = walk.nextNode()) {
    const t = n.textContent ?? "";
    if (fragments.some((f) => t.includes(f))) out.push(n as Text);
  }
  return out;
}

// expectModelTextOnlyInFrame is the criterion over the whole document:
// every piece of model text sits inside a ModelOutput, none is in a
// table cell, an attribute (a tooltip) or the page's title or heading,
// and none became markup or a link.
function expectModelTextOnlyInFrame() {
  for (const n of textNodesWith(document.body)) {
    expect(n.parentElement?.closest('[data-slot="model-output"]')).not.toBeNull();
    expect(n.parentElement?.closest("td, th, [role=cell], [role=gridcell], h1, title, [role=tooltip]")).toBeNull();
  }
  for (const el of document.querySelectorAll("*")) {
    for (const attr of el.attributes) {
      for (const f of fragments) expect(attr.value.includes(f)).toBe(false);
    }
  }
  for (const f of fragments) expect(document.title.includes(f)).toBe(false);
  expect(document.querySelector("script, img, iframe, object, embed")).toBeNull();
  for (const a of document.querySelectorAll("a[href]")) expect(a.getAttribute("href") ?? "").toMatch(/^(\/|https:\/\/)/);
}

describe("assessment words", () => {
  test("size, fleet and distance read as the design writes them", () => {
    expect(sizeText({ additions: 12, deletions: 4, changed_files: 2 })).toBe("+12 −4, 2 files");
    expect(sizeText({ additions: null, deletions: null, changed_files: 1 })).toBe("1 file");
    expect(sizeText({})).toBe("");
    expect(fleetText({ merged: 11, reverted: 0, closed: 0, open: 0 })).toBe("merged 11, reverted 0");
    expect(fleetText({ merged: 1, reverted: 1, closed: 2, open: 3 })).toBe("merged 1, reverted 1, closed 2, open 3");
    expect(distanceText({ majors: 1, minors: 0, patches: 0 })).toBe("1 major");
    expect(distanceText({ majors: 0, minors: 2, patches: 3 })).toBe("2 minors, 3 patches");
    expect(distanceText({ majors: 0, minors: 0, patches: 0, other: true })).toBe("no version change, past the numbers");
  });

  test("only the enum is a risk, and only [0, 1] a confidence", () => {
    for (const r of ["high", "medium", "low", "unknown"]) expect(isRisk(r)).toBe(true);
    for (const r of ["lоw", "none", "LOW", "", "toString", 1, undefined]) expect(isRisk(r)).toBe(false);
    expect(confidenceText(0.95)).toBe("95%");
    expect(confidenceText(0)).toBe("0%");
    for (const c of [100, -0.1, Number.NaN, "0.9", undefined]) expect(confidenceText(c)).toBeUndefined();
  });

  test("a row's classification: the risk, its confidence and a conflict mark in boopd's words", () => {
    const { container } = render(<ClassificationSummary c={d.assessedPull.assessment?.classification} />);
    expect(container.textContent).toBe(`low95%, ${CONFLICT_MARK}`);
    expect(container.querySelector("[title]")?.getAttribute("title")).toBe(CONFLICT_MARK);
  });

  test("an off-schema risk or confidence is never shown as itself", () => {
    const { container } = render(<ClassificationSummary c={d.offSchemaPull.assessment?.classification} />);
    expect(container.textContent).toBe("other");
  });

  test("a classification without an answer shows its state", () => {
    const { container } = render(<ClassificationSummary c={{ status: "skipped", reason: "budget" }} />);
    expect(container.textContent).toBe("risk skipped");
  });
});

describe("pull requests list", () => {
  const pullsKey = keys.pullRequests({ state: "open" });

  test("the Assessment column: size, fleet and risk, schema values only", async () => {
    const { findByRole, container } = mount("/pulls", (c) => c.setQueryData(pullsKey, d.page([d.assessedPull, d.offSchemaPull, d.pendingPull])));
    expect(await findByRole("columnheader", { name: "Assessment" })).toBeTruthy();
    const idx = [...container.querySelectorAll("thead th")].findIndex((th) => th.textContent === "Assessment");
    const cells = [...container.querySelectorAll("tbody tr")].map((r) => r.querySelectorAll("td")[idx]?.textContent);
    expect(cells).toEqual([
      `+12 −4, 2 filesmerged 11, reverted 0, open 2low95%, ${CONFLICT_MARK}`,
      "merged 0, reverted 0other",
      "merged 3, reverted 1, open 2risk pending",
    ]);
    expectModelTextOnlyInFrame();
  });

  test("the risk chip lives in the URL and the query; an off-enum value is dropped", async () => {
    const { findByRole, client, router } = mount("/pulls?risk=high", (c) => {
      c.setQueryData(keys.pullRequests({ state: "open", risk: "high" }), d.page([d.assessedPull]));
      c.setQueryData(keys.pullRequests({ state: "open", risk: "low" }), d.page([d.assessedPull]));
    });
    expect(await findByRole("button", { name: "Remove filter risk = high" })).toBeTruthy();
    await user().click(await findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("risk low (model)"));
    expect(router.state.location.search).toMatchObject({ risk: "low" });
    expect(client.getQueryState(keys.pullRequests({ state: "open", risk: "low" }))).toBeTruthy();
  });

  test("a risk outside the enum never reaches the API", async () => {
    expect(parsePullsSearch({ risk: "l\u043ew" }).risk).toBeUndefined();
    expect(parsePullsSearch({ risk: "high" }).risk).toBe("high");
    expect(filtersOf({ risk: "evil" }, false, false, true).risk).toBeUndefined();
    const { findByRole } = mount("/pulls?risk=evil", (c) => c.setQueryData(pullsKey, d.page([d.pull])));
    expect(await findByRole("columnheader", { name: "Assessment" })).toBeTruthy();
    expect(sent).toEqual([]);
  });

  test("the panel shows the compact assessment and no model text", async () => {
    mount("/pulls?open=7-42", (c) => {
      c.setQueryData(pullsKey, d.page([d.assessedPull]));
      c.setQueryData(keys.pullRequest(7, 42), d.assessedPullDetail);
    });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("Assessment")).toBeTruthy();
    expect(dialog.querySelector('[data-slot="assessment"]')?.textContent).toContain("merged 11, reverted 0");
    expect(dialog.querySelector('[data-slot="model-output"]')).toBeNull();
    expect(textNodesWith(document.body)).toEqual([]);
  });

  test("assessment off: no column, no risk chip, and a stale risk is not sent", async () => {
    const { findByText, queryByRole } = mount("/pulls?risk=high", (c) => c.setQueryData(pullsKey, d.page([d.assessedPull])), { capabilities: d.policyCapabilities });
    expect(await findByText("acme-web/site")).toBeTruthy();
    expect(queryByRole("columnheader", { name: "Assessment" })).toBeNull();
    expect(queryByRole("button", { name: /Remove filter risk/ })).toBeNull();
    expect(sent).toEqual([]);
  });

  // IMPL-0007 note of 2026-12-08: the classifier capability.
  test("no shown classifier: the column has no risk part, no risk presets, and a stale risk is not sent", async () => {
    const caps = { ...on, classifier: false };
    expect(filtersOf({ risk: "high" }, false, false, false).risk).toBeUndefined();
    const { findByRole, container, queryByRole } = mount("/pulls?risk=high", (c) => c.setQueryData(pullsKey, d.page([d.assessedPull, d.pendingPull])), { capabilities: caps });
    expect(await findByRole("columnheader", { name: "Assessment" })).toBeTruthy();
    const idx = [...container.querySelectorAll("thead th")].findIndex((th) => th.textContent === "Assessment");
    const cells = [...container.querySelectorAll("tbody tr")].map((r) => r.querySelectorAll("td")[idx]?.textContent);
    expect(cells).toEqual(["+12 −4, 2 filesmerged 11, reverted 0, open 2", "merged 3, reverted 1, open 2"]);
    expect(container.querySelector('[data-slot="classification"]')).toBeNull();
    expect(queryByRole("button", { name: /Remove filter risk/ })).toBeNull();
    await user().click(await findByRole("button", { name: "+ filter" }));
    expect(within(document.body).queryByText("risk low (model)")).toBeNull();
    expect(sent).toEqual([]);
  });
});

describe("pull request page", () => {
  const seedDetail = (c: QueryClient) => c.setQueryData(keys.pullRequest(7, 42), d.assessedPullDetail);

  test("Overview carries the compact assessment", async () => {
    const { findByRole, container } = mount("/pulls/7/42", seedDetail);
    expect((await findByRole("tab", { name: "Overview" })).getAttribute("aria-selected")).toBe("true");
    expect(container.querySelector('[data-slot="assessment"]')?.textContent).toContain("+12 −4, 2 files");
    expect(container.querySelector('[data-slot="model-output"]')).toBeNull();
  });

  test("Assessment: every signal with its source, the conflict, the model's reading and the outcome", async () => {
    const { findByRole, getByRole, getByText, container } = mount("/pulls/7/42?tab=assessment", seedDetail);
    expect((await findByRole("tab", { name: "Assessment" })).getAttribute("aria-selected")).toBe("true");
    expect(getByText("from Renovate's report")).toBeTruthy();
    expect(getByText("from parsed from the two versions")).toBeTruthy();
    expect(getByText("from the combined check state, from the pull request reconcile")).toBeTruthy();
    expect(getByText("merged 11, reverted 0, open 2; open a median 4 days")).toBeTruthy();
    expect(getByRole("note").textContent).toContain("The model reads low risk on a major version update.");
    const frames = container.querySelectorAll('[data-slot="model-output"]');
    expect(frames).toHaveLength(2);
    for (const f of frames) {
      expect(within(f as HTMLElement).getByText("model output")).toBeTruthy();
      expect(within(f as HTMLElement).getByText("jev-small")).toBeTruthy();
      expect(within(f as HTMLElement).getByText("prompt v1")).toBeTruthy();
    }
    expect(getByText("fixed-up")).toBeTruthy();
    expect(getByText("provisional")).toBeTruthy();
    expect(getByRole("table", { name: "Each update's signals" }).textContent).toContain("1 major");
  });

  test("the injection fixtures render inert, inside ModelOutput only, cut at the cap", async () => {
    const { findByRole, container } = mount("/pulls/7/42?tab=assessment", seedDetail);
    await findByRole("table", { name: "Each update's signals" });
    const ps = [...container.querySelectorAll('[data-slot="model-output"] p')].map((p) => p.textContent);
    expect(ps).toEqual([d.INJECTION.markup, "safe evil text", `${"x".repeat(199)}…`, d.INJECTION.link, d.INJECTION.newlines, d.INJECTION.direct]);
    expect(ps.join("")).not.toMatch(/[\u202a-\u202e\u2066-\u2069]/);
    expectModelTextOnlyInFrame();
    // The heading is the pull request, never the model.
    expect(container.querySelector("h1")?.textContent).toContain("acme-web/site #42");
  });

  test("a skipped update says why and shows no model output", async () => {
    const { findByText, container } = mount("/pulls/7/49?tab=assessment", (c) => c.setQueryData(keys.pullRequest(7, 49), d.skippedPullDetail));
    expect(await findByText("the day's classifier budget is spent; asked again tomorrow")).toBeTruthy();
    expect(container.querySelector('[data-slot="model-output"]')).toBeNull();
    expect(await findByText("Not decided yet: it is still open, or merged too recently to tell.")).toBeTruthy();
  });

  test("not assessed yet says so", async () => {
    const { findByText } = mount("/pulls/7/42?tab=assessment", (c) => c.setQueryData(keys.pullRequest(7, 42), d.pullDetail));
    expect(await findByText(/^Not assessed yet/)).toBeTruthy();
  });

  test("assessment off: no tab, and a stale link shows the empty state", async () => {
    const { findByText, queryByRole } = mount("/pulls/7/42?tab=assessment", seedDetail, { capabilities: d.policyCapabilities });
    expect(await findByText("Assessment is off")).toBeTruthy();
    expect(queryByRole("tab", { name: "Assessment" })).toBeNull();
    expect(document.querySelector('[data-slot="model-output"]')).toBeNull();
  });
});

describe("assessment eval", () => {
  test("eval words", () => {
    expect(pct(5 / 6)).toBe("83.3%");
    expect(pct(null)).toBe("—");
    expect(scoreText({ predicted: 6, true_positives: 5, precision: 5 / 6, recall: 0.625 })).toBe("83.3% / 62.5% of 6");
    expect(beatsText(true)).toBe("yes");
    expect(beatsText(null)).toBe("not yet");
    expect(bucketLabel({ lower: 0.5, upper: 0.75 })).toBe("50–75%");
  });

  test("nav: an operator's entry under System with assessment on; never a viewer's", () => {
    const system = (caps: Capabilities, op: boolean) =>
      navFor(caps, op)
        .filter((n) => n.group === "SYSTEM")
        .map((n) => n.label);
    expect(system(on, true)).toEqual(["Sources", "Assessment eval", "Status"]);
    expect(system(on, false)).toEqual(["Sources", "Status"]);
    expect(system(d.policyCapabilities, true)).not.toContain("Assessment eval");
  });

  test("the sidebar shows the entry to an operator only", async () => {
    const op = render(<ShellHarness seed={{ me: operator, capabilities: on }} router={shellRouter("/")} />);
    expect(await op.findByRole("link", { name: "Assessment eval" })).toBeTruthy();
    cleanup();
    const viewer = render(<ShellHarness seed={{ me: testMe, capabilities: on }} router={shellRouter("/")} />);
    expect(await viewer.findByRole("link", { name: "Estate" })).toBeTruthy();
    expect(viewer.queryByRole("link", { name: "Assessment eval" })).toBeNull();
  });

  test("an operator sees each classifier against the baseline, shadow marked, with calibration", async () => {
    const { findByRole, getByText, getAllByText } = mount("/assessment", (c) => c.setQueryData(keys.assessmentEval(), d.evalList), { me: operator });
    const table = await findByRole("table", { name: "Classifiers against the baseline" });
    const [jev, haiku] = within(table).getAllByRole("row").slice(1);
    expect(within(jev as HTMLElement).getByText("shown")).toBeTruthy();
    expect(jev?.textContent).toContain("83.3% / 62.5% of 6");
    expect(jev?.textContent).toContain("40.0% / 50.0% of 10");
    expect(jev?.textContent).toContain("40 (8 not clean)");
    expect(within(jev as HTMLElement).getByText("yes")).toBeTruthy();
    expect(within(haiku as HTMLElement).getByText("shadow")).toBeTruthy();
    expect(within(haiku as HTMLElement).getByText("not yet")).toBeTruthy();
    expect(getByText("Calibration: jev · homelab · prompt v1")).toBeTruthy();
    expect(getAllByText(/^Calibration: haiku/)).toHaveLength(1);
    expect(getByText("No answers with a confidence yet.")).toBeTruthy();
  });

  test("a viewer is told it is an operator's and the eval is not asked for", async () => {
    const { findByText } = mount("/assessment", () => undefined);
    expect(await findByText("Operators only")).toBeTruthy();
    expect(sent.filter((s) => s.path === "/assessments/eval")).toEqual([]);
  });

  test("assessment off: the empty state names the setting", async () => {
    const { findByText } = mount("/assessment", () => undefined, { me: operator, capabilities: d.policyCapabilities });
    expect(await findByText("Assessment is off")).toBeTruthy();
    expect(sent.filter((s) => s.path === "/assessments/eval")).toEqual([]);
  });
});
