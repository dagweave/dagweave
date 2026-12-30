import { test, expect } from "@playwright/test";
import { freshEmail, signUp, signIn, openEditor } from "./authed";
import { openHeaderItem } from "../e2e/support/header";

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

  await openHeaderItem(page, "API tokens");
  await expect(page.getByRole("heading", { name: "API tokens" })).toBeVisible();

  await page.getByPlaceholder("What is this token for?").fill("copy truth");
  await page.getByRole("button", { name: "Create token" }).click();

  const secret = page.locator(".token-plaintext");
  await expect(secret).toBeVisible({ timeout: 15_000 });
  const shown = ((await secret.textContent()) ?? "").trim();
  expect(shown.length, "the token should be on screen to copy by hand").toBeGreaterThan(8);

  const copy = page.getByRole("button", { name: /^(Copy|Copied)$/ });
  await copy.click();
  await expect(page.getByTestId("token-copy-failed")).toBeVisible();
  await expect(copy).toHaveText("Copy");
  await expect(copy).not.toHaveText("Copied");

  // An uncopied token is one click from gone, so leaving the pane asks first.
  await page.getByRole("navigation", { name: "Settings" }).getByRole("link", { name: "Git", exact: true }).click();
  const ask = page.getByRole("alertdialog", { name: "Leave this pane?" });
  await expect(ask).toBeVisible();
  await ask.getByRole("button", { name: "Stay" }).click();
  await expect(secret).toBeVisible();
});
