import { defineConfig, devices } from "@playwright/test";
import base from "./playwright.config";

// The three engines the PDF viewer's sandbox claim covers, on one spec. Kept out of the
// gate because firefox and webkit are not available by default: they come
// from a nixpkgs whose playwright revision has to match web/'s @playwright/test,
// and webkit's headless build wants an EGL that only mesa provides. The
// Makefile's e2e-pdf target resolves all of that. Chromium is in the gate
// anyway, through the default config.
export default defineConfig({
  ...base,
  testMatch: "artifact-pdf-sandbox.spec.ts",
  outputDir: "./test-results/pdf",
  // A rescued run is a run where something else had the box; this one is evidence.
  retries: 0,
  projects: [
    { name: "chromium", use: { ...base.use } },
    {
      name: "firefox",
      // Playwright's own Firefox ships pref("pdfjs.disabled", true), which would
      // answer the question with a browser that has no viewer to sandbox.
      use: {
        ...devices["Desktop Firefox"],
        baseURL: base.use?.baseURL,
        launchOptions: { firefoxUserPrefs: { "pdfjs.disabled": false } },
      },
    },
    // WebKitGTK/WPE, which is not Safari and does not share its PDF viewer.
    // launchOptions is emptied or this project starts the base config's chromium.
    {
      name: "webkit",
      use: { ...devices["Desktop Safari"], baseURL: base.use?.baseURL, launchOptions: {} },
    },
  ],
});
