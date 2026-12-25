import { test, expect, type Page } from "@playwright/test";

// A dialog never shows a raw HTTP status. Where the instance can't do the thing, it says
// what the feature needs.

test.beforeEach(async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
});

const RAW = /\b(40\d|50\d)\b|Not Found|Internal Server Error|Bad Gateway/i;

async function openShare(page: Page) {
  const name = `share-${Date.now()}`;
  const res = await page.request.post("/api/workflows", {
    data: { name, nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  expect(res.ok()).toBe(true);
  await page.goto("/");
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  const row = page.locator(".ws-item").filter({ hasText: name });
  await row.getByRole("button", { name: `Actions for ${name}` }).click();
  await page.getByRole("menuitem", { name: "Share", exact: true }).click();
}

test("Share on an instance with no teams says what it needs, not 404 Not Found", async ({ page }) => {
  await page.route(/\/api\/workflow\/[^/]+\/grants/, (route) =>
    route.fulfill({ status: 404, contentType: "text/plain", body: "404 page not found\n" }),
  );
  await openShare(page);
  const note = page.getByTestId("share-unavailable");
  await expect(note).toBeVisible();
  await expect(note).toContainText("Sharing needs teams");
  await expect(page.locator(".modal-backdrop .modal")).not.toContainText(RAW);
});

test("a server error in Share is a sentence, not a status line", async ({ page }) => {
  await page.route(/\/api\/workflow\/[^/]+\/grants/, (route) =>
    route.fulfill({ status: 500, contentType: "text/plain", body: "" }),
  );
  await openShare(page);
  const modal = page.locator(".modal-backdrop .modal");
  await expect(modal).toBeVisible();
  await expect(modal).toContainText(/server|try again/i);
  await expect(modal).not.toContainText(RAW);
});
