import { test, expect } from "@playwright/test";

// The failure badge sits inside the Runs button's right edge. At 99+ it must still
// leave the word Runs clear, at a narrow and a wide window.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();

// 640 is the last width of the phone layout (max-width: 640px), 768 the tablet.
const SIZES = [
  { width: 390, height: 844 },
  { width: 640, height: 800 },
  { width: 768, height: 1024 },
  { width: 1024, height: 800 },
  { width: 1440, height: 900 },
];

for (const size of SIZES) {
  for (const count of [1, 42, 150]) {
    test(`the ${count} badge clears the Runs label at ${size.width}px`, async ({ page }) => {
      await page.setViewportSize(size);
      await page.route(
        (url) => url.pathname === "/api/metrics/workflows",
        (route) =>
          route.fulfill({
            json: {
              since: SINCE,
              days: 30,
              bucketSeconds: 86400,
              workflows: [
                {
                  workflowId: "wf",
                  workflowName: "wf",
                  total: count,
                  succeeded: 0,
                  failed: count,
                  errored: 0,
                  running: 0,
                  queued: 0,
                  successRate: 0,
                  runtimeP50Sec: 0,
                  runtimeP95Sec: 0,
                  runtimeSamples: 0,
                  failedRuntimeP50Sec: 0,
                  failedRuntimeSamples: 0,
                  recentTerminal: 0,
                  recentFailed: 0,
                  priorTerminal: 0,
                  priorFailed: 0,
                },
              ],
            },
          }),
      );
      await page.route(
        (url) => url.pathname === "/api/runs",
        (route) => route.fulfill({ json: [] }),
      );
      await page.addInitScript(() => {
        localStorage.setItem("dagweave:onboarded:v1", "1");
        localStorage.removeItem("dagweave:draft:v1");
      });
      await page.goto("/");
      // The phone layout hides the name input, so wait on the bar's own Runs button.
      await expect(page.locator(".tb-runs")).toBeVisible();
      const pill = page.locator(".tb-runs-badge-pill");
      await expect(pill).toHaveText(count > 99 ? "99+" : String(count));

      // The label's own box: the button's text node, not the button.
      const label = await page.locator(".tb-runs").evaluate((el) => {
        const text = [...el.childNodes].find((n) => n.nodeType === Node.TEXT_NODE && n.textContent?.trim());
        const range = document.createRange();
        range.selectNodeContents(text!);
        const r = range.getBoundingClientRect();
        return { left: r.left, right: r.right, top: r.top, bottom: r.bottom };
      });
      const box = (await pill.boundingBox())!;
      await page.screenshot({
        path: `test-results/runs-badge-${count}-${size.width}.png`,
        clip: { x: Math.max(0, box.x - 160), y: 0, width: 260, height: 60 },
      });
      expect(box.x, "pill starts right of the label").toBeGreaterThanOrEqual(label.right);
    });
  }
}
