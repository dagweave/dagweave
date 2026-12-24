import { expect, test, type Page } from "@playwright/test";
import { linkFor, openGitPopover, openLinked } from "./support/canvas-banners";

// The Git chip in the header: its five states, the popover's keyboard path, the Unlink confirm, and
// that nothing of the old banner is left. The GitHub side is mocked; the workflow is a real one on
// the test server. Screenshots go to scratch-ui for the review.

const SIZES = [
  { width: 1280, height: 720 },
  { width: 1440, height: 900 },
];
const chipOf = (page: Page) => page.getByTestId("git-link-chip");
const popOf = (page: Page) => page.getByRole("dialog", { name: "Git status" });
const shot = (page: Page, name: string) =>
  page.screenshot({ path: `../scratch-ui/git-chip-${name}-${page.viewportSize()!.width}x${page.viewportSize()!.height}.png` });

async function pushThrough(page: Page, id: string, status: number, json: Record<string, unknown>) {
  await page.route(`**/api/workflows/${id}/publish`, (route) => route.fulfill({ status, json }));
  await (await openGitPopover(page)).getByRole("button", { name: /^(Push to Git|Retry push)$/ }).click();
  const modal = page.locator(".modal").filter({ hasText: "Push to Git" });
  await modal.getByRole("button", { name: "Open pull request" }).click();
  return modal;
}

for (const size of SIZES) {
  test(`the chip shows each Git state at ${size.width}x${size.height}`, async ({ page }) => {
    await page.setViewportSize(size);
    const extra: Record<string, unknown> = {};
    const { id, name } = await openLinked(page, { image: "alpine:3.20" }, extra);

    // The old banner is gone, with its dismiss and its "Git owns this file" line.
    await expect(page.locator(".git-link-banner, .git-link-chip, .git-link-dismiss")).toHaveCount(0);
    await expect(page.getByText("Git owns this file")).toHaveCount(0);

    // In sync.
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "sync");
    await expect(chipOf(page)).toContainText("In sync");
    await expect(chipOf(page)).toHaveAttribute("title", "In sync with Git · acme/flows · main");
    await expect(page.locator(".tb-save")).toHaveText("In sync with Git");
    const pop = await openGitPopover(page);
    await expect(pop).toContainText("This workflow matches Git. Nothing to push.");
    const push = pop.getByRole("button", { name: "Push to Git" });
    await expect(push).toHaveAttribute("aria-disabled", "true");
    await expect(pop).toContainText("Push is off: this file matches Git.");
    await shot(page, "sync");

    // Local changes.
    await page.locator(".name-input").fill(`${name} edited`);
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "changes");
    await expect(page.locator(".tb-save")).toHaveText("Changes saved here, not in Git");
    await expect(await openGitPopover(page)).toContainText("saved here, not in Git yet");
    await expect(push).not.toHaveAttribute("aria-disabled", "true");
    await shot(page, "changes");

    // Push failed: the cause shows, Retry is the primary, and the changes stay.
    const modal = await pushThrough(page, id, 422, { error: "branch main is protected" });
    await expect(modal.locator(".modal-error")).toContainText("branch main is protected");
    await modal.getByRole("button", { name: "Close" }).click();
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "failed");
    await expect(chipOf(page)).toContainText("Push failed");
    const failed = await openGitPopover(page);
    await expect(failed).toContainText("The push failed: branch main is protected.");
    await expect(failed.getByRole("button", { name: "Retry push" })).toBeVisible();
    await shot(page, "push-failed");

    // Conflict: a push finds Git moved on, and Push is off until the author pulls.
    await page.route(`**/api/workflows/${id}/publish`, async (route) => {
      Object.assign(extra, { contentHash: "hash-at-c2", sha: "d41e8aaffff0000000000000000000000000" });
      await route.fulfill({ status: 409, json: { error: "The file changed in Git since you opened it.", code: "git_changed" } });
    });
    await (await openGitPopover(page)).getByRole("button", { name: "Retry push" }).click();
    await page.locator(".modal").filter({ hasText: "Push to Git" }).getByRole("button", { name: "Open pull request" }).click();
    await page.locator(".modal").filter({ hasText: "Push to Git" }).getByRole("button", { name: "Close" }).click();
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "conflict");
    await expect(page.locator(".tb-save")).toHaveText("Conflict with Git");
    const conflict = await openGitPopover(page);
    await expect(conflict).toContainText("Git has a newer version (d41e8aa) and so do you. Pull and compare before you push.");
    await expect(conflict.getByRole("button", { name: "Push to Git" })).toHaveAttribute("aria-disabled", "true");
    await expect(conflict).toContainText("Push is off: Git has a newer version. Pull first.");
    await shot(page, "conflict");

    // Not linked.
    await page.unroute(`**/api/workflows/${id}/publish`);
    await page.route(`**/api/workflows/${id}/git`, (route) => {
      if (route.request().method() === "DELETE") return route.fulfill({ status: 204 });
      return route.fulfill({ status: 404, json: { error: "This workflow isn't linked to Git." } });
    });
    await (await openGitPopover(page)).getByRole("button", { name: "Unlink..." }).click();
    await page.getByRole("alertdialog", { name: "Unlink from Git" }).getByRole("button", { name: "Unlink", exact: true }).click();
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "none");
    await expect(chipOf(page)).toContainText("Not linked");
    await expect(popOf(page)).toHaveCount(0);
    await expect(chipOf(page)).toBeFocused();
    await expect(await openGitPopover(page)).toContainText("This workflow is not linked to Git. It is saved in dagweave only.");
    await expect(popOf(page).getByRole("button", { name: "Link to a Git repo..." })).toBeVisible();
    await shot(page, "not-linked");
    void extra;
  });
}

test("a long repo and branch name stay inside 240px and the toolbar keeps its buttons", async ({ page }) => {
  const repo = "acme-platform/data-pipelines";
  const ref = "feature/DAG-1234-add-nightly-compaction";
  for (const size of SIZES) {
    await page.setViewportSize(size);
    if (size === SIZES[0]) await openLinked(page, { image: "alpine:3.20" }, { repo, ref });
    await expect(chipOf(page)).toBeVisible();
    const box = (await chipOf(page).boundingBox())!;
    expect(box.width).toBeLessThanOrEqual(240);
    await expect(chipOf(page)).toHaveAttribute("title", new RegExp(`In sync with Git · ${repo} · ${ref}$`));
    const pop = await openGitPopover(page);
    await expect(pop).toContainText(repo);
    await expect(pop).toContainText(ref);
    await expect(page.getByRole("button", { name: "Run", exact: true })).toBeInViewport();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    // The popover hangs 4px under the chip's left edge and stays on the screen.
    const p = (await pop.boundingBox())!;
    expect(Math.abs(p.x - box.x)).toBeLessThanOrEqual(1);
    expect(Math.abs(p.y - (box.y + box.height) - 4)).toBeLessThanOrEqual(1);
    expect(p.x + p.width).toBeLessThanOrEqual(size.width);
    await shot(page, "long");
  }
});

test("the popover follows the keyboard: open, Tab in, Tab out closes, Esc returns focus", async ({ page }) => {
  await openLinked(page, { image: "alpine:3.20" }, {});
  await chipOf(page).focus();
  await page.keyboard.press("Enter");
  await expect(chipOf(page)).toHaveAttribute("aria-expanded", "true");
  await expect(chipOf(page)).toHaveAttribute("aria-haspopup", "dialog");
  await expect(popOf(page)).toHaveAttribute("aria-modal", "false");
  // The popover sits right after its chip, so Tab from the chip lands inside it, on the repo link first.
  await page.keyboard.press("Tab");
  await expect(popOf(page).getByRole("link", { name: /acme\/flows/ })).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await expect(chipOf(page)).toBeFocused();
  // Esc closes it and focus stays on the chip.
  await page.keyboard.press("Tab");
  await expect(popOf(page).getByRole("link", { name: /acme\/flows/ })).toBeFocused();
  await page.keyboard.press("Escape");
  await expect(popOf(page)).toHaveCount(0);
  await expect(chipOf(page)).toBeFocused();
  await expect(chipOf(page)).toHaveAttribute("aria-expanded", "false");
  // Tabbing out of the last popover button closes it.
  await page.keyboard.press("Enter");
  await page.keyboard.press("Tab");
  for (const n of ["Push to Git", "Pull latest from Git", "See changes", "Unlink..."]) {
    await page.keyboard.press("Tab");
    await expect(popOf(page).getByRole("button", { name: n })).toBeFocused();
  }
  await page.keyboard.press("Tab");
  await expect(popOf(page)).toHaveCount(0);
  await expect(chipOf(page)).toHaveAttribute("aria-expanded", "false");
});

test("a click outside closes the popover, a click inside keeps it, a click on the chip toggles it", async ({ page }) => {
  await openLinked(page, { image: "alpine:3.20" }, {});
  const pop = await openGitPopover(page);
  await pop.getByRole("heading").click();
  await expect(pop).toBeVisible();
  await page.locator(".react-flow__pane").click({ position: { x: 40, y: 300 } });
  await expect(popOf(page)).toHaveCount(0);
  await expect(chipOf(page)).toHaveAttribute("aria-expanded", "false");
  await chipOf(page).click();
  await expect(popOf(page)).toBeVisible();
  await chipOf(page).click();
  await expect(popOf(page)).toHaveCount(0);
});

test("the Unlink confirm is modal, Esc closes only it, and closing the popover dismisses it", async ({ page }) => {
  await openLinked(page, { image: "alpine:3.20" }, {});
  const pop = await openGitPopover(page);
  const unlinkBtn = pop.getByRole("button", { name: "Unlink..." });
  await unlinkBtn.click();
  const dlg = page.getByRole("alertdialog", { name: "Unlink from Git" });
  await expect(dlg).toHaveAttribute("aria-modal", "true");
  await expect(dlg).toContainText("The file stays here as it is now, with its run history.");
  await expect(dlg.getByRole("button", { name: "Cancel" })).toBeFocused();
  await expect(unlinkBtn).toHaveAttribute("aria-expanded", "true");
  // The rest of the popover is inert: none of its buttons can take focus.
  const inertCount = await page.evaluate(() => document.querySelectorAll(".git-pop [inert] button").length);
  expect(inertCount).toBe(4);
  // Tab stays on the confirm's two buttons, both ways.
  await page.keyboard.press("Tab");
  await expect(dlg.getByRole("button", { name: "Unlink", exact: true })).toBeFocused();
  await page.keyboard.press("Tab");
  await expect(dlg.getByRole("button", { name: "Cancel" })).toBeFocused();
  await page.keyboard.press("Shift+Tab");
  await expect(dlg.getByRole("button", { name: "Unlink", exact: true })).toBeFocused();
  await shot(page, "unlink-confirm");
  // Esc closes the confirm only, and focus goes back to Unlink....
  await page.keyboard.press("Escape");
  await expect(dlg).toHaveCount(0);
  await expect(popOf(page)).toBeVisible();
  await expect(unlinkBtn).toBeFocused();
  await expect(unlinkBtn).toHaveAttribute("aria-expanded", "false");
  // Close the popover with the confirm open, reopen it: no stale confirm, focus on the chip.
  await unlinkBtn.click();
  await expect(dlg).toBeVisible();
  await page.locator(".react-flow__pane").click({ position: { x: 40, y: 300 } });
  await expect(popOf(page)).toHaveCount(0);
  await chipOf(page).click();
  await expect(popOf(page)).toBeVisible();
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
  await expect(popOf(page).getByRole("button", { name: "Unlink..." })).toHaveAttribute("aria-expanded", "false");
  await expect(chipOf(page)).toBeFocused();
});

test("Unlink really unlinks: the request goes, the chip says Not linked, and the canvas saves again", async ({ page }) => {
  const { id, name } = await openLinked(page, { image: "alpine:3.20" }, {});
  let linked = true;
  const calls: string[] = [];
  await page.route(`**/api/workflows/${id}/git`, (route) => {
    calls.push(route.request().method());
    if (route.request().method() === "DELETE") {
      linked = false;
      return route.fulfill({ status: 204 });
    }
    return linked ? route.fulfill({ json: linkFor(id) }) : route.fulfill({ status: 404, json: { error: "This workflow isn't linked to Git." } });
  });
  const puts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "PUT" && r.url().endsWith(`/api/workflows/${id}`)) puts.push(r.url());
  });
  await (await openGitPopover(page)).getByRole("button", { name: "Unlink..." }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Unlink", exact: true }).click();
  await expect(chipOf(page)).toHaveAttribute("data-git-state", "none");
  expect(calls).toContain("DELETE");
  await page.locator(".name-input").fill(`${name} after`);
  await expect.poll(() => puts.length).toBeGreaterThan(0);
  await expect(page.locator(".tb-save")).toHaveText("Saved");
});

test("an unlink the server refuses stays in the confirm with the reason", async ({ page }) => {
  const { id } = await openLinked(page, { image: "alpine:3.20" }, {});
  await page.route(`**/api/workflows/${id}/git`, (route) =>
    route.request().method() === "DELETE"
      ? route.fulfill({ status: 403, json: { error: "Only an admin can unlink this workflow." } })
      : route.fulfill({ json: linkFor(id) }),
  );
  await (await openGitPopover(page)).getByRole("button", { name: "Unlink..." }).click();
  const dlg = page.getByRole("alertdialog");
  await dlg.getByRole("button", { name: "Unlink", exact: true }).click();
  await expect(dlg.getByRole("alert")).toContainText("Only an admin can unlink this workflow.");
  await expect(chipOf(page)).toHaveAttribute("data-git-state", "sync");
});

test("at 1280x720 the header fits with the longest name and a flash message: no overlap, no clipped text", async ({ page }) => {
  await page.setViewportSize({ width: 1280, height: 720 });
  const long = "A very long workflow name that someone really did write into the box ".repeat(2).slice(0, 120);
  const created = await page.request.post("/api/workflows", {
    data: { name: long, kind: "WorkflowTemplate", nodes: [{ id: "n1", typeId: "run-container", config: { image: "alpine:3.20" } }], edges: [] },
  });
  const { id } = (await created.json()) as { id: string };
  // The name is longer than any other in the suite, so it must not stay in the shared store for the specs after this one.
  try {
    await openLinked(page, { image: "alpine:3.20" }, { repo: "acme-platform/data-pipelines", ref: "feature/DAG-1234-add-nightly-compaction" }, { id, name: long });
    await page.locator(".name-input").fill(`${long} edited`);
    await expect(chipOf(page)).toHaveAttribute("data-git-state", "changes");
    await expect(page.locator(".status")).toBeVisible();
    const report = await page.evaluate(() => {
      const bar = document.querySelector(".editorbar")!;
      const vw = window.innerWidth;
      const boxes: { name: string; l: number; r: number; t: number; b: number }[] = [];
      const clipped: string[] = [];
      for (const el of Array.from(bar.querySelectorAll("button, input, .status-text, .tb-save:not(.tb-save-git), .brand"))) {
        const r = el.getBoundingClientRect();
        if (r.width === 0 || (el as HTMLElement).closest(".git-pop")) continue;
        const name = el.className?.toString().split(" ")[0] || el.tagName;
        boxes.push({ name, l: r.left, r: r.right, t: r.top, b: r.bottom });
        // Inputs scroll by nature, the chip's repo and branch and the flash shrink with a tooltip by design.
        if (el.tagName !== "INPUT" && !el.matches(".git-chip, .status-text") && el.scrollWidth > el.clientWidth + 1) clipped.push(name);
      }
      const overlaps: string[] = [];
      for (let i = 0; i < boxes.length; i++)
        for (let j = i + 1; j < boxes.length; j++) {
          const a = boxes[i], c = boxes[j];
          if (a.l < c.r - 0.5 && c.l < a.r - 0.5 && a.t < c.b - 0.5 && c.t < a.b - 0.5) overlaps.push(a.name + "/" + c.name);
        }
      const over = boxes.filter((b) => b.r > vw + 0.5 || b.l < -0.5).map((b) => b.name);
      return { overlaps, clipped, over, texts: Array.from(bar.querySelectorAll(".tb-save")).map((e) => e.textContent) };
    });
    expect(report.overlaps).toEqual([]);
    expect(report.over).toEqual([]);
    expect(report.clipped).toEqual([]);
    await shot(page, "header-long-name");
  } finally {
    await page.request.delete(`/api/workflows/${id}`);
  }
});

test("Pull latest from Git returns focus to the chip, and the name box carries its name as a tooltip", async ({ page }) => {
  const { name } = await openLinked(page, { image: "alpine:3.20" }, {});
  await expect(page.locator(".name-input")).toHaveAttribute("title", name);
  await (await openGitPopover(page)).getByRole("button", { name: "Pull latest from Git" }).click();
  await expect(popOf(page)).toHaveCount(0);
  await expect(page.locator(".name-input")).toHaveValue(name);
  await expect(chipOf(page)).toBeFocused();
});
