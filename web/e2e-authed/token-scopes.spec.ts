// A token already pasted into every client gets new scopes in place, and the list
// names each scope the way the picker does, with the raw name on hover.
import { execFileSync } from "node:child_process";
import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import {
  AUTHED_API_ORIGIN,
  asNewOwner,
  call,
  freshEmail,
  openEditor,
  signIn,
  signUp,
} from "./authed";

async function openTokens(page: Page) {
  await openHeaderItem(page, "API tokens");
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

test("the token page's two calls can be pasted as they are", async ({ page, context }) => {
  const email = freshEmail("example");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { id } = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    name: "nightly",
    nodes: [],
    edges: [],
  });
  await openEditor(page);
  await openTokens(page);
  await page.getByPlaceholder("What is this token for?").fill("starter");
  await page.getByRole("checkbox", { name: "Start and stop runs", exact: true }).check();
  await page.getByRole("button", { name: "Create token" }).click();
  const secret = page.locator(".token-plaintext");
  await expect(secret).toBeVisible({ timeout: 15_000 });
  const token = ((await secret.textContent()) ?? "").trim();

  const start = (await page.getByLabel("Start a run", { exact: true }).textContent()) ?? "";
  const read = (await page.getByLabel("Read its result", { exact: true }).textContent()) ?? "";
  await expect(page.getByRole("button", { name: "Copy Start a run" })).toBeVisible();
  await expect(page.getByRole("button", { name: "Copy Read its result" })).toBeVisible();
  const where = page.locator(".token-example");
  await expect(where).toContainText("/workflows/<id>");
  await expect(where).toContainText("/workflows/WORKFLOW_ID/clusters");

  // Pasted into a shell with the placeholders filled in. No cluster is enrolled here, so the
  // start gets as far as looking for one and the read finds no such run.
  const paste = (command: string) =>
    execFileSync("bash", ["-c", `${command.replace("curl ", "curl -sS -w '\\n%{http_code}' ")}`], {
      env: { ...process.env, DAGWEAVE_TOKEN: token },
    }).toString();
  const started = paste(
    start.replace("WORKFLOW_ID", id).replace("CONNECTOR_ID", "no-such-cluster").replace("NAMESPACE", "argo"),
  );
  // The API's own answer, so the address, the scope and the body were right.
  expect(started).toMatch(/^\{"error":".* not found"\}\s+404$/);
  expect(paste(read.replace("RUN_ID", "no-such-run"))).toMatch(/\n404$/);
  expect(
    paste(
      `curl -H "Authorization: Bearer $DAGWEAVE_TOKEN" ${AUTHED_API_ORIGIN}/api/v1/workflows/${id}/clusters`,
    ),
  ).toMatch(/\n200$/);
});
