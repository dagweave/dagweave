import { test, expect } from "@playwright/test";
import { apiFetch, createTeam, freshEmail, signIn, signUp, switchTeam } from "./authed";

// The whole product, for anybody who signs up and does not make a team.
//
// A personal team is the user's own id by the aliasing trick resolveOwner depends
// on, and it carries no membership row. With RBAC_ENABLED on, the embedded checker
// must read that empty role on your own team as owner. Read as "stranger", a fresh
// account would get 403 on every workflow read and write.
//
// The pair matters: solo alone could pass on a build where RBAC is off entirely,
// and teamed alone is what the rest of this directory covers.

test("an account with only its personal team can save a workflow", async ({ context }) => {
  const email = freshEmail("solo");
  await signUp(context.request, email);
  await signIn(context.request, email);

  const res = await apiFetch(context.request, "post", "/api/workflows", {
    name: "solo", nodes: [], edges: [], params: [],
  });
  expect(
    res.status(),
    "a fresh signup cannot save, so the core loop is shut to every solo account",
  ).toBe(200);

  // And can read them back, which was the other half of the 403.
  const list = await apiFetch(context.request, "get", "/api/workflows");
  expect(list.status(), "a fresh signup cannot list its own workflows").toBe(200);
});

test("an account with a named team still can", async ({ context }) => {
  const email = freshEmail("teamed");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const teamId = await createTeam(context.request, "Has a team");
  await switchTeam(context.request, teamId);

  const res = await apiFetch(context.request, "post", "/api/workflows", {
    name: "teamed", nodes: [], edges: [], params: [],
  });
  expect(res.status()).toBe(200);
});
