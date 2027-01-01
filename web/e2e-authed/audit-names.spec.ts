import { test, expect, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import { apiFetch, call, freshEmail, openEditor, signIn, signUp } from "./authed";

async function openLog(page: Page) {
  await openEditor(page);
  await openHeaderItem(page, "Audit log");
  return page.getByRole("region", { name: "Audit log" });
}

test("a grant names its Argo instance, and an older token row finds the token's name", async ({
  page,
  context,
}) => {
  const email = freshEmail("names");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { id: connectorId } = await call<{ id: string }>(context.request, "post", "/api/connectors", {
    name: "prod",
  });
  for (const argoInstanceId of ["blue", "green"]) {
    await call(context.request, "post", "/api/dispatch-scopes/grants", {
      connectorId,
      argoInstanceId,
      namespace: "team-ns",
      role: "editor",
    });
  }
  const { id } = await call<{ id: string }>(context.request, "post", "/api/tokens", {
    name: "ci poller",
    scopes: ["workflows:read"],
  });
  // A scope edit records no name, as older rows don't.
  const edit = await apiFetch(context.request, "patch", `/api/tokens/${id}`, { scopes: ["runs:read"] });
  expect(edit.status()).toBe(200);
  expect((await apiFetch(context.request, "delete", `/api/tokens/${id}`)).status()).toBe(204);

  const log = await openLog(page);
  for (const instance of ["blue", "green"]) {
    await expect(log.locator(".audit-row", { hasText: new RegExp(`dispatch to prod .*${instance}`) })).toHaveCount(1);
  }
  await expect(log.locator(".audit-row", { hasText: "apitoken.update" })).toContainText("ci poller");
});

test("a row whose object's name survives nowhere says the name is not known", async ({ page, context }) => {
  const email = freshEmail("unnamed");
  await signUp(context.request, email);
  await signIn(context.request, email);
  // Only rows written before names were recorded are like this, so the answer is given here.
  const row = (action: string, objectType: string, objectId: string) => ({
    id: objectId,
    occurredAt: new Date().toISOString(),
    action,
    objectType,
    objectId,
    objectDeleted: true,
    outcome: "success",
  });
  await page.route(/\/api\/audit(\?|$)/, (route) =>
    route.fulfill({
      json: [
        row("group.member.add", "group", "0123456789abcdef"),
        row("apitoken.update", "api_token", "fedcba9876543210"),
      ],
    }),
  );
  const log = await openLog(page);
  await expect(log).toContainText("a deleted group whose name is not known (01234567)");
  await expect(log).toContainText("an API token whose name is not known (fedcba98)");
});
