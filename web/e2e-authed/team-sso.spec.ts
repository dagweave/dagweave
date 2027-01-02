import { test, expect, type Page } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  call,
  createTeam,
  freshEmail,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
} from "./authed";

// The Sign-in pane is the only thing that can turn Google SSO on, and two fields
// on it are the feature. Without an admin subject nothing reads the Admin SDK at
// all; without a mapping SyncMembership sets Unmapped and returns before it calls
// Google. Both are easy to drop on the wire and a rendered input proves nothing
// about either, so every assertion here reads the value back off the server and
// not off the form that sent it.

type Connection = {
  domain: string;
  adminSubject: string;
  verified: boolean;
  enforced: boolean;
  machineSignInDays: number;
};

// idpGroupId and ssoRole are omitempty, so a manual group carries neither.
type GroupRow = {
  id: string;
  name: string;
  source: string;
  idpGroupId?: string;
  ssoRole?: string;
};

// The domain is unique across the server this file shares, so a fixed one collides.
let seq = 0;
function freshDomain(): string {
  seq += 1;
  return `sso-${seq}-${process.pid}.test`;
}

// The pane fetches the connection as it opens: wait for it, so each test starts from what is stored.
async function openSignIn(page: Page) {
  const loaded = page.waitForResponse(
    (r) => new URL(r.url()).pathname.endsWith("/sso") && r.request().method() === "GET",
  );
  const pane = await openTeamPane(page, "Sign-in");
  await loaded;
  return pane;
}

test("saving a connection sends the address the directory is read as", async ({
  context,
  page,
}) => {
  const { teamId } = await asNewOwner(context, page, "Reads its own directory");
  const domain = freshDomain();
  const pane = await openSignIn(page);

  await pane.getByLabel("Workspace domain").fill(domain);
  await pane.getByRole("button", { name: "Save domain" }).click();
  // Mixed case, so a match on the way back is the server's lowercasing and not an echo.
  await pane.getByLabel("Directory admin").fill(`Sync-Admin@${domain.toUpperCase()}`);
  await pane.getByRole("button", { name: "Save admin" }).click();
  await expect(pane.locator(".sso-step.done")).toHaveCount(2);

  await expect(pane).toContainText("Not verified yet");
  // Enforcement is last and the proof unlocks it, so an unproved domain leaves it out of reach.
  await expect(pane.getByRole("checkbox")).toBeDisabled();

  const saved = await call<Connection>(
    context.request,
    "get",
    `/api/teams/${teamId}/sso`,
  );
  expect(saved.domain).toBe(domain);
  expect(
    saved.adminSubject,
    "the pane saved a domain with no admin subject behind it, which leaves the sync switched off",
  ).toBe(`sync-admin@${domain}`);
});

test("mapping a group sends the Google group and the role it hands out", async ({
  context,
  page,
}) => {
  const { teamId } = await asNewOwner(context, page, "Filled from the directory");
  const domain = freshDomain();
  const pane = await openSignIn(page);

  // Nothing to name a group in before a connection exists, which is the pane's ordering.
  await expect(pane.getByLabel("Google group")).toBeDisabled();

  await pane.getByLabel("Workspace domain").fill(domain);
  await pane.getByRole("button", { name: "Save domain" }).click();
  await pane.getByLabel("Directory admin").fill(`admin@${domain}`);
  await pane.getByRole("button", { name: "Save admin" }).click();
  await expect(pane.getByLabel("Google group")).toBeEnabled();

  // A connection with nothing mapped reads as configured and syncs nobody.
  await expect(pane).toContainText("No groups mapped, so nobody is added from Google");

  await pane.getByLabel("Google group").fill(`Engineering@${domain.toUpperCase()}`);
  await pane.getByLabel("Fills the Dagweave group").fill("Engineering");
  await pane.getByLabel("Its members get").selectOption("admin");
  await pane.getByRole("button", { name: "Map group" }).click();
  // The form clears on a create that landed, mapped or not, so this waits without assuming which.
  await expect(pane.getByLabel("Fills the Dagweave group")).toHaveValue("");

  const groups = await call<GroupRow[]>(
    context.request,
    "get",
    `/api/teams/${teamId}/groups`,
  );
  const mapped = groups.find((g) => g.name === "Engineering");
  expect(mapped, "the pane created no group at all").toBeTruthy();
  expect(
    mapped?.idpGroupId,
    "a group was created with no Google group under it, so the sync has nothing to reconcile against",
  ).toBe(`engineering@${domain}`);
  expect(
    mapped?.ssoRole,
    "a mapped group with no role reads as no role at all and takes its members out of the team",
  ).toBe("admin");
  expect(
    mapped?.source,
    "the group is the team's own list rather than one the sync fills",
  ).toBe("idp");

  await expect(pane).not.toContainText("No groups mapped, so nobody is added from Google");
});

test("the role picker does not offer owner, which no sync can take back", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Ranks what it hands out");
  const pane = await openSignIn(page);
  const roles = await pane.getByLabel("Its members get").locator("option").allInnerTexts();
  expect(roles).toEqual(["Admin", "Editor", "Viewer"]);
});

test("a mapping whose groups can't be read again says so on this pane", async ({ context, page }) => {
  await asNewOwner(context, page, "Mapped unseen");
  const domain = freshDomain();
  const pane = await openSignIn(page);
  await pane.getByLabel("Workspace domain").fill(domain);
  await pane.getByRole("button", { name: "Save domain" }).click();
  await pane.getByLabel("Google group").fill(`ops@${domain}`);
  await pane.getByLabel("Fills the Dagweave group").fill("Ops");
  await page.route(/\/api\/teams\/[^/]+\/groups$/, (route) =>
    route.request().method() === "GET" ? route.fulfill({ status: 500, json: { error: "groups unread" } }) : route.fallback(),
  );
  await pane.getByRole("button", { name: "Map group" }).click();
  await expect(pane.locator(".modal-error")).toContainText("groups unread");
});

test("a mapping saved after a switch leaves the other team its own groups", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Mapped and left");
  const elsewhere = await createTeam(context.request, "Elsewhere");
  await call(context.request, "post", `/api/teams/${elsewhere}/groups`, { name: "Outsiders" });
  await switchTeam(context.request, teamId);
  await page.reload();
  const domain = freshDomain();
  const pane = await openSignIn(page);
  await pane.getByLabel("Workspace domain").fill(domain);
  await pane.getByRole("button", { name: "Save domain" }).click();
  await pane.getByLabel("Google group").fill(`ops@${domain}`);
  await pane.getByLabel("Fills the Dagweave group").fill("Ops");

  // The read after the save is held until the other team is on screen.
  let release = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  const path = `/api/teams/${teamId}/groups`;
  await page.route(`**${path}`, async (route) => {
    if (route.request().method() === "GET") await held;
    await route.fallback();
  });
  const reread = page.waitForRequest((r) => r.url().endsWith(path) && r.method() === "GET");
  await pane.getByRole("button", { name: "Map group" }).click();
  await reread;
  await openTeamPane(page, "Team");
  await page.locator(".team-rail .team-nav-item", { hasText: "Elsewhere" }).click();
  await openTeamPane(page, "Groups");
  await expect(pane.locator(".team-group-name")).toHaveText(/Outsiders/);

  const late = page.waitForResponse((r) => r.url().endsWith(path) && r.request().method() === "GET");
  release();
  await (await late).finished();
  // Long enough for the answer to be drawn, were it going to be.
  await page.waitForTimeout(500);
  await expect(pane.locator(".team-group-name")).toHaveText(/Outsiders/);
});

// DELETE /api/teams/{id}/sso frees the domain for another team, and a mapping row can go.
test("Google sign-in can be removed, and a mapping deleted", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Changed its mind");
  const domain = freshDomain();
  const pane = await openSignIn(page);

  await pane.getByLabel("Workspace domain").fill(domain);
  await pane.getByRole("button", { name: "Save domain" }).click();
  await pane.getByLabel("Directory admin").fill(`admin@${domain}`);
  await pane.getByRole("button", { name: "Save admin" }).click();
  await pane.getByLabel("Google group").fill(`ops@${domain}`);
  await pane.getByLabel("Fills the Dagweave group").fill("Ops");
  await pane.getByRole("button", { name: "Map group" }).click();

  const row = pane.locator(".team-person", { hasText: `ops@${domain}` });
  await row.getByRole("button", { name: "Delete" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete" }).click();
  await expect(row).toHaveCount(0);
  const groups = await call<GroupRow[]>(context.request, "get", `/api/teams/${teamId}/groups`);
  expect(groups.find((g) => g.name === "Ops"), "the mapping row went and the group stayed").toBeUndefined();

  await pane.getByRole("button", { name: "Remove Google sign-in" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(pane.getByLabel("Workspace domain")).toHaveValue("");
  const after = await call<Connection>(context.request, "get", `/api/teams/${teamId}/sso`);
  expect(after.domain, "the domain is still held").toBe("");

  // And a second team can now claim it.
  const other = await asNewOwner(context, page, "Claims it next");
  const claimed = await apiFetch(context.request, "put", `/api/teams/${other.teamId}/sso`, { domain });
  expect(claimed.status(), await claimed.text()).toBe(200);
});

test("an admin changes how long machines stay connected without a sign-in", async ({ context, page }) => {
  const admin = freshEmail("sso-admin");
  await signUp(context.request, admin);
  await signOut(context.request);
  const { teamId, email: owner } = await asNewOwner(context, page, "Limits its machines");
  await addMember(context.request, teamId, admin, "admin");
  const saved = await apiFetch(context.request, "put", `/api/teams/${teamId}/sso`, { domain: freshDomain() });
  expect(saved.status(), await saved.text()).toBe(200);
  await signOut(context.request);
  await signIn(context.request, admin);
  await switchTeam(context.request, teamId);
  expect(admin).not.toBe(owner);

  const stored = async () =>
    (await call<Connection>(context.request, "get", `/api/teams/${teamId}/sso`)).machineSignInDays;
  await page.goto("/");
  const pane = await openSignIn(page);
  const limit = pane.getByLabel("Disconnect machines after");
  const warning = pane.getByText("Machines of people disabled in your directory will stay connected.");
  await expect(limit).toHaveValue("7");

  await limit.selectOption("14");
  await expect.poll(stored).toBe(14);
  await expect(warning).toHaveCount(0);

  await limit.selectOption({ label: "Never" });
  await expect(warning).toBeVisible();
  await expect.poll(stored).toBe(0);

  // With the connection gone there is nothing to set, and the next one starts at the default.
  await pane.getByRole("button", { name: "Remove Google sign-in" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(limit).toBeDisabled();
  await expect(limit).toHaveValue("7");
});
