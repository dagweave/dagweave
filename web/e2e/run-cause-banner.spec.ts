import { test, expect, type Page } from "@playwright/test";
import { rangeBody } from "./run-log-mock";

// The red banner on a failed run. Argo reports the workflow's own root node as
// FAILED beside the pod that actually failed, and that root is named after the run
// instance, so taking the first FAILED node in the list would make the banner name
// the whole run back at itself. The step list below it is unaffected, which is why
// this is easy to miss: the banner is the first thing the eye lands on when a run
// goes red.

const RUN_ID = "ffc7f5e8e61ef3e83a9e48191d6b22ba";
const ROOT = "ci-logs-probe-vet-fails-on-pur-ffc7f5e8";

type Node = { id: string; name: string; phase: string; message?: string };

async function openRun(page: Page, over: { message?: string; nodes: Node[] }, query = "") {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        connectorId: "c1",
        phase: "FAILED",
        ...over,
      },
    }),
  );
  await page.route("**/api/runs/*/nodes/*/log-range**", (route) =>
    route.fulfill({ json: rangeBody("pod-vet", "vet: exit 1", {}) }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}${query}`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".phase-badge")).toContainText("Failed");
  return modal;
}

// The root node carries Argo's own "created" as its message, which is how the
// banner ended up reading "Run failed at step <the run> / created".
const FANOUT: Node[] = [
  { id: ROOT, name: ROOT, phase: "FAILED", message: "created" },
  { id: "pod-vet", name: "go-vet", phase: "FAILED", message: "exit code 1" },
  { id: "pod-lint", name: "go-lint", phase: "FAILED", message: "exit code 2" },
];

test("the banner names the step that failed, not the run it belongs to", async ({ page }) => {
  const modal = await openRun(page, { nodes: FANOUT });

  const banner = modal.locator(".rp-strip-text");
  await expect(banner).toContainText("go-vet failed");
  await expect(banner).not.toContainText(ROOT);
  await expect(banner).toContainText("exit code 1");
});

test("the failing step's logs open by themselves", async ({ page }) => {
  const modal = await openRun(page, { nodes: FANOUT });

  // The step list never held the root, so the old banner's node had no row to open.
  await expect(modal.locator(".rp-step")).toHaveCount(3); // All steps, go-vet, go-lint
  await expect(modal.locator(".rp-step").filter({ hasText: "go-vet" })).toHaveAttribute("aria-current", "step");
  await expect(modal.locator(".rp-line").first()).toContainText("vet: exit 1");
});

test("a run message the banner already printed is not printed again below it", async ({
  page,
}) => {
  const modal = await openRun(page, {
    message: "pod deleted during execution",
    nodes: [
      { id: ROOT, name: ROOT, phase: "FAILED" },
      { id: "pod-vet", name: "go-vet", phase: "FAILED" },
    ],
  }, "?tab=overview");

  await expect(modal.locator(".rp-strip-text")).toContainText("pod deleted during execution");
  await expect(
    modal.locator(".modal-hint", { hasText: "pod deleted during execution" }),
  ).toHaveCount(0);
});

test("a run message the banner did not print still shows below it", async ({ page }) => {
  const modal = await openRun(page, {
    message: "pod deleted during execution",
    nodes: FANOUT,
  }, "?tab=overview");

  await expect(modal.locator(".rp-strip-text")).toContainText("exit code 1");
  await expect(
    modal.locator(".modal-hint", { hasText: "pod deleted during execution" }),
  ).toHaveCount(1);
});
