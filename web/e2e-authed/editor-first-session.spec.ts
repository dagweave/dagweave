import { test, expect, type Page } from "@playwright/test";
import { addMember, apiFetch, createTeam, freshEmail, signIn, signOut, signUp, switchTeam, toEditor } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

// The colleague's first session. no-unexpected-4xx.spec.ts does this for the
// person who signed up; this does it for the person they invited.
//
// An editor is meant to be refused some things, and this does not look for those.
// It looks for a refusal on a surface an editor is meant to use.
const BY_DESIGN: Array<[string, string]> = [
  // api/usage.go: no ledger row means no answer, because a zero would be a claim
  // about a pipeline we cannot see. api.ts logUsage() turns 404 into null.
  ["/api/usage", "a fresh team has never metered a log line"],
  // Both seams are registered CONDITIONALLY in api/server.go, so an unwired
  // deployment serves no route at all and the UI reads 404 as { kind: "off" }.
  ["/api/dispatch-scoping", "the seam is not wired on this deployment"],
  ["/api/sa-approval", "the seam is not wired on this deployment"],
];

const CLICK = { timeout: 8000 };

async function menu(page: Page, _button: string, item: string) {
  await openHeaderItem(page, item, CLICK);
  await page.waitForTimeout(700);
  // Settings is a page, so the next item is reached from the editor again.
  const backToEditor = page.getByRole("button", { name: "Back to the editor" });
  if (await backToEditor.isVisible().catch(() => false)) await backToEditor.click({ timeout: 3000 });
  // Triggers is a page too, and Back returns to the editor it was opened from.
  if (new URL(page.url()).pathname === "/triggers") await page.goBack();
  // Skip the top bar's Close: it closes the workflow, not the panel.
  const close = page
    .getByRole("button", { name: "Close" })
    .and(page.locator(":not(.tb-close)"))
    .first();
  if (await close.isVisible().catch(() => false)) {
    await close.click({ timeout: 3000 }).catch(() => {});
  } else {
    await page.keyboard.press("Escape");
  }
  await page.locator(".modal-backdrop").waitFor({ state: "detached", timeout: 4000 }).catch(() => {});
}

test("an invited editor's first session asks for nothing the server refuses", async ({
  context,
  page,
}) => {
  test.setTimeout(240_000);

  // The owner makes the team and puts the colleague on it. addMember and not an
  // invite link, because the link is covered by invite-accept.spec.ts and this is
  // about what happens after somebody is on the roster.
  const owner = freshEmail("sweepowner");
  await signUp(context.request, owner);
  await signIn(context.request, owner);
  const teamId = await createTeam(context.request, "Editor Sweep Co");
  const editor = freshEmail("sweepeditor");
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");
  await signOut(context.request);

  await signIn(context.request, editor);
  // Signup mints the colleague their own personal team, and an unpinned session lands there and not on the team they were invited to.
  await switchTeam(context.request, teamId);
  const seen: string[] = [];
  page.on("response", (r) => {
    if (!r.url().includes("/api/") || r.status() < 400) return;
    const path = r.url().replace(/.*\/api/, "/api").replace(/\?.*$/, "");
    if (BY_DESIGN.some(([p]) => path === p)) return;
    seen.push(`${r.status()} ${r.request().method()} ${path}`);
  });

  await page.goto("/");
  await page.evaluate(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  await page.goto("/");
  await toEditor(page, 30_000);

  // A saved workflow, because an editor is meant to be able to build. If this is
  // refused the role is not an editor in practice, whatever the roster says.
  await page.locator(".canvas-empty").getByRole("button", { name: "Add a trigger" }).click(CLICK);
  await page.locator(".node-picker-item").first().click(CLICK);
  await expect(page.locator(".react-flow__node")).toHaveCount(1);
  await page.waitForTimeout(2500);

  for (const item of ["Clusters", "Triggers", "Workflow settings"]) {
    await menu(page, "Settings", item);
  }
  for (const item of ["Workflows", "Import", "Library"]) {
    await menu(page, "Workflow menu", item);
  }

  // Team settings, every pane offered to a member. An editor sees the team they
  // were added to, so the rail is not empty the way a solo account's is.
  await openHeaderItem(page, "Team settings", CLICK);
  await expect(page.locator(".team-panel")).toBeVisible();
  // The panel is visible before its rail is populated, and allInnerTexts reads once
  // and does not retry the way an expect does. Reading straight after the panel
  // appeared returned [] often enough to make this flaky, and a flaky guard over a
  // privilege boundary gets re-run until it passes.
  const rail = page.locator('.settings-group[aria-label="Team"] .settings-item');
  await expect(rail.first()).toBeVisible();
  const sections = (await rail.allInnerTexts())
    .map((x) => x.split("\n")[0].trim())
    .filter(Boolean);
  // Named and not counted, and the naming does two jobs. An editor who stops being
  // offered People has lost something they are meant to have. An editor who starts
  // being offered Namespaces or Run identity has gained something they are not
  // meant to, a privilege leak no 4xx would report, because the server would answer
  // a request the screen should never have made.
  // An owner is offered seven of these; an editor four: Notifications holds their own mute, and Organisation is on an editor's list too, and tells them it is not theirs to change.
  expect(sections, "the panes an editor may open have changed").toEqual(["Team", "People", "Notifications", "Groups", "Organisation"]);
  for (const sec of sections) {
    await page.locator(".settings-item", { hasText: sec }).first().click(CLICK);
    await page.waitForTimeout(800);
  }

  // The same modal on a team the editor owns but is not pinned to, which is one
  // click away and is where gating these panes on the selected team's role goes
  // wrong. Dispatch scoping, Namespaces and Run identity read the active team, and
  // their seams take no team id, so offering them here asks the server for a team
  // it will not scope to and would name the wrong team over the answer.
  await page.locator(".settings-item", { hasText: /^Team$/ }).click(CLICK);
  const otherTeam = page
    .locator(".team-rail-group")
    .first()
    .locator(".team-nav-item")
    .filter({ hasNot: page.locator(".team-nav-dot") });
  await expect(otherTeam).toHaveCount(1);
  await otherTeam.click(CLICK);
  await expect(otherTeam).toHaveAttribute("aria-current", "true");
  await page.waitForTimeout(1200);
  const ownedSections = (await rail.allInnerTexts())
    .map((x) => x.split("\n")[0].trim())
    .filter(Boolean);
  // Owner of this one, so Sign-in and Notifications are theirs and have to stay:
  // an over-tight guard that took those away would pass a test that only counted
  // the three that must go.
  expect(ownedSections, "the panes offered on a team the caller owns but is not pinned to").toEqual([
    "Team",
    "People",
    "Notifications",
    "Groups",
    "Sign-in",
  ]);

  expect(seen, "an editor's first session hit a refusal the owner does not").toEqual([]);
});
