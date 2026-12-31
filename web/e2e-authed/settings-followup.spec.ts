import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { asNewOwner, call, openTeamPane, withMail } from "./authed";

// L5 follow-up on a signed-in instance: invite links, Notifications, the leave guard, Audit and the
// Share and People cross-links.

const list = (page: Page) => page.getByRole("navigation", { name: "Settings" });

test("an invite link opens on the address the app is served from, not the API's", async ({ context, page }) => {
  await asNewOwner(context, page, "Invite Origin Co");
  const pane = await openTeamPane(page, "People");
  await pane.getByPlaceholder("Email address").fill(`origin-${Date.now()}@example.test`);
  await pane.getByRole("button", { name: "Invite", exact: true }).click();
  const link = pane.getByLabel("Invite link");
  await expect(link).toHaveValue(/\/invite\?token=./);
  const origin = new URL(page.url()).origin;
  expect(new URL(await link.inputValue()).origin).toBe(origin);
  // The pending row's own copy comes from the same link.
  await page.reload();
  const row = (await openTeamPane(page, "People")).locator(".team-person.pending");
  await expect(row).toHaveCount(1);
});

test("a team starts with the run-failure alert on, and the pane shows status, rate and a preview", async ({ context, page }) => {
  await withMail(page);
  await asNewOwner(context, page, "Notify Default Co");
  await page.goto("/settings/notifications");
  const failure = page.getByLabel("Alert when a run fails");
  await expect(failure).toBeChecked();
  await expect(page.getByTestId("notif-status")).toBeVisible();
  await expect(page.getByTestId("notif-rate")).toBeVisible();
  await expect(page.getByTestId("notif-preview")).toBeVisible();
  await failure.uncheck();
  await expect(page.getByTestId("notif-preview")).toHaveCount(0);
  await expect(page.getByTestId("notif-status")).not.toHaveText("");
});

test("an unsaved notification change asks before leaving the pane, and a saved one does not", async ({ context, page }) => {
  await asNewOwner(context, page, "Notify Guard Co");
  await page.goto("/settings/notifications");
  const failure = page.getByLabel("Alert when a run fails");
  await expect(failure).toBeChecked();
  await failure.uncheck();
  await list(page).getByRole("link", { name: "People", exact: true }).click();
  const ask = page.getByRole("alertdialog", { name: "Leave this pane?" });
  await expect(ask).toBeVisible();
  await ask.getByRole("button", { name: "Stay" }).click();
  await expect(failure).not.toBeChecked();

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByRole("button", { name: "Saved", exact: true })).toBeVisible();
  await list(page).getByRole("link", { name: "People", exact: true }).click();
  await expect(ask).toHaveCount(0);
  expect(new URL(page.url()).pathname).toBe("/settings/people");
});

test("an invite email typed and not sent asks before leaving People", async ({ context, page }) => {
  await asNewOwner(context, page, "People Guard Co");
  const pane = await openTeamPane(page, "People");
  await pane.getByPlaceholder("Email address").fill("someone@example.test");
  await list(page).getByRole("link", { name: "Notifications", exact: true }).click();
  await expect(page.getByRole("alertdialog", { name: "Leave this pane?" })).toBeVisible();
});

test("the Audit pane opens on changes only, and its header row is one face", async ({ context, page }) => {
  await asNewOwner(context, page, "Audit Head Co");
  await page.goto("/settings/audit");
  const log = page.getByRole("region", { name: "Audit log" });
  await expect(log.locator(".audit-head")).toBeVisible();
  await expect(log.getByLabel("Reads")).toHaveValue("hide");
  await expect(log.getByLabel("Action")).toBeVisible();
  const heads = log.locator(".audit-head > span");
  const faces = await heads.evaluateAll((els) =>
    els.map((el) => {
      const s = getComputedStyle(el);
      return [s.fontFamily, s.fontSize, s.fontWeight, s.textTransform, s.color].join("|");
    }),
  );
  expect(faces.length).toBeGreaterThanOrEqual(5);
  expect(new Set(faces).size).toBe(1);
});

test("Share points at People and People points at Share", async ({ context, page }) => {
  await asNewOwner(context, page, "Cross Link Co");
  const name = `xlink-${Date.now()}`;
  await call(context.request, "post", "/api/workflows", { name, nodes: [], edges: [] });
  await page.goto("/");
  await page.getByRole("link", { name: "Workflows", exact: true }).click();
  const row = page.locator(".ws-item").filter({ hasText: name });
  await row.getByRole("button", { name: "Actions" }).click();
  await page.getByRole("menu").getByRole("menuitem", { name: "Share", exact: true }).click();
  await expect(page.locator(".modal.code").filter({ hasText: "Share ·" })).toBeVisible();
  const link = page.getByTestId("share-people-link").getByRole("link");
  await expect(link).toHaveAttribute("href", "/settings/people");

  await page.goto("/settings/people");
  await expect(page.locator(".team-pane").getByRole("link", { name: "Workflows", exact: true })).toBeVisible();
});

const leaveAsk = (page: Page) => page.getByRole("alertdialog", { name: "Leave this pane?" });

test("typed and unsaved input on Sign-in, Security, API tokens and Organisation asks before leaving", async ({ context, page }) => {
  await asNewOwner(context, page, "Guard Sweep Co");
  await openTeamPane(page, "People");
  await expect(list(page).getByRole("link", { name: "Sign-in" })).toBeVisible();
  const cases: [string, () => Promise<void>][] = [
    ["Sign-in", () => page.getByLabel(/Workspace domain|Email domain|GitHub organisation/).fill("typed.example")],
    ["Security", () => page.getByLabel("New password").fill("a-long-password-1")],
    ["API tokens", () => page.getByLabel("Token name").fill("ci token")],
    ["Organisation", () => page.getByLabel(/New organisation name|Team id to invite/).first().fill("Some Org")],
  ];
  for (const [label, type] of cases) {
    await list(page).getByRole("link", { name: label, exact: true }).click();
    await type();
    await list(page).getByRole("link", { name: "Notifications", exact: true }).click();
    await expect(leaveAsk(page), label).toBeVisible();
    await leaveAsk(page).getByRole("button", { name: "Leave" }).click();
    await expect(leaveAsk(page)).toHaveCount(0);
  }
});

// A load that lands after the user has typed must not wipe what they typed. The route holds the answer back
// until after the fill, which is what a slow server or a window refocus does.
test("a Sign-in load that lands after typing does not wipe the typed domain", async ({ context, page }) => {
  await asNewOwner(context, page, "Late Load Co");
  await openTeamPane(page, "People");
  let release: () => void = () => {};
  const held = new Promise<void>((resolve) => (release = resolve));
  await page.route(/\/api\/teams\/[^/]+\/sso$/, async (route) => {
    await held;
    await route.continue();
  });
  await list(page).getByRole("link", { name: "Sign-in", exact: true }).click();
  const field = page.getByLabel(/Workspace domain|Email domain|GitHub organisation/);
  await field.fill("typed.example");
  release();
  await page.waitForResponse(/\/api\/teams\/[^/]+\/sso$/);
  await expect(field).toHaveValue("typed.example");
  await list(page).getByRole("link", { name: "Notifications", exact: true }).click();
  await expect(leaveAsk(page)).toBeVisible();
});

// The test server has only a Google client, and the provider select shows with more than one, so the
// connection is mocked. `saved` is what the server holds; a test changes it to stand for another tab.
async function mockSSO(page: Page, domain: string, provider: string) {
  const none = { domain: "", adminSubject: "", verified: false, enforced: false, machineSignInDays: 7 };
  const providers = [
    { id: "google", name: "Google" },
    { id: "oidc", name: "Okta" },
  ];
  const saved = { ...none, domain, provider, providers };
  await page.route(/\/api\/teams\/[^/]+\/sso$/, async (route) => {
    const method = route.request().method();
    if (method === "PUT") Object.assign(saved, route.request().postDataJSON());
    if (method === "DELETE") Object.assign(saved, none);
    await route.fulfill({ json: saved });
  });
  return saved;
}

const providerSelect = (page: Page) => page.getByLabel("Sign-in provider");
const domainField = (page: Page) => page.getByLabel(/Workspace domain|Email domain|GitHub organisation/);
const refocus = (page: Page) => page.evaluate(() => window.dispatchEvent(new Event("focus")));

test("a window focus reload keeps the picked sign-in provider", async ({ context, page }) => {
  await asNewOwner(context, page, "Kept Provider Co");
  const saved = await mockSSO(page, "one.example", "google");
  await openTeamPane(page, "Sign-in");
  await expect(domainField(page)).toHaveValue("one.example");
  await providerSelect(page).selectOption("oidc");
  // The untouched domain follows the second answer, which shows that the reload was applied.
  saved.domain = "two.example";
  await refocus(page);
  await expect(domainField(page)).toHaveValue("two.example");
  await expect(providerSelect(page)).toHaveValue("oidc");

  // The pick is unsaved, so leaving asks, and it is gone on the way back.
  await list(page).getByRole("link", { name: "Notifications", exact: true }).click();
  await leaveAsk(page).getByRole("button", { name: "Leave" }).click();
  await list(page).getByRole("link", { name: "Sign-in", exact: true }).click();
  await expect(providerSelect(page)).toHaveValue("google");
});

test("a window focus reload follows the saved sign-in provider when none was picked", async ({ context, page }) => {
  await asNewOwner(context, page, "Followed Provider Co");
  const saved = await mockSSO(page, "one.example", "google");
  await openTeamPane(page, "Sign-in");
  await expect(domainField(page)).toHaveValue("one.example");
  saved.provider = "oidc";
  await refocus(page);
  await expect(providerSelect(page)).toHaveValue("oidc");
});

test("saving or removing a sign-in connection leaves no provider pick behind", async ({ context, page }) => {
  await asNewOwner(context, page, "Reset Provider Co");
  const saved = await mockSSO(page, "", "google");
  await openTeamPane(page, "Sign-in");
  await domainField(page).fill("one.example");
  await page.getByRole("button", { name: "Save domain" }).click();
  await expect(page.getByRole("button", { name: "Remove", exact: false }).first()).toBeVisible();
  saved.provider = "oidc";
  await refocus(page);
  await expect(providerSelect(page)).toHaveValue("oidc");

  await page.locator("button.team-danger", { hasText: "Remove" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove", exact: true }).click();
  await expect(domainField(page)).toHaveValue("");
  await expect(providerSelect(page)).toHaveValue("google");
});

// Opens the Sign-in pane and waits for the connection to be on screen, so no check passes before it is.
async function openSignIn(context: BrowserContext, page: Page, org: string, domain: string, provider: string) {
  await asNewOwner(context, page, org);
  const saved = await mockSSO(page, domain, provider);
  await openTeamPane(page, "Sign-in");
  await expect(providerSelect(page)).toHaveValue(domain ? provider : "google");
  await expect(domainField(page)).toHaveValue(domain);
  return saved;
}

const openPane = async (page: Page, name: string) => {
  await list(page).getByRole("link", { name, exact: true }).click();
};

const onPane = (page: Page, path: string) => expect.poll(() => new URL(page.url()).pathname).toBe(`/settings/${path}`);

for (const [state, domain, saved, other] of [
  ["a saved connection", "one.example", "oidc", "google"],
  ["no saved connection", "", "google", "oidc"],
]) {
  test.describe(`with ${state}`, () => {
    test("changing only the sign-in provider asks before leaving the pane", async ({ context, page }) => {
      await openSignIn(context, page, `Ask Provider ${other} Co`, domain, saved);
      await providerSelect(page).selectOption(other);
      await openPane(page, "Notifications");
      await leaveAsk(page).getByRole("button", { name: "Leave" }).click();
      await onPane(page, "notifications");
      await openPane(page, "People");
      await onPane(page, "people");
      await expect(leaveAsk(page)).toHaveCount(0);
      await openPane(page, "Sign-in");
      await expect(providerSelect(page)).toHaveValue(saved);
    });

    test("an unchanged sign-in provider does not ask before leaving the pane", async ({ context, page }) => {
      await openSignIn(context, page, `Quiet Provider ${other} Co`, domain, saved);
      await openPane(page, "Notifications");
      await onPane(page, "notifications");
      await expect(leaveAsk(page)).toHaveCount(0);
      await openPane(page, "Sign-in");
      await providerSelect(page).selectOption(other);
      await providerSelect(page).selectOption(saved);
      await openPane(page, "Notifications");
      await onPane(page, "notifications");
      await expect(leaveAsk(page)).toHaveCount(0);
    });
  });
}

// Changing a pick back is no pick: a connection saved in another tab still moves the select.
test("a sign-in provider changed back follows a connection saved elsewhere", async ({ context, page }) => {
  const saved = await openSignIn(context, page, "Changed Back Co", "", "google");
  await providerSelect(page).selectOption("oidc");
  await providerSelect(page).selectOption("google");
  Object.assign(saved, { domain: "one.example", provider: "oidc" });
  await refocus(page);
  await expect(domainField(page)).toHaveValue("one.example");
  await expect(providerSelect(page)).toHaveValue("oidc");
  await openPane(page, "Notifications");
  await onPane(page, "notifications");
  await expect(leaveAsk(page)).toHaveCount(0);
});

test("removing a sign-in connection leaves no unsaved provider behind", async ({ context, page }) => {
  await openSignIn(context, page, "Removed Provider Co", "one.example", "oidc");
  await page.locator("button.team-danger", { hasText: "Remove" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove", exact: true }).click();
  await expect(domainField(page)).toHaveValue("");
  await expect(providerSelect(page)).toHaveValue("google");
  await openPane(page, "Notifications");
  await onPane(page, "notifications");
  await expect(leaveAsk(page)).toHaveCount(0);
});

test("the notification rate line stops talking about failed runs once that alert is off", async ({ context, page }) => {
  await withMail(page);
  await asNewOwner(context, page, "Notify Rate Co");
  await page.goto("/settings/notifications");
  await expect(page.getByTestId("notif-rate")).toContainText("run fails");
  await page.getByLabel("Alert when a run fails").uncheck();
  await expect(page.getByTestId("notif-rate")).not.toContainText("run fails");
});

test("at 390 the Audit filter selects are wide enough to read", async ({ context, page }) => {
  await asNewOwner(context, page, "Audit Narrow Co");
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/settings/audit");
  const log = page.getByRole("region", { name: "Audit log" });
  for (const name of ["Reads", "Action"]) {
    const box = await log.getByLabel(name).boundingBox();
    expect(box!.width, name).toBeGreaterThan(120);
  }
});
