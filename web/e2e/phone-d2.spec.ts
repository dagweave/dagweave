import { test, expect, type Page } from "@playwright/test";

// The rest of the phone round: the workflows list, the workflow a phone gets in place of the editor,
// and the small dead ends on the way to a first run. Layout checks use boxes, not pictures.

const PHONE = { width: 390, height: 844 };
const DESKTOP = { width: 1366, height: 768 };

async function boot(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
}

async function sideways(page: Page) {
  return page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
}

function pickItem(page: Page, label: string) {
  return page.locator(".node-picker-name").filter({ hasText: new RegExp(`^${label}$`) });
}

// The editor is a desktop screen, so these run there. A phone gets the step list below.
{
  test.describe("at 1366px", () => {
    test.use({ viewport: DESKTOP });

    test("the New menu offers examples by that name once a workflow exists", async ({ page }) => {
      await boot(page);
      await page.goto("/");
      await expect(page.locator(".name-input")).toBeVisible();
      await page.getByRole("button", { name: "New workflow" }).click();
      const menu = page.locator(".tb-dropdown");
      await expect(menu.getByRole("menuitem", { name: "Start from an example" })).toBeVisible();
      await expect(menu.getByRole("menuitem", { name: "Library", exact: true })).toHaveCount(0);
    });

    test("with no cluster, the test panel says so and offers to connect one", async ({ page }) => {
      await page.route("**/api/connectors", (route) =>
        route.request().method() === "GET" ? route.fulfill({ json: [] }) : route.fallback(),
      );
      await boot(page);
      await page.goto("/");
      await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
      await pickItem(page, "Manually").click();
      const last = page.locator(".react-flow__node").last();
      await last.click();
      await last.locator(".wf-node-add").click();
      await pickItem(page, "Container").click();
      await page.locator(".node-config #root_image").fill("alpine:3.20");
      await page.locator(".node-config").getByRole("button", { name: "Add step" }).click();
      await page.locator(".tb-test").click();
      const target = page.locator(".trp-target");
      await expect(target).toContainText("Connect a cluster to run this");
      await expect(target.getByRole("button", { name: "Connect a cluster" })).toBeVisible();
      await expect(target.getByRole("button", { name: "Change" })).toHaveCount(0);
    });

    test("a blank argument is named and holds the container step until it is removed, and the step takes the name typed", async ({ page }) => {
      await boot(page);
      await page.goto("/");
      await page.locator(".canvas-empty").getByRole("button", { name: "Add a step" }).click();
      await pickItem(page, "Container").click();
      const dialog = page.locator(".node-config");
      await expect(dialog.getByLabel("Step name")).toHaveValue("Container");
      await dialog.locator("#root_image").fill("alpine:3.20");
      await dialog.locator("#root_args__add").click();
      await expect(dialog).not.toContainText("must be text");
      await expect(dialog).toContainText("Fill in or remove the empty row");
      await expect(dialog.getByRole("button", { name: "Add step" })).toBeDisabled();
      await dialog.locator("#root_args_0__remove").click();
      await expect(dialog.getByRole("button", { name: "Add step" })).toBeEnabled();
      await dialog.getByLabel("Step name").fill("fetch-data");
      await dialog.getByRole("button", { name: "Add step" }).click();
      await expect(page.locator(".react-flow__node").filter({ hasText: "fetch-data" })).toHaveCount(1);
    });

    test("importing a manifest that only has generateName names the workflow from it", async ({ page }) => {
      await boot(page);
      await page.goto("/");
      await expect(page.locator(".name-input")).toBeVisible();
      await page.getByRole("button", { name: "New workflow" }).click();
      await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Import", exact: true }).click();
      const modal = page.locator(".modal.code");
      await modal.locator(".import-input").fill(`apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  generateName: hello-dag-
spec:
  entrypoint: main
  templates:
    - name: main
      dag:
        tasks:
          - name: a
            template: t
    - name: t
      container:
        image: alpine:3.20
`);
      await modal.getByRole("button", { name: "Import", exact: true }).click();
      await expect(modal).toHaveCount(0);
      await expect(page.locator(".name-input")).toHaveValue("hello-dag");
    });
  });
}

test.describe("on a phone", () => {
  test.use({ viewport: PHONE });

  const draft = (page: Page) =>
    page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.setItem(
        "dagweave:draft:v1",
        JSON.stringify({
          workflowId: "wf-etl",
          name: "nightly-etl",
          params: [],
          nodes: [
            { id: "build", typeId: "run-container", config: { image: "alpine:3.20" }, position: { x: 0, y: 200 } },
            { id: "checkout", typeId: "git-checkout", config: { url: "https://example.com/r.git" }, position: { x: 0, y: 0 } },
          ],
          edges: [{ id: "e1", kind: "control", from: { nodeId: "checkout" }, to: { nodeId: "build" } }],
        }),
      );
    });

  test("a workflow opens as a list of its steps in run order, with Run and Copy link", async ({ page, context }) => {
    await context.grantPermissions(["clipboard-write", "clipboard-read"]);
    await draft(page);
    await page.goto("/");
    const view = page.locator(".phone-wf");
    await expect(view.getByRole("heading", { name: "nightly-etl" })).toBeVisible();
    const items = view.getByRole("listitem");
    await expect(items).toHaveCount(2);
    await expect(items.nth(0)).toContainText("Starts first");
    await expect(items.nth(1)).toContainText("After: ");
    await expect(page.locator(".react-flow")).toHaveCount(0);
    await expect(view.getByRole("button", { name: "Run", exact: true })).toBeVisible();
    await view.getByRole("button", { name: "Copy link" }).click();
    await expect(view.getByRole("status")).toHaveText("Link copied");
    expect(await sideways(page)).toBeLessThanOrEqual(0);
  });

  test("a workflow the viewer cannot change has no Run", async ({ page }) => {
    await page.route("**/api/workflows", (route) =>
      route.request().method() === "GET"
        ? route.fulfill({ json: [{ id: "wf-etl", name: "nightly-etl", readOnly: true }] })
        : route.fallback(),
    );
    await draft(page);
    await page.goto("/");
    await expect(page.locator(".phone-wf")).toBeVisible();
    await expect(page.locator(".phone-wf").getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
  });

  test("an empty workflow says what to do", async ({ page }) => {
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.setItem(
        "dagweave:draft:v1",
        JSON.stringify({ workflowId: "wf-e", name: "empty", params: [], nodes: [], edges: [] }),
      );
    });
    await page.goto("/");
    await expect(page.locator(".phone-wf")).toContainText("This workflow has no steps yet.");
  });

  test("each workflow row keeps its content inside its card and its menu inside the screen", async ({ page }) => {
    const stamp = Date.now();
    for (const [i, extra] of [{}, { folder: "billing" }, { folder: "a-folder-with-a-rather-long-name-for-a-phone" }].entries()) {
      const res = await page.request.post("/api/workflows", {
        data: { name: `phone-row-${stamp}-${i}`, kind: "WorkflowTemplate", nodes: [], edges: [], ...extra },
      });
      expect(res.ok()).toBe(true);
    }
    // Enough other workflows that the list scrolls: rows must keep their height rather than shrink to fit.
    for (let i = 0; i < 12; i++) {
      const res = await page.request.post("/api/workflows", {
        data: { name: `phone-fill-${stamp}-${i}`, kind: "WorkflowTemplate", nodes: [], edges: [] },
      });
      expect(res.ok()).toBe(true);
    }
    await boot(page);
    await page.goto("/workflows");
    const rows = page.locator(".ws-item").filter({ hasText: `phone-row-${stamp}` });
    await expect(rows).toHaveCount(3);
    for (let i = 0; i < 3; i++) {
      const row = rows.nth(i);
      const card = (await row.boundingBox())!;
      const kids = row.locator(":scope > *");
      for (let k = 0; k < (await kids.count()); k++) {
        const b = await kids.nth(k).boundingBox();
        if (!b) continue;
        expect(b.y + b.height, "child ends inside its card").toBeLessThanOrEqual(card.y + card.height + 1);
        expect(b.x + b.width, "child ends inside the screen").toBeLessThanOrEqual(PHONE.width);
      }
      const menu = row.getByRole("button", { name: /^Actions for / });
      const m = (await menu.boundingBox())!;
      expect(m.width).toBeGreaterThanOrEqual(44);
      expect(m.height).toBeGreaterThanOrEqual(44);
      expect(m.x + m.width).toBeLessThanOrEqual(PHONE.width);
    }
    expect(await sideways(page)).toBeLessThanOrEqual(0);
  });
});

test.describe("a refused run on a phone", () => {
  test.use({ viewport: PHONE });

  test("says nothing about the next workflow opened", async ({ page }) => {
    const make = async (name: string) =>
      (
        (await (
          await page.request.post("/api/workflows", {
            data: { name, nodes: [{ id: "n1", typeId: "run-container", config: {} }], edges: [] },
          })
        ).json()) as { id: string }
      ).id;
    const first = await make("refused-one");
    const second = await make("refused-two");
    await boot(page);
    await page.goto(`/workflows/${first}`);
    const view = page.locator(".phone-wf");
    await view.getByRole("button", { name: "Run", exact: true }).click();
    await expect(view.getByRole("alert")).toBeVisible();
    await page.evaluate((to) => {
      window.history.pushState(null, "", to);
      window.dispatchEvent(new PopStateEvent("popstate"));
    }, `/workflows/${second}`);
    await expect(view.getByRole("heading", { name: "refused-two" })).toBeVisible();
    await expect(view.getByRole("alert")).toHaveCount(0);
  });
});
