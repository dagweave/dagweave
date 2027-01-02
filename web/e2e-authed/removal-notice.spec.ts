// Somebody taken off a team is told on whichever browser they use next, until they dismiss it.
import { test, expect, type Browser, type BrowserContext, type Page } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  createTeam,
  freshEmail,
  listMembers,
  signIn,
  signUp,
  switchTeam,
} from "./authed";

// A browser that has never been here, signed in as email.
async function freshBrowser(browser: Browser, email: string): Promise<{ context: BrowserContext; page: Page }> {
  const context = await browser.newContext();
  await signIn(context.request, email);
  return { context, page: await context.newPage() };
}

// Opens the workflows list and waits until the page has been told what there is to tell.
async function visit(page: Page) {
  const read = page.waitForResponse((r) => new URL(r.url()).pathname === "/api/removal-notices");
  await page.goto("/workflows");
  const res = await read;
  expect(res.status()).toBe(200);
  await res.finished();
}

const notices = (page: Page) => page.getByRole("status").filter({ hasText: "You are no longer in" });

async function removeFrom(context: BrowserContext, teamId: string, email: string): Promise<string> {
  const { userId } = (await listMembers(context.request, teamId)).find((m) => m.email === email)!;
  const removed = await apiFetch(context.request, "delete", `/api/teams/${teamId}/members/${userId}`);
  expect(removed.status(), await removed.text()).toBe(204);
  return userId;
}

test("a removed member is told in any browser until they dismiss it", async ({ browser, context, page }) => {
  const member = freshEmail("told");
  await signUp(context.request, member);
  const { teamId: one } = await asNewOwner(context, page, "One Co");
  const two = await createTeam(context.request, "Two Co");
  for (const team of [one, two]) await addMember(context.request, team, member, "viewer");
  const userId = await removeFrom(context, one, member);
  await removeFrom(context, two, member);

  const first = await freshBrowser(browser, member);
  // What an older version left behind, which would tell them a second time.
  const key = `dagweave.teams.${userId}`;
  await first.context.addInitScript((k) => {
    if (sessionStorage.getItem("seeded")) return;
    sessionStorage.setItem("seeded", "1");
    localStorage.setItem(k, JSON.stringify([{ id: "gone", name: "Older Co" }]));
  }, key);
  await visit(first.page);
  const text = "You are no longer in One Co or Two Co. Ask one of its admins if that is a mistake.";
  await expect(notices(first.page)).toContainText(text);
  await expect(notices(first.page)).not.toContainText("Older Co");
  expect(await first.page.evaluate((k) => localStorage.getItem(k), key)).toBeNull();
  await visit(first.page);
  await expect(notices(first.page)).toContainText(text);

  // One of the two can't be dismissed: that one stays, and says so.
  const second = await freshBrowser(browser, member);
  await visit(second.page);
  await expect(notices(second.page)).toContainText(text);
  let refuse = true;
  await second.page.route("**/api/removal-notices/*", async (route) => {
    if (!refuse) return route.fallback();
    refuse = false;
    await route.fulfill({ status: 500, json: { error: "no" } });
  });
  await notices(second.page).getByRole("button", { name: "Dismiss" }).click();
  await expect(notices(second.page)).toContainText("Could not dismiss this. Try again.");
  await expect(notices(second.page)).not.toContainText(" or ");
  await notices(second.page).getByRole("button", { name: "Dismiss" }).click();
  await expect(notices(second.page)).toHaveCount(0);

  for (const where of [second, first]) {
    await visit(where.page);
    await expect(where.page.locator("#main-content")).toBeAttached();
    await expect(notices(where.page)).toHaveCount(0);
  }
  await first.context.close();
  await second.context.close();
});

test("somebody who leaves a team by choice is told nothing", async ({ browser, context, page }) => {
  const leaver = freshEmail("leaves");
  await signUp(context.request, leaver);
  const { teamId } = await asNewOwner(context, page, "Left Co");
  await addMember(context.request, teamId, leaver, "admin");

  const theirs = await freshBrowser(browser, leaver);
  await switchTeam(theirs.context.request, teamId);
  await visit(theirs.page);
  await removeFrom(theirs.context, teamId, leaver);
  await visit(theirs.page);
  await expect(theirs.page.locator("#main-content")).toBeAttached();
  await expect(notices(theirs.page)).toHaveCount(0);
  await theirs.context.close();
});

test("Dismiss fits inside its button on a phone", async ({ browser, context, page }) => {
  const member = freshEmail("narrow");
  await signUp(context.request, member);
  const { teamId } = await asNewOwner(context, page, "Narrow Co");
  await addMember(context.request, teamId, member, "viewer");
  await removeFrom(context, teamId, member);

  const phone = await freshBrowser(browser, member);
  await phone.page.setViewportSize({ width: 390, height: 844 });
  await visit(phone.page);
  const button = notices(phone.page).getByRole("button", { name: "Dismiss" });
  await expect(button).toBeVisible();
  expect(await button.evaluate((b) => b.scrollWidth - b.clientWidth)).toBeLessThanOrEqual(0);
  await phone.context.close();
});
