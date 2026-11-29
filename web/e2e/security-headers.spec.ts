import { test, expect } from "@playwright/test";
import { derivePortBase } from "../playwright.config";

// These read a real served response rather than the string in proxy.ts. Three
// go further and make the browser act on it: one feeds the page an inline script
// the way stored XSS would, one hands a trusted script a string to eval, the last
// tries to frame the app. The API case goes through the /api rewrite, since that
// is the only route a browser takes to the Go server and a proxy may drop headers.

test("the app shell carries the policy and nosniff", async ({ request }) => {
  const res = await request.get("/");
  expect(res.status()).toBe(200);

  const csp = res.headers()["content-security-policy"];
  expect(csp).toBeTruthy();
  for (const directive of [
    "default-src 'self'",
    "style-src 'self' 'unsafe-inline'",
    "font-src 'self'",
    "img-src 'self' data:",
    // Spelled out instead of imported from proxy.ts, which would only prove the string equals itself.
    "frame-src https://dagweaveusercontent.com",
    "connect-src 'self'",
    "object-src 'none'",
    "base-uri 'none'",
    "form-action 'self'",
    "frame-ancestors 'none'",
  ]) {
    expect(csp).toContain(directive);
  }

  // Those are substring checks, so a host appended to one would slip through.
  const origins = csp.match(/https?:\/\/[^\s;]+/g) ?? [];
  expect(origins).toEqual(["https://dagweaveusercontent.com"]);

  // A nonce per request, and neither escape hatch that would make this decorative.
  const scriptSrc = csp.split(";").map((d) => d.trim()).find((d) => d.startsWith("script-src"));
  expect(scriptSrc).toMatch(/'nonce-[A-Za-z0-9+/_-]+={0,2}'/);
  expect(scriptSrc).toContain("'strict-dynamic'");
  expect(scriptSrc).not.toContain("unsafe-inline");
  expect(scriptSrc).not.toContain("unsafe-eval");

  expect(res.headers()["x-content-type-options"]).toBe("nosniff");
});

test("the theme bootstrap is served with the nonce the policy issued", async ({ request }) => {
  const res = await request.get("/");
  const nonce = /'nonce-([A-Za-z0-9+/_-]+={0,2})'/.exec(
    res.headers()["content-security-policy"],
  )?.[1];
  expect(nonce).toBeTruthy();

  const html = await res.text();
  expect(html).toContain("wf-theme");
  expect(html).toMatch(new RegExp(`<script nonce="${nonce}"[^>]*>[^<]*wf-theme`));
});

// Prerender /verify and it ships script tags stamped with the build's nonce, of which there is none.
test("a route with nothing dynamic in it still gets this request's nonce", async ({ request }) => {
  const res = await request.get("/verify");
  expect(res.status()).toBe(200);

  const nonce = /'nonce-([A-Za-z0-9+/_-]+={0,2})'/.exec(
    res.headers()["content-security-policy"],
  )?.[1];
  expect(nonce).toBeTruthy();
  expect(await res.text()).toContain(`nonce="${nonce}"`);
});

test("an API reply carries its own locked-down policy through the proxy", async ({ request }) => {
  const res = await request.get("/api/config");
  expect(res.status()).toBe(200);

  const csp = res.headers()["content-security-policy"];
  expect(csp).toContain("default-src 'none'");
  expect(csp).toContain("frame-ancestors 'none'");
  expect(res.headers()["x-content-type-options"]).toBe("nosniff");
});

test("an inline script injected into the HTML is refused", async ({ page }) => {
  // Listen from document-start so the parser cannot reach the tag first.
  await page.addInitScript(() => {
    (window as unknown as { __violations: string[] }).__violations = [];
    document.addEventListener("securitypolicyviolation", (e) => {
      (window as unknown as { __violations: string[] }).__violations.push(
        `${e.violatedDirective} ${e.blockedURI}`,
      );
    });
  });

  // Stored XSS: it arrives in the HTML, so it is parser-inserted and un-nonced.
  await page.route("**/", async (route) => {
    const res = await route.fetch();
    const body = (await res.text()).replace(
      "</body>",
      "<script data-xss>window.__pwned = true</script></body>",
    );
    await route.fulfill({ response: res, body });
  });

  await page.goto("/");
  await expect(page.locator("script[data-xss]")).toHaveCount(1);
  expect(
    await page.evaluate(() => (window as unknown as { __pwned?: boolean }).__pwned),
  ).toBeUndefined();

  const violations = await page.evaluate(
    () => (window as unknown as { __violations: string[] }).__violations,
  );
  expect(violations.some((v) => v.startsWith("script-src"))).toBe(true);
});

test("a script the policy trusts still cannot eval a string", async ({ page }) => {
  await page.addInitScript(() => {
    (window as unknown as { __violations: string[] }).__violations = [];
    document.addEventListener("securitypolicyviolation", (e) => {
      (window as unknown as { __violations: string[] }).__violations.push(
        `${e.violatedDirective} ${e.blockedURI}`,
      );
    });
  });

  // Nonced, so the tag itself runs. Only the string-to-code step should fail.
  await page.route("**/", async (route) => {
    const res = await route.fetch();
    const nonce = /'nonce-([A-Za-z0-9+/_-]+={0,2})'/.exec(
      res.headers()["content-security-policy"],
    )?.[1];
    const body = (await res.text()).replace(
      "</body>",
      `<script nonce="${nonce}" data-eval>window.__ran = true;
       try { window.__evalled = new Function("return 40 + 2")(); }
       catch (e) { window.__refusal = e.name; }</script></body>`,
    );
    await route.fulfill({ response: res, body });
  });

  await page.goto("/");
  const result = await page.evaluate(() => ({
    ran: (window as unknown as { __ran?: boolean }).__ran,
    evalled: (window as unknown as { __evalled?: number }).__evalled,
    refusal: (window as unknown as { __refusal?: string }).__refusal,
    violations: (window as unknown as { __violations: string[] }).__violations,
  }));

  expect(result.ran).toBe(true);
  expect(result.evalled).toBeUndefined();
  expect(result.refusal).toBe("EvalError");
  expect(result.violations.some((v) => v.startsWith("script-src"))).toBe(true);
});

test("another page cannot frame the app", async ({ page }) => {
  const refusals: string[] = [];
  page.on("console", (m) => {
    if (/frame-ancestors/.test(m.text())) refusals.push(m.text());
  });

  // Served from the app's origin so the test can read what the frame rendered.
  await page.route("**/attacker", (route) =>
    route.fulfill({
      contentType: "text/html",
      body: '<html><body><iframe id="f" src="/"></iframe></body></html>',
    }),
  );
  await page.goto("/attacker");
  await page.waitForTimeout(2000);

  const framedTitle = await page.evaluate(() => {
    const f = document.getElementById("f") as HTMLIFrameElement;
    return f.contentDocument?.title ?? null;
  });
  expect(framedTitle).not.toBe("dagweave");
  expect(refusals.length).toBeGreaterThan(0);
});

test("both tiers ask the browser to remember https", async ({ request }) => {
  // The shell and the API answer on the same host, so a gap in either is a
  // window for the first request of the day on a hostile network.
  for (const path of ["/", "/api/config"]) {
    const res = await request.get(path);
    const hsts = res.headers()["strict-transport-security"];
    expect(hsts, `${path} sent no HSTS`).toBeTruthy();
    expect(hsts).toContain("max-age=");
    expect(hsts).toContain("includeSubDomains");
  }
});

test("the shell names a referrer policy and denies unused device features", async ({
  request,
}) => {
  const res = await request.get("/reset");
  expect(res.headers()["referrer-policy"]).toBeTruthy();

  const pp = res.headers()["permissions-policy"];
  expect(pp).toBeTruthy();
  expect(pp).toContain("camera=()");
  // Naming either of these turns passkey MFA off.
  expect(pp).not.toContain("publickey-credentials-get");
  expect(pp).not.toContain("publickey-credentials-create");
});

// Only the Go API holds the transport peer, so only it decides who the client is.
test("Next hands the API no client-supplied X-Forwarded-For", async ({ request }) => {
  const apiBase = `http://localhost:${Number(process.env.E2E_PORT_BASE) || derivePortBase(process.cwd())}`;
  const flood = (base: string) => {
    const stamp = Date.now();
    return Promise.all(
      // Distinct trigger ids, so only the per-IP bucket can produce a 429.
      Array.from({ length: 20 }, (_, i) =>
        request
          .post(`${base}/api/triggers/xff-${stamp}-${i}/webhook`, {
            headers: { "X-Forwarded-For": `198.51.100.${i + 1}` },
            data: {},
          })
          .then((r) => r.status()),
      ),
    );
  };

  // The forgery works when aimed at the API, which is what makes the next check able to fail.
  expect(
    await flood(apiBase),
    "the API stopped honouring X-Forwarded-For from a peer it trusts, which leaves the check below unable to fail",
  ).not.toContain(429);

  // Through Next the same flood shares one bucket, because the claim never arrived.
  expect(
    await flood(""),
    "a forged X-Forwarded-For survived the Next hop, so any caller can pick its own rate-limit bucket and its own audit IP",
  ).toContain(429);
});

test("a researcher can find somewhere to report", async ({ request }) => {
  const res = await request.get("/.well-known/security.txt");
  expect(res.status()).toBe(200);

  const body = await res.text();
  expect(body).toMatch(/^Contact:\s*\S+/m);
  const expires = body.match(/^Expires:\s*(\S+)/m)?.[1];
  expect(expires, "security.txt needs an Expires line").toBeTruthy();
  expect(
    new Date(expires as string).getTime(),
    "the Expires date has passed, which makes the file worse than absent",
  ).toBeGreaterThan(Date.now());
});
