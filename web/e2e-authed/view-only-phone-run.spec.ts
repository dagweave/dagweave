import { expect, test } from "@playwright/test";
import { addMember, asNewOwner, call, freshEmail, signIn, signOut, signUp, switchTeam } from "./authed";

// A viewer on a phone is told up front that they cannot start a run, not after filling the form.

test("a viewer's Start a run is off, with the reason it points at", async ({ context, page }) => {
  const viewer = freshEmail("viewer");
  await signUp(context.request, viewer);
  await signOut(context.request).catch(() => {});
  const { teamId } = await asNewOwner(context, page, `phone-run-${Date.now()}`);
  await addMember(context.request, teamId, viewer, "viewer");
  await call(context.request, "post", "/api/workflows", {
    name: `wf-${Date.now()}`,
    kind: "WorkflowTemplate",
    nodes: [{ id: "n0", typeId: "run-container", config: { image: "alpine:3.20" } }],
    edges: [],
  });
  await signOut(context.request).catch(() => {});
  await signIn(context.request, viewer);
  await switchTeam(context.request, teamId);

  await page.addInitScript(() => localStorage.setItem("dagweave:onboarded:v1", "1"));
  // Set here: making the team goes through the editor, which a phone does not have.
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto("/runs");
  const start = page.locator(".exec-start");
  await expect(start).toHaveAttribute("aria-disabled", "true");
  await expect(start).toHaveAttribute("aria-describedby", "runs-view-only");
  await expect(page.locator("#runs-view-only")).toBeVisible();
  await start.click({ force: true });
  await expect(page.getByRole("dialog", { name: "Start a run" })).toHaveCount(0);
});
