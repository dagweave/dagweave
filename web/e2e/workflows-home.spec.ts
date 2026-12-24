import { test, expect, type Page } from "@playwright/test";

// The home page of the app is /workflows: a page with a URL, not a dialog. This server runs
// with auth and audit off, so the editor stays the landing page and Edited by says it is
// not recorded. The signed-in landing, the failed strip and the history are in e2e-authed.

async function open(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
}

test("Workflows is a page: it has a URL, a heading, a marked tab, and no dialog or editor bar", async ({ page }) => {
  await open(page);
  await page.goto("/workflows");
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Workflows", exact: true })).toHaveAttribute("aria-current", "page");
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.locator(".editorbar")).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole("heading", { level: 1, name: "Workflows" })).toBeVisible();
});

test("opening a workflow leaves the page for the editor, and Back returns to the list", async ({ page }) => {
  const name = `home-open-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, kind: "WorkflowTemplate", nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  await open(page);
  await page.goto("/workflows");
  await page.getByRole("button", { name: new RegExp(`^${name}`) }).click();
  await expect(page).not.toHaveURL(/\/workflows$/);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await page.goBack();
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(page.getByRole("button", { name: new RegExp(`^${name}`) })).toBeVisible();
});

test("with audit off, Edited by says Not recorded and the Edited column still shows the time", async ({ page }) => {
  const name = `home-by-${Date.now()}`;
  await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes: [], edges: [] } });
  await open(page);
  await page.goto("/workflows");
  const row = page.locator(".ws-item").filter({ hasText: name });
  await expect(row.locator(".ws-item-by")).toContainText("Not recorded");
  await expect(row.locator(".ws-item-at")).toContainText("just now");
  await expect(page.locator(".ws-cols")).toContainText("Edited by");
});

test("the list sorts by recently edited first and the search box is labelled", async ({ page }) => {
  const stamp = Date.now();
  const mk = async (name: string, extra: object) => {
    const res = await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes: [], edges: [], ...extra } });
    expect(res.ok()).toBe(true);
  };
  await mk(`home-old-${stamp}`, {});
  await mk(`home-new-${stamp}`, {});
  await open(page);
  await page.goto("/workflows");
  await expect(page.locator(".ws-item").filter({ hasText: `home-old-${stamp}` })).toBeVisible();
  const names = await page.locator(".ws-item .ws-item-name").allInnerTexts();
  const iNew = names.findIndex((n) => n.includes(`home-new-${stamp}`));
  const iOld = names.findIndex((n) => n.includes(`home-old-${stamp}`));
  expect(iNew).toBeGreaterThanOrEqual(0);
  expect(iNew).toBeLessThan(iOld);
  await expect(page.getByRole("searchbox", { name: "Search workflows" })).toBeVisible();
});

test("the row menu is labelled with the workflow's name and offers History, which opens its page", async ({ page }) => {
  const name = `home-menu-${Date.now()}`;
  await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes: [], edges: [] } });
  await open(page);
  await page.goto("/workflows");
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "History", exact: true }).click();
  await expect(page).toHaveURL(/\/workflows\?history=/);
  await expect(page.getByRole("heading", { level: 1, name: `History of ${name}` })).toBeVisible();
  // Audit is off on this server: the page says it could not read the history and offers a retry.
  await expect(page.getByTestId("history-unread")).toBeVisible();
  await page.getByRole("button", { name: "Back to workflows" }).click();
  await expect(page).toHaveURL(/\/workflows$/);
});

test("with audit off, / stays the editor", async ({ page }) => {
  await open(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
});
