import { test, expect, type Page } from "@playwright/test";

// The galleries (Blueprints, Marketplace) live in one "Library" menu
// entry with a source tab per gallery. These cover the entry point and the
// on-screen definition each tab carries.

// ownerName is what the gallery prints: the id is 32 hex characters on a real
// deployment and reads as noise.
const LISTING = {
  owner: "other-team",
  ownerName: "Platform Engineering",
  base: "nightly-backup",
  name: "nightly-backup-v2",
  version: 2,
};

async function openBlank(page: Page) {
  page.on("dialog", (d) => {
    if (d.type() !== "prompt") void d.accept();
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function openLibrary(page: Page) {
  await page.getByRole("button", { name: "New workflow" }).click();
  await page.locator(".tb-dropdown").getByRole("menuitem", { name: "Start from an example", exact: true }).click();
  await expect(page.locator(".modal-gallery")).toBeVisible();
}

function tab(page: Page, name: string) {
  return page.locator(".library-tab").filter({ hasText: new RegExp(`^${name}$`) });
}

test("one Start from an example entry replaces the separate gallery menu items", async ({ page }) => {
  await openBlank(page);
  await page.getByRole("button", { name: "New workflow" }).click();
  const menu = page.locator(".tb-dropdown");
  await expect(menu.getByRole("menuitem", { name: "Start from an example", exact: true })).toHaveCount(1);
  for (const gone of ["Examples", "Blueprints", "Marketplace"]) {
    await expect(menu.getByRole("menuitem", { name: gone, exact: true })).toHaveCount(0);
  }
});

test("each tab says what it holds, and the library points at the node picker for single steps", async ({
  page,
}) => {
  await openBlank(page);
  await openLibrary(page);
  const modal = page.locator(".modal-gallery");

  // Blueprints lead by default and say they are whole workflows. One source needs no tab bar.
  await expect(page.locator(".library-tabs")).toHaveCount(0);
  await expect(modal).toContainText("written by the Dagweave team");
  // The one thing the library does NOT hold has its address on screen.
  await expect(modal).toContainText("step picker, under Catalog");

  // The upstream Argo corpus is a test fixture, so it is not on offer here.
  await expect(tab(page, "Examples")).toHaveCount(0);
});

test("a blueprint still opens its whole graph on the canvas", async ({ page }) => {
  await openBlank(page);
  await openLibrary(page);
  const items = page.locator(".example-item");
  await items.first().waitFor();
  await expect(page.locator(".examples-heading").first()).toHaveText("Featured");
  await items.first().click();
  await expect(page.locator(".modal-gallery")).toHaveCount(0);
  // A blueprint is a multi-step graph, not a single node.
  expect(await page.locator(".wf-node").count()).toBeGreaterThan(1);
});

test("with a listing published, the Marketplace tab browses and installs", async ({
  page,
}) => {
  await page.route("**/api/marketplace/listings*", (route) =>
    route.fulfill({ contentType: "application/json", body: JSON.stringify([LISTING]) }),
  );
  await page.route("**/api/marketplace/install", (route) =>
    route.fulfill({
      contentType: "application/json",
      body: JSON.stringify({ name: LISTING.name, base: LISTING.base, version: LISTING.version }),
    }),
  );
  await openBlank(page);
  await openLibrary(page);

  await tab(page, "Marketplace").click();
  const modal = page.locator(".modal-gallery");
  await expect(modal).toContainText("your teams have listed");
  const row = page.locator(".example-item").filter({ hasText: LISTING.base });
  await expect(row).toContainText(`Published by ${LISTING.ownerName}`);
  await row.getByRole("button", { name: "Install" }).click();
  await expect(row).toContainText(`installed as ${LISTING.name}`);
  // The copy's whereabouts are on screen.
  await expect(row).toContainText("Find it under My WorkflowTemplates in the step picker.");
  await expect(row.getByRole("button", { name: "Open" })).toBeVisible();
});

test("your own team's listing says so and offers no Install that would fail", async ({ page }) => {
  await page.route("**/api/marketplace/listings*", (route) =>
    route.fulfill({ json: [LISTING, { ...LISTING, owner: "mine", ownerName: "Mine", base: "own-thing", name: "own-thing-v1", own: true }] }),
  );
  await openBlank(page);
  await openLibrary(page);
  await tab(page, "Marketplace").click();
  const own = page.locator(".example-item").filter({ hasText: "own-thing" });
  await expect(own).toContainText("Your team's listing");
  await expect(own.getByRole("button", { name: "Install" })).toHaveCount(0);
  await expect(page.locator(".example-item").filter({ hasText: LISTING.base }).getByRole("button", { name: "Install" })).toBeVisible();
});

test("a listing can be looked inside before installing", async ({ page }) => {
  await page.route("**/api/marketplace/listings*", (route) => route.fulfill({ json: [LISTING] }));
  const body = [
    "apiVersion: argoproj.io/v1alpha1",
    "kind: WorkflowTemplate",
    "metadata:",
    `  name: ${LISTING.name}`,
    "spec:",
    "  entrypoint: main",
    "  templates:",
    "    - name: main",
    "      dag:",
    "        tasks:",
    "          - name: dump",
    "            template: dump",
    "          - name: upload",
    "            template: upload",
    "            dependencies: [dump]",
    "    - name: dump",
    "      container:",
    "        image: postgres:16",
    "    - name: upload",
    "      container:",
    "        image: amazon/aws-cli:2",
    "",
  ].join("\n");
  let viewed = false;
  await page.route(`**/api/marketplace/listings/${LISTING.name}`, (route) => {
    viewed = true;
    return route.fulfill({
      json: { name: LISTING.name, kind: "WorkflowTemplate", body, entrypoint: "main", parameters: [], owner: LISTING.owner },
    });
  });
  await openBlank(page);
  await openLibrary(page);
  await tab(page, "Marketplace").click();
  await page.locator(".example-item").filter({ hasText: LISTING.base }).getByRole("button", { name: "View" }).click();
  const viewer = page.getByRole("dialog", { name: /^WorkflowTemplate / });
  await expect(viewer.locator(".wf-node")).toHaveCount(2);
  expect(viewed).toBe(true);
});
