// Reaching a cluster is its own permission in the authorization model:
// api/grants.go takes objType=connector, so the share modal must offer it
// for a cluster as well as for a workflow. This covers that path.
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

const CONNECTOR = { id: "conn-1", name: "prod-eu-west", status: "online", lastSeenAt: new Date().toISOString() };

async function open(page: Page, connector: Record<string, unknown> = CONNECTOR) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route("**/api/connectors", async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    await route.fulfill({ json: [connector] });
  });
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Clusters");
  await expect(page.locator(".modal.mid")).toBeVisible();
}

test("a connector can be shared, and it asks the connector's own grants route", async ({ page }) => {
  // The assertion that matters: workflow grants and connector grants are separate
  // routes, and this screen must ask for the second one.
  const asked: string[] = [];
  await page.route("**/api/*/*/grants", async (route) => {
    asked.push(new URL(route.request().url()).pathname);
    await route.fulfill({ json: [] });
  });
  await open(page);

  await page.locator(".connector-item").getByRole("button", { name: "Share", exact: true }).click();
  await expect(page.locator(".modal.code").filter({ hasText: "Share ·" })).toBeVisible();
  await expect(page.locator(".modal.code")).toContainText(CONNECTOR.name);
  expect(asked).toContain(`/api/connector/${CONNECTOR.id}/grants`);
  expect(asked.some((p) => p.startsWith("/api/workflow/"))).toBe(false);
  // Can edit takes in Can delete, so it comes last.
  await expect(page.locator(".modal.code select").last().locator("option")).toHaveText(["Can view", "Can delete", "Can edit"]);
});

test("a pending connector offers no Share, because nothing reaches it yet", async ({ page }) => {
  await open(page, { ...CONNECTOR, status: "pending", lastSeenAt: null });
  await expect(
    page.locator(".connector-item").getByRole("button", { name: "Share", exact: true }),
  ).toHaveCount(0);
});
