import { test, expect, type Page } from "@playwright/test";
import { VIEWPORTS, noHorizontalScroll, setTheme } from "./states-helpers";

// F07: a failed load says what failed and what to do, with the raw text a click away.

test.beforeEach(() => test.setTimeout(45_000));

async function openRuns(page: Page) {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/runs");
  await expect(page.getByRole("heading", { name: "Runs", exact: true })).toBeVisible();
}

const alerts = (page: Page) => page.locator("[role=alert]:not(next-route-announcer *)").filter({ hasText: /./ });

for (const vp of VIEWPORTS) {
  test(`runs list: an unreachable server shows one block with a retry (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    await page.route(/\/api\/runs(\?.*)?$/, (r) => r.abort());
    await page.route("**/api/workflows/health*", (r) => r.abort());
    await openRuns(page);

    const block = page.locator(".error-state");
    await expect(block).toHaveCount(1);
    await expect(alerts(page)).toHaveCount(1);
    await expect(block.getByRole("button", { name: "Try again" })).toBeVisible();
    await expect(page.getByText(/newest first/)).toHaveCount(0);
    await expect(page.getByText(/runs below aren't affected/)).toHaveCount(0);
    await expect(block.locator("details summary")).toHaveText("Details");
    await block.locator("details summary").click();
    await expect(block.locator("details pre")).toHaveCSS("font-family", /mono|Menlo|Consolas/i);
    await expect(block).toHaveCSS("border-left-style", "solid");
    await noHorizontalScroll(page);
    for (const theme of ["light", "dark"] as const) {
      await setTheme(page, theme);
      await expect(block).toBeVisible();
    }
  });
}

test("runs list: a 500 names Dagweave's side, and Try again recovers", async ({ page }) => {
  let ok = false;
  await page.route(/\/api\/runs(\?.*)?$/, (r) =>
    ok ? r.fallback() : r.fulfill({ status: 500, contentType: "application/json", body: '{"error":"boom"}' }),
  );
  await openRuns(page);
  const block = page.locator(".error-state").first();
  await expect(block).toBeVisible();
  await expect(block).toContainText(/problem on its side/);
  await block.getByRole("button", { name: "Try again" }).click();
  await expect(block.getByRole("status")).toBeVisible();
  ok = true;
  await block.getByRole("button", { name: "Try again" }).click();
  await expect(page.locator(".error-state")).toHaveCount(0);
  // The result lands under the page heading, which takes focus (not body).
  await expect(page.getByRole("heading", { name: "Runs", exact: true })).toBeFocused();
});

test("runs list: a 403 shows the cause and no retry", async ({ page }) => {
  await page.route(/\/api\/runs(\?.*)?$/, (r) =>
    r.fulfill({ status: 403, contentType: "application/json", body: '{"error":"forbidden"}' }),
  );
  await openRuns(page);
  const block = page.locator(".error-state").first();
  await expect(block).toContainText(/access/);
  await expect(block.getByRole("button", { name: "Try again" })).toHaveCount(0);
  await expect(block.locator("details")).toHaveCount(1);
});

test("run dialog: Try again after a dropped answer replays the same Idempotency-Key", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  const keys: (string | undefined)[] = [];
  await page.route("**/api/workflows/*/clusters", (r) =>
    r.fulfill({
      contentType: "application/json",
      body: JSON.stringify({ clusters: [{ connectorId: "c1", argoInstanceId: "a1", namespace: "argo", rank: 1 }] }),
    }),
  );
  await page.route("**/api/workflows/*/run", (r) => {
    keys.push(r.request().headers()["idempotency-key"]);
    return keys.length === 1 ? r.abort() : r.fallback();
  });
  const bp = (await (await page.request.get("/api/blueprints")).json()) as { id: string; ir: Record<string, unknown> }[];
  const made = await page.request.post("/api/workflows", { data: { ...bp[0].ir, name: "states-errors-run" } });
  expect(made.ok()).toBe(true);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/runs");
  await page.locator(".exec-start").click();
  await page.getByRole("button", { name: /states-errors-run/ }).first().click();
  await page.locator(".modal").getByRole("button", { name: /^Run/ }).last().click();
  await expect(page.locator(".error-state")).toBeVisible();
  await page.locator(".error-state").getByRole("button", { name: "Try again" }).click();
  await expect.poll(() => keys.length).toBeGreaterThanOrEqual(2);
  expect(keys[0]).toBeTruthy();
  expect(keys[1]).toBe(keys[0]);
});

for (const vp of VIEWPORTS) {
  test(`runs metrics: a failed card offers Try again and clears when it works (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    const fail = (r: import("@playwright/test").Route) =>
      r.fulfill({ status: 500, contentType: "application/json", body: '{"error":"boom"}' });
    await page.route("**/api/metrics/workflows*", fail);
    await openRuns(page);
    const card = page.locator(".error-state.compact");
    await expect(card).toContainText("Run metrics didn't load");
    await page.unroute("**/api/metrics/workflows*", fail);
    await card.getByRole("button", { name: "Try again" }).click();
    await expect(page.locator(".error-state")).toHaveCount(0);
    await expect(page.getByRole("heading", { name: "Runs", exact: true })).toBeFocused();
    await noHorizontalScroll(page);
  });
}

test("editor: a failed step catalog says so in the card and Try again loads it", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  const down = (r: import("@playwright/test").Route) => r.abort();
  await page.route("**/api/node-types*", down);
  await page.goto("/");
  const empty = page.locator(".canvas-empty");
  const block = empty.locator(".error-state");
  await expect(block).toContainText("Steps didn't load");
  await expect(block).toContainText("Only built-in steps are available until it loads.");
  await expect(empty.getByRole("button", { name: "Add a step" })).toBeEnabled();
  await expect(page.getByText("Can't reach Dagweave, so only built-in steps are available.")).toHaveCount(0);
  await page.unroute("**/api/node-types*", down);
  await block.getByRole("button", { name: "Try again" }).click();
  await expect(page.locator(".canvas-empty .error-state")).toHaveCount(0);
  await expect(empty.getByRole("button", { name: "Add a step" })).toBeFocused();
});

test("opening a workflow that fails shows the retryable block, not the not-found card", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  let gets = 0;
  await page.route(/\/api\/workflows\/abc$/, (r) => {
    gets += 1;
    return r.fulfill({ status: 500, contentType: "application/json", body: '{"error":"boom"}' });
  });
  await page.goto("/workflows/abc");
  const card = page.locator(".state-card");
  await expect(card).toContainText("Couldn't open that workflow");
  await expect(page.getByRole("heading", { name: "We couldn't find that workflow" })).toHaveCount(0);
  await expect(page.locator(".topbar").getByText(/Couldn't open it/)).toHaveCount(0);
  const before = gets;
  await card.getByRole("button", { name: "Try again" }).click();
  await expect.poll(() => gets).toBeGreaterThan(before);
  await card.getByRole("button", { name: "Back to editor" }).click();
  await expect(card).toHaveCount(0);
});
