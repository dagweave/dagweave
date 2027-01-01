import { expect, test } from "@playwright/test";
import type { Locator, Page } from "@playwright/test";
import { mockRunLogs } from "./run-log-mock";

// What a viewer is told on the run page, how a button they cannot use looks, and what a
// run of a deleted or never saved workflow is called.

const ID = "run-viewer";
const at = new Date(Date.now() - 60_000).toISOString();
const base = { id: ID, workflowId: "wf1", workflowName: "release", connectorId: "c1", createdAt: at, startedAt: at };
const note = (to: string) => `View only. Ask an admin of this team for the Editor role to ${to}.`;
const waiting = {
  ...base,
  phase: "RUNNING",
  canRun: false,
  awaitingStep: "approve-prod",
  nodes: [{ id: "pod-2", name: "approve-prod", type: "Suspend", phase: "RUNNING" }],
};
const failed = {
  ...base,
  phase: "FAILED",
  canRun: false,
  finishedAt: at,
  rootCauseNode: "p1",
  rootCauseMessage: "the step exited because the input file it was told to read is not there ".repeat(3),
  nodes: [{ id: "p1", name: "load", type: "Pod", phase: "FAILED" }],
};

async function mock(page: Page, run: object) {
  await page.route("**/api/runs/" + ID, (route) => route.fulfill({ json: run }));
  await mockRunLogs(page, ID, () => "INFO a log line");
}

// Text colour against the first painted background behind it, per WCAG.
const contrast = (el: Locator) =>
  el.evaluate((node) => {
    const canvas = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
    const rgba = (c: string) => {
      canvas.clearRect(0, 0, 1, 1);
      canvas.fillStyle = c;
      canvas.fillRect(0, 0, 1, 1);
      return Array.from(canvas.getImageData(0, 0, 1, 1).data);
    };
    const layers: number[][] = [];
    for (let e: Element | null = node; e; e = e.parentElement) {
      const bg = rgba(getComputedStyle(e).backgroundColor);
      if (bg[3]) layers.unshift(bg);
      if (bg[3] === 255) break;
    }
    let under = [255, 255, 255];
    for (const l of layers) under = under.map((u, i) => (l[i] * l[3] + u * (255 - l[3])) / 255);
    const lum = (c: number[]) =>
      [0.2126, 0.7152, 0.0722].reduce((sum, k, i) => {
        const v = c[i] / 255;
        return sum + k * (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
      }, 0);
    const [a, b] = [lum(rgba(getComputedStyle(node).color)), lum(under)];
    return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
  });

const look = (el: Locator) =>
  el.evaluate((e) => {
    const s = getComputedStyle(e);
    return { border: s.borderTopStyle, fill: s.backgroundColor, opacity: s.opacity };
  });
const disabledLook = { border: "dashed", fill: "rgba(0, 0, 0, 0)", opacity: "1" };

for (const theme of ["dark", "light"] as const) {
  test(`a viewer's buttons read as disabled, with and without hover (${theme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme });
    await mock(page, waiting);
    await page.goto("/runs/" + ID);
    for (const name of ["Approve approve-prod", "Reject"]) {
      const button = page.getByRole("button", { name, exact: true });
      await expect(button).toHaveAttribute("aria-disabled", "true");
      await button.hover({ force: true });
      await expect.poll(() => look(button), { message: name }).toEqual(disabledLook);
      expect(await contrast(button), name).toBeGreaterThanOrEqual(4.5);
    }
  });

  test(`every kind of filled button loses its fill when disabled (${theme})`, async ({ page }) => {
    await page.emulateMedia({ colorScheme: theme });
    await mock(page, waiting);
    await page.goto("/runs/" + ID);
    await expect(page.locator(".rp-strip")).toBeVisible();
    await page.evaluate(() => {
      const add = (parent: string, cls: string) => {
        const wrap = document.createElement("div");
        wrap.className = parent;
        wrap.innerHTML = `<button class="${cls}" aria-disabled="true" data-probe="${parent} ${cls}">Go</button>`;
        document.querySelector(".rp")!.prepend(wrap);
      };
      add("x", "rp-btn rp-primary danger");
      add("topbar", "primary");
      add("editorbar", "primary");
      add("editorbar", "tb-cta-main primary");
      add("row-acts", "primary");
    });
    const probes = page.locator("[data-probe]");
    await expect(probes).toHaveCount(5);
    for (const probe of await probes.all()) {
      const what = (await probe.getAttribute("data-probe"))!;
      await probe.hover({ force: true });
      await expect.poll(() => look(probe), { message: what }).toEqual(disabledLook);
      expect(await contrast(probe), what).toBeGreaterThanOrEqual(4.5);
    }
  });
}

for (const size of [
  { width: 1366, height: 768 },
  { width: 390, height: 844 },
]) {
  test(`the view-only sentence has its own line and is whole at ${size.width}x${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    await mock(page, failed);
    await page.goto("/runs/" + ID);
    const line = page.locator("#rp-strip-viewonly");
    await expect(line).toHaveText(note("run this again"));
    await expect(line).toBeInViewport({ ratio: 1 });
    expect(await line.evaluate((e) => e.scrollWidth <= e.clientWidth + 1)).toBe(true);
    expect(await page.locator(".rp-strip").evaluate((e) => e.scrollHeight <= e.clientHeight + 1)).toBe(true);
    const text = (await page.locator("#rp-strip-text").boundingBox())!;
    expect((await line.boundingBox())!.y).toBeGreaterThanOrEqual(text.y + text.height - 1);
    await expect(page.getByRole("button", { name: "Re-run" })).toHaveAttribute("aria-describedby", "rp-strip-viewonly");
  });
}

test("a run that waits keeps its own view-only sentence", async ({ page }) => {
  await mock(page, waiting);
  await page.goto("/runs/" + ID);
  await expect(page.locator("#rp-strip-viewonly")).toHaveText(
    "View only: an editor, admin or owner of this team can approve or reject it.",
  );
});

test("a viewer on Triggers is told which role to ask for", async ({ page }) => {
  const can = { create: false, write: false, run: false, delete: false, manage: false };
  await page.route("**/api/teams", (route) =>
    route.fulfill({ json: { activeTeamId: "t1", teams: [{ id: "t1", name: "Data", role: "viewer", can }] } }),
  );
  await page.goto("/triggers");
  await expect(page.locator("#trig-view-only")).toHaveText(note("add triggers"));
});

const done = { ...base, workflowName: "", phase: "SUCCEEDED", finishedAt: at, nodes: [] };

test("a deleted workflow keeps its name, without links", async ({ page }) => {
  await mock(page, { ...done, deletedWorkflowName: "weekly-report" });
  await page.goto("/runs/" + ID + "?tab=parameters");
  const crumb = page.locator(".rp-crumb");
  await expect(crumb).toContainText("weekly-report (deleted)");
  await expect(crumb.locator("button")).toHaveCount(0);
  const row = page.getByTestId("run-details").locator("dd").first();
  await expect(row).toHaveText("weekly-report (deleted)");
  await expect(row.locator("a, button")).toHaveCount(0);
});

test("a long deleted name is cut before (deleted), not after", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mock(page, { ...done, deletedWorkflowName: "quarterly-revenue-reconciliation-for-every-region-and-currency" });
  await page.goto("/runs/" + ID);
  const name = page.locator(".rp-crumb .runs-noname");
  await expect(name).toBeVisible();
  const fit = await name.evaluate((e) => {
    const cut = e.querySelector(".runs-noname-cut")!;
    const range = document.createRange();
    range.selectNode(e.lastChild!);
    return {
      cut: cut.scrollWidth > cut.clientWidth,
      suffixInside: range.getBoundingClientRect().right <= e.getBoundingClientRect().right + 1,
    };
  });
  expect(fit).toEqual({ cut: true, suffixInside: true });
});

test("a test run of a workflow nobody saved says Never saved", async ({ page }) => {
  await mock(page, { ...done, source: "test" });
  await page.goto("/runs/" + ID + "?tab=parameters");
  await expect(page.locator(".rp-crumb")).toContainText("Unsaved workflow");
  const gone = page.getByTestId("run-details").locator("dd").first().locator(".run-gone");
  await expect(gone).toContainText("Never saved");
  await expect(gone).toHaveAttribute("title", "this workflow was not saved when it was test run");
  await expect(gone.locator(".sr-only")).toHaveText("(this workflow was not saved when it was test run)");
});
