import { test, expect } from "@playwright/test";

// The onboarding tour sends every new user to Add a trigger and Add a step,
// and both open a searchable picker. onboarding-claims.spec.ts checks the controls
// the tour names exist; this checks the search.
//
// The step picker carries every core step and the whole catalog, so typing is how
// anyone finds anything in it.
test("the picker's search narrows the list to what was typed", async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");

  await page.getByRole("button", { name: "Add a step" }).click();
  const picker = page.locator(".node-picker");
  await expect(picker).toBeVisible();

  const names = picker.locator(".node-picker-name");
  const all = await names.count();
  // Without this the narrowing below could be narrowing from nothing.
  expect(all).toBeGreaterThan(3);

  // The placeholder ends in a real ellipsis, not three dots, so match loosely.
  await picker.getByPlaceholder(/Search steps/).fill("webhook");

  const shown = names.filter({ hasText: /webhook/i });
  await expect(shown.first()).toBeVisible();
  const narrowed = await names.count();
  expect(narrowed).toBeLessThan(all);

  // Every row still on screen has to match somewhere, otherwise "narrowed" only
  // means the list got shorter for some other reason. Name or description, because
  // the search reads both: "Post a message to Discord" is a webhook result, and its
  // description says so ("via an incoming-webhook URL"), which is more useful than
  // matching titles alone.
  for (const row of await picker.locator(".node-picker-item").all()) {
    const text = (await row.innerText()).toLowerCase();
    expect(text).toContain("webhook");
  }

  // And a term nothing carries empties it instead of falling back to everything.
  await picker.getByPlaceholder(/Search steps/).fill("zzzznotathing");
  await expect(names).toHaveCount(0);
});
