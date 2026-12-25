import { test, expect, type Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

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
  await page.getByRole("link", { name: new RegExp(`^${name}`) }).click();
  await expect(page).not.toHaveURL(/\/workflows$/);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await page.goBack();
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(page.getByRole("link", { name: new RegExp(`^${name}`) })).toBeVisible();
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

async function make(page: Page, name: string, extra: object = {}) {
  const res = await page.request.post("/api/workflows", { data: { name, kind: "WorkflowTemplate", nodes: [], edges: [], ...extra } });
  expect(res.ok()).toBe(true);
  return ((await res.json()) as { id: string }).id;
}

function failedRuns(page: Page, runs: object[]) {
  return page.route(
    (u) => u.pathname === "/api/runs",
    (route) => route.fulfill({ json: runs }),
  );
}

test("at 390px the page does not scroll sideways, the filters fold away, rows do not overlap and all three tabs show", async ({ page }) => {
  const stamp = Date.now();
  // A fixed list, so the folders and namespaces that fill the rail on a phone are there.
  const list = Array.from({ length: 4 }, (_, i) => ({
    id: `phone${i}0000${stamp}`,
    name: `phone-${i}-${stamp}`,
    kind: "WorkflowTemplate",
    nodeCount: i + 1,
    folder: `team/f${i}`,
    namespace: "argo",
    updatedAt: new Date(Date.now() - (i + 1) * 3_600_000).toISOString(),
  }));
  await page.route(
    (u) => u.pathname === "/api/workflows",
    (route) => (route.request().method() === "GET" ? route.fulfill({ json: list }) : route.fallback()),
  );
  await open(page);
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/workflows");
  await expect(page.locator(".ws-item").first()).toBeVisible();
  const scroll = await page.evaluate(() => ({ doc: document.documentElement.scrollWidth, win: window.innerWidth }));
  expect(scroll.doc).toBeLessThanOrEqual(scroll.win);
  // The facets sit behind a Filters button until it is pressed.
  const filters = page.getByRole("button", { name: "Filters" });
  await expect(filters).toBeVisible();
  await expect(page.locator(".ws-rail")).toBeHidden();
  await filters.click();
  await expect(page.locator(".ws-rail")).toBeVisible();
  await filters.click();
  await expect(page.locator(".ws-rail")).toBeHidden();
  // The first row starts on the first screen.
  const top = await page.locator(".ws-item").first().evaluate((e) => e.getBoundingClientRect().top);
  expect(top).toBeLessThan(600);
  // Nothing inside a row sits on top of anything else, and nothing leaves the row.
  const rows = await page.locator(".ws-item").evaluateAll((els) =>
    els.map((el) => {
      const row = el.getBoundingClientRect();
      const kids = [".ws-item-name", ".ws-item-meta", ".ws-item-by", ".ws-item-at", ".ws-kebab"].map((q) => {
        const r = el.querySelector(q)!.getBoundingClientRect();
        return { q, l: r.left, t: r.top, r: r.right, b: r.bottom };
      });
      return { row: { l: row.left, r: row.right }, kids };
    }),
  );
  expect(rows.length).toBeGreaterThan(3);
  for (const { row, kids } of rows) {
    for (const k of kids) {
      expect(k.l).toBeGreaterThanOrEqual(row.l - 1);
      expect(k.r).toBeLessThanOrEqual(row.r + 1);
    }
    for (let i = 0; i < kids.length; i++)
      for (let j = i + 1; j < kids.length; j++) {
        const a = kids[i], b = kids[j];
        const apart = a.r <= b.l + 1 || b.r <= a.l + 1 || a.b <= b.t + 1 || b.b <= a.t + 1;
        expect(apart, `${a.q} overlaps ${b.q}`).toBe(true);
      }
  }
  // Workflows, Runs and Triggers can all be reached on a phone.
  for (const tab of ["Workflows", "Runs", "Triggers"]) {
    const link = page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: tab, exact: true });
    await expect(link).toBeVisible();
    const box = (await link.boundingBox())!;
    expect(box.x + box.width).toBeLessThanOrEqual(390);
  }
});

test("a workflow row and a failed-run row are links, and one failed run reads 1 run", async ({ page }) => {
  const name = `home-link-${Date.now()}`;
  const id = await make(page, name);
  await failedRuns(page, [
    { id: "run-fail-1", workflowId: "w1", workflowName: "nightly-etl", phase: "FAILED", rootCauseNode: "load", rootCauseMessage: "refused", startedAt: new Date().toISOString() },
  ]);
  await open(page);
  await page.goto("/workflows");
  const row = page.getByRole("link", { name: new RegExp(`^${name}`) });
  await expect(row).toHaveAttribute("href", `/workflows/${id}`);
  const strip = page.locator(".ws-failed");
  await expect(strip.getByRole("link", { name: /nightly-etl/ })).toHaveAttribute("href", "/runs/run-fail-1");
  await expect(strip).toContainText("1 run");
  await expect(strip).not.toContainText("1 runs");
});

test("Back from History puts focus on the row's actions button", async ({ page }) => {
  const name = `home-focus-${Date.now()}`;
  await make(page, name);
  await open(page);
  await page.goto("/workflows");
  await page.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "History", exact: true }).click();
  await page.getByRole("button", { name: "Back to workflows" }).click();
  await expect(page.getByRole("button", { name: `Actions for ${name}` })).toBeFocused();
});

test("each page has its own document title", async ({ page }) => {
  const name = `home-title-${Date.now()}`;
  const id = await make(page, name);
  await open(page);
  await page.goto("/workflows");
  await expect(page).toHaveTitle(/^Workflows/);
  await page.goto(`/workflows?history=${id}`);
  await expect(page).toHaveTitle(new RegExp(`^History of ${name}`));
  await page.goto("/runs");
  await expect(page).toHaveTitle(/^Runs/);
  await page.goto("/triggers");
  await expect(page).toHaveTitle(/^Triggers/);
});

test("the Runs tab is marked on a run page", async ({ page }) => {
  const RUN_ID = "home-run-tab";
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "wf1", workflowName: "ci-pipeline", connectorId: "c1", phase: "FAILED", nodes: [{ id: "pod-1", name: "package", phase: "FAILED" }] },
    }),
  );
  await mockRunLogs(page, RUN_ID, () => "INFO line");
  await open(page);
  await page.goto("/runs/" + RUN_ID);
  await expect(page.getByTestId("run-page")).toBeVisible();
  await expect(page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Runs", exact: true })).toHaveAttribute("aria-current", "page");
});
