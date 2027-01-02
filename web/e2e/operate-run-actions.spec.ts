import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// What a person asked of a run reads the same after a reload: suspended, stopped, rejected.
// The API is mocked; the server's own rules have Go tests.

const RUN_ID = "run-actions";

async function mock(page: Page, over: Record<string, unknown>) {
  const run = {
    id: RUN_ID,
    workflowId: "wf1",
    workflowName: "release-with-approval",
    connectorId: "c1",
    phase: "RUNNING",
    startedAt: new Date(Date.now() - 90_000).toISOString(),
    nodes: [{ id: "pod-1", name: "build", type: "Pod", phase: "RUNNING" }],
    ...over,
  };
  await page.route("**/api/runs/" + RUN_ID, (route) => route.fulfill({ json: run }));
  await page.route("**/api/runs/" + RUN_ID + "/resume", (route) => {
    Object.assign(run, { suspended: false });
    return route.fulfill({ status: 204, body: "" });
  });
  await page.route((url) => url.pathname === "/api/runs", (route) => route.fulfill({ json: [run] }));
  await mockRunLogs(page, RUN_ID, () => "INFO a log line");
}

const button = (page: Page, name: string | RegExp) => page.getByRole("button", { name, exact: typeof name === "string" });

test("a suspended run reads Suspended after a reload and offers Resume", async ({ page }) => {
  await mock(page, { suspended: true });
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".phase-badge")).toHaveText("Suspended");
  await expect(button(page, "Suspend run")).toHaveCount(0);
  await button(page, "Resume run").click();
  await expect(button(page, "Suspend run")).toBeVisible();
  await expect(page.locator(".phase-badge")).toHaveText("Running");
});

test("the Runs list reads Suspended", async ({ page }) => {
  await mock(page, { suspended: true });
  await page.goto("/runs");
  await expect(page.locator(".phase-tag").first()).toHaveText("Suspended");
});

test("a run waiting at an approval is not offered Suspend", async ({ page }) => {
  await mock(page, { awaitingStep: "approve-prod", nodes: [{ id: "s", name: "approve-prod", type: "Suspend", phase: "RUNNING" }] });
  await page.goto("/runs/" + RUN_ID);
  await expect(button(page, "Stop run")).toBeVisible();
  await expect(button(page, "Suspend run")).toHaveCount(0);
});

const failed = {
  phase: "FAILED",
  finishedAt: new Date().toISOString(),
  rootCauseNode: "build",
  rootCauseMessage: "Stopped with strategy 'Stop'",
  nodes: [{ id: "pod-1", name: "build", type: "Pod", phase: "FAILED", message: "Stopped with strategy 'Stop'" }],
};

test("a rejected run has no retry", async ({ page }) => {
  await mock(page, { ...failed, rejection: { kind: "rejected", by: "dana@example.com", at: new Date().toISOString(), steps: "approve-prod" } });
  await page.goto("/runs/" + RUN_ID);
  await expect(button(page, "Re-run")).toBeVisible();
  await expect(button(page, /^Retry/)).toHaveCount(0);
  await page.goto("/runs");
  await expect(page.getByText("Rejected by dana@example.com at approve-prod").first()).toBeVisible();
  await expect(button(page, /^Retry/)).toHaveCount(0);
});

test("a stopped run says who stopped it", async ({ page }) => {
  await mock(page, { ...failed, stopped: { by: "dana@example.com" } });
  await page.goto("/runs/" + RUN_ID);
  await expect(page.locator(".rp-strip-text")).toContainText("Stopped by dana@example.com");
  await expect(page.locator(".rp-strip-text")).not.toContainText("strategy");
  await page.goto("/runs");
  await expect(page.locator(".exec-cause").first()).toHaveText("Stopped by dana@example.com");
});

test("a duplicated and a renamed import run under their own names", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  const tag = `own-${Date.now()}`;
  const node = { id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } };
  const made = await page.request.post("/api/workflows", {
    data: { name: tag, generateName: "release-with-approval-", nodes: [node], edges: [] },
  });
  const { id } = (await made.json()) as { id: string };
  const generateName = async (wf: string) => (await (await page.request.get(`/api/workflows/${wf}`)).json()).generateName;

  const copy = await page.request.post(`/api/workflows/${id}/duplicate`);
  expect(await generateName(((await copy.json()) as { id: string }).id)).toBeUndefined();

  await page.goto("/workflows");
  const row = page.locator(".ws-item").filter({ hasText: tag }).filter({ hasNotText: `${tag} copy` });
  await row.getByRole("button", { name: "Actions" }).click();
  await page.getByRole("menu").getByRole("menuitem", { name: "Rename", exact: true }).click();
  await page.locator(".workflow-rename input").fill(`${tag}-phone`);
  await page.locator(".workflow-rename").getByRole("button", { name: "Save" }).click();
  await expect(page.locator(".ws-item").filter({ hasText: `${tag}-phone` })).toHaveCount(1);
  expect(await generateName(id)).toBeUndefined();
});
