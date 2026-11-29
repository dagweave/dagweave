// A run's phase and its starter, as the run views word them.
import { test, expect } from "@playwright/test";
import { phaseTitle, phaseWord, sourceWord, startedBy } from "../src/runWords";

test("phases read in sentence case, with Argo's own word kept on hover", () => {
  expect(phaseWord("ERROR")).toBe("Error");
  expect(phaseTitle("ERROR")).toContain("not an error in the step itself");
  expect(phaseTitle("ERROR")).toContain("Argo phase: ERROR.");
  // Queued is Dagweave's own state, so it names no Argo phase.
  expect(phaseTitle("QUEUED")).not.toContain("Argo phase");
});

test("a run says who or what started it, never a raw source token", () => {
  expect(startedBy("manual", "tim@example.com")).toBe("Started by tim@example.com");
  expect(startedBy("manual")).toBe("Started by hand");
  expect(startedBy("cron")).toBe("Started by a schedule");
  expect(startedBy("test", "tim@example.com")).toBe("Test run started by tim@example.com");
  expect(sourceWord("cron")).toBe("Schedule");
  expect(sourceWord("")).toBe("Unknown");
});
