import { test, expect, type Page } from "@playwright/test";
import { freshEmail, signUp, signIn, openEditor, withACluster } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

// Opens every surface a new user reaches in their first session and fails on
// any 4xx the app asked for that is not named below. It catches requests like
// /api/workflows//triggers, made for an unsaved workflow, where a
// `.catch(() => null)` hides the 404.
//
// The allowlist below is the record of the exceptions. Each of these three is a
// signal with explicit handling on the client. A 404 nobody listed is a request
// the app should not have made.
const BY_DESIGN: Array<[string, string]> = [
  // api/usage.go: no ledger row means no answer, because a zero would be a claim
  // about a pipeline we cannot see. api.ts logUsage() turns 404 into null.
  ["/api/usage", "a fresh team has never metered a log line"],
  // Both seams are registered conditionally in api/server.go, so an unwired
  // deployment serves no route at all. TeamSettingsModal reads 404 as
  // { kind: "off" }.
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
  // Not every modal closes on Escape, and a leftover backdrop eats the next
  // click and not this one, which reads as a missing menu item.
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

test("a new user's first session asks for nothing the server refuses", async ({
  context,
  page,
}) => {
  test.setTimeout(240_000);
  const seen: string[] = [];
  page.on("response", (r) => {
    if (!r.url().includes("/api/") || r.status() < 400) return;
    const path = r.url().replace(/.*\/api/, "/api").replace(/\?.*$/, "");
    if (BY_DESIGN.some(([p]) => path === p)) return;
    seen.push(`${r.status()} ${r.request().method()} ${path}`);
  });

  const email = freshEmail("sweep");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await withACluster(page);
  await openEditor(page);

  // Before the first save, because an unsaved workflow has no id, and the URL
  // built from one 404s. Opened only after saving, this gate cannot catch that bug.
  await menu(page, "Settings", "Triggers");

  // A saved workflow, so the surfaces that need one are exercised for real.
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

  // Team settings. Signup mints the account its own personal team, membership row and all, so the rail already has a team in it and the create form sits there and not on an empty state.
  await openHeaderItem(page, "Team settings", CLICK);
  await page.locator(".settings-item", { hasText: /^Team$/ }).click(CLICK);
  const rail = page.locator(".team-rail");
  await expect(rail).toBeVisible({ timeout: 10_000 });
  // A shared team as well, because that is the usual case and the panes below are swept on it and not on the personal one.
  const create = rail.locator(".team-new");
  await create.locator("input").fill("Sweep Co");
  await create.getByRole("button").first().click(CLICK);
  const sweepCo = rail.locator(".team-nav-item", { hasText: "Sweep Co" });
  await expect(sweepCo).toBeVisible({ timeout: 10_000 });
  await sweepCo.click(CLICK);
  await page.waitForTimeout(1200);

  // Selecting a team in the rail is not being on it, and the three dispatch panes
  // are offered only when the selected team is also the active one. Without this
  // the walk below covers five panes and reports the other three as clean.
  //
  // Switching reloads the page (App.tsx passes window.location.reload as
  // onSwitched), so the modal has to be opened again afterwards.
  await page.getByRole("button", { name: "Switch to this team" }).click(CLICK);
  await page.waitForLoadState("domcontentloaded");
  // Settings has its own URL, so the reload after switching usually brings it back open.
  if (!new URL(page.url()).pathname.startsWith("/settings")) {
    await openHeaderItem(page, "Team settings", CLICK);
  }
  await page.locator(".settings-item", { hasText: /^Team$/ }).click(CLICK);
  await expect(rail).toBeVisible({ timeout: 10_000 });
  await rail.locator(".team-nav-item", { hasText: "Sweep Co" }).click(CLICK);
  await page.waitForTimeout(1200);

  const sections = (await page.locator('.settings-group[aria-label="Team"] .settings-item').allInnerTexts())
    .map((x) => x.split("\n")[0].trim())
    .filter(Boolean);
  // Named and not counted, so a pane that stops being offered fails here and is
  // not swept as an empty list and reported as clean.
  expect(sections).toEqual([
    "Team",
    "People",
    "Notifications",
    "Groups",
    "Sign-in",
    "Dispatch scoping",
    "Namespaces",
    "Run identity",
    "Organisation",
  ]);
  for (const sec of sections) {
    await page.locator(".settings-item", { hasText: sec }).first().click(CLICK);
    await page.waitForTimeout(800);
  }

  expect(seen, "the app asked for something the server refused").toEqual([]);
});
