import { defineConfig } from "@playwright/test";
import base, { apiCommand } from "./playwright.config";
import { MAIL_LOG, VERIFY_API_PORT, VERIFY_WEB_PORT } from "./e2e-verify/verify";

// The flows whose token never leaves the server: password reset, email
// verification, and the impersonation banner, whose superadmin address
// api/auth.go creates unverified so that signing up as one does not
// hand you the admin surface.
//
// They need EMAIL_VERIFICATION_ENABLED, and that cannot go in the authed config.
// With it on, api/auth.go's `verified := !s.verificationOn()` makes every new
// account unverified, and an unverified user is capped at one workflow of ten
// nodes, which would break most of e2e-authed. Hence a third pair on its own
// ports.
//
// MAIL_LOG_FILE makes this driveable: ConsoleMailer copies each link it logs
// into that file and the specs read it.
export default defineConfig({
  ...base,
  testDir: "./e2e-verify",
  outputDir: "./test-results/verify",
  webServer: [
    {
      command: apiCommand,
      cwd: "..",
      env: {
        ADDR: `:${VERIFY_API_PORT}`,
        AUTH_ENABLED: "1",
        TEAMS_ENABLED: "1",
        RBAC_ENABLED: "1",
        TRUSTED_PROXIES: "127.0.0.0/8,::1/128",
        MFA_ENABLED: "1",
        AUDIT_ENABLED: "1",
        EMAIL_VERIFICATION_ENABLED: "1",
        // One fixed address carries the admin surface. It has to be fixed because
        // the server reads this once at boot and cannot know a freshEmail(), and
        // it is safe to fix because every other account here is stamped with a
        // prefix and a pid. api/auth.go creates an ADMIN_EMAILS address
        // unverified, so it only becomes a superadmin after it walks
        // the verification link like anybody else.
        ADMIN_EMAILS: "superadmin@dagweave.test",
        MAIL_LOG_FILE: MAIL_LOG,
        // The links the mailer builds have to point at the web server these specs
        // actually open, not at the API's own port.
        APP_BASE_URL: `http://localhost:${VERIFY_WEB_PORT}`,
      },
      url: `http://localhost:${VERIFY_API_PORT}/api/examples`,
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
        API_INTERNAL_BASE: `http://localhost:${VERIFY_API_PORT}`,
        PORT: String(VERIFY_WEB_PORT),
        HOSTNAME: "::",
      },
      url: `http://localhost:${VERIFY_WEB_PORT}`,
      timeout: 900_000,
    },
  ],
  use: { ...base.use, baseURL: `http://localhost:${VERIFY_WEB_PORT}` },
});
