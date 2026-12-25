// E2E for running on your own laptop. The Run caret lists the caller's machines
// above the team's clusters, a machine that isn't listening stays in the list
// greyed with the word "offline", and a run headed for a cluster stops once to
// warn about images that look like they only exist on the laptop.
import { test, expect, type Page } from "@playwright/test";

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page.locator(".node-picker-name").filter({ hasText: new RegExp(`^${escaped}$`) });
}

// A manual trigger and one container step using image, saved as name.
async function buildAndSave(page: Page, image: string, name: string) {
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click();
  await pickItem(page, "Manually").click();
  await expect(page.locator(".wf-trigger-node")).toHaveCount(1);
  const last = page.locator(".react-flow__node").last();
  await last.click();
  await last.locator(".wf-node-add").click();
  await pickItem(page, "Container").click();
  const dialog = page.locator(".node-config");
  await dialog.locator("#root_image").fill(image);
  // The warning reads the compiled YAML, so wait for a compile that has the image in it.
  const compiled = page.waitForResponse(
    async (r) => r.url().includes("/api/compile") && (await r.text()).includes(image),
  );
  await dialog.getByRole("button", { name: "Add step" }).click();
  await page.locator(".name-input").fill(name);
  await expect(page.locator(".tb-save")).toContainText("Saved");
  await compiled;
}

async function mockEstate(page: Page) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({
      json: [
        {
          id: "conn-prod",
          name: "prod-cluster",
          status: "online",
          kind: "cluster",
          servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
        },
      ],
    });
  });
  // GET /api/connectors lists clusters only; a person's machines come from here.
  await page.route("**/api/machines", (route) =>
    route.fulfill({
      json: {
        mine: [
          { id: "mach-mbp", name: "alice-mbp", status: "online", ownerUserId: "alice" },
          { id: "mach-old", name: "old-thinkpad", status: "offline", ownerUserId: "alice" },
        ],
      },
    }),
  );
  // No ranking, so Run goes to the one online cluster.
  await page.route("**/api/workflows/*/clusters", (route) => route.fulfill({ json: { clusters: [] } }));
  const sent: Record<string, unknown>[] = [];
  await page.route(
    (url) => /^\/api\/workflows\/[^/]+\/run$/.test(url.pathname),
    (route) => {
      sent.push(route.request().postDataJSON());
      return route.fulfill({ json: { runId: "run-laptop" } });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/runs/run-laptop/events",
    (route) =>
      route.fulfill({
        status: 200,
        headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-cache" },
        body: `event: run\ndata: ${JSON.stringify({ id: "run-laptop", phase: "RUNNING", nodes: [] })}\n\n`,
      }),
  );
  return sent;
}

test("the Workflow actions menu offers my laptop above the clusters, and sends the run there", async ({ page }) => {
  const sent = await mockEstate(page);
  await openBlank(page);
  await buildAndSave(page, "alpine:3.20", `laptop-${Date.now()}`);

  await page.getByRole("button", { name: "Workflow actions" }).click();
  const menu = page.locator(".tb-dropdown");
  const items = menu.getByRole("menuitem");
  const laptop = menu.getByRole("menuitem", { name: /^On alice-mbp/ });
  await expect(laptop).toHaveText("On alice-mbp");
  await expect(laptop).toBeEnabled();

  const offline = menu.getByRole("menuitem", { name: /old-thinkpad/ });
  await expect(offline).toHaveText("On old-thinkpad offline");
  await expect(offline).toBeDisabled();
  await expect(menu).toContainText("Run dagweave listen on a machine to bring it online.");

  // The cluster picker has its own button beside Run, not a caret entry.
  expect(await items.allTextContents()).not.toContain("Where this runs");

  await laptop.click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ connectorId: "mach-mbp", argoInstanceId: "local", namespace: "argo" });
  expect(sent[0]).not.toHaveProperty("clusters");
});

test("a run headed for a cluster warns once about an image that looks built on the laptop", async ({
  page,
}) => {
  const sent = await mockEstate(page);
  await openBlank(page);
  await buildAndSave(page, "myapp:dev", `laptop-warn-${Date.now()}`);

  const run = page.getByRole("button", { name: "Run", exact: true });
  await run.click();
  const warning = page.getByRole("alertdialog", { name: "Before this runs on prod-cluster" });
  await expect(warning).toBeVisible();
  await expect(warning).toContainText("myapp:dev looks like an image built on your laptop");
  await expect(warning).toContainText("push it to one first");

  // Cancel sends nothing.
  await warning.getByRole("button", { name: "Cancel" }).click();
  await expect(warning).toHaveCount(0);
  expect(sent).toHaveLength(0);

  // It warns, it doesn't block.
  await run.click();
  await warning.getByRole("button", { name: "Run on prod-cluster anyway" }).click();
  await expect.poll(() => sent.length).toBe(1);
  expect(sent[0]).toMatchObject({ connectorId: "conn-prod" });

  // Said once: the same names don't ask again.
  await run.click();
  await expect.poll(() => sent.length).toBe(2);
  await expect(warning).toHaveCount(0);
});
