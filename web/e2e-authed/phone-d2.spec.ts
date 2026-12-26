import { test, expect } from "@playwright/test";
import { asNewOwner, freshEmail, signUp, signIn } from "./authed";

// Settings and the sign-in screen on a phone, against the real server: a personal and a team token
// each get a card whose Revoke is reachable, and the tab strip scrolls the open tab into view.

test.describe("on a phone", () => {
  test.use({ viewport: { width: 390, height: 844 } });

  test("token cards keep Revoke on screen, personal and team", async ({ page, context }) => {
    await page.setViewportSize({ width: 1366, height: 768 });
    await asNewOwner(context, page, "Phone token crew");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings/tokens");
    await page.getByPlaceholder("What is this token for?").fill("phone-personal");
    await page.getByRole("button", { name: "Create token" }).click();
    await page.getByRole("button", { name: "Done" }).click();
    const personal = page.locator(".token-list .data-row", { hasText: "phone-personal" });
    const revoke = personal.getByRole("button", { name: "Revoke" });
    await expect(revoke).toBeVisible();
    const b = (await revoke.boundingBox())!;
    expect(b.x).toBeGreaterThanOrEqual(0);
    expect(b.x + b.width).toBeLessThanOrEqual(390);
    expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0);
    await revoke.click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
    await page.getByRole("alertdialog").getByRole("button", { name: "Cancel" }).click();

    await page.getByRole("tab", { name: "Team" }).click();
    await page.getByLabel("Team token name").fill("phone-team");
    await page.getByRole("button", { name: "Create team token" }).click();
    await page.getByRole("button", { name: "Done" }).click();
    const teamRevoke = page.locator(".team-token-list .data-row", { hasText: "phone-team" }).getByRole("button", { name: "Revoke" });
    const t = (await teamRevoke.boundingBox())!;
    expect(t.x + t.width).toBeLessThanOrEqual(390);
    await teamRevoke.click();
    await expect(page.getByRole("alertdialog")).toBeVisible();
  });

  test("the settings tab strip shows the open tab and can reach the last one", async ({ page, context }) => {
    await page.setViewportSize({ width: 1366, height: 768 });
    await asNewOwner(context, page, "Phone strip crew");
    await page.setViewportSize({ width: 390, height: 844 });
    await page.goto("/settings/git");
    const strip = page.getByRole("navigation", { name: "Settings" });
    await expect(strip).toBeVisible();
    const inside = async (el: ReturnType<typeof strip.locator>) => {
      const s = (await strip.boundingBox())!;
      const b = (await el.boundingBox())!;
      return b.x >= s.x - 1 && b.x + b.width <= s.x + s.width + 1;
    };
    await expect.poll(() => inside(strip.locator('[aria-current="page"]'))).toBe(true);
    const last = strip.getByRole("link").last();
    await last.scrollIntoViewIfNeeded();
    await expect.poll(() => inside(last)).toBe(true);
    await last.click();
    await expect(last).toHaveAttribute("aria-current", "page");
  });

  test("signing in with a wrong password points to Sign up, the same for any email", async ({ page, context }) => {
    const known = freshEmail("known");
    await signUp(context.request, known);
    await signIn(context.request, known);
    await context.clearCookies();
    const hints: string[] = [];
    for (const email of [known, freshEmail("nobody")]) {
      await page.goto("/");
      await page.getByLabel("Email").fill(email);
      await page.getByRole("button", { name: "Next" }).click();
      await page.getByLabel("Password").fill("not-the-password-1");
      await page.getByRole("button", { name: "Sign in", exact: true }).click();
      const hint = page.locator(".auth-signup-hint");
      await expect(hint).toBeVisible();
      hints.push((await hint.textContent()) ?? "");
    }
    expect(hints[0]).toBe(hints[1]);
    await page.getByRole("button", { name: "Choose Sign up" }).click();
    await expect(page.getByRole("button", { name: "Create account" })).toBeVisible();
  });
});
