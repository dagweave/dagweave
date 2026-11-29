import { test, expect } from "@playwright/test";
import { asNewOwner } from "./authed";

// Half of this is untestable here. The impersonation banner needs a superadmin
// via ADMIN_EMAILS on the server, which no API call can grant at runtime. Both
// halves of that are shut:
//   auth.SeedAdmin errors when ADMIN_EMAIL is also in ADMIN_EMAILS, and
//   cmd/server/main.go log.Fatals on it, so the seeded admin cannot be one.
//   api/auth.go forces verified = false for exactly those addresses, and
//   isSuperadmin requires verified. With EMAIL_VERIFICATION_ENABLED off here the
//   verify routes are never registered, so nothing can flip it afterwards either.
//
// Stubbing the session does not work either. page.route intercepts requests the
// browser makes, and this app never asks the browser for its session:
// web/app/boot.ts fetches ${base}/api/auth/me from the Next server during SSR
// (ImpersonationBanner.tsx says as much: "a full reload re-runs the SSR session
// resolution"). The page's own requests show /api/config, /api/connectors,
// /api/workflows and others, and no /api/auth/me. A route on it never fires.
//
// Rendering the banner itself would need a real superadmin, which means a second
// playwright project with verification on and some way to read the token
// ConsoleMailer only logs, or a component test harness this repo does not have.
//
// What is left is still worth keeping: an impersonation banner shown to an
// ordinary user would be alarming, and nothing else asserts it is absent.

test("no impersonation banner on an ordinary session", async ({ context, page }) => {
  await asNewOwner(context, page, "Ordinary Ltd");
  await expect(page.locator(".name-input")).toBeVisible();
  await expect(page.locator(".impersonation-banner")).toHaveCount(0);
});
