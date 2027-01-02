// What the sign-in, invite and single sign-on screens tell people before they act.
// api/signon_clarity_test.go covers the server deciding each of these; answers this server
// can't produce without a real provider are rewritten here.
import { test, expect, type Page } from "@playwright/test";
import {
  asNewOwner,
  call,
  createTeam,
  freshEmail,
  openTeamPane,
  signIn,
  signUp,
  switchTeam,
} from "./authed";

const connection = {
  provider: "google",
  domain: "acme.example",
  adminSubject: "",
  verified: true,
  enforced: false,
  testGroups: [],
  machineSignInDays: 7,
  providers: [
    { id: "google", name: "Google Workspace", redirects: ["https://dagweave.test/api/auth/google/callback"] },
  ],
};

async function verifiedPane(page: Page, writes: string[]) {
  await page.route("**/api/teams/*/sso**", (route) => {
    if (route.request().method() !== "GET") writes.push(route.request().url());
    return route.fulfill({ json: connection });
  });
  return openTeamPane(page, "Sign-in");
}

test("requiring sign-on asks first and says who is signed out", async ({ context, page }) => {
  await asNewOwner(context, page, "Asks Before Requiring");
  const writes: string[] = [];
  const pane = await verifiedPane(page, writes);
  const box = pane.getByRole("checkbox", { name: "Require Google sign-in for this team" });
  await box.click();
  const dialog = page.getByRole("alertdialog", { name: "Require Google sign-in?" });
  await expect(dialog).toContainText("Everyone on Asks Before Requiring with an @acme.example address is signed out now");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(box).not.toBeChecked();
  expect(writes).toEqual([]);
});

test("a different domain on a proved connection asks, and cancel keeps what was typed", async ({ context, page }) => {
  await asNewOwner(context, page, "Asks Before Changing");
  const writes: string[] = [];
  const pane = await verifiedPane(page, writes);
  const domain = pane.getByLabel("Workspace domain");
  await expect(domain).toHaveValue("acme.example");
  await domain.fill("globex.example");
  await pane.getByRole("button", { name: "Save domain" }).click();
  const dialog = page.getByRole("alertdialog", { name: "Change the domain to globex.example?" });
  await expect(dialog).toContainText("The proof for acme.example is cleared.");
  await dialog.getByRole("button", { name: "Cancel" }).click();
  await expect(domain).toHaveValue("globex.example");
  expect(writes).toEqual([]);

  // The same domain in another case changes nothing, so nothing is asked.
  await domain.fill("ACME.example");
  await pane.getByRole("button", { name: "Save domain" }).click();
  await expect.poll(() => writes.length).toBe(1);
  await expect(page.getByRole("alertdialog")).toHaveCount(0);
});

test("the redirect address is shown to copy, and a failed test's reason stays", async ({ context, page }) => {
  const { teamId } = await asNewOwner(context, page, "Shows Its Redirect");
  await page.evaluate(
    (id) => localStorage.setItem(`dagweave-sso-test:${id}`, 'Google Workspace said "access_denied"'),
    teamId,
  );
  const pane = await verifiedPane(page, []);
  await expect(pane).toContainText("https://dagweave.test/api/auth/google/callback");
  await expect(
    pane.getByRole("button", { name: "Copy sign-in redirect address" }),
  ).toBeVisible();
  await expect(pane).toContainText('The last test failed: Google Workspace said "access_denied"');
});

test("a redirect address that can't be copied says so", async ({ context, page }) => {
  // A page served over plain http has no clipboard.
  await page.addInitScript(() => Object.defineProperty(navigator, "clipboard", { value: undefined }));
  await asNewOwner(context, page, "Has No Clipboard");
  const pane = await verifiedPane(page, []);
  const url = "https://dagweave.test/api/auth/google/callback";
  await pane.getByRole("button", { name: "Copy sign-in redirect address" }).click();
  await expect(pane.getByRole("button", { name: "Couldn't copy sign-in redirect address" })).toBeVisible();
});

test("an address that signs in with a provider is told before leaving for it", async ({ page }) => {
  await page.route("**/api/auth/discover", (route) => route.fulfill({ json: { method: "sso", provider: "google" } }));
  await page.goto("/");
  const card = page.locator(".auth-card");
  await card.getByLabel("Email").fill("someone@acme.example");
  await card.getByRole("button", { name: "Next" }).click();
  await expect(card.getByRole("status")).toHaveText(
    "@acme.example addresses sign in with Google, not with a Dagweave password.",
  );
  await expect(card.getByRole("link", { name: "Continue with Google" })).toBeFocused();
  await expect(card.getByLabel("Password")).toHaveCount(0);
  await card.getByRole("button", { name: "Use a different email" }).click();
  await expect(card.getByLabel("Email")).toHaveValue("someone@acme.example");
});

test("a server that sends no mail says so instead of offering a reset link", async ({ page }) => {
  await page.goto("/?forgot=1");
  const card = page.locator(".auth-card");
  await expect(card).toContainText("This server can't send email, so it can't send a reset link.");
  await expect(card.getByRole("button", { name: "Send reset link" })).toHaveCount(0);
});

test("an invite to a team that requires a provider offers only that provider", async ({ page }) => {
  await page.route("**/api/invites/accept", (route) => route.fulfill({ status: 401, json: { error: "unauthorized" } }));
  await page.route("**/api/invites/lookup", (route) =>
    route.fulfill({
      json: { email: "new@acme.example", teamName: "Acme", account: false, direct: true, sso: { provider: "google" } },
    }),
  );
  await page.goto("/invite?token=t1");
  const card = page.locator(".auth-card");
  await expect(card.getByRole("link", { name: "Continue with Google" })).toHaveAttribute(
    "href",
    /\/api\/auth\/google\?invite=t1$/,
  );
  await expect(card).toContainText("Acme signs in with Google.");
  await expect(card.getByLabel("Password")).toHaveCount(0);
});

test("an invite opened by the wrong account names both", async ({ browser, context, page }) => {
  const { teamId, email } = await asNewOwner(context, page, "Wrong Account Co");
  const invited = freshEmail("invited");
  const invite = await call<{ link: string }>(context.request, "post", `/api/teams/${teamId}/invites`, {
    email: invited,
    role: "viewer",
  });
  await page.goto(`/invite?token=${encodeURIComponent(new URL(invite.link).searchParams.get("token") ?? "")}`);
  const card = page.locator(".auth-card");
  await expect(card).toContainText(`You're signed in as ${email}. This invite was sent to ${invited}.`);
  await expect(card.getByRole("button", { name: "Sign out" })).toBeVisible();
});

test("an invite refused to the right account shows the server's reason", async ({ context, page }) => {
  const { email } = await asNewOwner(context, page, "Right Account Co");
  const reason = "you can't do this while impersonating someone";
  await page.route("**/api/invites/accept", (route) => route.fulfill({ status: 403, json: { error: reason } }));
  await page.route("**/api/invites/lookup", (route) =>
    route.fulfill({ json: { email: email.toUpperCase(), teamName: "Acme", account: true, direct: true } }),
  );
  await page.goto("/invite?token=t1");
  const card = page.locator(".auth-card");
  await expect(card).toContainText(reason);
  await expect(card).not.toContainText("This invite was sent to");
});

test("an empty personal team says it is yours", async ({ context, page }) => {
  const email = freshEmail("solo");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await createTeam(context.request, "Somewhere Else");
  const { teams } = await call<{ teams: { id: string; yours?: boolean }[] }>(context.request, "get", "/api/teams");
  await switchTeam(context.request, teams.find((t) => t.yours)!.id);
  await page.goto("/workflows");
  await expect(page.locator(".ws-empty-team")).toContainText("This is your personal team.");
});
