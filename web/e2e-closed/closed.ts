import { expect, type APIRequestContext } from "@playwright/test";
import { readFileSync, statSync } from "node:fs";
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
// settings-admin.spec.ts's own, so it does not take an address let-in.spec.ts signs up.
export const PANE_SUPERADMINS = ["panes-admin-0@dagweave.test", "panes-admin-1@dagweave.test"];

let seq = 0;
export function freshEmail(who: string): string {
  seq += 1;
  return `${who}-${seq}-${process.pid}@dagweave.test`;
}

export async function call<T = unknown>(
  request: APIRequestContext,
  method: "get" | "post",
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
