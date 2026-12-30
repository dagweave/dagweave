import { test, expect } from "@playwright/test";
import {
  addMember,
  apiFetch,
  asNewOwner,
  freshEmail,
  openTeamPane,
  signIn,
  signOut,
  signUp,
  switchTeam,
} from "./authed";

// Dispatch scoping decides which namespaces a person may send a run to, so who
// may change it is a security boundary. api/dispatch_scopes.go scopeAdmin gates
// every write on authz.ActionMemberManage, and this checks that an editor is
// refused.
//
// The second test is the one that matters. A UI that hides the control and a
// server that accepts the write anyway looks identical to a correct one from the
// screen, and the API is reachable by anyone who opens devtools.

test("an owner can set the scoping mode, so a refusal below means something", async ({
  context,
  page,
}) => {
  await asNewOwner(context, page, "Holds the keys");
  const pane = await openTeamPane(page, "Dispatch scoping");
  await expect(pane).toContainText("Choose which namespaces each person, group or team role can dispatch to");

  const res = await apiFetch(context.request, "put", "/api/dispatch-scoping", {
    mode: "enforce",
  });
  expect(res.status(), "an owner is refused their own team's scoping").toBe(200);
});

test("an editor is refused by the server, not merely by the screen", async ({
  context,
  page,
}) => {
  const editor = freshEmail("editor");
  const { teamId } = await asNewOwner(context, page, "Not the editor's to set");
  // signUp before addMember: the invite resolves an existing dagweave user by
  // address and 404s on one who has never signed up.
  await signUp(context.request, editor);
  await addMember(context.request, teamId, editor, "editor");

  await signOut(context.request);
  await signIn(context.request, editor);
  // Signup leaves everybody on a personal team where they are the owner, so
  // without this the request is made as an owner and passes for the wrong reason.
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "put", "/api/dispatch-scoping", {
    mode: "off",
  });
  expect(
    res.status(),
    "an editor changed where this team's runs may be dispatched",
  ).toBe(403);
});

test("the namespace hint fits its box", async ({ context, page }, testInfo) => {
  await asNewOwner(context, page, "Reads the hint");
  const pane = await openTeamPane(page, "Dispatch scoping");
  // The stand-in cluster reports no served namespaces, so this is the text box.
  const box = pane.getByLabel("Namespace", { exact: true });
  await expect(box).toHaveAttribute("placeholder", /blank.*whole cluster/i);

  for (const width of [390, 1366]) {
    await page.setViewportSize({ width, height: 900 });
    await box.scrollIntoViewIfNeeded();
    // scrollWidth does not count placeholder text, so measure the text itself.
    const { text, room } = await box.evaluate((el: HTMLInputElement) => {
      const style = getComputedStyle(el);
      const ctx = document.createElement("canvas").getContext("2d")!;
      ctx.font = `${style.fontStyle} ${style.fontWeight} ${style.fontSize} ${style.fontFamily}`;
      ctx.letterSpacing = style.letterSpacing;
      return {
        text: ctx.measureText(el.placeholder).width,
        room: el.clientWidth - parseFloat(style.paddingLeft) - parseFloat(style.paddingRight),
      };
    });
    await pane.screenshot({ path: testInfo.outputPath(`namespace-hint-${width}.png`) });
    expect(text, `the hint is cut off at ${width}px`).toBeLessThanOrEqual(room);
  }
});
