import { test, expect, type Page } from "@playwright/test";
import { freshEmail, signUp, tokenFrom, waitForLink } from "./verify";

// F04 and F17 on a server that has email verification on, which is the only place an
// unverified address can be seen: the resend link on the sign-in card exists only
// there, and Run says "Verify your email to run" only for a signed-in unverified user.

test.beforeEach(() => test.setTimeout(120_000));

const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];

function watchPosts(page: Page): string[] {
  const sent: string[] = [];
  page.on("request", (r) => {
    if (r.method() === "POST" && r.url().includes("/api/")) sent.push(r.url());
  });
  return sent;
}

for (const vp of VIEWPORTS) {
  test(`the resend link without an address names the address, and sends nothing (${vp.width}x${vp.height})`, async ({ page }) => {
    await page.setViewportSize(vp);
    await page.goto("/");
    const card = page.locator(".auth-card");
    await expect(card).toBeVisible({ timeout: 30_000 });
    const sent = watchPosts(page);
    const resend = card.getByRole("button", { name: /Send it again/ });
    await expect(resend).toBeVisible();
    await expect(resend).toBeEnabled();
    await resend.click();
    await expect(card.getByLabel("Email")).toBeFocused();
    await expect(card.locator("#auth-email-error")).toBeVisible();
    expect(sent).toEqual([]);
    await page.screenshot({ path: "../scratch-ui/f17-resend-empty-" + vp.width + ".png" });

    // With an address it is sent once, and the link says so.
    await card.getByLabel("Email").fill(freshEmail("resend"));
    await resend.click();
    const sentNote = card.getByRole("button", { name: /^Sent\./ });
    await expect(sentNote).toBeDisabled();
    expect(sent.filter((u) => u.includes("verif"))).toHaveLength(1);
  });
}

for (const vp of VIEWPORTS) {
  test(`an unverified editor sees why Run and Test are blocked (${vp.width}x${vp.height})`, async ({ context, page }) => {
    await page.setViewportSize(vp);
    const email = freshEmail("unverified");
    await signUp(context.request, email);
    const token = tokenFrom(await waitForLink(email));
    // The link signs the new account in; the server then has a real editor session.
    await page.goto(`/verify?token=${encodeURIComponent(token)}`);
    await expect(page.locator("body")).not.toContainText(/expired or was already used/i, { timeout: 30_000 });

    // The server cannot hand out an unverified session (login refuses one), so the one
    // field the gate reads is flipped on the real answers: the page the server renders
    // (which seeds the signed-in user) and the later /api/auth/me. Everything else is real.
    await page.route("**/api/auth/me", async (route) => {
      const res = await route.fetch();
      if (!res.ok()) return route.fulfill({ response: res });
      await route.fulfill({ response: res, json: { ...(await res.json()), emailVerified: false } });
    });
    await page.route(
      (u) => u.pathname === "/",
      async (route) => {
        const res = await route.fetch();
        const body = (await res.text()).replace(/(\\*"emailVerified\\*"):true/g, "$1:false");
        await route.fulfill({ response: res, body });
      },
    );
    await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/");
    // Signed in, "/" opens the workflows list: start a blank workflow from it.
    await page.locator(".ws-head").getByRole("button", { name: "New workflow" }).click({ timeout: 30_000 });
    const runBtn = page.getByRole("button", { name: "Run", exact: true });
    await expect(runBtn).toBeVisible({ timeout: 30_000 });
    await expect(runBtn).toHaveAttribute("aria-disabled", "true");
    await runBtn.focus();
    const reason = page.locator("#run-gate-reason");
    await expect(reason).toHaveText("Verify your email to run");
    const box = await reason.boundingBox();
    expect(box && box.width > 40 && box.height > 10, "the reason is not on screen").toBe(true);
    await page.screenshot({ path: "../scratch-ui/f04-unverified-run-" + vp.width + ".png" });

    const testBtn = page.getByRole("button", { name: "Test", exact: true });
    await testBtn.focus();
    await expect(reason).toHaveText("Verify your email to run");
  });
}
