import { test, expect } from "@playwright/test";
import { api } from "../src/api";

// The reset endpoints reply 200 with no body at all, which is what broke:
// res.json() on an empty body throws, so a password that HAD been changed came
// back to the user as "JSON.parse: unexpected end of data".
function stubFetch(status: number, body: string) {
  const calls: string[] = [];
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    calls.push(String(input));
    return new Response(body, {
      status,
      headers: body ? { "Content-Type": "application/json" } : {},
    });
  }) as typeof fetch;
  return calls;
}

test("a 200 with no body resolves instead of throwing a parse error", async () => {
  const calls = stubFetch(200, "");
  await expect(api.resetPassword("tok", "Abcd1234!xyz")).resolves.toBeUndefined();
  expect(calls.some((u) => u.includes("/api/auth/password/reset"))).toBe(true);
});

test("a 200 that does carry a body is still parsed", async () => {
  stubFetch(200, JSON.stringify({ ok: true }));
  await expect(api.resetPassword("tok", "Abcd1234!xyz")).resolves.toEqual({ ok: true });
});

test("a failure still surfaces the server's reason, not a parse error", async () => {
  stubFetch(400, JSON.stringify({ error: "this link is invalid or has expired" }));
  await expect(api.resetPassword("tok", "Abcd1234!xyz")).rejects.toThrow(
    "this link is invalid or has expired",
  );
});
