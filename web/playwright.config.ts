import { defineConfig, devices } from "@playwright/test";

// The browser comes from nix (`nix build --print-out-paths nixpkgs#chromium`),
// not Playwright's bundled download. Point CHROMIUM_BIN at its binary:
//   CHROMIUM_BIN="$(nix build --print-out-paths nixpkgs#chromium)/bin/chromium"
// Left unset, Playwright falls back to its own managed browser (needs
// `npx playwright install chromium`).
const chromiumBin = process.env.CHROMIUM_BIN;
const CHROMIUM_ARGS = ["--no-sandbox", "--disable-dev-shm-usage"];

// `go run` wants a Go toolchain in the same place as the browser, and an image
// with a browser in it has none. E2E_API_CMD takes a binary built from this tree.
export const apiCommand = process.env.E2E_API_CMD || "go run ./cmd/server";

// E2E_DEV=1 selects the fast local loop (turbopack dev server + reuse of an
// already-running server pair). Unset, which is the default and the gate, it runs a
// production build+serve and never reuses a foreign server.
const e2eDev = !!process.env.E2E_DEV;

// Ports come from this checkout's path so two worktrees don't both grab 8080/3000.
export function derivePortBase(seed: string): number {
  let h = 2166136261;
  for (let i = 0; i < seed.length; i++) {
    h ^= seed.charCodeAt(i);
    h = Math.imul(h, 16777619);
  }
  // 10000-31998 in steps of 2, below the 32768+ range the kernel hands out.
  return 10000 + ((h >>> 0) % 11000) * 2;
}
// One worktree always lands on the same pair, so a stale orphan is still findable.
const portBase = Number(process.env.E2E_PORT_BASE) || derivePortBase(process.cwd());
const apiPort = portBase;
const webPort = portBase + 1;

export default defineConfig({
  testDir: "./e2e",
  // The slowest test is 3.5s idle, so 30s is 8x margin. Under load a
  // shared machine can still push a test past a tighter limit.
  timeout: 90_000,
  // Assertions keep Playwright's 5000ms default only when the machine is idle: under
  // load the slowest 1% of tests take 4.6 to 5.2 seconds, so contention shows up as
  // red rather than slow. Ten seconds is twice that and a ninth of the budget
  // above it, so a hung assertion still reports in ten seconds and not ninety.
  expect: { timeout: 10_000 },
  // No retries: a retry turns a test that fails then passes on identical code into a
  // green run, which hides starvation and real races alike. The whole suite passed
  // 864 of 866 (2 skipped) with retries 0 on an otherwise idle machine, so a red run
  // is now a test to look at.
  retries: 0,
  // The app has global localStorage state (draft autosave), so keep runs serial.
  fullyParallel: false,
  workers: 1,
  // Second reporter, so its verdict lands under the summary rather than above it.
  reporter: [
    [process.env.CI ? "line" : "list"],
    ["./e2e-dead-server-reporter.ts", { apiPort, webPort }],
  ],
  use: {
    baseURL: `http://localhost:${webPort}`,
    ...devices["Desktop Chrome"],
    // PrivateTmp on the CI runner gives Chromium a /dev/shm too small to fork a zygote into.
    launchOptions: chromiumBin
      ? { executablePath: chromiumBin, args: CHROMIUM_ARGS }
      : { args: CHROMIUM_ARGS },
  },
  // Start both the Go API (in-memory store, auth off: AUTH_ENABLED unset) and
  // the Next frontend. The browser talks to Next same-origin at /api; Next
  // proxies to the Go API server-side (next.config.ts rewrites), so the Go CORS
  // allowlist is not exercised by the browser.
  //
  // As a gate the frontend runs a production build+serve, not `next dev`: the
  // turbopack dev server cold-compiles slowly on some filesystems and produces
  // false timeouts. A prod build is deterministic, at the cost of one
  // `next build` per run.
  //
  // reuseExistingServer is off by default so the gate never reuses a foreign
  // server: a stale dev server left on :8080/:3000 would serve old code and
  // produce misleading failures. With reuse off, Playwright starts the
  // freshly-built pair, or fails loudly if the ports are occupied. CI never sets
  // E2E_DEV, so CI never reuses.
  //
  // E2E_DEV=1 opts into the fast local loop: the turbopack dev server plus
  // reuse of an already-running pair (see `make e2e-dev`). Not for the gate.
  webServer: [
    {
      command: apiCommand,
      cwd: "..",
      // Loopback is trusted here the way a deployment trusts its ingress, so the
      // spec that checks Next drops a forged X-Forwarded-For has something to fail.
      env: { ADDR: `:${apiPort}`, TRUSTED_PROXIES: "127.0.0.0/8,::1/128" },
      url: `http://localhost:${apiPort}/api/examples`,
      timeout: 90_000,
      reuseExistingServer: e2eDev,
    },
    {
      // `npm run start` is `next start`, which Next refuses to run properly under
      // output: "standalone": it warns and serves in a mode that dies partway
      // through a long run. So the gate serves the standalone
      // bundle the same way web/Dockerfile does, static and public copied in
      // beside server.js, which is also the server production runs.
      // The copies use -T so a second run replaces the directory instead of
      // nesting a static/static inside the first one, which would start a server that
      // serves no assets.
      command: e2eDev
        ? "npm run dev"
        : "npm run build" +
          " && rm -rf .next/standalone/.next/static .next/standalone/public" +
          " && cp -rT .next/static .next/standalone/.next/static" +
          " && cp -rT public .next/standalone/public" +
          " && node .next/standalone/server.js",
      env: {
        API_INTERNAL_BASE: `http://localhost:${apiPort}`,
        PORT: String(webPort),
        // server.js listens on $HOSTNAME, which a pod inherits as its own name, so
        // the port opens on the pod IP and not on localhost. web/Dockerfile:16 too.
        HOSTNAME: "::",
      },
      url: `http://localhost:${webPort}`,
      // Prod path builds then serves, so allow for a cold `next build`.
      timeout: e2eDev ? 120_000 : 900_000,
      reuseExistingServer: e2eDev,
    },
  ],
});
