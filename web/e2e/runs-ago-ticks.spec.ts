import { test, expect } from "@playwright/test";

// "3m ago" has to keep counting on its own. Here every poll after the first fails,
// so nothing new ever arrives, and the row must still age.

test("a run's age keeps counting when polls bring nothing new", async ({ page }) => {
  await page.clock.install();
  const started = new Date(Date.now() - 170_000).toISOString();
  let calls = 0;
  await page.route(
    (url) => url.pathname.startsWith("/api/"),
    async (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/runs") {
        if (calls++ > 0) return route.fulfill({ status: 503, json: { error: "try again" } });
        return route.fulfill({
          json: [
            {
              id: "run01xx",
              workflowId: "nightly-etl",
              workflowName: "nightly-etl",
              connectorId: "c1",
              source: "cron",
              phase: "SUCCEEDED",
              createdAt: started,
              startedAt: started,
              finishedAt: started,
            },
          ],
        });
      }
      if (path === "/api/runs/adopted") return route.fulfill({ json: [] });
      if (path === "/api/connectors") return route.fulfill({ json: [{ id: "c1", name: "prod", status: "online" }] });
      return route.fallback();
    },
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/runs");
  const when = page.locator(".exec-row .exec-when").first();
  await expect(when).toHaveText("2m ago");
  await page.clock.runFor(125_000);
  await expect(when).toHaveText("4m ago");
});
