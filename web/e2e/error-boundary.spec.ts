import { test, expect } from "@playwright/test";

// Where a render throw stops. Without a boundary of its own, React unwinds to
// Next's root and one bad response replaces the whole editor with
// "This page couldn't load", indistinguishable from a tab that died.

const runId = "boundary-run";

// The placement here has no skipped array, which PlacementLine maps over
// unguarded. An object where a string was promised throws in React itself, so
// this case tests where a throw stops and does not depend on the next guard
// to be added.
const throwingRun = {
  id: runId,
  workflowId: "wf",
  connectorId: "c1",
  phase: "SUCCEEDED",
  message: {},
  nodes: [{ id: "n1", name: {}, phase: "FAILED" }],
};

test("a run view that throws is contained, and the editor behind it stands", async ({
  page,
}) => {
  await page.route(`**/api/runs/${runId}`, (route) => route.fulfill({ json: throwingRun }));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });

  await page.goto(`/runs/${runId}`);

  await expect(page.locator(".modal.code .modal-error")).toContainText(
    "The run view couldn't be shown. The rest of the editor still works.",
  );

  // What "unaffected" has to mean: the top bar and the canvas are still mounted.
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".canvas-wrap .react-flow")).toBeVisible();

  // And it is dismissable, not a dead overlay parked over the canvas.
  await page.locator(".modal.code").getByRole("button", { name: "Close" }).click();
  await expect(page.locator(".modal.code")).toHaveCount(0);
});
