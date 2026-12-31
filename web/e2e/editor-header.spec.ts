import { test, expect, type Page } from "@playwright/test";

// The editor header: a breadcrumb in place of Close, the saved state as text, one Run
// button with YAML beside it, and a saved workflow never called Untitled.

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

async function createOverApi(page: Page, name: string) {
  const res = await page.request.post("/api/workflows", {
    data: { name, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

test("the header has a breadcrumb, one Run button and a YAML button, and no Close", async ({ page }) => {
  const id = await createOverApi(page, `header-${Date.now()}`);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toBeVisible();

  const crumbs = page.getByRole("navigation", { name: "Breadcrumb" });
  await expect(crumbs.getByRole("button", { name: "Workflows", exact: true })).toBeVisible();
  await expect(crumbs.getByRole("textbox", { name: "Workflow name" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Close workflow" })).toHaveCount(0);

  await expect(page.locator(".tb-cta-main")).toHaveCount(1);
  await expect(page.getByRole("button", { name: "More actions" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "YAML", exact: true })).toBeVisible();
  await expect(page.locator(".tb-save")).toHaveText(/Saved|Saving/);
});

test("the breadcrumb goes back to the Workflows list", async ({ page }) => {
  const id = await createOverApi(page, `crumb-${Date.now()}`);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".name-input")).toBeVisible();
  await page
    .getByRole("navigation", { name: "Breadcrumb" })
    .getByRole("button", { name: "Workflows", exact: true })
    .click();
  const confirm = page.getByRole("alertdialog").getByRole("button", { name: "Close", exact: true });
  if (await confirm.isVisible().catch(() => false)) await confirm.click();
  await expect(page.locator(".ws-panel")).toBeVisible();
});

test("a saved workflow with no stored name is not called Untitled", async ({ page }) => {
  const id = await createOverApi(page, `blank-${Date.now()}`);
  // The API refuses an empty name, so serve one as an older record would arrive.
  await page.route(new RegExp(`/api/workflows/${id}$`), async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    const body = (await res.json()) as Record<string, unknown>;
    await route.fulfill({ response: res, json: { ...body, name: "" } });
  });
  await page.goto(`/workflows/${id}`);
  const name = page.locator(".name-input");
  await expect(name).toBeVisible();
  await expect(name).not.toHaveValue(/untitled/i);
  await expect(name).not.toHaveValue("");
});

test("a failed last run shows as a link to that run", async ({ page }) => {
  const id = await createOverApi(page, `lastrun-${Date.now()}`);
  await page.route(/\/api\/workflows\/[^/]+\/runs(\?.*)?$/, (route) =>
    route.fulfill({
      json: [{ id: "run-x", phase: "FAILED", startedAt: new Date(Date.now() - 12 * 60_000).toISOString() }],
    }),
  );
  await page.goto(`/workflows/${id}`);
  const link = page.getByRole("button", { name: /^Last run failed/ });
  await expect(link).toBeVisible();
  await link.click();
  await expect(page).toHaveURL(/\/runs\/run-x/);
});
test("opening a workflow leaves no Opened text in the header", async ({ page }) => {
  const id = await createOverApi(page, `quiet-${Date.now()}`);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".status")).toHaveCount(0);
  await expect(page.getByText(/^Opened /)).toHaveCount(0);
});

test("the YAML drawer takes focus on open and hands it back on close", async ({ page }) => {
  const id = await createOverApi(page, `focus-${Date.now()}`);
  await page.goto(`/workflows/${id}`);
  await expect(page.locator(".wf-node")).toHaveCount(1);
  const yaml = page.getByRole("button", { name: "YAML", exact: true });
  await yaml.focus();
  await yaml.press("Enter");
  const drawer = page.getByRole("dialog", { name: "Workflow YAML" });
  await expect(drawer).toBeVisible();
  await expect.poll(() => drawer.evaluate((d) => d.contains(document.activeElement))).toBe(true);
  await drawer.getByRole("button", { name: "Close" }).click();
  await expect(drawer).toHaveCount(0);
  await expect(yaml).toBeFocused();
});

test("Push to Git on an unsaved canvas is aria-disabled with its reason", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Workflow actions" }).click();
  const item = page.getByRole("menuitem", { name: "Push to Git" });
  await expect(item).toHaveAttribute("aria-disabled", "true");
  await expect(item).not.toHaveAttribute("disabled", /.*/);
  await expect(page.locator(".tb-dropdown-why").filter({ hasText: "Push to Git needs" })).toBeVisible();
});

test("a rejected last run is not offered as a failed one", async ({ page }) => {
  const id = await createOverApi(page, `rejected-${Date.now()}`);
  await page.route(/\/api\/workflows\/[^/]+\/runs(\?.*)?$/, (route) =>
    route.fulfill({
      json: [{ id: "run-x", phase: "FAILED", startedAt: new Date().toISOString(), rejection: { kind: "rejected" } }],
    }),
  );
  const answered = page.waitForResponse(/\/runs(\?.*)?$/);
  await page.goto(`/workflows/${id}`);
  await answered;
  await page.waitForTimeout(500);
  await expect(page.getByRole("button", { name: /^Last run failed/ })).toHaveCount(0);
});
