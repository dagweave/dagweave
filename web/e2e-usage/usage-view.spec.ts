import { test, expect } from "@playwright/test";
import { freshEmail, openEditor, openTeamPane, PASSWORD } from "../e2e-authed/authed";
import { openHeaderItem } from "../e2e/support/header";

test("viewing usage is recorded as usage.view in the audit log", async ({ page, context }) => {
  const data = { email: freshEmail("usage"), password: PASSWORD };
  for (const path of ["/api/auth/signup", "/api/auth/login"]) {
    const res = await context.request.post(path, { headers: { "x-requested-with": "dagweave-e2e" }, data });
    expect(res.ok(), `${path}: ${res.status()}`).toBe(true);
  }
  await openEditor(page);

  const pane = await openTeamPane(page, "Log storage");
  await expect(pane.getByRole("region", { name: "Log storage" })).toBeVisible();

  await page.goto("/");
  await openHeaderItem(page, "Audit log");
  const log = page.getByRole("region", { name: "Audit log" });
  await log.getByLabel("Reads").selectOption("only");
  await expect(log.locator(".audit-row", { hasText: "usage.view" })).toHaveCount(1);
});
