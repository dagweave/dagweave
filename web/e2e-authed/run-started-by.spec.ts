import { test, expect, type Page } from "@playwright/test";
import { freshEmail, signUp, signIn } from "./authed";

// "Who started this run" with a signed-in viewer: the viewer's own manual run says you,
// another person's names them, and a manual run with nobody recorded is not claimed as
// the viewer's. The auth-off branches are in e2e/run-copy.spec.ts.

const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";

async function openRun(page: Page, over: Record<string, unknown>) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "release-pipeline",
        connectorId: "c1",
        connectorName: "prod-cluster",
        phase: "SUCCEEDED",
        source: "manual",
        params: {},
        nodes: [],
        ...over,
      },
    }),
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  const modal = page.locator(".rp");
  await expect(modal.locator(".phase-badge")).toBeVisible({ timeout: 30_000 });
  return modal.locator(".run-started-by");
}

test.describe("signed in", () => {
  let me = "";
  test.beforeEach(async ({ context }) => {
    me = freshEmail("startedby");
    await signUp(context.request, me);
    await signIn(context.request, me);
  });

  test("my own manual run says you, never my address", async ({ page }) => {
    const line = await openRun(page, { actorEmail: me });
    await expect(line).toContainText("Started by you");
    expect(await line.innerText()).not.toContain(me);
  });

  test("another person's manual run names them", async ({ page }) => {
    const line = await openRun(page, { actorEmail: "someone.else@example.com" });
    await expect(line).toContainText("Started by someone.else@example.com");
    expect(await line.innerText()).not.toContain("by you");
  });

  test("a manual run with nobody recorded is not claimed as mine", async ({ page }) => {
    const line = await openRun(page, {});
    await expect(line).toBeVisible();
    expect(await line.innerText()).not.toContain("by you");
    expect(await line.innerText()).not.toContain("by hand");
  });
});
