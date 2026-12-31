// Settings, Clusters keeps a person's own Dagweave Local apart from the team's
// clusters, and gives owners and admins a list of everyone's machines to revoke.
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "./support/header";

const now = new Date().toISOString();
const MINE = {
  id: "m-1",
  name: "tims-macbook",
  status: "online",
  version: "v0.9.0",
  lastSeenAt: now,
  createdAt: now,
  ownerUserId: "u-tim",
};
const THEIRS = { ...MINE, id: "m-2", name: "joes-thinkpad", status: "offline", ownerUserId: "u-joe", ownerEmail: "joe@example.com" };

async function open(page: Page, machines: Record<string, unknown>) {
  const deleted: string[] = [];
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.route(
    (url) => url.pathname === "/api/machines",
    (route) => route.fulfill({ json: machines }),
  );
  await page.route(
    (url) => url.pathname.startsWith("/api/machines/"),
    async (route) => {
      deleted.push(new URL(route.request().url()).pathname);
      await route.fulfill({ status: 204, body: "" });
    },
  );
  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  await openHeaderItem(page, "Clusters");
  await expect(page.locator(".modal.mid")).toBeVisible();
  return deleted;
}

test("your machines are listed apart from the team's clusters, and removing one asks first", async ({ page }) => {
  const deleted = await open(page, { mine: [MINE] });
  const mine = page.getByTestId("your-machines");
  await expect(mine.getByRole("heading", { name: "Your machines" })).toBeVisible();
  const row = mine.locator(".machine-item");
  await expect(row).toHaveCount(1);
  await expect(row).toContainText("tims-macbook");
  await expect(row).toContainText("v0.9.0");
  await expect(row).toContainText("ONLINE");
  await expect(page.getByRole("heading", { name: "Team clusters" })).toBeVisible();
  // A member is not shown anyone else's machines.
  await expect(page.getByTestId("everyones-machines")).toHaveCount(0);

  await row.getByRole("button", { name: "Remove" }).click();
  expect(deleted).toEqual([]);
  const dialog = page.getByRole("alertdialog").filter({ hasText: "Remove tims-macbook?" });
  await expect(dialog).toBeVisible();
  await expect(dialog).toContainText(
    "you can reconnect it with dagweave login only while your role in this team lets you run workflows.",
  );
  await dialog.getByRole("button", { name: "Remove" }).click();
  await expect.poll(() => deleted).toEqual(["/api/machines/m-1"]);
});

test("an owner sees everyone's machines with whose they are, and revoking asks first", async ({ page }) => {
  const deleted = await open(page, { mine: [MINE], everyone: [MINE, THEIRS] });
  const everyone = page.getByTestId("everyones-machines");
  await expect(everyone.getByRole("heading", { name: "Everyone's machines" })).toBeVisible();
  await expect(everyone.locator(".machine-item")).toHaveCount(2);
  const joe = everyone.locator(".machine-item", { hasText: "joes-thinkpad" });
  await expect(joe).toContainText("joe@example.com");
  // An idle laptop is not painted as a failure.
  await expect(joe.locator(".row-state-bad")).toHaveCount(0);

  await joe.getByRole("button", { name: "Revoke" }).click();
  const dialog = page.getByRole("alertdialog").filter({ hasText: "Revoke joes-thinkpad for joe@example.com?" });
  await expect(dialog).toContainText(
    "its owner can reconnect it with dagweave login only while their role in this team lets them run workflows.",
  );
  await dialog.getByRole("button", { name: "Revoke" }).click();
  await expect.poll(() => deleted).toEqual(["/api/machines/m-2"]);
});

test("with no machines, it says how to connect one", async ({ page }) => {
  await open(page, { mine: [] });
  const empty = page.getByTestId("machines-empty");
  await expect(empty).toContainText("Install Dagweave Local, then run dagweave login");
  await expect(empty.getByRole("link", { name: "How to install Dagweave Local" })).toHaveAttribute(
    "href",
    "https://docs.dagweave.com/local/",
  );
});

// Each row opens the Runs list cut to that machine.
test("a machine's row opens its runs", async ({ page }) => {
  await open(page, { mine: [MINE] });
  const row = page.getByTestId("your-machines").locator(".machine-item");
  await row.getByRole("button", { name: "Runs" }).click();
  await expect(page).toHaveURL(/\/runs\?connector=m-1$/);
  await expect(page.locator(".exec-filter-chip")).toContainText("Runs on tims-macbook");
});
