// What the People pane says when an account or a role change gets in the way.
import { test, expect, type Page } from "@playwright/test";

const TEAM = { id: "t1", name: "Acme", personal: false };
const MEMBERS = [
  { userId: "u-me", email: "me@example.com", role: "owner" },
  { userId: "u-ada", email: "ada@example.com", role: "editor" },
];

async function openTeam(page: Page) {
  await page.route(
    (url) => url.pathname === "/api/teams",
    (route) => route.fulfill({ json: { teams: [{ ...TEAM, role: "owner" }], activeTeamId: TEAM.id } }),
  );
  await page.route(
    (url) => url.pathname === "/api/teams/t1/members",
    (route) => {
      if (route.request().method() === "POST") {
        return route.fulfill({ status: 404, json: { error: "No Dagweave account uses that email. Invite them instead." } });
      }
      return route.fulfill({ json: MEMBERS });
    },
  );
  await page.route(
    (url) => url.pathname === "/api/teams/t1/invites",
    (route) => {
      return route.fulfill({
        json: [{ id: "i1", email: "bob@example.com", role: "viewer", expiresAt: "2099-01-01T00:00:00Z" }],
      });
    },
  );
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/settings/people");
  const dialog = page.getByRole("dialog", { name: "Team settings" });
  await expect(dialog).toBeVisible();
  return dialog;
}

test("Invite for someone with no account sends them an invite instead", async ({ page }) => {
  const dialog = await openTeam(page);
  const posted: string[] = [];
  await page.route(
    (url) => url.pathname === "/api/teams/t1/invites",
    (route) => {
      if (route.request().method() !== "POST") return route.fallback();
      posted.push(route.request().postDataJSON().email);
      return route.fulfill({
        json: { id: "i2", email: "new@example.com", role: "editor", link: "http://x/invite?token=t", mail: "sent" },
      });
    },
  );
  await dialog.getByRole("button", { name: /^People/ }).click();
  await expect(dialog.getByRole("button", { name: "Invite", exact: true })).toBeDisabled();
  await dialog.getByPlaceholder("Email address").fill("new@example.com");
  await dialog.getByRole("button", { name: "Invite", exact: true }).click();
  await expect(dialog.getByRole("status")).toContainText("Invitation emailed to new@example.com.");
  await expect(dialog).not.toContainText("No Dagweave account");
  expect(posted).toEqual(["new@example.com"]);
});

test("roles say what they can do, and making someone an owner asks first", async ({ page }) => {
  const dialog = await openTeam(page);
  await dialog.getByRole("button", { name: /^People/ }).click();
  await expect(dialog.locator(".team-role-notes")).toContainText("Builds, saves and runs workflows");
  let changed = 0;
  await page.route(
    (url) => url.pathname === "/api/teams/t1/members/u-ada",
    (route) => {
      changed++;
      return route.fulfill({ status: 204, body: "" });
    },
  );
  await dialog.getByLabel("Role for ada@example.com").selectOption("owner");
  const confirm = page.getByRole("alertdialog", { name: "Make ada@example.com an owner?" });
  await expect(confirm).toBeVisible();
  await confirm.getByRole("button", { name: "Cancel" }).click();
  expect(changed).toBe(0);
});
