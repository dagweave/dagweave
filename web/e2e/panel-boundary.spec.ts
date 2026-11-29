import { test, expect, type Page } from "@playwright/test";

// Every panel App.tsx mounts needs a boundary like the run view's, or one bad
// connectors reply blanks the editor as thoroughly as one bad diff would. What a
// contained panel owes the reader is here: a sentence naming which panel went, a
// way out of it, and an app still standing behind it.

// An object where a string was promised: React refuses to render it, no guard involved.
const throwingConnectors = [
  {
    id: "c1",
    name: {},
    type: "argo",
    baseUrl: "https://argo.example",
    createdAt: "2026-01-01T00:00:00Z",
  },
];

async function openBlank(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

async function gearMenu(page: Page, label: string) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: label, exact: true })
    .click();
}

async function wfMenu(page: Page, label: string) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: label, exact: true })
    .click();
}

test("a panel that throws names itself, and the editor behind it stands", async ({ page }) => {
  await page.route("**/api/connectors", (route) => route.fulfill({ json: throwingConnectors }));
  await openBlank(page);
  await gearMenu(page, "Clusters");

  // Which panel went: "Something went wrong" would send the reader to the canvas.
  const fallback = page.locator(".modal.code");
  await expect(fallback.locator(".modal-error")).toContainText(
    "The clusters panel couldn't be shown. The rest of the editor still works.",
  );

  // What "unaffected" has to mean: the top bar, the canvas and the inspector stand.
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".canvas-wrap .react-flow")).toBeVisible();
  await expect(page.locator(".inspector")).toBeVisible();
});

test("a contained panel is dismissable, and the editor still works after it", async ({ page }) => {
  await page.route("**/api/connectors", (route) => route.fulfill({ json: throwingConnectors }));
  await openBlank(page);
  await gearMenu(page, "Clusters");

  const fallback = page.locator(".modal.code");
  await expect(fallback).toBeVisible();
  await fallback.getByRole("button", { name: "Close" }).click();
  await expect(fallback).toHaveCount(0);

  // Recovered, not closed: the state that opened it let go, so the next one opens.
  await wfMenu(page, "Workflows");
  await expect(page.getByRole("heading", { name: "Workflows" })).toBeVisible();
  await expect(page.locator(".modal-error")).toHaveCount(0);
});

test("the panel that threw is the only one that went", async ({ page }) => {
  await page.route("**/api/connectors", (route) => route.fulfill({ json: throwingConnectors }));
  await openBlank(page);

  // A panel that never read the bad reply renders normally with it already fetched.
  await wfMenu(page, "Import");
  await expect(page.locator(".modal-error")).toHaveCount(0);
});
