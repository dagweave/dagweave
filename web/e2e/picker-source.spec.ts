import { test, expect, type Page } from "@playwright/test";

// The core "Suspend" node has typeId "approval". We serve a catalog whose single
// item's id is also "approval", a cross-source id collision. Without an explicit
// `source` on picker items this would be unroutable (the pick would match the
// id against lists, so the catalog item would resolve as the Core node) and
// collide as a React key. With `source` on every item, both rows coexist
// and each picks to its own node-creation path.
const CORE_SUSPEND_LABEL = "Suspend";
const CATALOG_CLONE_LABEL = "Approval (catalog clone)";
const COLLIDING_ID = "approval";

// Open the app on a clean slate, but with /api/catalog stubbed to a single item
// whose id collides with the core Suspend node's typeId.
async function openWithCatalogCollision(page: Page) {
  page.on("dialog", (d) => {
    if (d.type() !== "prompt") void d.accept();
  });
  await page.route("**/api/catalog", (route) =>
    route.fulfill({
      contentType: "application/json",
      body: JSON.stringify([
        {
          typeId: COLLIDING_ID,
          label: CATALOG_CLONE_LABEL,
          description: "A catalog item deliberately sharing the Suspend id",
          version: "9.9.9",
          configSchema: { type: "object", properties: {} },
        },
      ]),
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

// Target a picker row by its exact label, matching the other specs.
function pickItem(page: Page, label: string) {
  const escaped = label.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  return page
    .locator(".node-picker-name")
    .filter({ hasText: new RegExp(`^${escaped}$`) });
}

test("same id from different sources both render and pick to their own path", async ({
  page,
}) => {
  await openWithCatalogCollision(page);

  // Open the start picker: both the Core "Suspend" (id "approval") and the
  // catalog clone (also id "approval") must render. A cross-source id collision
  // must not drop a row to a duplicate React key.
  await page
    .locator(".canvas-empty")
    .getByRole("button", { name: "Add a step" })
    .click();
  const picker = page.locator(".node-picker");
  await expect(picker).toBeVisible();
  await expect(pickItem(page, CORE_SUSPEND_LABEL)).toHaveCount(1);
  await expect(pickItem(page, CATALOG_CLONE_LABEL)).toHaveCount(1);

  // Pick the Core Suspend: source "core" routes to a Core node whose subtitle is
  // the typeId, not a catalog-ref, so the id "approval" did not leak to the catalog
  // path.
  await pickItem(page, CORE_SUSPEND_LABEL).click();
  const suspend = page.locator(".wf-node");
  await expect(suspend).toHaveCount(1);
  await expect(suspend.locator(".wf-node-name")).toHaveText(CORE_SUSPEND_LABEL);
  await expect(suspend.locator(".wf-node-type")).not.toContainText("catalog-ref");

  // Reopen the picker after that node and pick the catalog clone (same id
  // "approval", source "catalog"): it routes to a catalog-ref node labelled with
  // the catalog item. Same id, opposite path, so dispatch is by source.
  await suspend.click();
  await suspend.locator(".wf-node-add").click();
  await expect(picker).toBeVisible();
  await expect(pickItem(page, CATALOG_CLONE_LABEL)).toHaveCount(1);
  await pickItem(page, CATALOG_CLONE_LABEL).click();

  await expect(page.locator(".wf-node")).toHaveCount(2);
  const refNode = page.locator(".wf-node").last();
  await expect(refNode.locator(".wf-node-name")).toHaveText(CATALOG_CLONE_LABEL);
  await expect(refNode.locator(".wf-node-type")).toContainText("catalog-ref");
});
