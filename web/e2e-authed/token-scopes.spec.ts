// A token already pasted into every client gets new scopes in place, and the list
// names each scope the way the picker does, with the raw name on hover.
import { test, expect, type Page } from "@playwright/test";
import {
  AUTHED_API_ORIGIN,
  asNewOwner,
  freshEmail,
  openEditor,
  signIn,
  signUp,
} from "./authed";

async function openTokens(page: Page) {
  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "API tokens", exact: true })
    .click();
  await expect(page.getByRole("heading", { name: "API tokens" })).toBeVisible();
}

test("a personal token gains the Git scopes and keeps its secret", async ({
  page,
  context,
}) => {
  const email = freshEmail("tokenscopes");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await openEditor(page);
  await openTokens(page);

  await page.getByPlaceholder("What is this token for?").fill("mcp-client");
  await page.getByRole("button", { name: "Create token" }).click();
  const secret = page.locator(".token-plaintext");
  await expect(secret).toBeVisible({ timeout: 15_000 });
  const token = ((await secret.textContent()) ?? "").trim();
  await page.getByRole("button", { name: "Done" }).click();

  const row = page.locator(".token-list .data-row", { hasText: "mcp-client" });
  const scopes = row.locator(".token-scope-list");
  await expect(scopes).toHaveText("Read runs");
  await expect(scopes).toHaveAttribute("title", "Read runs (runs:read)");

  const auth = { headers: { Authorization: `Bearer ${token}` } };
  const gitStatus = () =>
    context.request.get(`${AUTHED_API_ORIGIN}/api/v1/git/status`, auth);
  expect((await gitStatus()).status()).toBe(403);

  await row.getByRole("button", { name: "Edit scopes" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit scopes for mcp-client" });
  await expect(dialog).toContainText("reconnect it to see the tools");
  await expect(
    dialog.getByRole("checkbox", { name: "Read runs", exact: true }),
  ).toBeChecked();
  await dialog.getByRole("checkbox", { name: "Read Git links", exact: true }).check();
  await dialog
    .getByRole("checkbox", { name: "Link, sync and push to Git", exact: true })
    .check();
  await dialog.getByRole("button", { name: "Save scopes" }).click();
  await expect(dialog).toHaveCount(0);

  await expect(scopes).toHaveText(
    "Read runs, Read Git links, Link, sync and push to Git",
  );
  await expect(scopes).toHaveAttribute(
    "title",
    "Read runs (runs:read)\nRead Git links (git:read)\nLink, sync and push to Git (git:write)",
  );
  // The same secret, and its very next call has the new scope.
  expect((await gitStatus()).status()).toBe(200);
});

test("an owner narrows a team token's scopes", async ({ page, context }) => {
  await asNewOwner(context, page, "Scope edit crew");
  await openTokens(page);
  await page.getByRole("tab", { name: "Team" }).click();

  await page.getByLabel("Team token name").fill("deploy-bot");
  await page
    .getByRole("group", { name: "Team token scopes" })
    .getByRole("checkbox", { name: "Start and stop runs", exact: true })
    .check();
  await page.getByRole("button", { name: "Create team token" }).click();
  await expect(page.locator(".token-plaintext")).toBeVisible({ timeout: 15_000 });
  await page.getByRole("button", { name: "Done" }).click();

  const row = page.locator(".team-token-list .data-row", { hasText: "deploy-bot" });
  await expect(row).toContainText("Read runs, Start and stop runs");

  await row.getByRole("button", { name: "Edit scopes" }).click();
  const dialog = page.getByRole("dialog", { name: "Edit scopes for deploy-bot" });
  await dialog.getByRole("checkbox", { name: "Read runs", exact: true }).uncheck();
  await dialog.getByRole("button", { name: "Save scopes" }).click();
  await expect(dialog).toHaveCount(0);

  await expect(row).toContainText("Start and stop runs");
  await expect(row).not.toContainText("Read runs");
});
