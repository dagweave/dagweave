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
  const off = { status: "disabled" } as const;
  const tim = { status: "authed", email: "Tim@Example.com" } as const;
  // Auth off: nobody to compare with, so an unnamed manual run is the viewer's own.
  expect(startedBy("manual", undefined, off)).toBe("Started by you");
  expect(startedBy("manual", "ann@example.com", off)).toBe("Started by ann@example.com");
  // Signed in: the viewer's own address, in any case, is "you"; another is named; none is "manually".
  expect(startedBy("manual", "tim@example.com", tim)).toBe("Started by you");
  expect(startedBy("manual", "ann@example.com", tim)).toBe("Started by ann@example.com");
  expect(startedBy("manual", undefined, tim)).toBe("Started manually");
  expect(startedBy("test", undefined, tim)).toBe("Test run");
  expect(startedBy("test", "tim@example.com", tim)).toBe("Test run started by you");
  expect(startedBy("test", "ann@example.com", tim)).toBe("Test run started by ann@example.com");
  expect(startedBy("cron", undefined, tim)).toBe("Started by a schedule");
  expect(startedBy("cron", undefined, off)).toBe("Started by a schedule");
  expect(sourceWord("cron")).toBe("Schedule");
  expect(sourceWord("")).toBe("Unknown");
});
