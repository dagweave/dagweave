import { expect, type APIRequestContext, type Page } from "@playwright/test";
import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { derivePortBase } from "../playwright.config";

// A pair of its own, because this suite needs a server the authed suite must not
// have. EMAIL_VERIFICATION_ENABLED changes what every signup produces: with it on
// a new account is unverified and capped at one workflow of ten nodes
// (cmd/server/main.go), which would break most of e2e-authed. So the flows that
// need verification get their own server.
const PORT_BASE = derivePortBase(`${process.cwd()}:verify`);
export const VERIFY_API_PORT = PORT_BASE;
export const VERIFY_WEB_PORT = PORT_BASE + 1;
export const VERIFY_API_ORIGIN = `http://localhost:${VERIFY_API_PORT}`;

export const PASSWORD = "e2e-verify-password-1";

// Where the API's ConsoleMailer copies every link it would have emailed
// (MAIL_LOG_FILE, dagweave 9d648d9b). Reading it is the only way to drive a flow
// whose token never otherwise leaves the server.
export const MAIL_LOG = resolve(process.cwd(), "..", "scratch-ui", "verify-mail.log");

let seq = 0;
export function freshEmail(who: string): string {
  seq += 1;
  return `${who}-${seq}-${process.pid}@dagweave.test`;
}

// Signup and login are throttled per source IP. The server derives that IP from
// X-Forwarded-For when the peer is trusted, and this config trusts loopback, so
// each identity gets its own bucket exactly as e2e-authed does.
export function bucketFor(email: string): string {
  let h = 2166136261;
  for (let i = 0; i < email.length; i++) {
    h ^= email.charCodeAt(i);
    h = Math.imul(h, 16777619) >>> 0;
  }
  return `10.${(h >>> 16) & 255}.${(h >>> 8) & 255}.${h & 255}`;
}

export function apiFetch(
  request: APIRequestContext,
  method: "get" | "post",
  path: string,
  data?: unknown,
) {
  const email = typeof data === "object" && data && "email" in data ? String(data.email) : "";
  return request[method](`${VERIFY_API_ORIGIN}${path}`, {
    headers: {
      "X-Requested-With": "XMLHttpRequest",
      ...(email ? { "X-Forwarded-For": bucketFor(email) } : {}),
    },
    ...(data ? { data } : {}),
  });
}

export async function call<T = unknown>(
  request: APIRequestContext,
  method: "get" | "post",
  path: string,
  data?: unknown,
): Promise<T> {
  const res = await apiFetch(request, method, path, data);
  expect(res.status(), `${method.toUpperCase()} ${path}: ${await res.text()}`).toBeLessThan(300);
  const body = await res.text();
  return (body ? JSON.parse(body) : undefined) as T;
}

export async function signUp(request: APIRequestContext, email: string): Promise<void> {
  await call(request, "post", "/api/auth/signup", { email, password: PASSWORD });
}

// linkFor returns the NEWEST link the mailer logged for one address. Newest,
// because a retry asks for a second one and only the second is still live.
export function linkFor(email: string): string {
  let body = "";
  try {
    body = readFileSync(MAIL_LOG, "utf8");
  } catch {
    return "";
  }
  const lines = body.split("\n").filter((l) => l.includes(email));
  for (let i = lines.length - 1; i >= 0; i--) {
    const m = /(https?:\/\/\S+)/.exec(lines[i]);
    if (m) return m[1];
  }
  return "";
}

// The file is written by the server, not by us, so reading it the instant signUp
// returns is a race. A lost read would yield "", then an empty token, then a 401
// on the next login that named nothing. Fail here instead, saying which address.
export async function waitForLink(email: string, timeoutMs = 15_000): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    const link = linkFor(email);
    if (link) return link;
    if (Date.now() > deadline) {
      throw new Error(`no mail for ${email} in ${MAIL_LOG} after ${timeoutMs}ms`);
    }
    await new Promise((r) => setTimeout(r, 200));
  }
}

// Opens a verification link and returns once the page's POST /api/auth/verify has
// been answered. The page renders before that request finishes, so "the page shows
// no error" holds at once and says nothing about the account: a login sent right
// after it can beat the verify to the server and get a 401 for an unverified address.
export async function openVerifyLink(page: Page, token: string): Promise<void> {
  const answered = page.waitForResponse(
    (r) => r.request().method() === "POST" && new URL(r.url()).pathname === "/api/auth/verify",
  );
  await page.goto(`/verify?token=${encodeURIComponent(token)}`);
  const res = await answered;
  expect(res.status(), `POST /api/auth/verify: ${await res.text()}`).toBeLessThan(300);
}

export function tokenFrom(link: string): string {
  try {
    return new URL(link).searchParams.get("token") ?? "";
  } catch {
    return "";
  }
}
