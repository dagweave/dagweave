import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// The run page below 800px is one column that scrolls: the log pane keeps a readable height, the
// failed-step strip names the step in full, and there is no desktop-only note. The API is mocked.

const RUN_ID = "run-page-narrow";
const STEP = "unit-tests-1";
const LOG = Array.from({ length: 160 }, (_, i) =>
  i === 59 ? "10:00:59 ERROR row 60 failed validation" : "10:00:" + String(i % 60).padStart(2, "0") + " INFO processed batch " + i,
).join("\n");

async function open(page: Page) {
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "ci-pipeline",
        connectorId: "c1",
        phase: "FAILED",
        nodes: [
          { id: "pod-1", name: "package", phase: "SUCCEEDED" },
          { id: "pod-2", name: STEP, phase: "FAILED" },
          { id: "pod-3", name: "build", phase: "PENDING" },
        ],
      },
    }),
  );
  await page.route("**/api/runs/" + RUN_ID + "/rerun", (route) => route.fulfill({ json: { runId: "next-run" } }));
  await mockRunLogs(page, RUN_ID, () => LOG);
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-pane")).toBeVisible();
}

test.describe("390px", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("the log pane is readable and scrolls, and the page has no desktop note", async ({ page }) => {
    await open(page);
    await expect(page.locator(".rp-desktop-note")).toHaveCount(0);
    const pane = page.locator(".rp-pane");
    const box = await pane.boundingBox();
    expect(box!.height).toBeGreaterThanOrEqual(300);
    expect(await pane.evaluate((el) => el.scrollHeight > el.clientHeight)).toBe(true);
    await page.locator(".rp").evaluate((el) => {
      el.scrollTop = el.scrollHeight;
    });
    await expect(pane).toBeInViewport();
  });

  test("the failed-step strip shows the whole step name with its buttons on screen", async ({ page }) => {
    await open(page);
    const text = page.locator("#rp-strip-text");
    await expect(text).toContainText(STEP);
    expect(await text.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
    for (const name of ["Jump to first error", "Compare with last success"]) {
      const b = page.getByRole("button", { name }).or(page.getByRole("link", { name }));
      await expect(b.first()).toBeInViewport();
      expect((await b.first().boundingBox())!.height).toBeGreaterThanOrEqual(44);
    }
  });

  test("the log toolbar keeps search on its own row and the toggles on one scrolling row", async ({ page }) => {
    await open(page);
    const [errors, search] = await Promise.all([
      page.getByRole("button", { name: "Errors only" }).boundingBox(),
      page.getByRole("searchbox", { name: "Search the log" }).boundingBox(),
    ]);
    expect(errors!.y).toBeGreaterThan(search!.y);
    await expect(page.getByRole("button", { name: "Keyboard shortcuts" })).toBeHidden();
    const row = page.locator(".rp-tools-row").nth(1);
    expect(await row.evaluate((el) => getComputedStyle(el).flexWrap)).toBe("nowrap");
  });

  test("Jump to first error brings the log pane into view", async ({ page }) => {
    await open(page);
    await page.locator(".rp").evaluate((el) => {
      el.scrollTop = 0;
    });
    await page.getByRole("button", { name: "Jump to first error" }).click();
    await expect(page.locator(".rp-pane")).toBeInViewport();
  });

  test("the Started a new run toast fits the screen", async ({ page }) => {
    await open(page);
    await page.getByRole("button", { name: "Re-run", exact: true }).click();
    await page.getByRole("dialog", { name: "Re-run" }).getByRole("button", { name: /^Re-run/ }).last().click();
    const toast = page.getByRole("status").filter({ hasText: "Started a new run" });
    await expect(toast).toBeVisible();
    const box = (await toast.boundingBox())!;
    expect(box.x).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
    await expect(toast.getByRole("button", { name: "Dismiss" })).toBeInViewport();
  });
});

test.describe("1366px", () => {
  test.use({ viewport: { width: 1366, height: 768 } });

  test("the desktop layout is kept: steps beside the log, the pane fills its column", async ({ page }) => {
    await open(page);
    await expect(page.locator(".rp-desktop-note")).toHaveCount(0);
    const [steps, pane] = await Promise.all([page.locator(".rp-steps").boundingBox(), page.locator(".rp-pane").boundingBox()]);
    expect(pane!.x).toBeGreaterThanOrEqual(steps!.x + steps!.width);
    expect(pane!.height).toBeGreaterThanOrEqual(300);
    await expect(page.locator(".rp-pane")).toBeInViewport();
  });
});
