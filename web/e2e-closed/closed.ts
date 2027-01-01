import { expect, type APIRequestContext } from "@playwright/test";
import { readFileSync, statSync } from "node:fs";
import { createServer, type Server } from "node:http";
import type { AddressInfo } from "node:net";
import { resolve } from "node:path";
import { derivePortBase } from "../playwright.config";

const PORT_BASE = derivePortBase(`${process.cwd()}:closed`);
export const CLOSED_API_PORT = PORT_BASE;
export const CLOSED_WEB_PORT = PORT_BASE + 1;
export const CLOSED_METRICS_PORT = derivePortBase(`${process.cwd()}:closed-metrics`);
export const CLOSED_API_ORIGIN = `http://localhost:${CLOSED_API_PORT}`;

export const MAIL_LOG = resolve(process.cwd(), "..", "scratch-ui", "closed-mail.log");
export const SEEDED = "seeded-owner@dagweave.test";
export const SEEDED_PASSWORD = "e2e-closed-password-1";
// One per attempt: the first attempt leaves its superadmin signed up, so a retry needs an address nobody has used.
export const SUPERADMINS = ["superadmin-0@dagweave.test", "superadmin-1@dagweave.test"];
// organisation-sso.spec.ts's own.
export const ORG_SUPERADMINS = ["org-admin-0@dagweave.test", "org-admin-1@dagweave.test"];
// settings-admin.spec.ts's own, so it does not take an address let-in.spec.ts signs up.
export const PANE_SUPERADMINS = ["panes-admin-0@dagweave.test", "panes-admin-1@dagweave.test"];

// admin-sso-provider.spec.ts's own.
export const SSO_SUPERADMINS = ["sso-admin-0@dagweave.test", "sso-admin-1@dagweave.test"];

let seq = 0;
export function freshEmail(who: string): string {
  seq += 1;
  return `${who}-${seq}-${process.pid}@dagweave.test`;
}

export async function call<T = unknown>(
  request: APIRequestContext,
  method: "get" | "post" | "put" | "delete",
  path: string,
  data?: unknown,
): Promise<T> {
  const res = await request.fetch(CLOSED_API_ORIGIN + path, {
    method,
    headers: { "X-Requested-With": "XMLHttpRequest" },
    ...(data === undefined ? {} : { data }),
  });
  expect(res.status(), `${method.toUpperCase()} ${path}: ${await res.text()}`).toBeLessThan(300);
  const body = await res.text();
  return (body ? JSON.parse(body) : undefined) as T;
}

// Where the mail log ends. The seeded and superadmin addresses are the same on
// every run, so a link is only this run's if it was written after the action.
export function mailMark(): number {
  try {
    return statSync(MAIL_LOG).size;
  } catch {
    return 0;
  }
}

export async function linkSince(email: string, mark: number, timeoutMs = 15_000): Promise<string> {
  const deadline = Date.now() + timeoutMs;
  for (;;) {
    let fresh = "";
    try {
      fresh = readFileSync(MAIL_LOG).subarray(mark).toString("utf8");
    } catch {
      // Not written yet.
    }
    const line = fresh.split("\n").findLast((l) => l.includes(email));
    const m = line ? /(https?:\/\/\S+)/.exec(line) : null;
    if (m) return m[1];
    if (Date.now() > deadline) throw new Error(`no mail for ${email} in ${MAIL_LOG} after ${timeoutMs}ms`);
    await new Promise((r) => setTimeout(r, 200));
  }
}

// A small OpenID Connect provider in the test process, so a sign-in through it is real HTTP.
const jwt = (claims: object) =>
  ["{\"alg\":\"RS256\"}", JSON.stringify(claims), "sig"].map((p) => Buffer.from(p).toString("base64url")).join(".");

export function fakeIdP(clientId: string): Promise<{ server: Server; url: string }> {
  return new Promise((done) => {
    const server = createServer((req, res) => {
      const u = new URL(req.url ?? "/", "http://x");
      const url = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
      if (u.pathname === "/.well-known/openid-configuration") {
        res.setHeader("Content-Type", "application/json");
        res.end(JSON.stringify({ issuer: url, authorization_endpoint: url + "/auth", token_endpoint: url + "/token" }));
      } else if (u.pathname === "/auth") {
        const back = new URL(u.searchParams.get("redirect_uri") ?? "");
        back.searchParams.set("code", "e2e-code");
        back.searchParams.set("state", u.searchParams.get("state") ?? "");
        res.writeHead(302, { Location: back.toString() }).end();
      } else if (u.pathname === "/token") {
        res.setHeader("Content-Type", "application/json");
        res.end(
          JSON.stringify({
            access_token: "a",
            token_type: "Bearer",
            id_token: jwt({
              iss: url,
              aud: clientId,
              exp: Math.floor(Date.now() / 1000) + 300,
              sub: "carol",
              email: "carol@acme.example",
              groups: ["Engineers", "Sales"],
            }),
          }),
        );
      } else {
        res.writeHead(404).end();
      }
    });
    server.listen(0, "127.0.0.1", () => done({ server, url: `http://127.0.0.1:${(server.address() as AddressInfo).port}` }));
  });
}
