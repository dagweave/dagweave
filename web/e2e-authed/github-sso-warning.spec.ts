// The warning under the switch that requires sign-in says whom the connection binds:
// an address domain for Google, the mapped teams for a GitHub organisation.
import { test, expect } from "@playwright/test";
import { asNewOwner, openTeamPane } from "./authed";

for (const c of [
  {
    provider: "github",
    domain: "acme-org",
    warning:
      "This binds members of the mapped GitHub teams, whatever their address: they can only sign in through the acme-org GitHub organisation. Everyone else signs in as before.",
  },
  {
    provider: "google",
    domain: "acme.example",
    warning: "Passwords and GitHub stop working for anyone on the team with an @acme.example address. Everyone else signs in as before.",
  },
]) {
  test(`the sign-in warning for a ${c.provider} connection`, async ({ context, page }) => {
    await asNewOwner(context, page, `Warned about ${c.provider}`);
    await page.route("**/api/teams/*/sso", (route) =>
      route.fulfill({
        json: {
          provider: c.provider,
          domain: c.domain,
          adminSubject: "",
          verified: true,
          enforced: false,
          testGroups: [],
          machineSignInDays: 7,
          providers: [
            { id: "google", name: "Google Workspace" },
            { id: "github", name: "GitHub organisation" },
          ],
        },
      }),
    );
    const pane = await openTeamPane(page, "Sign-in");
    await expect(pane.locator(".sso-step-warn").filter({ hasText: "Everyone else" })).toHaveText(c.warning);
  });
}
