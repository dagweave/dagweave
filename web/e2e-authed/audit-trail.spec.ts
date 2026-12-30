import { test, expect, type APIRequestContext, type Page } from "@playwright/test";
import { openHeaderItem } from "../e2e/support/header";
import {
  AUTHED_API_ORIGIN,
  apiFetch,
  bucketFor,
  call,
  freshEmail,
  openEditor,
  PASSWORD,
  signIn,
  signOut,
  signUp,
} from "./authed";
import { totp } from "./totp";

// api/dispatch_scopes.go states the principle this checks: "The trail has to
// carry refusals, not just completions, or the interesting half of it is missing."
// What an admin opens the audit log for is somebody failing to get in, so this
// checks the failures land.

type Row = { action: string; outcome: string; actorEmail?: string };

function trail(request: APIRequestContext, query = ""): Promise<Row[]> {
  return call<Row[]>(request, "get", `/api/audit${query}`);
}

const mine = (rows: Row[], email: string, action: string, outcome: string) =>
  rows.filter((e) => e.actorEmail === email && e.action === action && e.outcome === outcome);

test("a wrong password lands in the trail, next to the sign-in that worked", async ({
  context,
}) => {
  const email = freshEmail("audited");
  await signUp(context.request, email);
  await signIn(context.request, email);

  const wrong = await apiFetch(
    context.request,
    "post",
    "/api/auth/login",
    { email, password: `${PASSWORD}-wrong` },
    bucketFor(email),
  );
  expect(wrong.status(), "a wrong password was accepted").toBe(401);

  // The refusal above cost the session nothing, so the trail is still readable.
  const rows = await trail(context.request);
  expect(mine(rows, email, "auth.login", "failure"), "the refusal is missing").toHaveLength(1);
  expect(mine(rows, email, "auth.login", "success").length).toBeGreaterThan(0);
  expect(mine(rows, email, "auth.signup", "success")).toHaveLength(1);
});

test("the outcome filter answers the question an admin actually asks", async ({
  context,
}) => {
  const email = freshEmail("filtered");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await apiFetch(
    context.request,
    "post",
    "/api/auth/login",
    { email, password: `${PASSWORD}-wrong` },
    bucketFor(email),
  );

  const failures = await trail(context.request, "?outcome=failure");
  expect(failures.length).toBeGreaterThan(0);
  expect(
    failures.every((e) => e.outcome === "failure"),
    "outcome=failure returned rows that did not fail",
  ).toBe(true);
  expect(mine(failures, email, "auth.login", "failure")).toHaveLength(1);
});

test("a wrong second factor is recorded, which is the row that means somebody has the password", async ({
  context,
}) => {
  const email = freshEmail("stepup");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { secret } = await call<{ secret: string }>(
    context.request,
    "post",
    "/api/auth/mfa/totp/enroll",
    {},
  );
  await call(context.request, "post", "/api/auth/mfa/totp/confirm", { code: totp(secret) });
  await signOut(context.request);

  const started = await apiFetch(
    context.request,
    "post",
    "/api/auth/login",
    { email, password: PASSWORD },
    bucketFor(email),
  );
  const { pendingToken } = (await started.json()) as { pendingToken: string };

  const refused = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken,
    code: "000000",
  }, bucketFor(email));
  expect(refused.status(), "a made-up second factor was accepted").not.toBe(200);

  // Reading the trail needs a session, and the refused step-up granted none, so
  // sign in properly: password, then a second factor that is actually right.
  const pending = await apiFetch(
    context.request,
    "post",
    "/api/auth/login",
    { email, password: PASSWORD },
    bucketFor(email),
  );
  const second = (await pending.json()) as { pendingToken: string };
  const ok = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken: second.pendingToken,
    code: totp(secret),
  }, bucketFor(email));
  expect(ok.status(), await ok.text()).toBe(200);

  const rows = await trail(context.request);
  expect(
    mine(rows, email, "auth.mfa.stepup", "failure"),
    "the wrong second factor left no trace",
  ).toHaveLength(1);
});

async function openLog(page: Page) {
  await openEditor(page);
  await openHeaderItem(page, "Audit log");
  return page.getByRole("region", { name: "Audit log" });
}

test("the actor box finds part of an email or token name, and says when nothing matches", async ({
  page,
  context,
}) => {
  const email = freshEmail("partial");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const { token } = await call<{ token: string }>(context.request, "post", "/api/tokens", {
    name: "Nightly Poller",
    scopes: ["workflows:read"],
  });
  await context.request.get(`${AUTHED_API_ORIGIN}/api/v1/workflows`, {
    headers: { Authorization: `Bearer ${token}` },
  });
  const log = await openLog(page);
  const actor = log.getByLabel("Actor", { exact: true });
  await expect(actor).toHaveAttribute("placeholder", "Actor: email or token name");
  const created = log.locator(".audit-row", { hasText: "apitoken.create" });

  await actor.fill(email.slice(0, 12).toUpperCase());
  await expect(created).toHaveCount(1);
  await log.getByLabel("Reads").selectOption("");
  await actor.fill("ly poll");
  await expect(log.locator(".audit-row", { hasText: "workflow.list" })).toHaveCount(1);
  await expect(created).toHaveCount(0);

  await actor.fill("nobody-by-this-name");
  await expect(log).toContainText("No events match these filters.");
  await expect(log).not.toContainText("No audit events yet.");
  await log.getByRole("button", { name: "Clear filters" }).click();
  await expect(actor).toHaveValue("");
  await expect(log.getByLabel("Reads")).toHaveValue("hide");
  await expect(created).toHaveCount(1);
});

test("a saved workflow's row says which steps and parts changed", async ({ page, context }) => {
  const email = freshEmail("saved");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const step = (id: string, image: string) => ({
    id,
    typeId: "run-container",
    name: id,
    config: { image },
    position: { x: 0, y: 0 },
  });
  const doc = { name: "nightly", edges: [] };
  const { id } = await call<{ id: string }>(context.request, "post", "/api/workflows", {
    ...doc,
    nodes: [step("fetch", "alpine"), step("old", "alpine")],
  });
  const saved = await apiFetch(context.request, "put", `/api/workflows/${id}`, {
    ...doc,
    workflowId: id,
    params: [{ name: "region", value: "eu" }],
    nodes: [step("fetch", "busybox"), step("report", "alpine")],
  });
  expect(saved.status(), await saved.text()).toBe(200);

  const log = await openLog(page);
  await expect(log).toContainText(
    "Updated nightly. Steps added: report. Removed: old. Changed: fetch. Also changed: parameters.",
  );
});

test("an approval and a rejection are not called a resume and a terminate", async ({
  page,
  context,
}) => {
  const email = freshEmail("approver");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const row = (id: string, action: string, details: Record<string, string>) => ({
    id,
    action,
    details,
    outcome: "success",
    actorEmail: email,
    occurredAt: "2026-12-30T10:00:00Z",
    objectType: "run",
    objectId: id,
    objectName: "release",
  });
  await page.route(
    (url) => url.pathname === "/api/audit",
    (route) =>
      route.fulfill({
        json: [
          row("a", "run.resume", { steps: "sign-off" }),
          row("b", "run.terminate", { steps: "release-gate" }),
          row("c", "run.resume", { workflowId: "w" }),
        ],
      }),
  );
  await page.route(
    (url) => url.pathname === "/api/audit/actions",
    (route) => route.fulfill({ json: ["run.resume", "run.terminate"] }),
  );

  const log = await openLog(page);
  await expect(log).toContainText("Approved sign-off in release");
  await expect(log).toContainText("Rejected release-gate in release");
  await expect(log.getByText("Approved")).toHaveCount(1);
  await expect(log.getByLabel("Action").locator("option")).toHaveText([
    "All actions",
    "run.resume (approve or resume)",
    "run.terminate (reject or terminate)",
  ]);
});

test("the trail filters by workflow or object, from the address", async ({ page, context }) => {
  const email = freshEmail("object");
  await signUp(context.request, email);
  await signIn(context.request, email);
  for (const name of ["weekly-report", "nightly"]) {
    await call(context.request, "post", "/api/workflows", { name, nodes: [], edges: [] });
  }

  await openLog(page);
  await page.goto("/settings/audit?object=weekly");
  const field = page.getByRole("textbox", { name: "Workflow or object" });
  await expect(field).toHaveValue("weekly");
  const rows = page.locator(".audit-row", { hasText: "workflow.create" });
  await expect(rows).toHaveCount(1);
  await expect(rows).toContainText("weekly-report");

  await field.fill("night");
  await expect(page).toHaveURL(/\/settings\/audit\?object=night$/);
  await expect(rows).toContainText("nightly");
  const sent = page.waitForRequest((r) => r.url().includes("format=csv"));
  await page.getByRole("button", { name: /Export/ }).click();
  expect(new URL((await sent).url()).searchParams.get("object")).toBe("night");

  await field.fill("");
  await expect(rows).toHaveCount(2);
  await expect(page).toHaveURL(/\/settings\/audit$/);
});
