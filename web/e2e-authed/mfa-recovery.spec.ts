import { test, expect } from "@playwright/test";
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

// What a user does when they lose their phone. The security panel promises "Save
// these recovery codes somewhere safe. Each works once if you lose access to your
// authenticator app". This checks both halves: that a code gets you back in, and
// that it works once.
//
// The whole flow runs over real HTTP, because the second factor is real: the
// secret comes from the server's own enrolment and the code is computed off it.

type Enrolled = { email: string; codes: string[] };

async function enrolTOTP(request: import("@playwright/test").APIRequestContext): Promise<Enrolled> {
  const email = freshEmail("recovers");
  await signUp(request, email);
  await signIn(request, email);
  const { secret } = await call<{ secret: string }>(
    request,
    "post",
    "/api/auth/mfa/totp/enroll",
    {},
  );
  const { recoveryCodes } = await call<{ recoveryCodes: string[] }>(
    request,
    "post",
    "/api/auth/mfa/totp/confirm",
    { code: totp(secret) },
  );
  expect(recoveryCodes.length, "confirming TOTP handed back no recovery codes").toBeGreaterThan(0);
  await signOut(request);
  return { email, codes: recoveryCodes };
}

// Password alone stops at the step-up once a factor is enrolled, and hands back
// the pending token the second step is authorised by.
async function passwordStep(
  request: import("@playwright/test").APIRequestContext,
  email: string,
): Promise<string> {
  const res = await apiFetch(request, "post", "/api/auth/login", { email, password: PASSWORD }, bucketFor(email));
  expect(res.status()).toBe(200);
  const body = (await res.json()) as { mfaRequired?: boolean; pendingToken?: string };
  expect(body.mfaRequired, "a user with TOTP enrolled was let straight in").toBe(true);
  return body.pendingToken!;
}

test("a recovery code finishes a sign-in when the authenticator is gone", async ({
  context,
}) => {
  const { email, codes } = await enrolTOTP(context.request);
  const pendingToken = await passwordStep(context.request, email);

  const res = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken,
    code: codes[0],
  }, bucketFor(email));
  expect(res.status(), await res.text()).toBe(200);

  // Signed in for real and not just a 200: the session reads back as this user.
  const me = await call<{ email: string }>(context.request, "get", "/api/auth/me");
  expect(me.email).toBe(email);
});

test("and it works exactly once, which is the other half of the promise", async ({
  context,
}) => {
  const { email, codes } = await enrolTOTP(context.request);

  const first = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken: await passwordStep(context.request, email),
    code: codes[0],
  }, bucketFor(email));
  expect(first.status(), await first.text()).toBe(200);
  await signOut(context.request);

  const again = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken: await passwordStep(context.request, email),
    code: codes[0],
  }, bucketFor(email));
  expect(again.status(), "a spent recovery code was accepted a second time").not.toBe(200);

  // A different code from the same batch still works, so what was spent is the
  // one code and not the whole set.
  const other = await apiFetch(context.request, "post", "/api/auth/login/mfa", {
    pendingToken: await passwordStep(context.request, email),
    code: codes[1],
  }, bucketFor(email));
  expect(other.status(), await other.text()).toBe(200);
});
