import { defineConfig } from "@playwright/test";
import base, { apiCommand } from "./playwright.config";
import { USAGE_API_PORT, USAGE_WEB_PORT } from "./e2e-usage/usage";

// GET /api/usage records the read only where logs can be hosted, which takes
// LOKI_URL. That also adds the Log storage pane, so it cannot go in the authed config.
export default defineConfig({
  ...base,
  testDir: "./e2e-usage",
  outputDir: "./test-results/usage",
  use: { ...base.use, baseURL: `http://localhost:${USAGE_WEB_PORT}` },
  webServer: [
    {
      command: apiCommand,
      cwd: "..",
      env: {
        ADDR: `:${USAGE_API_PORT}`,
        AUTH_ENABLED: "1",
        TEAMS_ENABLED: "1",
        AUDIT_ENABLED: "1",
        TRUSTED_PROXIES: "127.0.0.0/8,::1/128",
        // Nothing listens here and nothing needs to: the read comes from the server's own ledger.
        LOKI_URL: "http://127.0.0.1:1",
      },
      url: `http://localhost:${USAGE_API_PORT}/api/examples`,
      timeout: 90_000,
    },
    {
      command:
        "npm run build" +
        " && rm -rf .next/standalone/.next/static .next/standalone/public" +
        " && cp -rT .next/static .next/standalone/.next/static" +
        " && cp -rT public .next/standalone/public" +
        " && node .next/standalone/server.js",
      env: {
        API_INTERNAL_BASE: `http://localhost:${USAGE_API_PORT}`,
        PORT: String(USAGE_WEB_PORT),
        HOSTNAME: "::",
      },
      url: `http://localhost:${USAGE_WEB_PORT}`,
      timeout: 900_000,
    },
  ],
});
