import { test, expect } from "@playwright/test";
import { createTeam, freshEmail, openTeamPane, signIn, signUp } from "./authed";

// The Log storage pane's card. This harness hosts no logs, so the usage route is
// stubbed; what is tested is what the card says about it.
const DAY = 24 * 60 * 60 * 1000;

const sentLogs = {
  sentBytes: 62e9,
  since: new Date(Date.now() - 41 * DAY).toISOString(),
  bytesPerDay: 1.5e9,
};

test("the log storage card says what was sent and who sets retention", async ({ context, page }) => {
  test.setTimeout(120_000);
  const owner = freshEmail("logstorage");
  await signUp(context.request, owner);
  await signIn(context.request, owner);
  await createTeam(context.request, "Logs Co");
  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));

  await page.route("**/api/usage", (route) => route.fulfill({ json: sentLogs }));

  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  const pane = await openTeamPane(page, "Log storage");
  const card = pane.getByRole("region", { name: "Log storage" });

  await expect(card).toContainText("about 62.0 GB");
  await expect(card).toContainText("At your current rate, about 1.5 GB a day.");
  await expect(card).toContainText("How long logs are kept is set by the Loki this install reads.");
  await expect(card.getByLabel("Keep logs for")).toHaveCount(0);
});
