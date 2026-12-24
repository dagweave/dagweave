import { expect, test, type Page } from "@playwright/test";
import type { RunNode, RunRecommendation } from "../src/types";

// The one-click resize on the run view. The flag is judged from a step's peak,
// the button carries the recommendation the run detail served, and where
// Dagweave cannot edit the template it offers YAML instead.

const RUN_ID = "rightsize-run";

const train = (over: Partial<RunNode> = {}): RunNode => ({
  id: "pod-1",
  name: "train",
  phase: "SUCCEEDED",
  startedAt: "2026-09-28T10:00:00Z",
  finishedAt: "2026-09-28T10:05:00Z",
  templateName: "train",
  resources: {
    requests: { memory: "1Gi", cpu: "500m" },
    limits: { memory: "2Gi" },
    usage: { memory: "102400Ki", cpu: "20m" },
    peak: { memory: "143360Ki", cpu: "300m" },
  },
  ...over,
});

const recommendation = (over: Partial<RunRecommendation> = {}): RunRecommendation => ({
  template: "train",
  requests: { memory: "192Mi" },
  basis: { peak: { memory: "140Mi", cpu: "300m" }, runs: 5, headroomPct: { memory: 30 } },
  target: { workflowId: "wf1", name: "nightly-etl", template: "train", version: "v1", canApply: true },
  ...over,
});

async function openStep(page: Page, node: RunNode, extra: Record<string, unknown> = {}) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: { id: RUN_ID, workflowId: "wf1", connectorId: "c1", phase: "SUCCEEDED", nodes: [node], ...extra },
    }),
  );
  await page.route(`**/api/runs/${RUN_ID}/nodes/**`, (route) =>
    route.fulfill({ json: { kind: "content", nodeId: node.id, content: "" } }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  const dialog = page.locator(".rp-main");
  await dialog.getByRole("button", { name: /train/ }).click();
  return dialog;
}

test("sets the recommended request in one click and says what the next run asks for", async ({ page }) => {
  let sent: unknown = null;
  await page.route("**/api/workflows/wf1/resources", (route) => {
    sent = route.request().postDataJSON();
    return route.fulfill({ json: { outcome: "saved", version: "v2" } });
  });
  const dialog = await openStep(page, train({ recommendation: recommendation() }));

  await expect(dialog.locator(".run-node-msg").filter({ hasText: "peak" })).toContainText(
    "mem 1Gi req/2Gi lim/140Mi peak",
  );
  await expect(dialog.locator(".res-flag-over")).toHaveText("memory over-provisioned");
  await expect(dialog.getByText("Peak 140Mi over the last 5 runs, plus 30% headroom")).toBeVisible();
  await expect(dialog.getByText("Saves a new version of nightly-etl.")).toBeVisible();

  await dialog.getByRole("button", { name: "Set memory request to 192Mi" }).click();
  await expect(dialog.getByRole("status")).toHaveText(
    "Saved a new version of nightly-etl. The next run asks for 192Mi of memory.",
  );
  expect(sent).toEqual({ template: "train", requests: { memory: "192Mi" }, baseVersion: "v1" });
});

test("opens a pull request for a workflow that comes from Git", async ({ page }) => {
  await page.route("**/api/workflows/wf1/resources", (route) =>
    route.fulfill({ json: { outcome: "pull-request", url: "https://github.com/acme/flows/pull/7" } }),
  );
  const rec = recommendation({
    target: {
      workflowId: "wf1",
      name: "nightly-etl",
      template: "train",
      version: "v1",
      canApply: true,
      git: { repo: "acme/flows", path: "wf/nightly.yaml", ref: "main" },
    },
  });
  const dialog = await openStep(page, train({ recommendation: rec }));

  await expect(dialog.getByText("Opens a pull request on acme/flows for wf/nightly.yaml.")).toBeVisible();
  await dialog.getByRole("button", { name: "Set memory request to 192Mi" }).click();
  await expect(dialog.getByRole("status")).toContainText("Pull request opened:");
  await expect(dialog.getByRole("link", { name: "https://github.com/acme/flows/pull/7" })).toBeVisible();
});

test("greys the button out and says why for someone who can't edit the workflow", async ({ page }) => {
  const reason = "You can view this workflow but not edit it. Ask someone who can edit it to apply this.";
  const rec = recommendation({
    target: { workflowId: "wf1", name: "nightly-etl", template: "train", version: "v1", canApply: false, reason },
  });
  const dialog = await openStep(page, train({ recommendation: rec }));

  await expect(dialog.getByRole("button", { name: "Set memory request to 192Mi" })).toBeDisabled();
  await expect(dialog.getByText(reason)).toBeVisible();
});

test("offers YAML to paste for a run Dagweave didn't start", async ({ page }) => {
  const dialog = await openStep(page, train({ recommendation: recommendation({ target: undefined }) }), {
    adopted: true,
  });

  await expect(dialog.getByRole("button", { name: /^Set memory request/ })).toHaveCount(0);
  await expect(dialog.locator(".rightsize-snippet")).toHaveText(
    "# template train\nresources:\n  requests:\n    memory: 192Mi",
  );
  await expect(dialog.getByRole("button", { name: "Copy YAML" })).toBeVisible();
});

// A last sample can sit far below the peak, so it never earns an over-provisioned chip.
test("calls a step with only a last sample neither over-provisioned nor fine", async ({ page }) => {
  const { peak: _peak, ...lastOnly } = train().resources ?? {};
  const dialog = await openStep(page, train({ resources: lastOnly }));

  await expect(dialog.locator(".run-node-msg").filter({ hasText: "last seen" })).toContainText(
    "mem 1Gi req/2Gi lim/100Mi last seen",
  );
  await expect(dialog.locator(".res-flag")).toHaveCount(0);
  await expect(dialog.getByTestId("rightsize-last-seen")).toContainText("and later report the peak.");
});
