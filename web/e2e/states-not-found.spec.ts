import { test, expect } from "@playwright/test";
import { VIEWPORTS, noHorizontalScroll, setTheme } from "./states-helpers";

// F15: a path with no page is a real 404 with a way back, not a blank editor.

test.beforeEach(() => test.setTimeout(45_000));

// The card sits in the middle of the area under the topbar, both ways, within 2px.
async function expectCentred(page: import("@playwright/test").Page, vp: { width: number; height: number }) {
  const box = (await page.locator(".state-card").boundingBox())!;
  expect(Math.abs(box.x + box.width / 2 - vp.width / 2)).toBeLessThanOrEqual(2);
  // The card sits under every bar the page draws: the global header, and the editor bar when there is one.
  // A fixed state page covers the editor bar, so it only has the global header above it.
  const top = await page.evaluate(() => {
    const bars = document.querySelector(".state-overlay.fixed") ? ".topbar" : ".topbar, .editorbar";
    return Math.max(0, ...[...document.querySelectorAll(bars)].map((b) => b.getBoundingClientRect().bottom));
  });
  expect(Math.abs(box.y + box.height / 2 - (top + (vp.height - top) / 2))).toBeLessThanOrEqual(2);
  expect(await page.locator(".state-card").evaluate((e) => getComputedStyle(e).borderTopWidth)).toBe("1px");
}

for (const vp of VIEWPORTS) {
  test(`an unknown path is a 404 with a way back (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    const res = await page.goto("/no/such/page");
    expect(res?.status()).toBe(404);
    await expect(page.getByRole("heading", { level: 1 })).toBeVisible();
    await expect(page).toHaveTitle(/Page not found/);
    const back = page.getByRole("link", { name: "Back to editor" });
    await expect(back).toHaveAttribute("href", "/");
    await expectCentred(page, vp);
    await noHorizontalScroll(page);
    await setTheme(page, "dark");
    await expect(back).toBeVisible();
  });
}

test("the card fits a 390px phone", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/no/such/page");
  const box = (await page.locator(".state-card").boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(16);
  expect(box.x + box.width).toBeLessThanOrEqual(390 - 16);
  await noHorizontalScroll(page);
});

for (const vp of VIEWPORTS) {
  test(`an unknown workflow shows a card, keeps the draft, and clears on opening another (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    const puts: string[] = [];
    page.on("request", (r) => {
      if (r.method() !== "GET" && /\/api\/workflows/.test(r.url())) puts.push(r.method() + r.url());
    });
    await page.goto("/workflows/does-not-exist");
    const h1 = page.getByRole("heading", { level: 1 });
    await expect(h1).toBeVisible();
    await expect(h1).toBeFocused();
    await expect(page.getByRole("button", { name: "Back to editor" })).toBeVisible();
    await expect(page.getByRole("button", { name: "Open workflows" })).toBeVisible();
    await expectCentred(page, vp);
    await expect(page.getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Test", exact: true })).toHaveCount(0);
    await noHorizontalScroll(page);
    await page.getByRole("button", { name: "Back to editor" }).click({ timeout: 8000 });
    await expect(h1).toHaveCount(0);
    expect(puts).toEqual([]);
  });
}

test("an unknown workflow url still answers 200 and loads the app", async ({ page }) => {
  const res = await page.goto("/workflows/does-not-exist");
  expect(res?.status()).toBe(200);
});

for (const vp of VIEWPORTS) {
  test(`an unknown run shows a card with a way to the runs list (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.route(/\/api\/runs\/abc$/, (r) =>
      r.fulfill({ status: 404, contentType: "application/json", body: '{"error":"not found"}' }),
    );
    await page.goto("/runs/abc");
    const h1 = page.getByRole("heading", { level: 1 });
    await expect(h1).toHaveText("We couldn't find that run");
    await expect(h1).toBeFocused();
    await expect(page.getByText("Start your workflow")).toBeHidden();
    // Run and Test would point at nothing on this page.
    await expect(page.getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "Test", exact: true })).toHaveCount(0);
    await expectCentred(page, vp);
    await noHorizontalScroll(page);
    await page.getByRole("button", { name: "Back to runs" }).click();
    await expect(page).toHaveURL(/\/runs$/);
    await expect(page.getByRole("heading", { name: "Runs", exact: true })).toBeVisible();
  });
}

test("the unknown-workflow card takes Run and Test off the topbar", async ({ page }) => {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.route(/\/api\/workflows\/abc$/, (r) =>
    r.fulfill({ status: 404, contentType: "application/json", body: '{"error":"not found"}' }),
  );
  await page.goto("/workflows/abc");
  await expect(page.getByRole("heading", { level: 1 })).toHaveText("We couldn't find that workflow");
  await expect(page.locator(".editorbar").getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
  await expect(page.locator(".editorbar").getByRole("button", { name: "Test", exact: true })).toHaveCount(0);
  await page.getByRole("button", { name: "Back to editor" }).click();
  await expect(page.locator(".editorbar").getByRole("button", { name: "Run", exact: true })).toBeVisible();
});
