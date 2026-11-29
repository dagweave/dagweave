import { test, expect, type APIRequestContext } from "@playwright/test";
import {
  apiFetch,
  bucketFor,
  call,
  freshEmail,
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
