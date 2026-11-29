import { test, expect, type APIRequestContext } from "@playwright/test";
import { AUTHED_API_ORIGIN, PASSWORD, bucketFor, createTeam, freshEmail, signIn, signUp } from "./authed";

// dagweave login prints a code and a URL, and the person approves the machine on
// /device. This drives the page the way they would, and plays the CLI's half
// against the API with no session at all, since the CLI has none.

type Started = { device_code: string; user_code: string; verification_uri_complete: string };

async function startLogin(request: APIRequestContext, machine: string): Promise<Started> {
  const res = await request.post(`${AUTHED_API_ORIGIN}/api/device/code`, {
    headers: { "x-forwarded-for": bucketFor(machine) },
    data: { machine_name: machine },
  });
  expect(res.status()).toBe(200);
  return (await res.json()) as Started;
}

async function poll(request: APIRequestContext, deviceCode: string) {
  const res = await request.post(`${AUTHED_API_ORIGIN}/api/device/token`, {
    headers: { "x-forwarded-for": bucketFor(deviceCode) },
    data: { device_code: deviceCode },
  });
  return { status: res.status(), body: (await res.json()) as Record<string, string> };
}

test("a signed-in member approves a machine and the CLI collects it", async ({ context, page, playwright }) => {
  const cli = await playwright.request.newContext();
  const email = freshEmail("device");
  await signUp(context.request, email);
  await signIn(context.request, email);
  await createTeam(context.request, "Laptop Crew");

  const started = await startLogin(cli, "e2e-laptop");
  expect(started.verification_uri_complete).toContain(`/device?code=${started.user_code}`);
  expect((await poll(cli, started.device_code)).body.error).toBe("authorization_pending");

  await page.goto(`/device?code=${started.user_code}`);
  const card = page.locator(".auth-card");
  await expect(card.getByText("Let e2e-laptop run and report workflows as you in Laptop Crew?")).toBeVisible({
    timeout: 20_000,
  });
  await expect(card.getByText(started.user_code)).toBeVisible();
  await card.getByRole("button", { name: "Approve" }).click();
  await expect(card.getByText("e2e-laptop is connected.", { exact: false })).toBeVisible();

  const collected = await poll(cli, started.device_code);
  expect(collected.status).toBe(200);
  expect(collected.body.enrollment_token).toBeTruthy();
  // Collected once. The same code is worth nothing a second time.
  expect((await poll(cli, started.device_code)).body.error).toBe("invalid_grant");
  await cli.dispose();
});

test("somebody signed out is asked to sign in first, and can deny", async ({ browser, playwright }) => {
  const cli = await playwright.request.newContext();
  const ctx = await browser.newContext();
  const email = freshEmail("devicedeny");
  await signUp(ctx.request, email);

  const started = await startLogin(cli, "not-my-laptop");
  const page = await ctx.newPage();
  await page.goto("/device");

  // Typed by hand, in lower case, the way somebody reading it off a terminal might.
  await page.getByLabel("Code from your terminal").fill(started.user_code.toLowerCase());
  await page.getByRole("button", { name: "Continue" }).click();

  const card = page.locator(".auth-card");
  await card.getByLabel("Email").fill(email);
  await card.getByRole("button", { name: "Next" }).click();
  await card.getByLabel("Password").fill(PASSWORD);
  await card.getByRole("button", { name: "Sign in" }).click();

  await expect(card.getByText("Let not-my-laptop run and report workflows as you in")).toBeVisible({
    timeout: 20_000,
  });
  await card.getByRole("button", { name: "Deny" }).click();
  await expect(card.getByText("Denied. not-my-laptop won't be connected.", { exact: false })).toBeVisible();
  expect((await poll(cli, started.device_code)).body.error).toBe("access_denied");
  await ctx.close();
  await cli.dispose();
});
