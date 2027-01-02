import { test, expect, type Page } from "@playwright/test";
import { addMember, asNewOwner, call, freshEmail, openTeamPane, signIn, signUp, switchTeam } from "./authed";
import type { BrowserContext } from "@playwright/test";

// A second person on the owner's team, who can be shared with or put in a group.
async function withTeammate(context: BrowserContext, page: Page, team: string) {
  const mate = freshEmail("mate");
  const { email, teamId } = await asNewOwner(context, page, team);
  await signUp(context.request, mate);
  await addMember(context.request, teamId, mate, "viewer");
  await signIn(context.request, email);
  await switchTeam(context.request, teamId);
  return { mate, teamId };
}

test("sharing offers Undo for the latest add only, and keeps it when Undo fails", async ({ context, page }) => {
  const { mate, teamId } = await withTeammate(context, page, "Share undo");
  await call(context.request, "post", `/api/teams/${teamId}/groups`, { name: "ops" });
  await call(context.request, "post", "/api/workflows", {
    name: "shared-flow",
    kind: "WorkflowTemplate",
    nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } }],
    edges: [],
  });
  await page.goto("/");
  await page.getByRole("button", { name: "Actions for shared-flow" }).click();
  await page.getByRole("menuitem", { name: /Share/ }).click();
  const share = page.locator(".modal", { hasText: "Share · shared-flow" });
  const line = share.getByRole("status");
  const rows = share.locator(".team-member-row");
  const who = share.locator("select").first();
  const as = share.locator("select").nth(1);
  // Focus stays where the person has put it while the add is still in flight.
  let release = () => {};
  const held = new Promise<void>((r) => (release = r));
  await page.route("**/grants", async (r) => {
    if (r.request().method() === "POST") await held;
    await r.continue();
  });
  const add = async (relation: string) => {
    await who.selectOption({ label: mate });
    await as.selectOption({ label: relation });
    await share.getByRole("button", { name: "Share", exact: true }).focus();
    await page.keyboard.press("Enter");
  };

  await add("Can view");
  await as.focus();
  release();
  await expect(line).toContainText(`Shared with ${mate}: Can view.`);
  await expect(as).toBeFocused();
  await expect(rows).toHaveCount(1);

  await add("Can edit");
  await expect(line).toContainText(": Can edit.");
  await expect(line).not.toContainText(": Can view.");
  await expect(who).toBeFocused();
  await expect(line.getByRole("button", { name: "Undo" })).toHaveCount(1);
  await expect(rows).toHaveCount(2);

  await page.route("**/grants/**", (r) =>
    r.request().method() === "DELETE" ? r.fulfill({ status: 500, body: "undo broke" }) : r.continue(),
  );
  await line.getByRole("button", { name: "Undo" }).click();
  await expect(share.locator(".modal-error")).toContainText("The server hit a problem.");
  await expect(line).toContainText(": Can edit.");
  await expect(rows).toHaveCount(2);

  await page.unroute("**/grants/**");
  await line.getByRole("button", { name: "Undo" }).click();
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText("Can view");
  await expect(line).toBeEmpty();
  await expect(share.locator(".modal-error")).toHaveCount(0);

  // Sharing what is already shared adds nothing, so there is no Undo that would take the access they had.
  const shareAgain = async () => {
    const again = page.waitForResponse((r) => r.url().endsWith("/grants") && r.request().method() === "POST");
    // The dialog reads its list again after the share. Left in flight, that read would take the next one-time route.
    let shared = false;
    const reread = page.waitForResponse((r) => {
      if (!r.url().endsWith("/grants")) return false;
      if (r.request().method() === "POST") shared = true;
      return shared && r.request().method() === "GET";
    });
    await add("Can view");
    expect((await again).status()).toBe(200);
    await reread;
    await expect(who).toHaveValue("");
    await expect(line).toBeEmpty();
    await expect(rows).toHaveCount(1);
  };
  await shareAgain();
  // Nor when the dialog's own list is out of date, as when somebody else shared it since it opened.
  await page.route("**/grants", (r) => r.fulfill({ json: [] }), { times: 1 });
  await share.getByRole("button", { name: "Close" }).click();
  await page.getByRole("button", { name: "Actions for shared-flow" }).click();
  await page.getByRole("menuitem", { name: /Share/ }).click();
  await expect(share).toContainText("Not shared with anyone by name yet.");
  await expect(share).toContainText("Your team's roles already give access");
  await shareAgain();
  // Nor when the list cannot be read, since it is then unknown whether the share is new.
  await page.route(
    "**/grants",
    (r) => (r.request().method() === "GET" ? r.fulfill({ status: 500, body: "no list" }) : r.fallback()),
    { times: 1 },
  );
  await shareAgain();

  // A group is named as one. Revoking another row leaves its line, and revoking its own takes it.
  await who.selectOption({ label: "ops (group)" });
  await as.selectOption({ label: "Can edit" });
  await share.getByRole("button", { name: "Share", exact: true }).click();
  await expect(line).toContainText("Shared with ops (group): Can edit.");
  await rows.filter({ hasText: "Can view" }).getByRole("button", { name: "Revoke" }).click();
  await share.getByRole("button", { name: "Remove access" }).click();
  await expect(rows).toHaveCount(1);
  await expect(line).toContainText("Shared with ops (group): Can edit.");
  await rows.filter({ hasText: "Can edit" }).getByRole("button", { name: "Revoke" }).click();
  await share.getByRole("button", { name: "Remove access" }).click();
  await expect(rows).toHaveCount(0);
  await expect(line).toBeEmpty();

  // An earlier add's line does not outlast a later share that added nothing.
  await add("Can view");
  await expect(line).toContainText(`Shared with ${mate}: Can view.`);
  await expect(rows).toHaveCount(1);
  await shareAgain();

  // An answer that beats the next frame leaves the focus on the disabled Share button.
  await page.evaluate(() => {
    const real = window.fetch;
    window.fetch = (input, init) =>
      String(input).endsWith("/grants")
        ? // A real Response reads its body in a later task, which lets a frame in.
          Promise.resolve({ ok: true, status: 200, json: async () => ({}), text: async () => "[]" } as Response)
        : real(input, init);
  });
  await add("Can view");
  await expect(who).toHaveValue("");
  await expect(who).toBeFocused();
});

test("a personal token needs a name that is not only spaces", async ({ context, page }) => {
  await asNewOwner(context, page, "Named tokens");
  const posts: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().endsWith("/api/tokens")) posts.push(r.url());
  });
  await page.goto("/settings/tokens");
  const name = page.getByRole("textbox", { name: "Token name", exact: true });
  const create = page.getByRole("button", { name: "Create token", exact: true });
  await expect(name).toHaveAccessibleDescription("Name the token so you can tell it apart later.");
  await expect(page.getByText("Name the token so you can tell it apart later.")).toBeVisible();

  for (const value of ["", "   "]) {
    await name.fill(value);
    await expect(create).toHaveAttribute("aria-disabled", "true");
    await name.press("Enter");
    await create.click({ force: true });
  }
  await name.fill("ci");
  await expect(create).not.toHaveAttribute("aria-disabled");
  await create.click();
  await expect(page.locator(".token-plaintext")).toBeVisible();
  expect(posts).toHaveLength(1);
});

test("an unknown settings address says so, after Loading, and never shows People", async ({ context, page }) => {
  await asNewOwner(context, page, "No such page");
  let release = () => {};
  const held = new Promise<void>((r) => (release = r));
  await page.route("**/api/teams", async (r) => {
    await held;
    await r.continue();
  });
  const people = page.locator(".settings-team");
  await page.goto("/settings/nonsense%3Cb%3E");
  await expect(page.locator(".settings-main").getByRole("status")).toHaveText("Loading…");
  await expect(people).toBeHidden();
  release();
  const block = page.locator(".settings-denied");
  await expect(block).toContainText("There is no settings page called nonsense<b>.");
  await expect(people).toBeHidden();
  await expect(page.locator(".settings-item[aria-current]")).toHaveCount(0);
  await block.getByRole("link").click();
  await expect(page).toHaveURL(/\/settings\/team$/);
  await expect(block).toHaveCount(0);

  // A team read that fails is an answer too.
  await page.unroute("**/api/teams");
  await page.route("**/api/teams", (r) => r.fulfill({ status: 500, body: "no teams" }));
  await page.goto("/settings/nonsense");
  await expect(block).toContainText("There is no settings page called nonsense.");
  await page.unroute("**/api/teams");

  // A real team pane that arrives late is not called unknown.
  await page.goto("/settings/scoping");
  await expect(people).toBeVisible();
  await expect(block).toHaveCount(0);
});

test("removing someone from a group asks first", async ({ context, page }) => {
  const { mate, teamId } = await withTeammate(context, page, "Group confirm");
  const invited = freshEmail("invited");
  await call(context.request, "post", `/api/teams/${teamId}/invites`, { email: invited, role: "viewer" });
  const pane = await openTeamPane(page, "Groups");
  await pane.getByPlaceholder("New group name").fill("operators");
  await pane.getByRole("button", { name: "Create group" }).click();
  const group = pane.locator(".team-group", { hasText: "operators" });
  await group.locator(".team-group-head button").first().click();
  await group.getByLabel("Add a teammate").selectOption({ label: mate });
  await group.getByRole("button", { name: "Add", exact: true }).click();
  const person = group.locator(".team-person", { hasText: mate });

  await person.getByRole("button", { name: "Remove" }).click();
  const ask = page.getByRole("alertdialog", { name: `Remove ${mate}?` });
  await expect(ask.getByRole("button", { name: "Keep" })).toBeFocused();
  await page.keyboard.press("Enter");
  await expect(ask).toHaveCount(0);
  await expect(person).toBeVisible();

  await person.getByRole("button", { name: "Remove" }).click();
  await ask.getByRole("button", { name: "Remove" }).click();
  await expect(person).toHaveCount(0);

  await group.getByLabel("Add a teammate").selectOption({ label: `${invited} (invited)` });
  await group.getByRole("button", { name: "Add", exact: true }).click();
  const pending = group.locator(".team-person", { hasText: invited });
  const askPending = page.getByRole("alertdialog", { name: `Remove ${invited}?` });
  await pending.getByRole("button", { name: "Remove" }).click();
  await askPending.getByRole("button", { name: "Keep" }).click();
  await expect(pending).toBeVisible();
  await pending.getByRole("button", { name: "Remove" }).click();
  await expect(askPending).toContainText("when they accept the invite");
  await askPending.getByRole("button", { name: "Remove" }).click();
  await expect(pending).toHaveCount(0);
});
