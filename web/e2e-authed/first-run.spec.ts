import { test, expect, type Page } from "@playwright/test";
import { THEMES, prepare } from "../e2e/a11y-helpers";
import { call, createTeam, freshEmail, signIn, signUp } from "./authed";

// A first visit: the sign-in card says what dagweave is and links the docs, a new account lands on
// a Workflows page that says how to start, and nothing of the old tour or checklist is left.

const DOCS = "https://docs.dagweave.com/";
const card = (page: Page) => page.locator(".auth-card");
const docsLink = (page: Page) => page.getByRole("link", { name: "Read the docs" });

async function visit(page: Page) {
  await page.goto("/");
  await expect(card(page)).toBeVisible({ timeout: 20_000 });
}

// --- A: the sign-in card ------------------------------------------------------------------

test("the sign-in and sign-up cards say what dagweave is and link the docs", async ({ page }) => {
  await visit(page);
  await expect(card(page).locator(".auth-intro")).toBeVisible();
  await expect(docsLink(page)).toHaveCount(1);
  await expect(docsLink(page)).toHaveAttribute("href", DOCS);
  await expect(docsLink(page)).toHaveAttribute("target", "_blank");
  expect(await docsLink(page).getAttribute("rel")).toContain("noreferrer");
  await card(page).getByRole("tab", { name: "Sign up" }).click();
  await expect(card(page).locator(".auth-intro")).toBeVisible();
  await expect(docsLink(page)).toHaveCount(1);
});

test("the password reset card has neither the sentence nor the link", async ({ page }) => {
  await visit(page);
  await card(page).getByRole("button", { name: "Forgot your password?" }).click();
  await expect(card(page).locator(".auth-intro")).toHaveCount(0);
  await expect(docsLink(page)).toHaveCount(0);
});

test("the invite card has neither the sentence nor the link", async ({ browser }) => {
  const owner = await browser.newContext();
  const email = freshEmail("docs-owner");
  await signUp(owner.request, email);
  await signIn(owner.request, email);
  const teamId = await createTeam(owner.request, `Docs Invite ${Date.now()}`);
  const invite = await call<{ link: string }>(owner.request, "post", `/api/teams/${teamId}/invites`, {
    email: freshEmail("docs-invitee"),
    role: "editor",
  });
  const token = new URL(invite.link).searchParams.get("token") ?? "";
  const anon = await browser.newContext();
  const page = await anon.newPage();
  await page.goto(`/invite?token=${encodeURIComponent(token)}`);
  await expect(card(page)).toBeVisible({ timeout: 20_000 });
  await expect(card(page).locator(".auth-intro")).toHaveCount(0);
  await expect(docsLink(page)).toHaveCount(0);
  await owner.close();
  await anon.close();
});

test("the sign-in card fits a phone: no sideways scroll, the docs link on screen", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await visit(page);
  const over = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth);
  expect(over).toBeLessThanOrEqual(0);
  await expect(docsLink(page)).toBeInViewport();
  const b = (await docsLink(page).boundingBox())!;
  expect(b.x).toBeGreaterThanOrEqual(0);
  expect(b.x + b.width).toBeLessThanOrEqual(390);
  expect(b.height).toBeGreaterThanOrEqual(24);
});

for (const theme of THEMES) {
  for (const vp of [{ width: 1440, height: 900 }, { width: 1072, height: 670 }]) {
    test(`the sign-in card reads at 4.5:1 with a docs link of at least 24px in ${theme} at ${vp.width}x${vp.height}`, async ({ page }) => {
      await prepare(page, theme, vp);
      await visit(page);
      const faults = await page.evaluate(() => {
        const a = (window as unknown as { __a11y: { textContrast: (r: Element) => { el: string; text: string; ratio: number }[] } }).__a11y;
        return a
          .textContrast(document.querySelector(".auth-card")!)
          .filter((t) => t.ratio < 4.5)
          .map((t) => `${t.el} "${t.text}" ${t.ratio.toFixed(2)}`);
      });
      expect(faults).toEqual([]);
      expect((await docsLink(page).boundingBox())!.height).toBeGreaterThanOrEqual(24);
    });
  }
}

// --- B: a new account's first page ---------------------------------------------------------

async function newAccount(page: Page, context: import("@playwright/test").BrowserContext) {
  const email = freshEmail("first-run");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await createTeam(context.request, `First Run ${Date.now()}`);
}

test("a new account's / ends on /workflows with the first-run page: three buttons, one primary", async ({ context, page }) => {
  await newAccount(page, context);
  await page.goto("/");
  await expect(page).toHaveURL(/\/workflows$/);
  await expect(page.getByRole("heading", { level: 2, name: "Build your first workflow" })).toBeVisible();
  const actions = page.locator(".ws-empty-actions").getByRole("button");
  expect((await actions.allInnerTexts()).map((t) => t.trim())).toEqual(["Start from an example", "Start from scratch", "Import YAML"]);
  const primaries = page.locator(".ws-panel button.primary");
  await expect(primaries).toHaveCount(1);
  await expect(primaries).toHaveText("New workflow");
});

for (const legacy of [false, true]) {
  test(`five reloads leave no tour, no checklist and no onboarding key${legacy ? " (with the old key already set)" : ""}`, async ({ context, page }) => {
    await newAccount(page, context);
    if (legacy) await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
    await page.goto("/");
    await expect(page).toHaveURL(/\/workflows$/);
    for (let i = 0; i < 5; i++) {
      await expect(page.getByRole("heading", { level: 2, name: "Build your first workflow" })).toBeVisible();
      await expect(page.locator(".modal.onboarding")).toHaveCount(0);
      await expect(page.getByText("Get started")).toHaveCount(0);
      await expect(page.locator("[data-tour-target]")).toHaveCount(0);
      const keys = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.includes("onboarded")));
      expect(keys).toEqual(legacy ? ["dagweave:onboarded:v1"] : []);
      await page.reload();
    }
  });
}
