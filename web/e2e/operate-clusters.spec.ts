// Settings, Clusters: a sign-in that did not finish says what to do, and a connected cluster
// says how its key is replaced.
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

const now = new Date().toISOString();
const old = new Date(Date.now() - 10 * 60_000).toISOString();
const pending = { id: "m-1", name: "laptop", status: "pending", createdAt: old, ownerUserId: "u-me" };
const theirs = { ...pending, id: "m-2", name: "other", ownerUserId: "u-joe", ownerEmail: "joe@example.com" };
const fresh = { ...pending, id: "m-3", name: "desktop", createdAt: now };

const cluster = { id: "c-1", name: "prod", status: "online", lastSeenAt: now, createdAt: old };
const CLUSTERS = [
  cluster,
  { ...cluster, id: "c-2", name: "edge-connector", status: "offline" },
  { ...cluster, id: "c-3", name: "in-cluster", bundled: true },
  { ...cluster, id: "c-4", name: "waiting", status: "pending" },
];

async function open(page: Page, machines: Record<string, unknown>) {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route((url) => url.pathname === "/api/machines", (route) => route.fulfill({ json: machines }));
  await page.route((url) => url.pathname === "/api/connectors", (route) => route.fulfill({ json: CLUSTERS }));
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Clusters");
  await expect(page.locator(".modal.mid")).toBeVisible();
}

test("a machine whose sign-in did not finish says what to do", async ({ page }) => {
  await open(page, { mine: [pending, fresh], everyone: [pending, theirs, fresh] });
  const mine = page.getByTestId("your-machines").locator(".machine-item");
  await expect(mine.filter({ hasText: "laptop" })).toContainText(
    "Sign-in did not finish. Run dagweave login again on this machine, then remove this row.",
  );
  await expect(mine.filter({ hasText: "desktop" })).toContainText("Waiting for sign-in to finish.");
  await expect(mine.filter({ hasText: "laptop" })).not.toContainText("—");
  const everyone = page.getByTestId("everyones-machines").locator(".machine-item");
  await expect(everyone.filter({ hasText: "joe@example.com" })).toContainText(
    "Sign-in did not finish. Its owner can run dagweave login again.",
  );
});

test("a connected cluster says how to replace its key and does not make a new token", async ({ page }) => {
  await open(page, { mine: [] });
  const row = (name: string) =>
    page.locator(".connector-item").filter({ has: page.locator(".conn-name", { hasText: name }) });
  const toggle = row("prod").getByRole("button", { name: "Replace key" });
  await expect(toggle).toHaveAttribute("aria-expanded", "false");
  await toggle.click();
  await expect(toggle).toHaveAttribute("aria-expanded", "true");
  await expect(row("prod")).toContainText("There is no way to replace the key in place.");
  await expect(row("prod")).toContainText("kubectl -n connector-system delete secret prod-connector-identity");
  await expect(row("prod").getByRole("button", { name: "Copy command" })).toBeVisible();
  await expect(row("prod").getByRole("button", { name: "New token" })).toHaveCount(0);
  // The connector chart does not repeat "connector" in a release name that has it.
  await row("edge-connector").getByRole("button", { name: "Replace key" }).click();
  await expect(row("edge-connector")).toContainText("delete secret edge-connector-identity");
  await expect(row("in-cluster").getByRole("button", { name: "Replace key" })).toHaveCount(0);
  await expect(row("waiting").getByRole("button", { name: "Replace key" })).toHaveCount(0);
});
