import { test, expect, type Page } from "@playwright/test";

// The Workflows panel from anywhere in the app: it shows what the API made since the
// page loaded, it opens a workflow onto the canvas, and Close puts the canvas away.

async function createOverApi(page: Page, name: string) {
  const res = await page.request.post("/api/workflows", {
    data: {
      name,
      nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }],
      edges: [],
    },
  });
  expect(res.ok()).toBe(true);
}

async function openWorkflowsPanel(page: Page) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Workflows", exact: true }).click();
}

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

test("the Workflows panel shows a workflow made over the API after the page loaded", async ({ page }) => {
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();

  const onOpen = `made-before-open-${Date.now()}`;
  await createOverApi(page, onOpen);
  await openWorkflowsPanel(page);
  await expect(page.locator(".ws-item").filter({ hasText: onOpen })).toBeVisible();

  // Coming back to the tab refreshes the open panel.
  const onReturn = `made-while-away-${Date.now()}`;
  await createOverApi(page, onReturn);
  await page.evaluate(() => document.dispatchEvent(new Event("visibilitychange")));
  await expect(page.locator(".ws-item").filter({ hasText: onReturn })).toBeVisible();
  await expect(page.locator(".ws-item").filter({ hasText: onOpen })).toBeVisible();
});

test("opening a workflow from the Runs page goes to the canvas", async ({ page }) => {
  const name = `open-from-runs-${Date.now()}`;
  await createOverApi(page, name);
  await page.goto("/runs");
  await openWorkflowsPanel(page);
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();

  await expect(page).toHaveURL((u) => u.pathname === "/");
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(page.locator(".wf-node")).toHaveCount(1);
});

test("Close puts the workflow away without saving anything", async ({ page }) => {
  const name = `close-me-${Date.now()}`;
  await createOverApi(page, name);
  await page.goto("/");
  await openWorkflowsPanel(page);
  await page.locator(".ws-item").filter({ hasText: name }).locator(".ws-item-open").click();
  await expect(page.locator(".name-input")).toHaveValue(name);

  const writes: string[] = [];
  page.on("request", (r) => {
    if (["PUT", "POST"].includes(r.method()) && r.url().includes("/api/workflows")) writes.push(r.url());
  });
  await page.locator(".tb-name").getByRole("button", { name: "Close" }).click();

  await expect(page.locator(".name-input")).toHaveValue("Untitled workflow");
  await expect(page.locator(".wf-node")).toHaveCount(0);
  await expect(page.locator(".tb-close")).toHaveCount(0);
  await page.waitForTimeout(2000);
  expect(writes).toEqual([]);
});
