import { expect, test } from "@playwright/test";

import { expectHeading, expectNoAxeViolations, PAGES, signIn, stack } from "./stack";

// The UI's flows against the deployed stack (IMPL-0005 12.8, 14.3).

test.describe("signed out", () => {
  test("a page sends the browser through the issuer and back", async ({ context, page }) => {
    await context.addCookies([{ name: "mock_user", value: "operator", url: stack.issuer }]);
    await page.goto("/pulls");
    await expect(page).toHaveURL(/\/pulls$/);
    await expectHeading(page, "Pull requests");
  });

  test("the status page is public and passes axe", async ({ page }) => {
    await page.goto("/status");
    await expect(page.getByText("boop status")).toBeVisible();
    await expect(page.getByRole("navigation", { name: "Primary" })).toHaveCount(0);
    await expectNoAxeViolations(page);
  });
});

test.describe("operator", () => {
  test.beforeEach(async ({ context, page }) => signIn(context, page, "operator"));

  for (const p of PAGES) {
    test(`${p.path} renders and passes axe`, async ({ page }) => {
      await page.goto(p.path);
      await expectHeading(page, p.heading);
      await expect(page.getByText("Loading…")).toHaveCount(0);
      await expectNoAxeViolations(page);
    });
  }

  test("recheck is accepted and lands in the timeline", async ({ page }) => {
    await page.goto(`/repositories/${stack.repoId}`);
    const accepted = page.waitForResponse((r) => r.url().endsWith(`/api/v1/repositories/${stack.repoId}/recheck`) && r.request().method() === "POST");
    await page.getByRole("button", { name: "Recheck" }).click();
    expect((await accepted).status()).toBe(202);
    await expect(page.getByRole("status").filter({ hasText: /Recheck requested|Already requested/ })).toBeVisible();
    await expect(page.getByText("action.recheck").first()).toBeVisible({ timeout: 30_000 });
  });

  // DESIGN-0013 § Testing Strategy: an operator's rescan reaches the API.
  test("rescan is accepted", async ({ page }) => {
    await page.goto(`/repositories/${stack.repoId}`);
    const accepted = page.waitForResponse((r) => r.url().endsWith(`/api/v1/repositories/${stack.repoId}/rescan`) && r.request().method() === "POST");
    await page.getByRole("button", { name: "Rescan" }).click();
    expect((await accepted).status()).toBe(202);
    await expect(page.getByRole("status").filter({ hasText: /Rescan requested|Already requested/ })).toBeVisible();
  });

  test("the pull requests panel's Open link reaches the pull request page", async ({ page }) => {
    test.skip(!stack.pull, "no seeded pull request (BOOP_E2E_PULL)");
    const [repo, number] = stack.pull.split("/");
    await page.goto(`/pulls?open=${repo}-${number}`);
    await page.getByRole("dialog").getByRole("button", { name: "Open", exact: true }).click();
    await expect(page).toHaveURL(new RegExp(`/pulls/${repo}/${number}$`));
    await expectHeading(page, new RegExp(`#${number}`));
    await expectNoAxeViolations(page);
  });

  // DESIGN-0013 § Testing Strategy, IMPL-0007 Phase 19's criteria: one
  // click from the list reaches the advisory a pull request fixes alone
  // (the note of 2026-12-08; the seeded one fixes one advisory), and its
  // Security tab names the same advisory; one click from a finding
  // reaches its fixing pull request.
  test("from the pull requests list to the advisory a pull request fixes", async ({ page }) => {
    test.skip(!stack.pull, "no seeded pull request (BOOP_E2E_PULL)");
    await page.goto("/pulls?fixes_severity=unknown");
    await page.getByRole("link", { name: /: open (CVE|GHSA)-/ }).first().click();
    await expect(page).toHaveURL(/\/advisories\//);
    const advisory = new URL(page.url()).pathname;
    await page.goto(`/pulls/${stack.pull}?tab=security`);
    await expectNoAxeViolations(page);
    await page.getByRole("table", { name: "Fixes: advisories" }).getByRole("link").first().click();
    await expect(page).toHaveURL(new RegExp(`${advisory}$`));
  });

  test("from a finding to its fixing pull request", async ({ page }) => {
    await page.goto("/findings?bucket=fixed-by-open-pr");
    await page.getByRole("link", { name: /^fixed by #\d+$/ }).first().click();
    await expect(page).toHaveURL(/\/pulls\/\d+\/\d+\?tab=security/);
    await expectNoAxeViolations(page);
  });

  test("a repository's Security tab passes axe", async ({ page }) => {
    await page.goto(`/repositories/${stack.repoId}?tab=security`);
    await expect(page.getByRole("list", { name: "Open findings by bucket" })).toBeVisible();
    await expectNoAxeViolations(page);
  });

  test("findings: the scan's finding of each kind", async ({ page }) => {
    await page.goto("/findings");
    await expectHeading(page, "Findings");
    await expect(page.getByRole("table").first()).toBeVisible();
    await expect(page.getByText("Findings are off")).toHaveCount(0);
  });

  // The seeded pull request's assessment (IMPL-0007 21.4): its signals,
  // computed without a model, on the Assessment tab.
  test("a pull request's Assessment tab shows its signals", async ({ page }) => {
    test.skip(!stack.pull, "no seeded pull request (BOOP_E2E_PULL)");
    await page.goto(`/pulls/${stack.pull}?tab=assessment`);
    await expect(page.getByRole("heading", { level: 3, name: "Signals" })).toBeVisible();
    await expect(page.getByText("Not assessed yet")).toHaveCount(0);
    await expectNoAxeViolations(page);
  });
});

test.describe("viewer", () => {
  test.beforeEach(async ({ context, page }) => signIn(context, page, "viewer"));

  test("a repository has no recheck button", async ({ page }) => {
    await page.goto(`/repositories/${stack.repoId}`);
    await expectHeading(page, /\//);
    await expect(page.getByRole("button", { name: "Recheck" })).toHaveCount(0);
  });

  test("a repository has no rescan button", async ({ page }) => {
    await page.goto(`/repositories/${stack.repoId}`);
    await expectHeading(page, /\//);
    await expect(page.getByText("Live phase")).toBeVisible();
    await expect(page.getByRole("button", { name: "Rescan" })).toHaveCount(0);
  });

  test("a repository under an invisible owner is 404", async ({ page }) => {
    const res = page.waitForResponse((r) => r.url().endsWith(`/api/v1/repositories/${stack.hiddenRepoId}`));
    await page.goto(`/repositories/${stack.hiddenRepoId}`);
    expect((await res).status()).toBe(404);
  });

  // DESIGN-0013 § Testing Strategy: a non-operator sees no Assessment
  // eval, in the nav or by its URL.
  test("a viewer sees no Assessment eval", async ({ page }) => {
    await expect(page.getByRole("link", { name: "Assessment eval" })).toHaveCount(0);
    await page.goto("/assessment");
    await expectHeading(page, "Assessment eval");
    await expect(page.getByText("Operators only").or(page.getByText("Assessment is off"))).toBeVisible();
    await expect(page.getByRole("table", { name: "Classifiers against the baseline" })).toHaveCount(0);
    await expectNoAxeViolations(page);
  });

  test("deliveries explain the restriction instead of asking", async ({ page }) => {
    await page.goto("/deliveries");
    await expect(page.getByText("Deliveries need every owner")).toBeVisible();
    await expectNoAxeViolations(page);
  });
});
