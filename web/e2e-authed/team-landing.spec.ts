import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { addMember, createTeam, freshEmail, signIn, signOut, signUp } from "./authed";

// Somebody added to a team signs in to it, not to an empty personal team, and can see and change which
// team they are in from the header (the avatar menu on a phone).

async function addedTo(context: BrowserContext, teamName: string, role = "editor") {
  const member = freshEmail("dana");
  const owner = freshEmail("owner");
  await signUp(context.request, member);
  await signOut(context.request);
  await signUp(context.request, owner);
  await signIn(context.request, owner);
  const teamId = await createTeam(context.request, teamName);
  await addMember(context.request, teamId, member, role);
  await signOut(context.request);
  await signIn(context.request, member);
  return { member, owner, teamId };
}

async function open(page: Page, path = "/workflows") {
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto(path);
}

const chip = (page: Page, name: string) => page.getByRole("button", { name: `Team: ${name}. Switch team` });

test("a direct add lands in that team, and the chip switches teams and back", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  const { member } = await addedTo(context, team);
  await open(page);
  await expect(chip(page, team)).toBeVisible();

  await chip(page, team).click();
  await expect(page.getByRole("menuitemradio", { name: new RegExp(team) })).toHaveAttribute("aria-checked", "true");
  await page.getByRole("menuitemradio", { name: /Your personal team/ }).click();
  await page.waitForURL("**/workflows");
  await expect(page.getByText(`You are also in ${team}`)).toBeVisible();
  await page.getByRole("button", { name: `Switch to ${team}` }).click();
  await expect(chip(page, team)).toBeVisible();

  // The team last chosen is the one the next sign-in lands in.
  await signOut(context.request);
  await signIn(context.request, member);
  await open(page);
  await expect(chip(page, team)).toBeVisible();
});

test("at 390px there is no chip, and the avatar menu names the team and switches it", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  await addedTo(context, team);
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page);
  await expect(page.getByRole("button", { name: /^Team: .*Switch team$/ })).toHaveCount(0);
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.getByText(`Team: ${team}`)).toBeVisible();
  await expect(page.getByRole("menuitemradio", { name: new RegExp(team) })).toHaveAttribute("aria-checked", "true");
  await page.getByRole("menuitemradio", { name: /Your personal team/ }).click();
  await page.waitForURL("**/workflows");
  await expect(page.getByRole("button", { name: `Switch to ${team}` })).toBeVisible();
});

test("the team menu and Settings say whose team each one is", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  const { owner } = await addedTo(context, team);
  await open(page);
  await chip(page, team).click();
  await expect(page.getByRole("menuitemradio", { name: new RegExp(team) })).toContainText(`Editor, owner ${owner}`);
  await expect(page.getByRole("menuitemradio", { name: /Your personal team/ })).toHaveCount(1);
  await page.getByRole("menuitem", { name: "Team settings" }).click();
  await page
    .getByRole("navigation", { name: "Settings" })
    .getByRole("link", { name: "Team", exact: true })
    .click();
  const rail = page.locator(".team-rail");
  await expect(rail.getByRole("button", { name: new RegExp(team) })).toContainText(`Editor, owner ${owner}`);
  await expect(rail.getByRole("button", { name: /Your personal team/ })).toHaveCount(1);

  await page.setViewportSize({ width: 390, height: 844 });
  await open(page);
  await page.getByRole("button", { name: "Account menu" }).click();
  const item = page.getByRole("menuitemradio", { name: new RegExp(team) });
  await expect(item).toContainText(owner);
  // The address stays inside the menu rather than running off a phone.
  const box = (await item.getByText(owner).boundingBox())!;
  expect(box.x).toBeGreaterThanOrEqual(0);
  expect(box.x + box.width).toBeLessThanOrEqual(390);
});

test("switching from a run page ends on the workflows list", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  await addedTo(context, team);
  await open(page, "/runs/not-a-real-run");
  await chip(page, team).click();
  await page.getByRole("menuitemradio", { name: /Your personal team/ }).click();
  await page.waitForURL("**/workflows");
});

test("a failed teams request shows no chip and the phone menu offers a retry", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  await addedTo(context, team);
  await page.setViewportSize({ width: 390, height: 844 });
  let fail = true;
  await page.route("**/api/teams", (route) =>
    fail && route.request().method() === "GET" ? route.fulfill({ status: 500, body: "boom" }) : route.continue(),
  );
  await open(page);
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.getByText("Couldn't load your teams.")).toBeVisible();
  fail = false;
  await page.getByRole("menuitem", { name: "Try again" }).click();
  await expect(page.getByText(`Team: ${team}`)).toBeVisible();
});

test("a refused switch shows the reason and stays on the team", async ({ context, page }) => {
  const team = "Demo " + Date.now();
  await addedTo(context, team);
  await open(page);
  await page.route("**/api/teams/switch", (route) =>
    route.fulfill({ status: 403, contentType: "application/json", body: JSON.stringify({ error: "You're not a member of that team." }) }),
  );
  await chip(page, team).click();
  await page.getByRole("menuitemradio", { name: /Your personal team/ }).click();
  await expect(page.getByText("Couldn't switch team: You're not a member of that team.")).toBeVisible();
  await expect(chip(page, team)).toBeVisible();
});

test("with one team there is no chip, and the phone menu names it", async ({ context, page }) => {
  const solo = freshEmail("solo");
  await signUp(context.request, solo);
  await signIn(context.request, solo);
  await page.setViewportSize({ width: 390, height: 844 });
  await open(page);
  await expect(page.getByRole("button", { name: /Switch team$/ })).toHaveCount(0);
  await page.getByRole("button", { name: "Account menu" }).click();
  await expect(page.getByText(/^Team: .+/)).toBeVisible();
  await expect(page.getByRole("menuitemradio")).toHaveCount(3); // the three themes only
});
