// What the settings panes say to somebody who is not an instance admin, and where their errors land.
import { test, expect, type Locator, type Page } from "@playwright/test";
import { asNewOwner } from "./authed";

test.beforeEach(async ({ page }) => {
  await asNewOwner(page.context(), page, "Panes");
});

// Under the heading: the alert is the next thing after it, and it holds focus.
async function underHeading(alert: Locator, heading: string) {
  await expect(alert).toBeFocused();
  expect(await alert.evaluate((el) => el.previousElementSibling?.textContent?.trim())).toBe(heading);
}

test("Security always has the Two-factor heading, and no way into Setup", async ({ page }) => {
  await page.goto("/settings/security");
  const pane = page.getByRole("region", { name: "Security" });
  await expect(pane.getByRole("heading", { name: "Two-factor" })).toBeVisible();
  await expect(pane.getByRole("link", { name: "Open Setup" })).toHaveCount(0);
});

test("Sign-in keeps the server steps closed", async ({ page }) => {
  await page.route("**/api/teams/*/sso", (route) =>
    route.fulfill({ json: { domain: "", adminSubject: "", verified: false, enforced: false, providers: [] } }),
  );
  await page.goto("/settings/signin");
  const steps = page.locator(".team-pane details");
  await expect(steps.locator("summary")).toBeVisible();
  await expect(steps).not.toHaveAttribute("open");
});

test("Git keeps the server steps closed and the token link outside them", async ({ page }) => {
  await page.route("**/api/git/status", (route) => route.fulfill({ json: { configured: false } }));
  await page.goto("/settings/git");
  const note = page.getByTestId("git-not-configured");
  await expect(note.locator("details")).not.toHaveAttribute("open");
  await expect(note.getByRole("link", { name: "Pushing with a token" })).toBeVisible();
});

const machine = (id: string, name: string) => ({
  id,
  name,
  status: "offline",
  ownerEmail: "someone@dagweave.test",
  connectorVersion: "v1.0.0",
  lastSeenAt: new Date().toISOString(),
});

for (const { list, action, heading } of [
  { list: "your-machines", action: "Remove", heading: "Your machines" },
  { list: "everyones-machines", action: "Revoke", heading: "Everyone's machines" },
]) {
  test(`a failed ${action} of a machine shows under ${heading}`, async ({ page }) => {
    await page.route("**/api/machines", (route) =>
      route.fulfill({ json: { mine: [machine("m1", "laptop")], everyone: [machine("m2", "desktop")] } }),
    );
    await page.route("**/api/machines/*", (route) => route.fulfill({ status: 500, json: { error: "refused" } }));
    await page.goto("/settings/clusters");
    const section = page.getByTestId(list);
    const alert = section.getByRole("alert");
    // Twice: the same words a second time take focus again.
    for (let i = 0; i < 2; i++) {
      await section.getByRole("button", { name: action }).click();
      await page.getByRole("alertdialog").getByRole("button", { name: action }).click();
      await expect(page.getByRole("alertdialog")).toHaveCount(0);
      await underHeading(alert, heading);
    }
  });
}

async function liveObjects(page: Page) {
  await page.route("**/api/connectors", (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    return route.fulfill({
      json: [
        {
          id: "conn-1",
          name: "prod-eu",
          status: "online",
          servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
        },
      ],
    });
  });
}

test("Live objects shows a failed read under its heading", async ({ page }) => {
  await liveObjects(page);
  await page.route("**/api/cluster/resources", (route) => route.fulfill({ status: 500, json: { error: "refused" } }));
  await page.goto("/settings/clusters/live");
  await underHeading(page.getByRole("region", { name: "Resources" }).getByRole("alert"), "ResourcesRefresh");
});

test("Live objects shows a failed delete under its heading", async ({ page }) => {
  await liveObjects(page);
  await page.route("**/api/cluster/resources", (route) =>
    route.request().method() === "DELETE"
      ? route.fulfill({ status: 500, json: { error: "refused" } })
      : route.fulfill({ json: { items: [{ kind: "WorkflowTemplate", name: "build" }], truncated: false, clusterTemplatesListed: true } }),
  );
  await page.goto("/settings/clusters/live");
  const pane = page.getByRole("region", { name: "Resources" });
  await pane.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await underHeading(pane.getByRole("alert"), "ResourcesRefresh");
});
