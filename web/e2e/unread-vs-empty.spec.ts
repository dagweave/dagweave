// E2E for the two absences a bare catch cannot tell apart: a list that came
// back empty, and a list that never came back at all. The second must not render
// as the screen that says the user has none of the thing, which would be a claim
// about their account made on the strength of a request that failed on the way there.
import { test, expect, type Page } from "@playwright/test";

const NO_CONNECTORS = "No clusters yet.";

async function open(page: Page) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
}

type Route = Parameters<Parameters<Page["route"]>[1]>[0];

async function connectorList(page: Page, answer: (route: Route) => unknown) {
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") {
      await route.fallback();
      return;
    }
    await answer(route);
  });
}

async function openConnectors(page: Page) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Clusters", exact: true })
    .click();
  const modal = page.locator(".modal.mid");
  await expect(modal).toBeVisible();
  return modal;
}

test("a connector list that will not load never reads as a team with no cluster", async ({
  page,
}) => {
  await connectorList(page, (route) =>
    route.fulfill({ status: 500, json: { error: "boom" } }),
  );
  await open(page);
  const modal = await openConnectors(page);

  await expect(modal.getByTestId("connector-unread")).toContainText(
    "not a team without a cluster",
  );
  await expect(modal.getByText(NO_CONNECTORS)).toHaveCount(0);
  await expect(modal.getByText("No cluster yet?")).toHaveCount(0);
});

// Run with nothing able to serve it opens this modal, and it must not head the screen with a claim.
test("pressing Run on a list that never answered is not told to connect a cluster", async ({
  page,
}) => {
  await connectorList(page, (route) => route.abort("failed"));
  await page.route("**/api/workflows/*/clusters", (route) =>
    route.fulfill({ json: { clusters: [] } }),
  );
  await open(page);

  const yaml = await page.evaluate(async () => {
    const res = await fetch("/api/examples");
    const list = (await res.json()) as { name: string; yaml: string }[];
    return list.find((e) => e.name.toLowerCase().includes("hello world"))?.yaml ?? null;
  });
  if (!yaml) throw new Error("no hello world example");
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Import", exact: true })
    .click();
  const importModal = page.locator(".modal.code");
  await expect(importModal).toBeVisible();
  await importModal.locator(".import-input").fill(yaml);
  await importModal.getByRole("button", { name: "Import", exact: true }).click();
  await expect(importModal).toHaveCount(0);
  await page.locator(".name-input").fill(`unread-${Date.now()}`);
  await expect(page.locator(".tb-save")).toContainText("Saved");

  await page.locator(".tb-cta-main").click();
  const modal = page.locator(".modal.mid");
  await expect(modal).toBeVisible();

  await expect(
    modal.getByRole("heading", { name: "Connect your cluster to run" }),
  ).toHaveCount(0);
  await expect(modal.getByRole("heading", { name: "Clusters", exact: true })).toBeVisible();
  await expect(modal.locator(".connector-run-intent")).toHaveCount(0);
  await expect(modal.getByTestId("connector-unread")).toBeVisible();
  // The enrol form stays: not knowing what they have is no reason to refuse one.
  await expect(modal.getByLabel("Name the new cluster")).toBeVisible();
});

// The direction a widened catch breaks: a real empty has to keep saying so.
test("a team with no connectors still hears that it has none", async ({ page }) => {
  await connectorList(page, (route) => route.fulfill({ json: [] }));
  await open(page);
  const modal = await openConnectors(page);

  await expect(modal.getByText(NO_CONNECTORS)).toBeVisible();
  await expect(modal.getByTestId("connector-unread")).toHaveCount(0);
});

async function openShare(page: Page) {
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  const row = page.locator(".ws-item").first();
  await expect(row).toBeVisible();
  await row.getByRole("button", { name: "Actions" }).click();
  await page
    .getByRole("menu")
    .getByRole("menuitem", { name: "Share", exact: true })
    .click();
  const modal = page.locator(".modal.code").filter({ hasText: "Share ·" });
  await expect(modal).toBeVisible();
  return modal;
}

test("a roster that will not load never reads as a team with nobody in it", async ({
  page,
}) => {
  await page.route("**/api/workflow/*/grants", (route) => route.fulfill({ json: [] }));
  await page.route("**/api/teams", (route) =>
    route.fulfill({ status: 500, json: { error: "boom" } }),
  );
  await open(page);
  const modal = await openShare(page);

  await expect(modal.getByTestId("share-roster-unread")).toContainText(
    "not a team with nobody in it",
  );
});

// A deployment with no group store leaves those routes unmounted, and the 404 is an answer.
test("a deployment without groups is not a roster that failed", async ({ page }) => {
  await page.route("**/api/workflow/*/grants", (route) => route.fulfill({ json: [] }));
  await page.route("**/api/teams", (route) =>
    route.fulfill({
      json: { teams: [{ id: "t1", name: "acme" }], activeTeamId: "t1" },
    }),
  );
  await page.route("**/api/teams/*/members", (route) =>
    route.fulfill({
      json: [{ userId: "u1", email: "ada@example.com", role: "owner" }],
    }),
  );
  await page.route("**/api/teams/*/groups", (route) =>
    route.fulfill({ status: 404, json: { error: "not found" } }),
  );
  await open(page);
  const modal = await openShare(page);

  await expect(modal.getByTestId("share-roster-unread")).toHaveCount(0);
  await expect(modal.getByRole("option", { name: "ada@example.com" })).toHaveCount(1);
});

// Same bug as the lists above, and the claim this screen makes
// is about the user's own saved work.
test("a workflow list that will not load never reads as an account with none", async ({
  page,
}) => {
  await page.route("**/api/workflows", async (route) => {
    if (route.request().method() !== "GET") {
      await route.fallback();
      return;
    }
    await route.fulfill({ status: 500, json: { error: "boom" } });
  });
  await open(page);
  await page.getByRole("button", { name: "Workflow menu" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "Workflows", exact: true })
    .click();
  const modal = page.locator(".ws-panel");
  await expect(modal).toBeVisible();
  await expect(modal.getByTestId("workflows-unread")).toBeVisible();
  await expect(modal.locator(".ws-empty-title")).toHaveCount(0);
  // The sentence is about the request, not about what the user has built.
  await expect(modal.getByTestId("workflows-unread")).toContainText(
    "That's a loading error",
  );
});
