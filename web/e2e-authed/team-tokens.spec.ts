import { test, expect, type Page } from "@playwright/test";
import {
  AUTHED_API_ORIGIN,
  addMember,
  asNewOwner,
  freshEmail,
  openEditor,
  signIn,
  signUp,
  switchTeam,
} from "./authed";

async function openTeamTokens(page: Page) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "API tokens", exact: true })
    .click();
  await expect(page.getByRole("heading", { name: "API tokens" })).toBeVisible();
  await page.getByRole("tab", { name: "Team" }).click();
}

test("an owner makes, uses and revokes a team token", async ({ page, context }) => {
  const { email } = await asNewOwner(context, page, "Team token crew");
  await openTeamTokens(page);

  await page.getByLabel("Team token name").fill("ci-provisioner");
  await page.getByRole("button", { name: "Create team token" }).click();
  const secret = page.locator(".token-plaintext");
  await expect(secret).toBeVisible({ timeout: 15_000 });
  const token = ((await secret.textContent()) ?? "").trim();
  expect(token.startsWith("dwk_")).toBe(true);
  await page.getByRole("button", { name: "Done" }).click();

  const row = page.locator(".team-token-list .data-row", { hasText: "ci-provisioner" });
  await expect(row).toContainText(email);
  await expect(row).toContainText("ACTIVE");

  const auth = { headers: { Authorization: `Bearer ${token}` } };
  expect((await context.request.get(`${AUTHED_API_ORIGIN}/api/v1/runs`, auth)).status()).toBe(200);

  // The personal tab never lists it.
  await page.getByRole("tab", { name: "Personal" }).click();
  await expect(page.getByText("ci-provisioner")).toHaveCount(0);
  await page.getByRole("tab", { name: "Team" }).click();

  await row.getByRole("button", { name: "Revoke" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Revoke" }).click();
  await expect(row).toContainText("REVOKED");
  expect((await context.request.get(`${AUTHED_API_ORIGIN}/api/v1/runs`, auth)).status()).toBe(401);
});

test("an owner trusts a GitHub repository and can take it back", async ({ page, context }) => {
  const { teamId } = await asNewOwner(context, page, "Trust crew");
  await openTeamTokens(page);

  const trust = page.getByRole("region", { name: "GitHub Actions" });
  // The step to paste already names this team.
  await expect(trust.locator(".github-trust-snippet pre")).toContainText(`\\"teamId\\":\\"${teamId}\\"`);
  await trust.getByLabel("Repository").fill("acme/infra");
  await trust.getByLabel("Ref").fill("refs/heads/main");
  await trust.getByRole("button", { name: "Trust repository" }).click();
  const rule = trust.locator(".github-trust-list .data-row", { hasText: "acme/infra" });
  await expect(rule).toContainText("refs/heads/main");

  // Scopes change in place, so a workflow is never between a remove and an add.
  await rule.getByRole("button", { name: "Edit scopes" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit scopes for acme/infra" });
  await expect(dialog).toContainText("within 15 minutes");
  await dialog.getByRole("checkbox", { name: "Read Git links", exact: true }).check();
  await dialog.getByRole("button", { name: "Save scopes" }).click();
  await expect(dialog).toHaveCount(0);
  await expect(rule).toContainText("Read Git links");

  // A pattern that could match more than it shows is refused where it is typed.
  await trust.getByLabel("Repository").fill("acme/*");
  await trust.getByRole("button", { name: "Trust repository" }).click();
  await expect(page.locator(".modal-error")).toContainText("owner/name");

  await rule.getByRole("button", { name: "Remove" }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Remove" }).click();
  await expect(trust).toContainText("No repositories trusted yet.");
});

test("an editor is told team tokens are for Owners and Admins", async ({ browser }) => {
  const ownerCtx = await browser.newContext();
  const editorEmail = freshEmail("tteditor");
  const editorCtx = await browser.newContext();
  await signUp(editorCtx.request, editorEmail);

  const ownerPage = await ownerCtx.newPage();
  const { teamId } = await asNewOwner(ownerCtx, ownerPage, "Editors crew");
  await addMember(ownerCtx.request, teamId, editorEmail, "editor");

  await signIn(editorCtx.request, editorEmail);
  await switchTeam(editorCtx.request, teamId);
  const page = await editorCtx.newPage();
  await openEditor(page);
  await openTeamTokens(page);
  await expect(page.getByTestId("team-tokens-refused")).toHaveText(
    "Only the team's Owners and Admins can see and manage team tokens.",
  );
  await ownerCtx.close();
  await editorCtx.close();
});
