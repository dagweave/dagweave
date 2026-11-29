// The boot resolver keeps two absences apart: a config document
// that arrived saying this server has no GitHub login, and a request that never
// answered and so says nothing at all. Below is every way the pair of boot
// lookups can land and what the first paint owes the visitor in each, then the
// one state this harness itself is in, read through real HTTP.
import { test, expect } from "@playwright/test";
import { resolveBoot } from "../app/boot";

// A lookup either answers with a response or never answers at all.
type Answer = (() => Response) | Error;

const realFetch = globalThis.fetch;

function stubBoot(me: Answer, config: Answer) {
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    const answer = String(input).includes("/api/config") ? config : me;
    if (answer instanceof Error) throw answer;
    return answer();
  }) as typeof fetch;
}

test.afterEach(() => {
  globalThis.fetch = realFetch;
});

const json = (code: number, body: unknown) => () =>
  new Response(JSON.stringify(body), {
    status: code,
    headers: { "Content-Type": "application/json" },
  });
const bare = (code: number) => () => new Response("", { status: code });
const unreachable = () => new Error("connect ECONNREFUSED 127.0.0.1:8080");

// Every login method a deployment can have, so a false below is the resolver's.
const EVERYTHING_ON = {
  authEnabled: true,
  githubOAuth: true,
  googleOAuth: true,
  emailVerification: true,
  mfaEnabled: true,
  webauthnEnabled: true,
};

test("a config document that arrived is the deployment's own answer", async () => {
  stubBoot(bare(401), json(200, EVERYTHING_ON));
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("anon");
  expect(boot.configFailed).toBe(false);
  expect(boot.config.githubOAuth).toBe(true);
  expect(boot.config.googleOAuth).toBe(true);
  expect(boot.config.webauthnEnabled).toBe(true);
});

test("a config that did not answer is not a config that said no", async () => {
  stubBoot(bare(401), bare(503));
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("anon");
  // Identical flags to a box with none of it, so only this separates them.
  expect(boot.config.githubOAuth).toBe(false);
  expect(boot.configFailed).toBe(true);
});

test("a config fetch that threw no longer costs the session its answer", async () => {
  stubBoot(bare(401), unreachable());
  const boot = await resolveBoot("http://api", {});
  // Promise.all put this visitor in the editor with auth reading as off.
  expect(boot.mode).toBe("anon");
  expect(boot.configFailed).toBe(true);
});

test("a session that could not be read follows the document that could", async () => {
  stubBoot(bare(500), json(200, EVERYTHING_ON));
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("anon");
  expect(boot.configFailed).toBe(false);
});

test("nothing answered at all still degrades to auth-off so the editor loads", async () => {
  stubBoot(unreachable(), unreachable());
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("disabled");
  expect(boot.configFailed).toBe(true);
});

test("auth off arrives as a 404 beside a document, and nothing failed", async () => {
  stubBoot(bare(404), json(200, { ...EVERYTHING_ON, authEnabled: false, githubOAuth: false }));
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("disabled");
  expect(boot.configFailed).toBe(false);
});

test("a signed-in session is still resolved when config never answers", async () => {
  stubBoot(json(200, { id: "u1", email: "a@b.c" }), unreachable());
  const boot = await resolveBoot("http://api", {});
  expect(boot.mode).toBe("authed");
  expect(boot.user?.email).toBe("a@b.c");
  expect(boot.configFailed).toBe(true);
});

test("this box says it has no GitHub login, and the app says nothing about it", async ({
  page,
  request,
}) => {
  const cfg = await (await request.get("/api/config")).json();
  expect(cfg.authEnabled).toBe(false);
  expect(cfg.githubOAuth).toBe(false);

  await page.goto("/");
  await expect(page.locator(".name-input")).toBeVisible();
  // An absence the deployment described is not a failure, so nothing is said.
  expect(await page.content()).not.toContain("Couldn't load every sign-in option");
});
