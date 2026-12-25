import { test, expect } from "@playwright/test";
import { createTeam, freshEmail, openTeamPane, signIn, signUp, toEditor } from "./authed";

// A first-time user sees the tour and can still reach Settings, so both modals
// end up open at once. The tour renders above everything, so the foot of whatever
// it covers goes dead: document.elementFromPoint over a button in a Settings pane
// returned "DIV.modal onboarding" and the click was refused.
//
// This does not set dagweave:onboarded:v1, so the state is the one a real
// first-time user lands in.
test("the tour steps aside so the modal underneath still works", async ({
  context,
  page,
}) => {
  test.setTimeout(120_000);
  const owner = freshEmail("tour");
  await signUp(context.request, owner);
  await signIn(context.request, owner);
  await createTeam(context.request, "Tour Co");

  await page.goto("/");
  // A first visit lands on the workflows list. The tour waits there and opens with the editor.
  await toEditor(page);
  await expect(page.locator(".modal.onboarding")).toBeVisible();

  const pane = await openTeamPane(page, "People");
  await expect(pane).toBeVisible();

  // Gone while the other modal is up and not merely behind it: a lower z-index
  // would still swallow the clicks below.
  await expect(page.locator(".modal.onboarding")).toBeHidden();

  // Clickability is the assertion. The button was always visible and enabled;
  // what it was not was reachable.
  const close = page.getByRole("button", { name: "Back to the editor" });
  const box = await close.boundingBox();
  expect(box, "Close has no box").not.toBeNull();
  const top = await page.evaluate(
    ([x, y]) => document.elementFromPoint(x, y)?.className ?? "none",
    [box!.x + box!.width / 2, box!.y + box!.height / 2] as [number, number],
  );
  expect(top, "something is covering Close").not.toContain("onboarding");

  // And the tour comes back when the modal it yielded to closes, because it was
  // never dismissed, only stood down.
  await close.click();
  await expect(page.locator(".modal.onboarding")).toBeVisible();
});
