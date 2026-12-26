import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, asNewOwner, freshEmail, signIn, signOut, signUp, switchTeam } from "./authed";

// The trigger ID on the run page opens that trigger, for somebody who can edit triggers only:
// the edit panel holds the webhook address and secret controls.

const RUN_ID = "aaaa1111bbbb2222cccc3333dddd4444";
const TRIGGER_ID = "feedface0123456789abcdef01234567";

const TRIGGERS = [
  { type: "cron", cronSpec: "0 3 * * *" },
  { type: "webhook" },
].map((t) => ({ id: TRIGGER_ID, workflowId: "wf1", connectorId: "c1", enabled: true, ...t }));

async function openRun(page: Page, trigger: (typeof TRIGGERS)[number] | undefined) {
  await page.route(`**/api/runs/${RUN_ID}`, (route) =>
    route.fulfill({
      json: {
        id: RUN_ID,
        workflowId: "wf1",
        workflowName: "release-pipeline",
        connectorId: "c1",
        connectorName: "prod-cluster",
        phase: "SUCCEEDED",
        source: trigger?.type ?? "webhook",
        triggerId: TRIGGER_ID,
        trigger,
        params: {},
        nodes: [],
      },
    }),
  );
  await page.route(
    (url) => url.pathname === "/api/triggers",
    (route) => route.fulfill({ json: trigger ? [trigger] : [] }),
  );
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  const capabilities = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/teams");
  await page.goto(`/runs/${RUN_ID}?tab=overview`);
  await capabilities;
  const line = page.locator(".rp .run-started-by");
  await expect(line).toContainText("feedface", { timeout: 30_000 });
  return line;
}

async function newOwner(context: BrowserContext, page: Page) {
  return asNewOwner(context, page, `triglink-${Date.now()}`);
}

for (const trigger of TRIGGERS) {
  test(`an owner opens a ${trigger.type} trigger from its run`, async ({ context, page }) => {
    await newOwner(context, page);
    const line = await openRun(page, trigger);
    await line.getByRole("link", { name: "feedface" }).click();
    await expect(page).toHaveURL(new RegExp(`/triggers\\?trigger=${TRIGGER_ID}$`));
    await expect(page.getByLabel("Edit trigger", { exact: true })).toBeVisible();
  });

  test(`a viewer reads a ${trigger.type} trigger's ID as plain text`, async ({ context, page }) => {
    const viewer = freshEmail("triglink-viewer");
    await signUp(context.request, viewer);
    await signOut(context.request);
    const { teamId } = await newOwner(context, page);
    await addMember(context.request, teamId, viewer, "viewer");
    await signOut(context.request);
    await signIn(context.request, viewer);
    await switchTeam(context.request, teamId);
    const line = await openRun(page, trigger);
    await expect(line).toContainText(trigger.cronSpec ?? "webhook");
    await expect(line.getByRole("link")).toHaveCount(0);
  });
}

test("a trigger that is gone has nothing to link to", async ({ context, page }) => {
  await newOwner(context, page);
  const line = await openRun(page, undefined);
  await expect(line.getByRole("link")).toHaveCount(0);
});
