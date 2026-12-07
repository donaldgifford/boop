// The DOM must exist before the overlays and user-event load: keep this first.
import { withDOM } from "../../testing/dom";

import { afterAll, afterEach, beforeAll, describe, expect, test } from "bun:test";
import type { QueryClient } from "@tanstack/react-query";
import { cleanup, render, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { Middleware } from "openapi-fetch";

import { api } from "../api/client";
import { type Capabilities, keys, noCapabilities } from "../api/queries";
import { HeldPosition, positionText, slotFigures, TierCell, words, HELD_REASONS } from "../components/policy";
import { navFor } from "../shell/nav";
import { AppHarness, appRouter, seededClient, testMe } from "../../testing/app";
import * as d from "../../testing/data";
import { slotsText, whyText } from "./policy";

withDOM(cleanup);

// The policy pages of IMPL-0007 Phase 20 (DESIGN-0013 phase 5) over a
// seeded cache: /policy, the repository's policy card, tier and
// released_by on pull requests, and held positions on waiting items.
// Every request the API client makes is recorded and answered 404
// unless a test says otherwise, so nothing leaves the process.

interface Sent {
  method: string;
  path: string;
}

let sent: Sent[] = [];
const notFound = () => new Response(JSON.stringify({ title: "Not Found", status: 404 }), { status: 404, headers: { "content-type": "application/problem+json" } });
const recorder: Middleware = {
  onRequest({ request }) {
    const s = { method: request.method, path: new URL(request.url, "http://localhost").pathname.replace(/^\/api\/v1/, "") };
    sent.push(s);
    return notFound();
  },
};
beforeAll(() => api.use(recorder));
afterAll(() => api.eject(recorder));

afterEach(() => {
  sent = [];
});

// POLICY_API are the endpoints only a security policy calls.
const POLICY_API = /^\/(policies|repositories\/\d+\/policy)$/;

function mount(path: string, seed: (c: QueryClient) => void, capabilities: Capabilities = d.policyCapabilities) {
  const client = seededClient({ me: testMe, capabilities });
  seed(client);
  const router = appRouter(path);
  return { client, router, ...render(<AppHarness client={client} router={router} />) };
}

const user = () => userEvent.setup({ pointerEventsCheck: 0, document });

describe("policy words", () => {
  test("a held position reads as the design writes it", () => {
    expect(positionText({ ahead: 3, tier: "high", free: 0 })).toBe("3 ahead in tier high, 0 slots free");
    expect(positionText({ ahead: 0, tier: "critical", free: 1 })).toBe("0 ahead in tier critical, 1 slot free");
    expect(positionText({ ahead: 2, tier: "low" })).toBe("2 ahead in tier low");
  });

  test("an unknown value of an open enum is shown as itself", () => {
    expect(words(HELD_REASONS, "no-slot")).toBe("waits for a free slot");
    expect(words(HELD_REASONS, "something-new")).toBe("something-new");
    // Not a prototype key either.
    expect(words(HELD_REASONS, "toString")).toBe("toString");
  });

  test("the slot meter's figures: every released branch fills a slot, the rest are over", () => {
    expect(slotFigures(d.gatePlan)).toEqual({ filled: 2, slots: 2, reserved: 1, overflow: 0 });
    expect(slotFigures({ ...d.gatePlan, released: [...d.gatePlan.released, { branch: "renovate/x", tier: "kev", via: "overflow" }] })).toMatchObject({ filled: 3, overflow: 1 });
  });

  test("settings and reasons in words", () => {
    expect(slotsText({ slots: 5, reserved_routine: 1, overflow: 2 })).toBe("5 (1 routine, +2 overflow)");
    expect(slotsText({ slots: 3, reserved_routine: 0, overflow: 0 })).toBe("3");
    expect(whyText({ fallback_reason: "db-stale" })).toMatch(/^ran as annotate: effects were not computed/);
    expect(whyText({ not_enforced: "top-level" })).toMatch(/^not enforced: the repository's own config sets dependencyDashboardApproval/);
    expect(whyText({})).toBe("");
  });

  test("a held position shows why it waits and how many are ahead of it", () => {
    const { container } = render(<HeldPosition held={d.heldPositionItem.held ?? { tier: "", reason: "", ahead: 0, free: 0, planned_at: "" }} />);
    expect(container.textContent).toBe("heldwaits for a free slot · 3 ahead in tier high, 0 slots free");
  });

  test("the Tier cell: the badge with what released it; an alert without a tier; nothing for none", () => {
    const { container, rerender } = render(<TierCell pr={d.tieredPull} />);
    expect(container.textContent).toBe("critical, released by the policy");
    expect(container.querySelector("[title]")?.getAttribute("title")).toBe("released by the policy");
    rerender(<TierCell pr={d.alertPull} />);
    expect(container.textContent).toBe("renovate-alert");
    rerender(<TierCell pr={{ released_by: "none" }} />);
    expect(container.textContent).toBe("");
    rerender(<TierCell pr={{}} />);
    expect(container.textContent).toBe("");
  });
});

describe("nav", () => {
  test("policy on adds Policy under Security; off, no entry", () => {
    expect(navFor({ ...noCapabilities, policy: true }).filter((n) => n.group === "SECURITY").map((n) => n.label)).toEqual(["Policy"]);
    expect(navFor({ ...noCapabilities, findings: true, effects: true, policy: true }).filter((n) => n.group === "SECURITY").map((n) => n.label)).toEqual(["Findings", "Policy"]);
    expect(navFor(d.effectsCapabilities).map((n) => n.label)).not.toContain("Policy");
  });
});

describe("policy page", () => {
  const seedPolicies = (c: QueryClient) => c.setQueryData(keys.policies({}), { pages: [d.policyList], pageParams: [undefined] });

  test("the policies with their settings and what each covers", async () => {
    const { findByRole } = mount("/policy", seedPolicies);
    const table = await findByRole("table", { name: "Policies" });
    const rows = within(table).getAllByRole("row").slice(1);
    expect(rows).toHaveLength(2);
    expect(rows[0]?.textContent).toContain("default");
    expect(within(rows[0] as HTMLElement).getByText("prioritize")).toBeTruthy();
    expect(rows[0]?.textContent).toContain("5 (1 routine, +2 overflow)");
    expect(within(rows[1] as HTMLElement).getByText("gate")).toBeTruthy();
    expect(rows[1]?.textContent).toContain("2 (1 routine, +1 overflow)");
    expect(rows[1]?.textContent).toContain("7 d");
    expect(rows[1]?.textContent).toContain("3 d");
  });

  test("each repository with its policy, mode, slots and any fallback reason", async () => {
    const { findByRole, getByRole } = mount("/policy", seedPolicies);
    const table = await findByRole("table", { name: "Repositories and their newest plan" });
    const [ledger, cdn, site] = within(table).getAllByRole("row").slice(1);
    expect(ledger?.textContent).toContain("ran as annotate: no scan or import within max_findings_age");
    expect(within(ledger as HTMLElement).getByText("fallback")).toBeTruthy();
    expect(cdn?.textContent).toContain("never");
    // Over the slots: the meter says so, in words.
    expect(getByRole("meter", { name: "Slots in use in acme-web/site" }).getAttribute("aria-valuetext")).toBe("2 of 2 slots filled, 1 over");
    expect(site?.textContent).toContain("+1");
    expect(within(site as HTMLElement).getByRole("link", { name: "acme-web/site" }).getAttribute("href")).toBe("/repositories/7?tab=security");
  });

  test("a row opens the repository's Security tab", async () => {
    const { findByRole, router } = mount("/policy", (c) => {
      seedPolicies(c);
      c.setQueryData(keys.repository(9), { ...d.repository, id: 9, slug: "acme-web/ledger" });
    });
    const table = await findByRole("table", { name: "Repositories and their newest plan" });
    await user().click(within(table).getAllByRole("row")[1]?.querySelector("td:nth-child(2)") as HTMLElement);
    expect(router.state.location.pathname).toBe("/repositories/9");
    expect(router.state.location.search).toMatchObject({ tab: "security" });
  });

  test("policy off: no nav entry, a stale link names the setting, and nothing is asked for", async () => {
    const { findByText, getByRole } = mount("/policy", () => undefined, d.effectsCapabilities);
    expect(await findByText("Security policy is off")).toBeTruthy();
    expect(within(getByRole("navigation", { name: "Primary" })).queryByRole("link", { name: "Policy" })).toBeNull();
    expect(sent.filter((s) => POLICY_API.test(s.path))).toEqual([]);
  });
});

const seedRepo = (policy: typeof d.repositoryPolicy) => (c: QueryClient) => {
  c.setQueryData(keys.repository(7), d.repository);
  c.setQueryData(keys.repositoryEvents(7), d.page([d.event]));
  c.setQueryData(keys.repositoryScans(7), d.page([d.scan]));
  c.setQueryData(keys.repositorySecurity(7), d.repositorySecurity);
  c.setQueryData(keys.repositoryPolicy(7), policy);
};

describe("repository policy card", () => {
  test("the mode, the slots, the release set, the held queue in rank order and what nothing released", async () => {
    const { findByRole, getByRole, getByText } = mount("/repositories/7?tab=security", seedRepo(d.repositoryPolicy));
    const card = (await findByRole("heading", { level: 3, name: /Security policy/ })).closest("[data-slot=card]") as HTMLElement;
    expect(within(card).getAllByText("gated")).toHaveLength(2);
    expect(within(card).getByText("gate")).toBeTruthy();
    expect(getByRole("meter", { name: "Pull request slots" }).getAttribute("aria-valuetext")).toBe("2 of 2 slots filled, 1 reserved for routine");
    expect(within(card).getByText(/1 open pull request, 0 security; 0 slots free/)).toBeTruthy();
    const released = within(card).getByRole("region", { name: /Release set/ });
    expect(within(released).getByText("renovate/lodash-4.x")).toBeTruthy();
    expect(within(released).getByText(/took a free slot/)).toBeTruthy();
    expect(within(released).getByRole("link", { name: "CVE-2024-1234" }).getAttribute("href")).toBe("/advisories/CVE-2024-1234");
    const held = within(card).getByRole("list", { name: "Held updates, in rank order" });
    const entries = within(held).getAllByRole("listitem");
    expect(entries.map((e) => e.textContent)).toEqual([
      expect.stringContaining("renovate/net-2.x"),
      expect.stringContaining("renovate/yaml-3.x"),
    ]);
    expect(entries[0]?.textContent).toContain("waits for a free slot · 0 ahead in tier high, 0 slots free");
    expect(entries[1]?.textContent).toContain("1 ahead in tier high");
    expect(getByText("and 1 more, past the first 2")).toBeTruthy();
    expect(within(card).getByText("renovate/surprise-1.x")).toBeTruthy();
    // The buckets are still there below it.
    expect(getByRole("list", { name: "Open findings by bucket" })).toBeTruthy();
  });

  test("a fallback says why and that nothing was held", async () => {
    const { findByRole } = mount("/repositories/7?tab=security", seedRepo(d.fallbackPolicy));
    const note = await findByRole("note");
    expect(note.textContent).toContain("fallback");
    expect(note.textContent).toContain("Ran as annotate because no scan or import within max_findings_age");
    expect(note.textContent).toContain("nothing was held");
    const card = note.closest("[data-slot=card]") as HTMLElement;
    expect(within(card).queryByRole("meter")).toBeNull();
    expect(within(card).queryByText(/released nothing/)).toBeNull();
  });

  test("a gate not enforced says why and lists the prioritized branches", async () => {
    const { findByRole } = mount("/repositories/7?tab=security", seedRepo(d.notEnforcedPolicy));
    const note = await findByRole("note");
    expect(note.textContent).toContain("not enforced");
    expect(note.textContent).toContain("a package rule in the repository's own config sets dependencyDashboardApproval");
    const card = note.closest("[data-slot=card]") as HTMLElement;
    expect(within(card).getByRole("region", { name: /Prioritized/ })).toBeTruthy();
    expect(within(card).queryByRole("meter")).toBeNull();
  });

  test("no policy covers the repository", async () => {
    const { findByText } = mount("/repositories/7?tab=security", seedRepo(d.noPolicy));
    expect(await findByText("No security policy covers this repository.")).toBeTruthy();
  });

  test("policy off: the Security tab has no policy card and asks for none", async () => {
    const { findByRole, queryByRole } = mount("/repositories/7?tab=security", seedRepo(d.repositoryPolicy), d.effectsCapabilities);
    expect(await findByRole("list", { name: "Open findings by bucket" })).toBeTruthy();
    expect(queryByRole("heading", { name: /Security policy/ })).toBeNull();
    expect(sent.filter((s) => POLICY_API.test(s.path))).toEqual([]);
  });
});

const pullsKey = keys.pullRequests({ state: "open" });

describe("pull requests: tier and released_by", () => {
  test("the Tier column: the tier with what released it, an alert's source, empty when nothing did", async () => {
    const { findByRole, container } = mount("/pulls", (c) => c.setQueryData(pullsKey, d.page([d.tieredPull, d.tickedPull, d.alertPull, d.pull])));
    expect(await findByRole("columnheader", { name: "Tier" })).toBeTruthy();
    const idx = [...container.querySelectorAll("thead th")].findIndex((th) => th.textContent === "Tier");
    const cells = [...container.querySelectorAll("tbody tr")].map((r) => r.querySelectorAll("td")[idx]?.textContent);
    expect(cells).toEqual(["critical, released by the policy", "high, released by a person's tick in the Dependency Dashboard", "renovate-alert", ""]);
  });

  test("the tier and released_by chips live in the URL and the query", async () => {
    const { findByRole, router, client } = mount("/pulls?tier=critical", (c) => {
      c.setQueryData(keys.pullRequests({ state: "open", tier: "critical" }), d.page([d.tieredPull]));
      c.setQueryData(keys.pullRequests({ state: "open", tier: "critical", released_by: "tick" }), d.page([]));
    });
    expect(await findByRole("button", { name: "Remove filter tier = critical" })).toBeTruthy();
    await user().click(await findByRole("button", { name: "+ filter" }));
    await user().click(await within(document.body).findByText("released by a tick"));
    expect(router.state.location.search).toMatchObject({ tier: "critical", released_by: "tick" });
    expect(client.getQueryState(keys.pullRequests({ state: "open", tier: "critical", released_by: "tick" }))?.status).toBe("success");
  });

  test("the pull request page and panel say the tier and what released it", async () => {
    const { findByText } = mount("/pulls/7/45", (c) => c.setQueryData(keys.pullRequest(7, 45), d.tickedPullDetail));
    expect(await findByText("released by a person's tick in the Dependency Dashboard")).toBeTruthy();
    cleanup();
    mount("/pulls?open=7-45", (c) => {
      c.setQueryData(pullsKey, d.page([d.tickedPull]));
      c.setQueryData(keys.pullRequest(7, 45), d.tickedPullDetail);
    });
    const dialog = await within(document.body).findByRole("dialog");
    expect(within(dialog).getByText("Tier")).toBeTruthy();
    expect(within(dialog).getByText("released by a person's tick in the Dependency Dashboard")).toBeTruthy();
  });

  test("policy off: no Tier column, no tier chips, and a stale chip is not sent", async () => {
    const { findByText, queryByRole, queryByText, client } = mount("/pulls?tier=critical", (c) => c.setQueryData(pullsKey, d.page([d.tieredPull])), d.effectsCapabilities);
    expect(await findByText("acme-web/site")).toBeTruthy();
    expect(queryByRole("columnheader", { name: "Tier" })).toBeNull();
    expect(queryByRole("button", { name: /Remove filter tier/ })).toBeNull();
    expect(queryByText("critical, released by the policy")).toBeNull();
    expect(client.getQueryState(pullsKey)?.status).toBe("success");
    expect(sent.filter((s) => s.path.startsWith("/pull-requests"))).toEqual([]);
  });
});

describe("waiting: held positions", () => {
  test("a held update shows why it waits and how many are ahead of it", async () => {
    const { findByText, getByText } = mount("/waiting", (c) => c.setQueryData(keys.dashboardItems({}), d.page([d.heldPositionItem, d.heldItem])));
    expect(await findByText("Update net to v2")).toBeTruthy();
    const pos = getByText("waits for a free slot").closest("[data-slot=held-position]") as HTMLElement;
    expect(pos.textContent).toBe("heldwaits for a free slot · 3 ahead in tier high, 0 slots free");
    // Only the held branch has a position.
    expect(document.querySelectorAll("[data-slot=held-position]")).toHaveLength(1);
  });

  test("the repository's Waiting tab shows the same position", async () => {
    const { findByText } = mount("/repositories/7?tab=waiting", (c) => {
      seedRepo(d.repositoryPolicy)(c);
      c.setQueryData(keys.dashboardItems({ repo: 7 }), d.page([d.heldPositionItem]));
    });
    expect(await findByText(/3 ahead in tier high, 0 slots free/)).toBeTruthy();
  });

  test("policy off: no position, though the item carries one", async () => {
    const { findByText, queryByText } = mount("/waiting", (c) => c.setQueryData(keys.dashboardItems({}), d.page([d.heldPositionItem])), d.effectsCapabilities);
    expect(await findByText("Update net to v2")).toBeTruthy();
    expect(queryByText(/ahead in tier/)).toBeNull();
  });
});
