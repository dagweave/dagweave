import { expect, test } from "@playwright/test";
import { rangeBody } from "./run-log-mock";

// A step of a run has a deep link, a Download logs action, an Events panel and, when
// it failed, a Retry step button that asks for that one step. The server side is
// api/ui_runs_test.go; here the API is mocked.

// RUN_SHOTS=<dir> saves each screen in light and dark for a person to look at.
const SHOTS = process.env.RUN_SHOTS;
const RUN_ID = "steps-run";
const NODES = [
  { id: "pod-a", name: "build", phase: "SUCCEEDED" },
  { id: "pod-b", name: "deploy", phase: "FAILED", message: "exit 1" },
];

for (const scheme of ["light", "dark"] as const) {
  test(`a step opens from its link, shows events, downloads logs and retries alone (${scheme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: scheme });
    await page.route(`**/api/runs/${RUN_ID}`, (r) =>
      r.fulfill({ json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "FAILED", podEvents: true, nodes: NODES } }));
    await page.route(`**/api/runs/${RUN_ID}/tree`, (r) => r.fulfill({ json: { rootId: RUN_ID, runs: [] } }));
    await page.route(`**/api/runs/${RUN_ID}/nodes/pod-b/logs**`, (r) =>
      r.fulfill({ json: { kind: "content", nodeId: "pod-b", content: "boom\nexit 1" } }));
    await page.route(`**/api/runs/${RUN_ID}/nodes/pod-b/log-range**`, (r) =>
      r.fulfill({ json: rangeBody("pod-b", "boom\nexit 1", {}) }));
    await page.route(`**/api/runs/${RUN_ID}/nodes/pod-b/events`, (r) =>
      r.fulfill({ json: { events: [
        { type: "Warning", reason: "BackOff", message: "Back-off restarting failed container", count: 3, firstSeen: "2026-11-23T10:00:00Z", lastSeen: "2026-11-23T10:05:00Z" },
        { type: "Normal", reason: "Pulled", message: "Container image already present", count: 1, firstSeen: "2026-11-23T10:00:00Z", lastSeen: "2026-11-23T10:00:00Z" },
      ] } }));
    const retried: string[] = [];
    await page.route(`**/api/runs/${RUN_ID}/nodes/*/retry`, (r) => {
      retried.push(new URL(r.request().url()).pathname);
      return r.fulfill({ status: 204 });
    });
    await page.addInitScript(() => {
      localStorage.setItem("dagweave:onboarded:v1", "1");
      localStorage.removeItem("dagweave:draft:v1");
    });

    await page.goto(`/runs/${RUN_ID}?step=pod-b`);
    // The link opened the page on that step: its log is showing without a click.
    await expect(page.locator(".rp-line").first()).toContainText("boom");

    const link = page.locator(".rp").getByRole("link", { name: /Download/ });
    await expect(link).toHaveAttribute("href", /\/api\/runs\/steps-run\/nodes\/pod-b\/logs\?download=1/);

    // Events and the per-step Retry live on the step's row in the Overview.
    await page.goto(`/runs/${RUN_ID}?tab=overview`);
    const modal = page.locator(".rp-main");

    const events = modal.getByTestId("step-events");
    await expect(events).toContainText("BackOff: Back-off restarting failed container (x3)");
    await expect(events).toContainText("Pulled");
    if (SHOTS) await page.screenshot({ path: `${SHOTS}/run-step-tools-${scheme}.png` });

    await modal.getByRole("button", { name: "Retry step" }).click();
    await expect.poll(() => retried).toEqual([`/api/runs/${RUN_ID}/nodes/pod-b/retry`]);

    // A step that did not fail has no retry of its own.
    await modal.locator(".rtl-row").filter({ hasText: "build" }).click();
    await expect(modal.getByRole("button", { name: "Retry step" })).toHaveCount(1);
  });
}
