import { expect, test, type Page } from "@playwright/test";

// One age in the list and on the run page, a step name that stays readable, and what the
// Outputs tab says to whom. The API is mocked.

const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
const RUN_ID = "details-run";
const STEP = "approve-the-production-rollout-of-the-billing-service";

async function mock(page: Page, run: Record<string, unknown>, manage = true) {
  const detail = { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [], ...run };
  await page.route(
    (u) => u.pathname.startsWith("/api/"),
    (route) => {
      const path = new URL(route.request().url()).pathname;
      if (path === "/api/runs") return route.fulfill({ json: [detail] });
      if (path === "/api/runs/adopted") return route.fulfill({ json: [] });
      if (path === "/api/runs/" + RUN_ID) return route.fulfill({ json: detail });
      if (path === "/api/teams")
        return route.fulfill({
          json: { activeTeamId: "t1", teams: [{ id: "t1", name: "ops", can: { create: true, write: true, run: true, delete: true, manage } }] },
        });
      return route.fallback();
    },
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
}

for (const [name, times, verb] of [
  // 1.6 days: rounding down and rounding to nearest disagree.
  ["started", { createdAt: ago(200_000), startedAt: ago(138_240) }, "started"],
  ["not started", { createdAt: ago(138_240), phase: "QUEUED" }, "created"],
] as const) {
  test(`a ${name} run is the same age in the list and on its page`, async ({ page }) => {
    await mock(page, times);
    await page.goto("/runs");
    const listed = await page.locator(".exec-row .exec-when").first().innerText();
    await page.goto(`/runs/${RUN_ID}`);
    await expect(page.locator(".rp-started")).toHaveText(`${verb} ${listed}`);
  });
}

test("a waiting step keeps a readable name beside its badges", async ({ page }) => {
  await page.setViewportSize({ width: 1366, height: 800 });
  await mock(page, {
    phase: "RUNNING",
    startedAt: ago(4000),
    nodes: [{ id: "n1", name: STEP, type: "Suspend", phase: "RUNNING", startedAt: ago(4000) }],
  });
  await page.goto(`/runs/${RUN_ID}`);
  const name = page.locator(".rp-step-name", { hasText: STEP });
  await expect(name).toHaveAttribute("title", STEP);
  // The width of twelve characters in the name's own font.
  const short = await name.evaluate((el) => {
    const probe = document.createElement("span");
    probe.style.cssText = "position:absolute;width:12ch";
    el.parentElement!.appendChild(probe);
    const min = probe.getBoundingClientRect().width;
    probe.remove();
    return min - el.getBoundingClientRect().width;
  });
  expect(short).toBeLessThanOrEqual(1);
});

for (const manage of [true, false]) {
  test(`artifact setup advice is ${manage ? "under Setup for a cluster manager" : "not shown to others"}`, async ({ page }) => {
    await mock(page, { artifacts: [{ name: "r.html", bucket: "b", key: "r.html" }], artifactsState: "disabled" }, manage);
    const teams = page.waitForResponse("**/api/teams");
    await page.goto(`/runs/${RUN_ID}?tab=outputs`);
    await teams;
    await expect(page.locator(".run-artifact-scope")).toBeVisible();
    const note = page.locator(".run-artifact-note");
    if (!manage) return expect(note).toHaveCount(0);
    await expect(note).toBeHidden();
    await page.locator("summary", { hasText: "Setup" }).click();
    await expect(note).toBeVisible();
  });
}
