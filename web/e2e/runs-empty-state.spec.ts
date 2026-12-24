import { test, expect, type Page } from "@playwright/test";

// The Runs page with nothing on it: a centred empty state with one next step, one
// primary button, and a topbar that offers no Run or Test while the page is open.

const SINCE = new Date(Date.now() - 30 * 24 * 3600 * 1000).toISOString();
const VIEWPORTS = [
  { width: 1440, height: 900 },
  { width: 1072, height: 670 },
];

async function openRuns(page: Page, opts: { connector?: boolean } = {}) {
  const asked: URLSearchParams[] = [];
  page.on("request", (r) => {
    const u = new URL(r.url());
    if (u.pathname === "/api/runs") asked.push(u.searchParams);
  });
  await page.route(
    (url) => url.pathname === "/api/metrics/workflows",
    (route) => route.fulfill({ json: { since: SINCE, days: 30, bucketSeconds: 86400, workflows: [] } }),
  );
  await page.route(
    (url) => url.pathname === "/api/runs" || url.pathname === "/api/runs/adopted",
    (route) => route.fulfill({ json: [] }),
  );
  if (opts.connector) {
    await page.route("**/api/connectors", async (route) => {
      if (route.request().method() !== "GET") return route.fallback();
      await route.fulfill({
        json: [
          {
            id: "conn-a",
            name: "prod-cluster",
            status: "online",
            servedInstances: [{ argoInstanceId: "default", namespace: "argo", healthy: true }],
          },
        ],
      });
    });
  }
  await page.addInitScript(() => {
    localStorage.setItem("dagweave:onboarded:v1", "1");
    localStorage.removeItem("dagweave:draft:v1");
  });
  await page.goto("/");
  await expect(page.locator(".tb-runs")).toBeVisible();
  await page.locator(".tb-runs").click();
  await expect(page.locator(".exec-fullscreen")).toBeVisible();
  return asked;
}

// WCAG contrast of two resolved CSS colours, read through a canvas so any colour syntax works.
async function contrast(page: Page, fg: string, bg: string): Promise<number> {
  return page.evaluate(
    ([a, b]) => {
      const c = document.createElement("canvas").getContext("2d", { willReadFrequently: true })!;
      const rgb = (s: string) => {
        c.clearRect(0, 0, 1, 1);
        c.fillStyle = "#000";
        c.fillStyle = s;
        c.fillRect(0, 0, 1, 1);
        return [...c.getImageData(0, 0, 1, 1).data].slice(0, 3).map((v) => {
          const x = v / 255;
          return x <= 0.03928 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
        });
      };
      const lum = (s: string) => {
        const [r, g, bl] = rgb(s);
        return 0.2126 * r + 0.7152 * g + 0.0722 * bl;
      };
      const [l1, l2] = [lum(a), lum(b)].sort((x, y) => y - x);
      return (l1 + 0.05) / (l2 + 0.05);
    },
    [fg, bg],
  );
}

for (const vp of VIEWPORTS) {
  test.describe(`${vp.width}x${vp.height}`, () => {
    test.use({ viewport: vp });

    test("no cluster: a centred block with one heading, one hint and one primary button", async ({ page }) => {
      await openRuns(page);
      const screen = page.locator(".exec-fullscreen");
      const empty = page.locator(".exec-no-runs");
      await expect(empty).toBeVisible();
      const [eb, sb, tb] = await Promise.all([
        empty.boundingBox(),
        screen.boundingBox(),
        page.locator(".exec-tabs").boundingBox(),
      ]);
      expect(Math.abs(eb!.x + eb!.width / 2 - (sb!.x + sb!.width / 2))).toBeLessThanOrEqual(1);
      expect(eb!.width).toBeLessThanOrEqual(480);
      expect(await empty.evaluate((e) => getComputedStyle(e).textAlign)).toBe("center");
      const gap = eb!.y - (tb!.y + tb!.height);
      expect(gap).toBeGreaterThanOrEqual(32);
      expect(gap).toBeLessThanOrEqual(48);

      await expect(empty.getByRole("heading", { level: 2 })).toHaveCount(1);
      await expect(empty.locator(".modal-hint")).toHaveCount(1);
      await expect(empty.getByRole("button", { name: "Connect a cluster", exact: true })).toHaveClass(/primary/);
      expect(await empty.evaluate((e) => e.textContent ?? "")).not.toContain("None of those can start");

      // One primary action on the page. (The header's "Start a run" only shows on a phone.)
      await expect(screen.locator("button.primary:visible")).toHaveCount(1);

      expect(await screen.evaluate((e) => e.scrollWidth <= e.clientWidth)).toBe(true);
      const lines = await empty.locator(".modal-hint").evaluate((e) => {
        const lh = parseFloat(getComputedStyle(e).lineHeight) || 18;
        return Math.round(e.getBoundingClientRect().height / lh);
      });
      expect(lines).toBeLessThanOrEqual(3);
    });

    test("a cluster is connected: no connect button, and Start a run is the one primary action", async ({ page }) => {
      await openRuns(page, { connector: true });
      const screen = page.locator(".exec-fullscreen");
      const empty = page.locator(".exec-no-runs");
      await expect(empty).toBeVisible();
      await expect(screen.getByRole("button", { name: "Connect a cluster" })).toHaveCount(0);
      const start = empty.getByRole("button", { name: "Start a run", exact: true });
      await expect(start).toBeVisible();
      await expect(start).toHaveClass(/primary/);
      await expect(screen.locator("button.primary:visible")).toHaveCount(1);
      await start.click();
      await expect(page.getByRole("dialog", { name: "Start a run" })).toBeVisible();
    });

    test("the topbar offers no Run or Test while the page is open", async ({ page }) => {
      await openRuns(page);
      const bar = page.locator(".topbar, .editorbar");
      await expect(bar.getByRole("button", { name: "Run", exact: true })).toHaveCount(0);
      await expect(bar.getByRole("button", { name: "Test", exact: true })).toHaveCount(0);
      await expect(page.locator(".tb-runs")).toHaveAttribute("aria-current", "page");
      await expect(bar.getByRole("button", { name: /Choose a cluster/ })).toBeVisible();
      await page.locator(".exec-fullscreen").getByRole("button", { name: "Back to editor", exact: true }).click();
      await expect(bar.getByRole("button", { name: "Run", exact: true })).toBeVisible();
      await expect(bar.getByRole("button", { name: "Test", exact: true })).toBeVisible();
      await expect(page.locator(".tb-runs")).not.toHaveAttribute("aria-current", /.*/);
    });

    test("Tab reaches the page's own buttons without a disabled stop, and not the heading", async ({ page }) => {
      await openRuns(page);
      const stops: { text: string; disabled: boolean; heading: boolean }[] = [];
      await page.locator(".exec-fullscreen").getByRole("heading", { name: "Runs", exact: true }).first().focus().catch(() => {});
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      for (let i = 0; i < 60; i++) {
        await page.keyboard.press("Tab");
        stops.push(
          await page.evaluate(() => {
            const el = document.activeElement as HTMLButtonElement;
            return {
              text: (el.textContent ?? "").trim(),
              disabled: !!el.disabled,
              heading: /^H[1-6]$/.test(el.tagName),
            };
          }),
        );
      }
      expect(stops.some((s) => s.text === "Back to editor")).toBe(true);
      expect(stops.some((s) => s.text === "Connect a cluster")).toBe(true);
      expect(stops.some((s) => s.disabled)).toBe(false);
      expect(stops.some((s) => s.heading)).toBe(false);
    });

    for (const scheme of ["dark", "light"] as const) {
      test(`the empty state is readable (${scheme})`, async ({ page }) => {
        await page.emulateMedia({ colorScheme: scheme });
        await openRuns(page);
        const empty = page.locator(".exec-no-runs");
        // The first ancestor that paints a background is what the text sits on.
        const bg = await page.locator(".exec-fullscreen").evaluate((e) => {
          for (let n: Element | null = e; n; n = n.parentElement) {
            const c = getComputedStyle(n).backgroundColor;
            if (c !== "rgba(0, 0, 0, 0)" && c !== "transparent") return c;
          }
          return "rgb(255, 255, 255)";
        });
        const title = await empty.getByRole("heading").evaluate((e) => getComputedStyle(e).color);
        const hint = await empty.locator(".modal-hint").evaluate((e) => getComputedStyle(e).color);
        expect(await contrast(page, title, bg)).toBeGreaterThanOrEqual(4.5);
        expect(await contrast(page, hint, bg)).toBeGreaterThanOrEqual(4.5);
        const icon = empty.locator("svg");
        await expect(icon).toHaveCount(1);
        await expect(icon).toHaveAttribute("aria-hidden", "true");
        const iconColor = await icon.evaluate((e) => getComputedStyle(e).color);
        expect(await contrast(page, iconColor, bg)).toBeGreaterThanOrEqual(3);
        await expect(page.locator(".exec-fullscreen").getByRole("img")).toHaveCount(0);
      });
    }

    test("a filter with no match says so, and Clear filters clears all four", async ({ page }) => {
      const asked = await openRuns(page);
      const screen = page.locator(".exec-fullscreen");
      const empty = page.locator(".exec-no-runs");

      await screen.locator(".exec-filters").getByRole("button", { name: /^Failed/ }).click();
      await expect(empty.getByRole("heading", { name: "No runs match" })).toBeVisible();
      await expect(screen.getByRole("button", { name: "Connect a cluster" })).toHaveCount(0);
      await screen.getByRole("button", { name: /^Filters/ }).click();
      await screen.getByLabel("Namespace", { exact: true }).fill("ci");
      await screen.getByLabel("Argo name", { exact: true }).fill("nightly");
      await empty.getByRole("button", { name: "Clear filters", exact: true }).click();

      await expect(screen.getByLabel("Namespace", { exact: true })).toHaveValue("");
      await expect(screen.getByLabel("Argo name", { exact: true })).toHaveValue("");
      await expect(screen.locator(".exec-filters").getByRole("button", { name: /^All/ })).toHaveAttribute("aria-pressed", "true");
      await expect(empty.getByRole("heading", { name: "No runs yet" })).toBeVisible();
      await expect
        .poll(() => {
          const q = asked.at(-1);
          return q && ["phase", "connectorId", "namespace", "namePrefix"].every((k) => !q.has(k)) && q.has("since");
        })
        .toBe(true);
    });
  });
}

test("Clear filters also drops the cluster filter that arrived in the URL", async ({ page }) => {
  const asked = await openRuns(page);
  await page.goto("/runs?connector=m1");
  const screen = page.locator(".exec-fullscreen");
  await expect(screen.locator(".exec-filter-chip")).toBeVisible();
  await screen.locator(".exec-no-runs").getByRole("button", { name: "Clear filters", exact: true }).click();
  await expect(screen.locator(".exec-filter-chip")).toHaveCount(0);
  await expect
    .poll(() => {
      const q = asked.at(-1);
      return !!q && !q.has("connectorId");
    })
    .toBe(true);
});

test("on a phone, with a cluster, Start a run shows once, in the header", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await openRuns(page, { connector: true });
  const screen = page.locator(".exec-fullscreen");
  await expect(page.locator(".exec-no-runs")).toBeVisible();
  await expect(screen.getByRole("button", { name: "Start a run", exact: true })).toHaveCount(1);
  await expect(page.locator(".exec-no-runs").getByRole("button", { name: "Start a run" })).toHaveCount(0);
  await expect(page.locator(".exec-no-runs .exec-start-empty")).toBeHidden();
});

test("on a phone, with no cluster, the header's Start a run steps back for Connect a cluster", async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 });
  await openRuns(page);
  const screen = page.locator(".exec-fullscreen");
  await expect(screen.getByRole("button", { name: "Connect a cluster", exact: true })).toHaveClass(/primary/);
  const start = screen.getByRole("button", { name: "Start a run", exact: true });
  await expect(start).toBeVisible();
  await expect(start).not.toHaveClass(/primary/);
  await expect(screen.locator("button.primary:visible")).toHaveCount(1);
});
