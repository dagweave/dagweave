import { expect, test } from "@playwright/test";
import { health, mock, run } from "./runs-list-mock";

// A deleted workflow keeps its name, and an ID that matches nothing says so. The API is mocked.

const KEPT = "11111111aaaaaaaaaaaaaaaaaaaaaaaa";
const NAMELESS = "5cae3557bbbbbbbbbbbbbbbbbbbbbbbb";
const LONG = "weekly-report-for-the-finance-team-with-a-very-long-name-indeed";

const gone = (id: string, over: Record<string, unknown> = {}) => ({ workflowId: id, workflowName: undefined, ...over });
const data = {
  runs: [
    run("aaaa1111", gone(KEPT, { deletedWorkflowName: "weekly-report" })),
    run("bbbb2222", gone(NAMELESS, { phase: "FAILED" })),
  ],
  workflows: [
    health(KEPT, { workflowName: undefined, deletedWorkflowName: "weekly-report" }),
    health(NAMELESS, { workflowName: undefined }),
  ],
};
const names = ["weekly-report (deleted)", "Deleted workflow #5cae3557"];

test("run rows, By workflow, the picker and the filter line use the kept name", async ({ page }) => {
  await mock(page, data);
  await page.goto("/runs");
  await expect(page.locator(".exec-row .exec-wf a")).toHaveText(names);
  await expect(page.locator("#exec-workflow-options option").first()).toHaveAttribute("value", /\(deleted\)$/);
  await page.getByRole("combobox", { name: "Workflow" }).fill(names[0]);
  await expect(page).toHaveURL(new RegExp("workflow=" + KEPT));
  await expect(page.locator(".exec-filter-chip")).toContainText(names[0]);
  await expect(page.locator(".exec-eyebrow").first()).toContainText(names[0]);
  await page.goto("/runs?group=workflow");
  await expect(page.locator(".wf-health-row .wf-name")).toHaveText([...names].reverse());
  await page.locator(".wf-health-row").first().click();
  await expect(page.getByRole("button", { name: "Runs for this workflow" })).toHaveCount(0);
});

test("a long kept name is cut before (deleted), and is muted", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mock(page, { ...data, runs: [run("aaaa1111", gone(KEPT, { deletedWorkflowName: LONG }))] });
  await page.goto("/runs");
  const name = page.locator(".exec-row .runs-noname").last();
  const cut = name.locator(".runs-noname-cut");
  expect(await cut.evaluate((e) => e.scrollWidth > e.clientWidth)).toBe(true);
  const [box, cutBox] = [(await name.boundingBox())!, (await cut.boundingBox())!];
  expect(box.x + box.width).toBeLessThanOrEqual(390);
  expect(box.x + box.width - (cutBox.x + cutBox.width)).toBeGreaterThan(30);
  const [color, muted] = await name.evaluate((e) => {
    const probe = document.body.appendChild(document.createElement("i"));
    probe.style.color = "var(--text-muted)";
    const want = getComputedStyle(probe).color;
    probe.remove();
    return [getComputedStyle(e).color, want];
  });
  expect(color).toBe(muted);
});

test("an ID that matches nothing says so, and only once the list found no run", async ({ page }) => {
  await mock(page, { runs: [] });
  await page.goto("/runs?workflow=data-quality-check");
  await expect(page.locator(".exec-eyebrow").first()).toContainText("Unknown workflow");
  await expect(page.locator(".exec-filter-chip")).toContainText("No workflow here has the ID data-quality-check. Show every workflow");
  await expect(page.getByRole("combobox", { name: "Workflow" })).toHaveValue("Unknown workflow");
});

test("an ID with runs but no summary row is not called unknown", async ({ page }) => {
  await mock(page, { runs: [run("aaaa1111", gone(KEPT, { deletedWorkflowName: "weekly-report" }))] });
  await page.goto("/runs?workflow=" + KEPT);
  await expect(page.locator(".exec-filter-chip")).toContainText(names[0]);
  await expect(page.getByRole("combobox", { name: "Workflow" })).toHaveValue(names[0]);
});

test("the workflows page names a deleted workflow's failed run", async ({ page }) => {
  await mock(page, { runs: [run("bbbb2222", gone(KEPT, { phase: "FAILED", deletedWorkflowName: "weekly-report" }))] });
  await page.goto("/workflows");
  await expect(page.locator(".ws-failed-wf")).toHaveText(names[0]);
});
