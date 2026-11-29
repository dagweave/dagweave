import { defineConfig } from "@playwright/test";
import base, { apiCommand } from "./playwright.config";
import { AUTHED_API_PORT, AUTHED_WEB_PORT } from "./e2e-authed/authed";

// Every screen that only exists when somebody is signed in, against its own
// server pair. app/page.tsx resolves the session during SSR, so the Next server
// has to be the one pointed at an auth-enabled API: intercepting in the
// browser cannot change what the server already rendered.
export default defineConfig({
  ...base,
  testDir: "./e2e-authed",
  outputDir: "./test-results/authed",
  use: {
    ...base.use,
    baseURL: `http://localhost:${AUTHED_WEB_PORT}`,
  },
  webServer: [
    {
      // The same hook the main config uses, and for the same reason:
      // go run wants a Go toolchain in the same place as the browser, and the
      // image CI runs this in has a browser and no Go. Locally E2E_API_CMD is
      // unset and this falls back to go run.
      command: apiCommand,
      cwd: "..",
      env: {
        ADDR: `:${AUTHED_API_PORT}`,
        AUTH_ENABLED: "1",
        TEAMS_ENABLED: "1",
        RBAC_ENABLED: "1",
        // Loopback is trusted here the way a deployment trusts its ingress, which
        // is what lets each identity carry its own X-Forwarded-For and so its own
        // auth rate-limit bucket. Without it every test shares one and the suite
        // goes red on 429. Same setting, same reason, as playwright.config.ts.
        TRUSTED_PROXIES: "127.0.0.0/8,::1/128",
        // A user with no second factor enrolled logs in exactly as before, so this
        // changes nothing for the specs that do not enrol one. It mounts the routes
        // account recovery is tested through.
        MFA_ENABLED: "1",
        // And an RP, so the passkey routes register too. Without these the server
        // warns on boot that passkey support is disabled and the enrol call 404s.
        // localhost is the RP id for the same reason shots-audit uses it: WebAuthn
        // scopes a credential to a registrable domain, and the origin has to be the
        // page's own, which is the web port and not the API's.
        WEBAUTHN_RP_ID: "localhost",
        WEBAUTHN_RP_ORIGINS: `http://localhost:${AUTHED_WEB_PORT}`,
        // The trail the audit tests read.
        AUDIT_ENABLED: "1",
        // The Sign-in pane and every /api/teams/{id}/sso route mount only with a Google client, and nothing here reaches Google.
        GOOGLE_CLIENT_ID: "google-e2e-not-a-real-client",
        GOOGLE_CLIENT_SECRET: "google-e2e-not-a-real-secret",
      },
      url: `http://localhost:${AUTHED_API_PORT}/api/examples`,
      timeout: 90_000,
    },
    {
      // The standalone bundle, exactly as playwright.config.ts serves it and for
      // the same reason: next start dies partway through a long run
      // under output: "standalone". This is the second build of the run, so it is
      // a cache hit.
      command:
        "npm run build" +
        " && rm -rf .next/standalone/.next/static .next/standalone/public" +
        " && cp -rT .next/static .next/standalone/.next/static" +
        " && cp -rT public .next/standalone/public" +
        " && node .next/standalone/server.js",
      env: {
        API_INTERNAL_BASE: `http://localhost:${AUTHED_API_PORT}`,
        PORT: String(AUTHED_WEB_PORT),
        HOSTNAME: "::",
      },
      url: `http://localhost:${AUTHED_WEB_PORT}`,
      timeout: 900_000,
    },
  ],
});
