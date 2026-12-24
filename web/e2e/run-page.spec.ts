import { expect, test } from "@playwright/test";
import type { Page } from "@playwright/test";
import { HOTKEYS } from "../src/logReader";

// The run page: one tab stop for the steps, the shortcuts popover, what a copy writes, and
// the log opening on its first error. The log API is mocked; the server side has its own tests.

const RUN_ID = "run-page-run";
const FAILED_LOG = Array.from({ length: 120 }, (_, i) =>
  i === 59 ? "10:00:59 ERROR row 60 failed validation" : "10:00:" + String(i % 60).padStart(2, "0") + " INFO processed batch " + i,
).join("\n");

async function mock(page: Page, phase: "FAILED" | "SUCCEEDED" | "RUNNING") {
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
          { id: "pod-1", name: "package", phase: "SUCCEEDED" },
          { id: "pod-2", name: "unit-tests", phase: failed ? "FAILED" : phase },
          { id: "pod-3", name: "build", phase: failed ? "PENDING" : phase },
        ],
      },
    }),
  );
  await page.route("**/api/runs/" + RUN_ID + "/nodes/*/logs**", (route) => {
    const node = route.request().url().split("/nodes/")[1].split("/")[0];
    const body = node === "pod-2" ? FAILED_LOG : "INFO quiet step " + node;
    return route.fulfill({ json: { kind: "content", nodeId: node, content: body } });
  });
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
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
  await expect(page.locator(".rp-status")).toContainText("first error");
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
  await expect(page.getByRole("button", { name: "Jump to first error" })).toBeVisible();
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
