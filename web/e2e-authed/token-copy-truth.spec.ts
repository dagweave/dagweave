import { test, expect } from "@playwright/test";
import { freshEmail, signUp, signIn, openEditor } from "./authed";

// An API token is shown once. A browser that refuses the clipboard write must
// not leave somebody reading a confirmation of a copy they do not have. The token
// is on screen, so the copy button stops claiming and points at it.
test("a clipboard that refuses does not get reported as a copy", async ({
  page,
  context,
}) => {
  const email = freshEmail("tokencopy");
  await signUp(context.request, email);
  await signIn(context.request, email);
  // Refuse every write, the way a browser without clipboard permission does.
  await page.addInitScript(() => {
    Object.defineProperty(navigator, "clipboard", {
      configurable: true,
      value: { writeText: () => Promise.reject(new Error("refused")) },
    });
  });
  await openEditor(page);

  await page.getByRole("button", { name: "Settings" }).click();
  await page
    .locator(".tb-dropdown")
    .getByRole("menuitem", { name: "API tokens", exact: true })
    .click();
  await expect(page.getByRole("heading", { name: "API tokens" })).toBeVisible();

  await page.getByPlaceholder("What is this token for?").fill("copy truth");
  await page.getByRole("button", { name: "Create token" }).click();

  const secret = page.locator(".token-plaintext");
  await expect(secret).toBeVisible({ timeout: 15_000 });
  const shown = ((await secret.textContent()) ?? "").trim();
  expect(shown.length, "the token should be on screen to copy by hand").toBeGreaterThan(8);

  const copy = page.getByRole("button", { name: /^Copy/ });
  await copy.click();
  await expect(page.getByTestId("token-copy-failed")).toBeVisible();
  await expect(copy).toHaveText("Copy");
  await expect(copy).not.toHaveText("Copied");

  // An uncopied token is one Escape from gone, so leaving asks first.
  await page.keyboard.press("Escape");
  const ask = page.getByRole("alertdialog", { name: "Close without copying the token?" });
  await expect(ask).toBeVisible();
  await ask.getByRole("button", { name: "Keep it open" }).click();
  await expect(secret).toBeVisible();
});
