import { expect, test } from "@playwright/test";
import {
  LINE_CAP,
  capLine,
  copyText,
  errorsOnly,
  findHits,
  firstErrorIndex,
  levelOf,
  parseLines,
} from "../src/logReader";

// The log reader's pure parts. No browser page is used; the page behaviour is in run-page.spec.ts.

test("the first error is the first line with a failure level, not prose that says error", () => {
  const lines = parseLines(
    ["INFO 0 errors so far", "see error handling docs", "INFO fine", "ERROR row 4 failed", "ERROR again"].join("\n"),
  );
  expect(firstErrorIndex(lines)).toBe(3);
  expect(levelOf("level=error msg=boom")).toBe("error");
  expect(levelOf("exit code 2")).toBe("error");
  expect(levelOf("exit code 0")).toBe("");
});

test("a log with no error has no first error", () => {
  expect(firstErrorIndex(parseLines("INFO a\nINFO b"))).toBeNull();
});

test("a timestamp is split off the line and written back only when asked for", () => {
  const lines = parseLines("10:00:01 INFO a\n10:00:02 ERROR b");
  expect(lines.map((l) => l.ts)).toEqual(["10:00:01", "10:00:02"]);
  expect(copyText(lines, false)).toBe("INFO a\nERROR b");
  expect(copyText(lines, true)).toBe("10:00:01 INFO a\n10:00:02 ERROR b");
});

test("a copy is one line per row, with the step in front when steps are merged", () => {
  const lines = parseLines("one\ntwo", 1, "build");
  expect(copyText(lines, false)).toBe("[build] one\n[build] two");
});

test("a line is shown to 4,000 characters and says how many it hides", () => {
  const long = "x".repeat(LINE_CAP + 250);
  const cut = capLine(long);
  expect(cut.shown).toHaveLength(LINE_CAP);
  expect(cut.hidden).toBe(250);
  expect(capLine("short")).toEqual({ shown: "short", hidden: 0 });
});

test("errors only keeps 3 lines either side of an error and counts the gap", () => {
  const raw = Array.from({ length: 30 }, (_, i) => (i === 14 ? "ERROR boom" : "INFO line " + i)).join("\n");
  const view = errorsOnly(parseLines(raw), 3);
  const shown = view.filter((v) => v.kind === "line").map((v) => (v.kind === "line" ? v.line.n : 0));
  expect(shown).toEqual([12, 13, 14, 15, 16, 17, 18]);
  const gaps = view.filter((v) => v.kind === "gap");
  expect(gaps).toHaveLength(2);
  expect(gaps[0]).toMatchObject({ count: 11 });
});

test("search is plain text unless regex is on, and a bad pattern says so", () => {
  const lines = parseLines("Alpha a.c\nabc\nALPHA");
  expect(findHits(lines, "a.c", false, false)).toEqual([0]);
  expect(findHits(lines, "a.c", false, true)).toEqual([0, 1]);
  expect(findHits(lines, "alpha", true, false)).toEqual([]);
  expect(findHits(lines, "alpha", false, false)).toEqual([0, 2]);
  expect(findHits(lines, "(", false, true)).toBe("bad");
});
