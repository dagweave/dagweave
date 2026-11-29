import { defineConfig } from "@playwright/test";
import base from "./playwright.config";

// The fan-out scale bench: same app, same servers and same nix chromium as the
// e2e gate, kept out of testDir ./e2e because it renders ten thousand rows and
// asserts almost nothing. It answers "where does it fall over", which is not a
// question to pay for on every push.
//
// Run it with `make scale`.
export default defineConfig({
  ...base,
  testDir: "./scale",
  outputDir: "./test-results/scale",
  // Ten thousand rows and a six-second observation window; the gate's 90s is not enough.
  timeout: 300_000,
  // A rescued sample is a sample taken while something else had the box.
  retries: 0,
});
