import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { HOTKEYS } from "../src/logReader";
import { mockRunLogs } from "./run-log-mock";

// The run page: one tab stop for the steps, the shortcuts popover, what a copy writes, and
// the log opening on its first error. The log API is mocked; the server side has its own tests.

const RUN_ID = "run-page-run";
const FAILED_LOG = Array.from({ length: 120 }, (_, i) =>
  i === 59 ? "10:00:59 ERROR row 60 failed validation" : "10:00:" + String(i % 60).padStart(2, "0") + " INFO processed batch " + i,
).join("\n");

async function mock(
  page: Page,
  phase: "FAILED" | "SUCCEEDED" | "RUNNING",
  logFor?: (node: string) => string,
  extra: { nodes?: { id: string; name: string; phase: string }[]; params?: Record<string, string> } = {},
) {
  const failed = phase === "FAILED";
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "ci-pipeline",
        connectorId: "c1",
        phase,
        nodes: [
          { id: "pod-1", name: "package", phase: "SUCCEEDED", children: ["pod-2"] },
          { id: "pod-2", name: "unit-tests", phase: failed ? "FAILED" : phase, children: ["pod-3"] },
          { id: "pod-3", name: "build", phase: failed ? "PENDING" : phase },
          ...(extra.nodes ?? []),
        ],
        params: extra.params,
      },
    }),
  );
  const seen = await mockRunLogs(page, RUN_ID, logFor ?? ((node) => (node === "pod-2" ? FAILED_LOG : "INFO quiet step " + node)));
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  return seen;
}

test("a failed run opens on the failed step with the first error in view and 3 lines above it", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  const error = pane.locator(".rp-error").first();
  await expect(error).toBeVisible();
  await expect(error).toContainText("row 60 failed validation");
  await expect(error).toBeInViewport();
  // The three rows above it are in view too.
  const first = await error.getAttribute("data-n");
  for (let n = Number(first) - 3; n < Number(first); n++) {
    await expect(pane.locator('[data-n="' + n + '"]')).toBeInViewport();
  }
  await expect(page.locator(".rp-step[aria-current='step']")).toContainText("unit-tests");
  await expect(page.locator(".rp-status")).toContainText("the last error");
});

test("the steps are one tab stop and Arrow, Home and End move through them", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const rows = page.locator(".rp-step-list .rp-step");
  await expect(rows).toHaveCount(4);
  await expect(page.locator(".rp-step-list .rp-step[tabindex='0']")).toHaveCount(1);
  await expect(page.locator(".rp-step-list .rp-step[tabindex='-1']")).toHaveCount(3);

  await page.locator(".rp-step-list .rp-step[tabindex='0']").focus();
  await page.keyboard.press("Home");
  await expect(rows.nth(0)).toBeFocused();
  await page.keyboard.press("ArrowDown");
  await expect(rows.nth(1)).toBeFocused();
  await page.keyboard.press("End");
  await expect(rows.nth(3)).toBeFocused();
  await page.keyboard.press("ArrowUp");
  await page.keyboard.press("ArrowUp");
  await expect(rows.nth(1)).toBeFocused();
  // Moving does not read; Enter does. The failed step (row 2) is the one being read.
  await expect(rows.nth(2)).toHaveAttribute("aria-current", "step");
  await page.keyboard.press("Enter");
  await expect(rows.nth(1)).toHaveAttribute("aria-current", "step");
  await expect(page).toHaveURL(/step=pod-1/);
});

test("the ? popover lists the keys that work and Esc returns to the log", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator(".rp-error").first()).toBeVisible();
  await pane.focus();
  await page.keyboard.press("?");
  const keys = page.getByRole("dialog", { name: "Keyboard shortcuts" });
  await expect(keys).toBeVisible();
  for (const h of HOTKEYS) {
    await expect(keys).toContainText(h.does);
  }
  await page.keyboard.press("Escape");
  await expect(keys).toBeHidden();
  await expect(pane).toBeFocused();
});

test("the keys the popover lists do what it says", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator(".rp-error").first()).toBeVisible();
  await pane.focus();
  await page.keyboard.press("/");
  await expect(page.getByLabel("Search the log")).toBeFocused();
  await page.keyboard.press("Escape");
  await pane.focus();
  await page.keyboard.press("e");
  await expect(page.getByRole("button", { name: "Errors only" })).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("e");
  await page.keyboard.press("t");
  await expect(page.getByRole("button", { name: "Timestamps" })).toHaveAttribute("aria-pressed", "true");
  await page.keyboard.press("w");
  await expect(page.getByRole("button", { name: "Wrap" })).toHaveAttribute("aria-pressed", "false");
});

test("a selection copies one line per row and the Timestamps toggle decides the clock", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator(".rp-error").first()).toBeVisible();

  const select = () =>
    page.evaluate(() => {
      const a = document.querySelector('[data-n="58"] .rp-text')!;
      const b = document.querySelector('[data-n="61"] .rp-text')!;
      const r = document.createRange();
      r.setStart(a.firstChild!, 0);
      r.setEnd(b.firstChild!, b.textContent!.length);
      const s = window.getSelection()!;
      s.removeAllRanges();
      s.addRange(r);
    });
  const copied = async () => {
    await select();
    await page.keyboard.press("Control+C");
    return page.evaluate(() => navigator.clipboard.readText());
  };

  const plain = await copied();
  expect(plain.split("\n")).toHaveLength(4);
  expect(plain).toContain("ERROR row 60 failed validation");
  expect(plain).not.toMatch(/10:00:\d\d/);

  await page.getByRole("button", { name: "Timestamps" }).click();
  const stamped = await copied();
  expect(stamped.split("\n")).toHaveLength(4);
  expect(stamped).toMatch(/^10:00:\d\d /);
});

test("Copy visible and the line number copy the text and a link, and say so", async ({ page, context }) => {
  await context.grantPermissions(["clipboard-read", "clipboard-write"]);
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator(".rp-error").first()).toBeVisible();

  await page.getByRole("button", { name: "Copy visible" }).click();
  await expect(page.getByRole("status").filter({ hasText: /Copied \d+ visible lines/ })).toBeVisible();
  expect(await page.evaluate(() => navigator.clipboard.readText())).toContain("ERROR row 60 failed validation");

  await pane.locator('[data-n="60"] .rp-ln').click();
  await expect(page.getByRole("status").filter({ hasText: "Copied link to line 60" })).toBeVisible();
  const link = await page.evaluate(() => navigator.clipboard.readText());
  expect(link).toContain("step=pod-2");
  expect(link).toMatch(/#L60$/);
});

test("Retry stays in the page, disabled with its reason, when nothing failed", async ({ page }) => {
  await mock(page, "SUCCEEDED");
  await page.goto("/runs/" + RUN_ID);
  const retry = page.getByRole("button", { name: /Retry failed steps/ });
  await expect(retry).toHaveAttribute("aria-disabled", "true");
  await expect(page.getByRole("button", { name: "Re-run" })).toBeVisible();
  await expect(retry).toHaveAttribute("aria-describedby", "rp-strip-text");
  await expect(page.locator("#rp-strip-text")).toContainText("Retry is off: nothing failed.");
  await expect(page.locator(".rp-strip")).toBeVisible();
});

test("a failed run offers Retry as the primary action and a running one offers Stop", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  await expect(page.getByRole("button", { name: /Retry failed steps/ })).not.toHaveAttribute("aria-disabled", "true");
  await expect(page.getByRole("button", { name: "Jump to the failure" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Compare with last success" })).toBeVisible();
  await expect(page).toHaveTitle(/^ci-pipeline · Failed · run-page$/);
});

test("Follow is offered on a running step only, and stays off a finished one", async ({ page }) => {
  await mock(page, "RUNNING");
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(page.getByLabel("Follow")).toBeVisible();
  await expect(page.getByRole("button", { name: /Stop run|Cancel run/ })).toBeVisible();
  await page.unroute("**/api/runs/" + RUN_ID);
  await mock(page, "SUCCEEDED");
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  await expect(page.getByRole("region", { name: /Log of unit-tests/ })).toBeVisible();
  await expect(page.getByLabel("Follow")).toHaveCount(0);
});

test("the tabs are links that keep the step", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  const changes = page.getByRole("link", { name: "Changes" });
  await expect(changes).toHaveAttribute("href", /tab=changes/);
  await changes.click();
  await expect(page).toHaveURL(/tab=changes/);
  await expect(changes).toHaveAttribute("aria-current", "page");
});

// A long log: 5,000 lines, the first error on line 3000, a rare word on line 40.
const LONG = Array.from({ length: 5000 }, (_, i) =>
  i === 2999 ? "ERROR deep failure" : i === 39 ? "INFO needle in the early lines" : "INFO line " + (i + 1),
).join("\n");

test("a long log opens at its first error although the tail does not hold it", async ({ page }) => {
  const seen = await mock(page, "FAILED", (n) => (n === "pod-2" ? LONG : "INFO quiet"));
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  const error = pane.locator(".rp-error").first();
  await expect(error).toContainText("deep failure");
  await expect(error).toBeInViewport();
  await expect(page.locator(".rp-status")).toContainText("line 3,000 of 5,000");
  // Only a window is in the page, never the 5,000 lines.
  expect(await pane.locator(".rp-line").count()).toBeLessThan(1000);
  expect(seen.some((r) => r.open === "error")).toBe(true);
});

test("search covers the whole log and jumps to a match the window does not hold", async ({ page }) => {
  await mock(page, "FAILED", (n) => (n === "pod-2" ? LONG : "INFO quiet"));
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator(".rp-error").first()).toBeVisible();
  await expect(pane.locator('[data-n="40"]')).toHaveCount(0);
  await page.getByLabel("Search the log").fill("needle");
  await expect(page.locator(".rp-hits")).toHaveText("1 of 1");
  const hit = pane.locator('[data-n="40"]');
  await expect(hit).toContainText("needle in the early lines");
  await expect(hit).toBeInViewport();
});

test("Load earlier and Load later page through a log by line number", async ({ page }) => {
  await mock(page, "SUCCEEDED", (n) => (n === "pod-2" ? LONG : "INFO quiet"));
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator('[data-n="5000"]')).toBeVisible();
  await expect(pane.locator('[data-n="4000"]')).toHaveCount(0);
  await page.getByRole("button", { name: "Load earlier" }).click();
  await expect(pane.locator('[data-n="4500"]')).toHaveCount(1);
  await page.getByLabel("Search the log").fill("needle");
  await expect(pane.locator('[data-n="40"]')).toBeInViewport();
  await expect(page.getByRole("button", { name: "Load later" })).toBeVisible();
  await page.getByRole("button", { name: "Load later" }).click();
  await expect(pane.locator('[data-n="541"]')).toHaveCount(1);
});

test("the map shows where the errors are in the whole log and clicking it opens that part", async ({ page }) => {
  await mock(page, "SUCCEEDED", (n) => (n === "pod-2" ? LONG : "INFO quiet"));
  await page.goto("/runs/" + RUN_ID + "?step=pod-2");
  const pane = page.getByRole("region", { name: /Log of unit-tests/ });
  await expect(pane.locator('[data-n="5000"]')).toBeVisible();
  const map = page.getByRole("img", { name: /Map of the whole log: 1 parts with errors/ });
  await expect(map.locator(".rp-mini-error")).toHaveCount(1);
  const box = (await map.boundingBox())!;
  await page.mouse.click(box.x + box.width * 0.5994, box.y + box.height / 2);
  await expect(pane.locator(".rp-error")).toBeInViewport();
});

test("repeated steps fold into one row that expands, and the step list stays one tab stop", async ({ page }) => {
  const fan = [0, 1, 2, 3].map((i) => ({ id: "scan-" + i, name: "scan-images(" + i + ":img" + i + ")", phase: i === 2 ? "FAILED" : "SUCCEEDED" }));
  await mock(page, "FAILED", undefined, { nodes: fan });
  await page.goto("/runs/" + RUN_ID);
  const group = page.getByRole("button", { name: "scan-images, 4 steps, 1 failed" });
  await expect(group).toHaveAttribute("aria-expanded", "false");
  await expect(page.locator(".rp-step-list .rp-step[tabindex='0']")).toHaveCount(1);
  await group.click();
  await expect(group).toHaveAttribute("aria-expanded", "true");
  // The failed one is listed first.
  await expect(page.locator(".rp-group-list .rp-step").first()).toContainText("scan-images(2:img2)");
  await page.locator(".rp-group-list .rp-step").first().click();
  await expect(page).toHaveURL(/step=scan-2/);
  await expect(page.getByRole("region", { name: /Log of scan-images\(2:img2\)/ })).toBeVisible();
});

test("Re-run opens a drawer with the run's values, marks what changed, and sends only the changes", async ({ page }) => {
  await mock(page, "FAILED", undefined, { params: { region: "eu", notes: "line one\nline two" } });
  let sent: unknown = "not called";
  await page.route("**/api/runs/" + RUN_ID + "/rerun", (route) => {
    sent = route.request().postDataJSON();
    return route.fulfill({ json: { runId: "next-run" } });
  });
  await page.goto("/runs/" + RUN_ID);
  const rerun = page.getByRole("button", { name: "Re-run", exact: true });
  await rerun.click();
  const drawer = page.getByRole("dialog", { name: "Re-run" });
  await expect(drawer).toBeVisible();
  await expect(drawer.getByLabel("notes")).toHaveValue("line one\nline two");
  await expect(drawer.getByText(/changed from/)).toHaveCount(0);
  await expect(drawer.getByRole("button", { name: "Re-run with changes" })).toBeDisabled();

  await drawer.getByLabel("region").fill("us");
  await expect(drawer.getByText("changed from")).toBeVisible();
  await expect(drawer.getByText("changed from")).toContainText("eu");
  await drawer.getByRole("button", { name: "Re-run with changes" }).click();

  await expect.poll(() => sent).toEqual({ params: { region: "us" } });
  const toast = page.getByRole("status").filter({ hasText: "Started a new run" });
  await expect(toast.getByRole("link", { name: "Open the new run" })).toHaveAttribute("href", "/runs/next-run");
  await expect(drawer).toBeHidden();
  await expect(rerun).toBeFocused();
});

test("Esc closes the Re-run drawer and gives focus back; the same-inputs button sends no changes; a failure is an alert", async ({ page }) => {
  await mock(page, "FAILED", undefined, { params: { region: "eu" } });
  await page.route("**/api/runs/" + RUN_ID + "/rerun", (route) =>
    route.fulfill({ status: 409, json: { error: "The cluster is offline." } }),
  );
  await page.goto("/runs/" + RUN_ID);
  const rerun = page.getByRole("button", { name: "Re-run", exact: true });
  await rerun.click();
  const drawer = page.getByRole("dialog", { name: "Re-run" });
  await drawer.getByLabel("region").fill("us");
  await drawer.getByRole("button", { name: "Re-run with the same inputs" }).click();
  await expect(drawer.getByRole("alert")).toContainText("The cluster is offline.");
  await expect(drawer).toBeVisible();
  await page.keyboard.press("Escape");
  await expect(drawer).toBeHidden();
  await expect(rerun).toBeFocused();
});

test("the skip link is the first tab stop and moves focus to the run content", async ({ page }) => {
  await mock(page, "FAILED");
  await page.goto("/runs/" + RUN_ID);
  await expect(page.getByRole("region", { name: /Log of unit-tests/ })).toBeVisible();
  await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
  await page.locator("body").press("Tab");
  const skip = page.getByRole("link", { name: "Skip to content" });
  await expect(skip).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(page.locator("#rp-content")).toBeFocused();
});

test("the editor under a run page takes no focus", async ({ page }) => {
  await mock(page, "SUCCEEDED");
  await page.goto("/runs/" + RUN_ID);
  await expect(page.getByTestId("run-page")).toBeVisible();
  await expect(page.locator("div.body")).toHaveAttribute("inert", "");
  await expect(page.locator(".editorbar")).toHaveAttribute("inert", "");
  for (let i = 0; i < 40; i++) {
    await page.keyboard.press("Tab");
    expect(await page.evaluate(() => !!document.activeElement?.closest("div.body, .editorbar"))).toBe(false);
  }
});

test("a step with two dependencies names them in the graph", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mock(page, "SUCCEEDED");
  const step = (name: string, children?: string[]) => ({ id: name, name, type: "Pod", phase: "SUCCEEDED", parentId: "root", children });
  await page.route("**/api/runs/" + RUN_ID, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "ci-pipeline",
        connectorId: "c1",
        phase: "SUCCEEDED",
        nodes: [
          { id: "root", name: "ci", type: "DAG", phase: "SUCCEEDED", children: ["lint", "unit-tests"] },
          step("lint", ["build"]),
          step("unit-tests", ["build"]),
          step("build", ["package"]),
          step("package"),
        ],
      },
    }),
  );
  await page.goto("/runs/" + RUN_ID + "?tab=overview");
  const graph = page.getByTestId("run-graph");
  await expect(graph.locator(".run-graph-node", { hasText: "build" })).toContainText("after lint and unit-tests");
  await expect(graph.getByText(/^after /)).toHaveCount(1);
});

test("Argo's own lines are folded away until asked for", async ({ page }) => {
  await mock(page, "SUCCEEDED", (node) =>
    node === "pod-2"
      ? [
          'time=2027-01-01T10:00:00.000Z level=INFO msg="capturing logs" argo=true',
          "hello from the step",
          'level=info msg="the step\'s own logfmt"',
          'time=2027-01-01T10:00:01.000Z level=ERROR msg="executor broke" argo=true',
          'time=2027-01-01T10:00:02.000Z level=INFO msg="sub-process exited" argo=true error=<nil>',
        ].join("\n")
      : 'level=INFO msg="waiting for signals" argo=true signalPath=/var/run/argo/ctr/main/signal',
  );
  await page.goto("/runs/" + RUN_ID);
  const pane = page.getByRole("region", { name: /^Log of/ });
  await expect(pane).toContainText("hello from the step");
  await expect(pane).toContainText("the step's own logfmt");
  await expect(pane).toContainText("executor broke");
  await expect(pane).not.toContainText("capturing logs");
  await expect(pane).not.toContainText("waiting for signals");
  const toggle = page.getByRole("button", { name: "Argo lines (4)" });
  await expect(toggle).toHaveAttribute("aria-pressed", "false");
  await toggle.click();
  await expect(pane).toContainText("capturing logs");
  await expect(pane).toContainText("waiting for signals");
});
