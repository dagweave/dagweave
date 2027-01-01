import { defineConfig } from "@playwright/test";
import base, { apiCommand } from "./playwright.config";
import { CLOSED_API_PORT, CLOSED_METRICS_PORT, CLOSED_WEB_PORT, MAIL_LOG, SEEDED, SEEDED_PASSWORD, SUPERADMINS, PANE_SUPERADMINS, ORG_SUPERADMINS, SSO_SUPERADMINS } from "./e2e-closed/closed";

// The production shape of signup: closed, with verification on because the only
// ways in are emailed links. A pair of its own, since every other suite makes its
// accounts through the signup route this server refuses.
//
// Nobody can sign up here, so ADMIN_EMAIL seeds the one account the walk starts
// from. It cannot be the superadmin, because SeedAdmin refuses a password for an
// ADMIN_EMAILS address, so the superadmin comes in through that account's invite.
export default defineConfig({
  ...base,
  testDir: "./e2e-closed",
  outputDir: "./test-results/closed",
  webServer: [
    {
      command: apiCommand,
      cwd: "..",
      env: {
        ADDR: `:${CLOSED_API_PORT}`,
        METRICS_ADDR: `:${CLOSED_METRICS_PORT}`,
        AUTH_ENABLED: "1",
        TEAMS_ENABLED: "1",
        TRUSTED_PROXIES: "127.0.0.0/8,::1/128",
        EMAIL_VERIFICATION_ENABLED: "1",
        PUBLIC_SIGNUP_ENABLED: "false",
        ADMIN_EMAILS: [...SUPERADMINS, ...PANE_SUPERADMINS, ...ORG_SUPERADMINS, ...SSO_SUPERADMINS].join(","),
        ADMIN_EMAIL: SEEDED,
        ADMIN_PASSWORD: SEEDED_PASSWORD,
        MAIL_LOG_FILE: MAIL_LOG,
        APP_BASE_URL: `http://localhost:${CLOSED_WEB_PORT}`,
      },
      url: `http://localhost:${CLOSED_API_PORT}/api/examples`,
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
        API_INTERNAL_BASE: `http://localhost:${CLOSED_API_PORT}`,
        PORT: String(CLOSED_WEB_PORT),
        HOSTNAME: "::",
      },
      url: `http://localhost:${CLOSED_WEB_PORT}`,
      timeout: 900_000,
    },
  ],
  use: { ...base.use, baseURL: `http://localhost:${CLOSED_WEB_PORT}` },
});
