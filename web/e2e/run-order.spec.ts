import { expect, test, type Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

const ID = "run-order";

async function open(page: Page, extra: Record<string, unknown>) {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.route("**/api/runs/" + ID, (route) =>
    route.fulfill({
      json: { id: ID, workflowId: "wf1", workflowName: "order", connectorId: "c1", phase: "RUNNING", ...extra },
    }),
  );
  await mockRunLogs(page, ID, () => "INFO a line");
  await page.goto("/runs/" + ID);
}

test("the waiting banner names what approving lets run", async ({ page }) => {
  await open(page, {
    startedAt: new Date(Date.now() - 60_000).toISOString(),
    awaitingStep: "approve",
    afterApproval: ["deploy", "smoke", "notify", "tidy"],
    nodes: [{ id: "a", name: "approve", type: "Suspend", phase: "RUNNING" }],
  });
  await expect(page.locator(".rp-strip")).toContainText("After approval: deploy, smoke, notify and 1 more.");
});

test("run order is start time, then dependencies, then name", async ({ page }) => {
  const at = new Date(Date.now() - 60_000).toISOString();
  await open(page, {
    startedAt: at,
    nodes: [
      { id: "z", name: "zeta", phase: "RUNNING", startedAt: at, children: ["p"] },
      { id: "a", name: "alpha", phase: "RUNNING", startedAt: at },
      { id: "q", name: "aardvark", phase: "PENDING" },
      { id: "p", name: "pack", phase: "PENDING", children: ["q"] },
    ],
  });
  await expect(page.locator(".rp-step-name")).toHaveText(["All steps", "alpha", "zeta", "pack", "aardvark"]);
  await page.goto("/runs/" + ID + "?tab=overview");
  await expect(page.locator(".rtl-name")).toHaveText(["alpha", "zeta", "pack", "aardvark"]);
});

// Short steps at the end of a long run are all drawn against the right edge, and keep their start order.
test("the Overview run order matches the Steps list when the bars crowd one edge", async ({ page }) => {
  const at = (s: number) => new Date(Date.now() - 3600_000 + s * 1000).toISOString();
  const step = (name: string, s: number) => ({ id: "id-" + name, name, phase: "SUCCEEDED", startedAt: at(s), finishedAt: at(s + 1) });
  await open(page, {
    phase: "SUCCEEDED",
    startedAt: at(0),
    finishedAt: at(3600),
    nodes: [step("apple", 3597), step("lint", 3590), step("unit", 3595)],
  });
  await expect(page.locator(".rp-step-name")).toHaveText(["All steps", "lint", "unit", "apple"]);
  await page.goto("/runs/" + ID + "?tab=overview");
  await expect(page.locator(".rtl-name")).toHaveText(["lint", "unit", "apple"]);
});
