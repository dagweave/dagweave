// The harness for every screen that only exists when somebody is signed in.
//
// Nothing in web/e2e can reach those screens, and that is structural:
// web/app/page.tsx is a Next server component and it resolves the session during
// SSR, so page.route never sees /api/auth/me. Intercepting in the browser cannot
// change what the server already rendered. The main e2e API also runs with auth
// off, so /api/auth/me 404s and the boot resolves as "disabled".
//
// So this pair boots its own auth-enabled API with Next pointed at it, the same
// shape playwright.shots-audit.config.ts uses for the audit frame, and signs in
// over real HTTP. page.tsx forwards the caller's cookie, so once the browser
// context holds a session the server-side boot resolves as authed.
//
// Use context.request and not the top-level `request` fixture: only the context's
// own request shares the browser's cookie jar.

import type { APIRequestContext, BrowserContext, Page } from "@playwright/test";
import { expect } from "@playwright/test";
import { derivePortBase } from "../playwright.config";
import { openHeaderItem } from "../e2e/support/header";

// Its own seed, so this pair never lands on the ports e2e or the shots use.
const PORT_BASE = derivePortBase(`${process.cwd()}:authed`);
export const AUTHED_API_PORT = PORT_BASE;
export const AUTHED_WEB_PORT = PORT_BASE + 1;
export const AUTHED_API_ORIGIN = `http://localhost:${AUTHED_API_PORT}`;

export const PASSWORD = "e2e-authed-password-1";

// Every spec makes its own accounts. The server is shared across the file, so a
// fixed address would collide with whatever ran before it.
let seq = 0;
export function freshEmail(who: string): string {
  seq += 1;
  return `${who}-${seq}-${process.pid}@dagweave.test`;
}

// Signup and login are throttled per source IP: authRatePerSec is one token every
// three seconds after a burst of eight. Every test here talks to the same loopback
// address, so several specs exhaust the burst in seconds and the suite goes red on
// 429 instead of on anything it is testing.
//
// The server derives that IP from X-Forwarded-For when the peer is a trusted
// proxy, and this config trusts loopback as the main e2e config does. So each
// identity gets its own bucket, derived from its own address. One identity makes
// at most three throttled calls, well inside a burst of eight.
//
// This keeps these tests from exercising the limiter, which belongs in a test
// about the limiter.
export function bucketFor(email: string): string {
  let h = 2166136261;
  for (let i = 0; i < email.length; i++) {
    h ^= email.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  h >>>= 0;
  return `10.${(h >>> 16) & 0xff}.${(h >>> 8) & 0xff}.${h & 0xff}`;
}

function headers(bucket?: string): Record<string, string> {
  // x-requested-with is the header the SPA sends; without it every mutation is
  // refused as CSRF.
  const h: Record<string, string> = { "x-requested-with": "dagweave-e2e" };
  if (bucket) h["x-forwarded-for"] = bucket;
  return h;
}

export async function call<T = unknown>(
  request: APIRequestContext,
  method: "get" | "post",
  path: string,
  data?: unknown,
  bucket?: string,
): Promise<T> {
  const res = await request.fetch(AUTHED_API_ORIGIN + path, {
    method,
    headers: headers(bucket),
    ...(data === undefined ? {} : { data }),
  });
  if (!res.ok()) throw new Error(`${method.toUpperCase()} ${path}: ${res.status()} ${await res.text()}`);
  return (res.status() === 204 ? null : await res.json().catch(() => null)) as T;
}

// The response itself, for the tests whose point is the status code. call()
// throws on a refusal, which is right for setup and wrong for asserting one.
export function apiFetch(
  request: APIRequestContext,
  method: "get" | "put" | "post" | "patch" | "delete",
  path: string,
  data?: unknown,
  bucket?: string,
) {
  return request.fetch(AUTHED_API_ORIGIN + path, {
    method,
    headers: headers(bucket),
    ...(data === undefined ? {} : { data }),
  });
}

// The route answers with the array itself, not an object wrapping one, which is
// what api.ts:1352 types it as too.
export async function listMembers(
  request: APIRequestContext,
  teamId: string,
): Promise<{ userId: string; email: string; role: string }[]> {
  return await call<{ userId: string; email: string; role: string }[]>(
    request,
    "get",
    `/api/teams/${teamId}/members`,
  );
}

export async function signUp(request: APIRequestContext, email: string): Promise<void> {
  await call(request, "post", "/api/auth/signup", { email, password: PASSWORD }, bucketFor(email));
}

export async function signIn(request: APIRequestContext, email: string): Promise<void> {
  await call(request, "post", "/api/auth/login", { email, password: PASSWORD }, bucketFor(email));
}

export async function signOut(request: APIRequestContext): Promise<void> {
  await call(request, "post", "/api/auth/logout", {});
}

// Makes a shared team and leaves the caller on it. Signup gives everybody a
// personal team, and a personal team has no roster to hold a second person.
export async function createTeam(request: APIRequestContext, name: string): Promise<string> {
  await call(request, "post", "/api/teams", { name });
  const { teams } = await call<{ teams: { id: string; name: string; personal?: boolean }[] }>(
    request,
    "get",
    "/api/teams",
  );
  const team = teams.find((t) => t.name === name);
  if (!team) throw new Error(`created team ${name} is not on the roster`);
  await call(request, "post", "/api/teams/switch", { teamId: team.id });
  return team.id;
}

// Signup gives everybody a personal team and leaves them on it, where they are
// the owner. Without this an "editor" reads the Settings panes as the owner of
// their own team and every role assertion below passes for the wrong reason.
export async function switchTeam(request: APIRequestContext, teamId: string): Promise<void> {
  await call(request, "post", "/api/teams/switch", { teamId });
}

export async function addMember(
  request: APIRequestContext,
  teamId: string,
  email: string,
  role: string,
): Promise<void> {
  await call(request, "post", `/api/teams/${teamId}/members`, { email, role });
}

// Loads the editor with a session already in the jar, so SSR resolves it authed.
// The name input is the same readiness signal web/e2e uses.
export async function openEditor(page: Page): Promise<void> {
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await toEditor(page);
}

// Signed in with no draft, "/" lands on the workflows list: start a blank workflow from it.
export async function toEditor(page: Page, timeout?: number): Promise<void> {
  await expect(page.locator(".name-input").or(page.locator(".ws-panel"))).toBeVisible({ timeout });
  if (await page.locator(".ws-panel").isVisible()) {
    await page.locator(".ws-head").getByRole("button", { name: "New workflow" }).click();
  }
  await expect(page.locator(".name-input")).toBeVisible({ timeout });
}

// Team settings lists these only once the team has a cluster, and nothing here enrols one.
export const CLUSTER_PANES = ["Dispatch scoping", "Namespaces", "Run identity"];

// Adds one cluster to whatever the server lists, so the rail offers the panes above.
export async function withACluster(page: Page): Promise<void> {
  await page.route(
    (url) => url.pathname === "/api/connectors",
    async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      const res = await route.fetch();
      const real = (await res.json()) as unknown[];
      await route.fulfill({
        response: res,
        json: [...real, { id: "e2e-cluster", name: "e2e-cluster", status: "offline", kind: "cluster" }],
      });
    },
  );
}

// Opens Team settings on the named rail pane. The menu item only exists when the
// boot resolved a user, so reaching it at all shows this harness works.
export async function openTeamPane(page: Page, pane: string) {
  if (CLUSTER_PANES.includes(pane)) await withACluster(page);
  // Settings has its own URL, so a reload on /settings comes back with it open.
  await page.waitForLoadState("domcontentloaded");
  if (!new URL(page.url()).pathname.startsWith("/settings")) {
    await openHeaderItem(page, "Team settings");
  }
  await expect(page.locator(".team-panel")).toBeVisible();
  await page.locator(".settings-item", { hasText: pane }).first().click();
  return page.locator(".team-pane");
}

// Signs a fresh owner in through the browser's own jar and lands on the editor.
export async function asNewOwner(
  context: BrowserContext,
  page: Page,
  teamName: string,
): Promise<{ email: string; teamId: string }> {
  const email = freshEmail("owner");
  await signUp(context.request, email);
  await signIn(context.request, email);
  const teamId = await createTeam(context.request, teamName);
  await openEditor(page);
  return { email, teamId };
}


// The harness server has no mailer. This answers as one that does, for the specs about who is emailed.
export async function withMail(page: Page): Promise<void> {
  await page.route(/\/api\/teams\/[^/]+\/notifications$/, async (route) => {
    if (route.request().method() !== "GET") return route.fallback();
    const res = await route.fetch();
    await route.fulfill({ response: res, json: { ...(await res.json()), emailSetUp: true } });
  });
}
