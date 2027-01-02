import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

// Triggers is a page: its own path, its own header, a table, and a side panel for the form.
// Everything the server says is mocked, so this pins layout and wiring.

const TRIGGERS = [
  {
    id: "t1",
    workflowId: "w1",
    workflowName: "nightly-etl-with-a-long-name-that-has-to-fit-a-phone",
    connectorId: "prod-eu-west",
    namespace: "data-platform",
    type: "cron",
    enabled: true,
    cronSpec: "0 2 * * *",
    nextFireAt: "2030-01-02T02:00:00.000Z",
    lastFiredAt: "2030-01-01T02:00:00.000Z",
  },
  {
    id: "t2",
    workflowId: "w2",
    workflowName: "customer-export",
    connectorId: "prod-us-east",
    namespace: "data-platform",
    type: "webhook",
    enabled: false,
    signed: false,
    webhookUrl: "https://hooks.example/t2",
  },
];

const path = (page: Page) => new URL(page.url()).pathname;
const search = (page: Page) => new URL(page.url()).search;

async function mock(page: Page, theme: "light" | "dark" = "light") {
  await page.addInitScript((t) => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
    localStorage.setItem("wf-theme", t);
  }, theme);
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: TRIGGERS }) : route.fallback(),
  );
  // Workflows other specs saved would each add an undeployed line above the table and push the rows down.
  await page.route(/\/api\/workflows\/[^/]+\/deploy-schedule$/, (route) =>
    route.fulfill({ json: { schedules: [{ connectorId: "prod-eu-west", namespace: "data-platform" }] } }),
  );
}

async function sideways(page: Page): Promise<string> {
  return page.evaluate(() => {
    const d = document.documentElement;
    return d.scrollWidth > d.clientWidth ? `${d.scrollWidth - d.clientWidth}px too wide` : "";
  });
}

const heading = (page: Page) => page.getByRole("heading", { level: 1, name: "Triggers" });
const panel = (page: Page) => page.locator(".trig-side");

test("the Triggers tab opens a page with New trigger at the top right, and no modal", async ({ page }) => {
  await mock(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Triggers");

  await expect(heading(page)).toBeVisible();
  expect(path(page)).toBe("/triggers");
  await expect(page.locator(".modal-backdrop")).toHaveCount(0);
  await expect(page.getByRole("dialog")).toHaveCount(0);
  await expect(page.getByRole("link", { name: "Triggers", exact: true })).toHaveAttribute("aria-current", "page");

  // The primary action is one button in the page header, on its right edge.
  const head = page.locator(".ws-head");
  const primary = head.getByRole("button", { name: "New trigger" });
  await expect(primary).toHaveCount(1);
  const [h, b] = await Promise.all([head.boundingBox(), primary.boundingBox()]);
  expect(h && b && h.x + h.width - (b.x + b.width)).toBeLessThan(2);
  // A row's visible action is Run now. Copy URL, the signing key and the rest wait in the panel.
  const row = page.locator(".trigger-row").nth(1);
  await expect(row.getByRole("button", { name: "Run now" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Copy URL" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "New signing key" })).toHaveCount(0);
  await expect(page.getByRole("button", { name: "Delete" })).toHaveCount(0);
});

test("Triggers is not in the Account menu or any other menu", async ({ page }) => {
  await mock(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.getByRole("menuitem", { name: "Triggers" })).toHaveCount(0);
});

test("Edit opens the side panel and puts the trigger in the URL, and Back and Forward walk the page", async ({ page }) => {
  await mock(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Triggers");
  await expect(heading(page)).toBeVisible();

  await page.getByRole("button", { name: "Edit trigger t2" }).click();
  await expect(panel(page).getByRole("heading", { name: "Edit trigger #t2" })).toBeVisible();
  expect(search(page)).toBe("?trigger=t2");
  // The webhook's tools live in the panel.
  await expect(panel(page).getByRole("button", { name: "Copy URL" })).toBeVisible();
  await expect(panel(page).getByRole("button", { name: "New signing key" })).toBeVisible();

  // Opening the panel is a history step, so the first Back closes it and the second leaves the page.
  await page.goBack();
  await expect(panel(page)).toHaveCount(0);
  expect(path(page) + search(page)).toBe("/triggers");
  await page.goBack();
  expect(path(page)).toBe("/");
  await expect(heading(page)).toHaveCount(0);

  await page.goForward();
  await page.goForward();
  await expect(panel(page).getByRole("heading", { name: "Edit trigger #t2" })).toBeVisible();
  expect(path(page) + search(page)).toBe("/triggers?trigger=t2");

  // Close steps back, so Back after it does not reopen the panel.
  await panel(page).getByRole("button", { name: "Close" }).first().click();
  await expect(panel(page)).toHaveCount(0);
  await page.goBack();
  expect(path(page)).toBe("/");
});

test("a link to a trigger opens its panel, and a link to a workflow filters the table", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers?trigger=t1");
  await expect(panel(page).getByRole("heading", { name: "Edit trigger #t1" })).toBeVisible();
  await expect(panel(page).getByLabel("Cron spec")).toHaveValue("0 2 * * *");
  await page.reload();
  await expect(panel(page).getByRole("heading", { name: "Edit trigger #t1" })).toBeVisible();

  await page.goto("/triggers?workflow=w2");
  await expect(page.locator(".trigger-row")).toHaveCount(1);
  await expect(page.locator(".trigger-row")).toContainText("prod-us-east");
  await expect(page.getByLabel("Workflow")).toHaveValue("w2");

  // Picking another workflow writes it to the URL without stacking Back presses.
  await page.getByLabel("Workflow").selectOption("w1");
  expect(path(page) + search(page)).toBe("/triggers?workflow=w1");
  await expect(page.locator(".trigger-row")).toHaveCount(1);
  await expect(page.locator(".trigger-row")).toContainText("prod-eu-west");
});

test("a link to a trigger that is not there says so", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers?trigger=gone");
  await expect(panel(page)).toContainText("This trigger doesn't exist");
  await expect(panel(page).getByRole("heading", { name: "Trigger not found" })).toBeVisible();
  // It is a notice and not an empty New trigger form.
  await expect(panel(page).getByRole("button", { name: "Create trigger" })).toHaveCount(0);
  await expect(panel(page).getByLabel("Type")).toHaveCount(0);
  await panel(page).getByRole("button", { name: "Close" }).click();
  await expect(panel(page)).toHaveCount(0);
  expect(path(page) + search(page)).toBe("/triggers");
});

test("the keyboard reaches New trigger, the panel takes focus, and Escape closes it", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers");
  await expect(heading(page)).toBeVisible();

  const primary = page.locator(".ws-head").getByRole("button", { name: "New trigger" });
  await primary.focus();
  await page.keyboard.press("Enter");
  await expect(panel(page).getByRole("heading", { name: "New trigger" })).toBeFocused();

  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);

  // A row's Edit is a button in the tab order, and opens the same panel from the keyboard.
  const edit = page.getByRole("button", { name: "Edit trigger t1" });
  await edit.focus();
  await page.keyboard.press("Enter");
  await expect(panel(page).getByRole("heading", { name: "Edit trigger #t1" })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  expect(search(page)).toBe("");
});

for (const theme of ["light", "dark"] as const) {
  for (const size of [
    { width: 1280, height: 720 },
    { width: 1024, height: 768 },
    { width: 390, height: 844 },
  ]) {
    test(`the page fits at ${size.width}px in the ${theme} theme, with the panel shut and open`, async ({ page }) => {
      await page.setViewportSize(size);
      await mock(page, theme);
      await page.goto("/triggers");
      await expect(heading(page)).toBeVisible();
      await expect(page.locator(".trigger-row")).toHaveCount(2);
      expect(await sideways(page)).toBe("");
      await expect(page.locator(".ws-head").getByRole("button", { name: "New trigger" })).toBeInViewport();
      await expect(page.locator(".trigger-row").first().getByRole("button", { name: "Run now" })).toBeInViewport();

      await page.getByRole("button", { name: "Edit trigger t1" }).click();
      await expect(panel(page)).toBeVisible();
      expect(await sideways(page)).toBe("");
      const box = await panel(page).boundingBox();
      expect(box && box.x >= 0 && box.x + box.width <= size.width).toBe(true);
      // The panel's own fields scroll inside it, and the page itself does not scroll.
      expect(await page.evaluate(() => document.documentElement.scrollHeight <= window.innerHeight)).toBe(true);

      // Beside the table from 1280, in place of it below.
      const listShown = await page.locator(".trig-main").isVisible();
      expect(listShown).toBe(size.width >= 1280);

      // The theme reaches the panel: its surface is not the other theme's.
      const bg = await panel(page).evaluate((el) => getComputedStyle(el).backgroundColor);
      const lum = bg.match(/\d+/g)!.slice(0, 3).map(Number).reduce((a, c) => a + c, 0) / 3;
      expect(theme === "dark" ? lum < 80 : lum > 200, `panel background ${bg}`).toBe(true);

      await panel(page).getByRole("button", { name: "Close" }).first().click();
      await expect(panel(page)).toHaveCount(0);
      await expect(page.locator(".trig-main")).toBeVisible();
    });
  }
}

test("Run now on a row starts the run and opens it", async ({ page }) => {
  await mock(page);
  await page.route("**/api/triggers/*/fire", (route) => route.fulfill({ json: { runId: "run-now" } }));
  await page.goto("/triggers");
  await page.locator(".trigger-row").first().getByRole("button", { name: "Run now" }).click();
  await expect(page).toHaveURL(/\/runs\/run-now$/);
});

test("closing the panel puts focus back on the control that opened it", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers");
  const edit = page.getByRole("button", { name: "Edit trigger t2" });
  const add = page.locator(".ws-head").getByRole("button", { name: "New trigger" });

  await edit.click();
  await panel(page).getByRole("button", { name: "Close" }).first().click();
  await expect(edit).toBeFocused();

  await edit.click();
  await panel(page).getByRole("button", { name: "Cancel" }).click();
  await expect(edit).toBeFocused();

  await add.click();
  await panel(page).getByRole("button", { name: "Close" }).first().click();
  await expect(add).toBeFocused();

  await add.click();
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  await expect(add).toBeFocused();

  await edit.click();
  await page.keyboard.press("Escape");
  await expect(edit).toBeFocused();
});

test("Escape closes the panel wherever focus is on the page", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers?trigger=t1");
  await expect(panel(page)).toBeVisible();
  await page.locator(".trigger-row").first().getByRole("button", { name: "Run now" }).focus();
  await page.keyboard.press("Escape");
  await expect(panel(page)).toHaveCount(0);
  expect(path(page) + search(page)).toBe("/triggers");
});

test("the Workflow filter fits a phone, long names and all", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mock(page);
  await page.goto("/triggers");
  await expect(page.getByLabel("Workflow")).toBeVisible();
  expect(await sideways(page)).toBe("");
  const box = await page.getByLabel("Workflow").boundingBox();
  expect(box && box.x + box.width <= 390).toBe(true);
});

// A new secret is shown once. Every way off the page asks first while it is uncopied.
async function withSecret(page: Page) {
  await page.context().grantPermissions(["clipboard-read", "clipboard-write"]);
  await page.route(/\/api\/triggers\/t2(\?.*)?$/, (route) =>
    route.fulfill({ json: { ...TRIGGERS[1], secret: "fresh-s3cret" } }),
  );
  await page.getByRole("button", { name: "Edit trigger t2" }).click();
  await panel(page).getByRole("button", { name: "New secret" }).click();
  await page.locator(".confirm-overlay").getByRole("button", { name: "New secret" }).click();
  await expect(page.locator(".connector-enroll")).toContainText("fresh-s3cret");
}
const asked = (page: Page) => page.locator(".confirm-overlay").filter({ hasText: "You haven't copied the secret" });

test("an uncopied secret is guarded on Close, Cancel and Escape, and let go once copied", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers");
  await withSecret(page);

  for (const how of ["Close", "Cancel", "Escape"]) {
    if (how === "Escape") await page.keyboard.press("Escape");
    else await panel(page).getByRole("button", { name: how }).first().click();
    await expect(asked(page)).toBeVisible();
    await asked(page).getByRole("button", { name: "Cancel" }).click();
    await expect(panel(page)).toBeVisible();
  }
  await panel(page).getByRole("button", { name: "Close" }).first().click();
  await asked(page).getByRole("button", { name: "Close anyway" }).click();
  await expect(panel(page)).toHaveCount(0);
  // The secret is still on the page until it is dismissed.
  await expect(page.locator(".connector-enroll")).toContainText("fresh-s3cret");

  await page.locator(".connector-enroll").getByRole("button", { name: "Copy secret" }).click();
  await page.getByRole("button", { name: "Edit trigger t2" }).click();
  await panel(page).getByRole("button", { name: "Close" }).first().click();
  await expect(asked(page)).toHaveCount(0);
  await expect(panel(page)).toHaveCount(0);
});

test("an uncopied secret is guarded against the header, Back and a reload", async ({ page }) => {
  await mock(page);
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Triggers");
  await withSecret(page);

  // The header.
  await page.getByRole("link", { name: "Runs", exact: true }).click();
  await expect(asked(page)).toBeVisible();
  expect(path(page)).toBe("/triggers");
  await asked(page).getByRole("button", { name: "Cancel" }).click();
  expect(path(page)).toBe("/triggers");

  // Back, past the panel that Edit opened and then off the page.
  await page.goBack();
  await expect(panel(page)).toHaveCount(0);
  await page.goBack();
  await expect(asked(page)).toBeVisible();
  // The guard shows at once and history.go(1) puts the URL back a moment later.
  await expect(page).toHaveURL(/\/triggers$/);
  await expect(page.locator(".connector-enroll")).toContainText("fresh-s3cret");
  await asked(page).getByRole("button", { name: "Cancel" }).click();

  // A reload or a closed tab.
  const blocked = await page.evaluate(() => {
    const e = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(e);
    return e.defaultPrevented;
  });
  expect(blocked).toBe(true);

  // Leaving anyway goes where it was headed.
  await page.getByRole("link", { name: "Runs", exact: true }).click();
  await asked(page).getByRole("button", { name: "Close anyway" }).click();
  await expect(page).toHaveURL(/\/runs/);
});

test("with the secret copied, nothing asks on the way out", async ({ page }) => {
  await mock(page);
  await page.goto("/triggers");
  await withSecret(page);
  await page.locator(".connector-enroll").getByRole("button", { name: "Copy secret" }).click();
  await expect(page.locator(".connector-enroll").getByRole("button", { name: "Done" })).toBeVisible();
  const blocked = await page.evaluate(() => {
    const e = new Event("beforeunload", { cancelable: true });
    window.dispatchEvent(e);
    return e.defaultPrevented;
  });
  expect(blocked).toBe(false);
  await page.getByRole("link", { name: "Runs", exact: true }).click();
  await expect(page).toHaveURL(/\/runs/);
  await expect(asked(page)).toHaveCount(0);
});

// The New trigger form shows only when a workflow is saved, and a fresh server has none.
async function savedWorkflow(page: Page): Promise<string> {
  const res = await page.request.post("/api/workflows", { data: { name: `trig-${Date.now()}`, nodes: [], edges: [] } });
  return ((await res.json()) as { id: string }).id;
}

test("an Argo instance serving two namespaces is suggested once", async ({ page }) => {
  await mock(page);
  await page.route("**/api/connectors", (route) =>
    route.fulfill({
      json: [
        {
          id: "conn-a",
          name: "prod-cluster",
          status: "online",
          servedInstances: ["team-a", "team-b"].map((namespace) => ({
            argoInstanceId: "shared",
            namespace,
            healthy: true,
          })),
        },
      ],
    }),
  );
  await savedWorkflow(page);
  await page.goto("/triggers");
  await page.locator(".ws-head").getByRole("button", { name: "New trigger" }).click();
  await panel(page).getByLabel("Cluster").selectOption("conn-a");
  await expect(page.locator("#trigger-argo-instances option")).toHaveCount(1);
  await expect(page.locator("#trigger-argo-instances option")).toHaveAttribute("value", "shared");
});

test("workflows that share a name are told apart by their short id in the picker", async ({ page }) => {
  await mock(page);
  await page.route(/\/api\/triggers$/, (route) =>
    route.fulfill({
      json: [
        { ...TRIGGERS[0], id: "a", workflowId: "wf-aaa111", workflowName: "twin" },
        { ...TRIGGERS[0], id: "b", workflowId: "wf-bbb222", workflowName: "twin" },
        { ...TRIGGERS[1], id: "c", workflowId: "wf-ccc333", workflowName: "single" },
      ],
    }),
  );
  await page.goto("/triggers");
  await expect(page.getByLabel("Workflow").locator("option")).toHaveText([
    "All workflows",
    "single",
    "twin #aaa111",
    "twin #bbb222",
  ]);
});

const ONLINE = [{ id: "conn-a", name: "in-cluster", status: "online", servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }] }];

test("a namespace the cluster does not serve is refused under the Namespace field", async ({ page }) => {
  const refusal = "in-cluster does not serve the namespace r3-hook. It serves argo.";
  await mock(page);
  await page.route("**/api/connectors", (route) => route.fulfill({ json: ONLINE }));
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "POST" ? route.fulfill({ status: 400, json: { error: refusal } }) : route.fallback(),
  );
  await savedWorkflow(page);
  await page.goto("/triggers");
  await page.locator(".ws-head").getByRole("button", { name: "New trigger" }).click();
  const namespace = panel(page).getByRole("textbox", { name: "Namespace" });
  await panel(page).locator("select").first().selectOption({ index: 1 });
  await namespace.fill("r3-hook");
  await panel(page).getByRole("button", { name: "Create trigger" }).click();
  await expect(namespace).toHaveAccessibleDescription(refusal);
  await expect(namespace).toHaveAttribute("aria-invalid", "true");
  await expect(panel(page).getByText(refusal)).toHaveCount(1);
  await namespace.fill("argo");
  await expect(panel(page).getByText(refusal)).toHaveCount(0);
});

test("New trigger from one workflow's triggers starts with that workflow chosen", async ({ page }) => {
  await mock(page);
  await page.route("**/api/connectors", (route) => route.fulfill({ json: ONLINE }));
  const id = await savedWorkflow(page);
  await page.goto(`/triggers?workflow=${id}`);
  await page.locator(".ws-head").getByRole("button", { name: "New trigger" }).click();
  await expect(panel(page).locator("select").first()).toHaveValue(id);
});

test("an undeployed schedule is named only under its own workflow's filter", async ({ page }) => {
  await mock(page);
  await page.route(/\/api\/triggers$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
  );
  await page.route(/\/api\/workflows$/, (route) =>
    route.fulfill({
      json: [
        { id: "cron-one", name: "cron-one", kind: "CronWorkflow" },
        { id: "cron-two", name: "cron-two", kind: "CronWorkflow" },
        { id: "plain", name: "plain", kind: "Workflow" },
      ],
    }),
  );
  await page.route(/\/api\/workflows\/[^/]+\/deploy-schedule$/, (route) => route.fulfill({ json: { schedules: [] } }));
  await page.goto("/triggers");
  await expect(page.getByTestId("trig-undeployed")).toHaveCount(2);
  await page.goto("/triggers?workflow=cron-one");
  await expect(page.getByTestId("trig-undeployed")).toHaveText([/cron-one/]);
  await expect(page.getByText("No triggers yet")).toHaveCount(0);
  await page.goto("/triggers?workflow=plain");
  await expect(page.getByText("No triggers yet")).toBeVisible();
  await expect(page.getByTestId("trig-undeployed")).toHaveCount(0);
});

for (const [width, last, next] of [
  [390, '"Last run "', '"Next run "'],
  [1366, "none", "none"],
] as const) {
  test(`the run times of a trigger carry their names only without the column heads, at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await mock(page);
    await page.goto("/triggers");
    const row = page.locator(".trigger-row").first();
    const before = (cell: string) => row.locator(cell).evaluate((e) => getComputedStyle(e, "::before").content);
    await expect(row).toBeVisible();
    expect(await before(".trigger-last")).toBe(last);
    expect(await before(".trigger-next")).toBe(next);
  });
}
