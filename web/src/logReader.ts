// The log reader's pure parts: what a line is, which one is the first error, what a copy
// writes, how a long line is cut and what "errors only" keeps. The component draws them.

export type LogLine = {
  // 1-based position in the log. The loaded page knows its first index, so these are original numbers.
  n: number;
  // The clock the line carries, kept apart so the Timestamps toggle can hide it.
  ts: string;
  // The line with its timestamp taken off. The level stays in it, where the reader sees it.
  text: string;
  level: "error" | "warn" | "info" | "";
  // The step a line came from, set only in the merged "All steps" stream.
  step?: string;
};

const TS = /^(\d{4}-\d{2}-\d{2}[T ])?\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2})?\s+/;
const TS_LOGFMT = /^time="?([^"\s]+)"?\s+/;

// Argo's executor writes logfmt (level=error); a step's own output uses a bare token.
const ERROR_STRICT = /(?:^|[\s[(])(?:ERROR|FATAL|PANIC)\b|\blevel=(?:error|fatal|panic)\b|\bpanic:|Traceback \(most recent call last\)|\bexit (?:code|status) [1-9]\d*/;
const WARN_LEVEL = /(?:^|[\s[(])(?:WARN|WARNING)\b|\blevel=warn(?:ing)?\b/;
const INFO_LEVEL = /(?:^|[\s[(])(?:INFO|DEBUG)\b|\blevel=(?:info|debug)\b|^time=/;

export function levelOf(text: string): LogLine["level"] {
  // Upper case only for the bare token: "0 errors" and "error handling" are prose, not a failure.
  if (ERROR_STRICT.test(text) || /\blevel=(?:error|fatal|panic)\b/i.test(text)) return "error";
  if (WARN_LEVEL.test(text)) return "warn";
  if (INFO_LEVEL.test(text)) return "info";
  return "";
}

export function parseLines(raw: string, first = 1, step?: string): LogLine[] {
  const body = raw.replace(/\n+$/, "");
  if (body === "") return [];
  return body.split("\n").map((line, i) => {
    let ts = "";
    let text = line;
    const m = TS.exec(line);
    if (m) {
      ts = m[0].trim();
      text = line.slice(m[0].length);
    } else {
      const l = TS_LOGFMT.exec(line);
      if (l) {
        ts = l[1];
        text = line.slice(l[0].length);
      }
    }
    return { n: first + i, ts, text, level: levelOf(line), ...(step ? { step } : {}) };
  });
}

// A stack trace's lines carry no level of their own: they take the one before them.
export function withContinuations(lines: LogLine[]): LogLine[] {
  let prev: LogLine["level"] = "";
  return lines.map((l) => {
    if (l.level === "" && prev !== "" && /^\s+\S/.test(l.text)) return { ...l, level: prev };
    prev = l.level;
    return l;
  });
}

// The first of ERROR, FATAL, panic, Traceback or a non-zero exit; null when the log has none.
// With none, the caller shows the last FALLBACK_LINES lines.
export const FALLBACK_LINES = 50;
export function firstErrorIndex(lines: LogLine[]): number | null {
  const i = lines.findIndex((l) => l.level === "error");
  return i < 0 ? null : i;
}

// The same text the reader sees: a line is one line, with its clock only while the toggle shows it.
export function copyText(lines: LogLine[], showTimestamps: boolean): string {
  return lines
    .map((l) => (l.step ? `[${l.step}] ` : "") + (showTimestamps && l.ts ? `${l.ts} ` : "") + l.text)
    .join("\n");
}

// The most a plain copy writes, the same as what the browser holds.
export const COPY_MAX = 5000;

export const LINE_CAP = 4000;
export function capLine(text: string, cap = LINE_CAP): { shown: string; hidden: number } {
  return text.length <= cap ? { shown: text, hidden: 0 } : { shown: text.slice(0, cap), hidden: text.length - cap };
}

export type ErrorView = { kind: "line"; line: LogLine } | { kind: "gap"; from: number; to: number; count: number };

// ERROR lines with ctx lines each side, a gap row between groups, original numbers kept.
export function errorsOnly(lines: LogLine[], ctx = 3): ErrorView[] {
  const keep = new Array<boolean>(lines.length).fill(false);
  lines.forEach((l, i) => {
    if (l.level !== "error") return;
    for (let j = Math.max(0, i - ctx); j <= Math.min(lines.length - 1, i + ctx); j++) keep[j] = true;
  });
  const out: ErrorView[] = [];
  let i = 0;
  while (i < lines.length) {
    if (keep[i]) {
      out.push({ kind: "line", line: lines[i] });
      i++;
      continue;
    }
    let j = i;
    while (j < lines.length && !keep[j]) j++;
    out.push({ kind: "gap", from: lines[i].n, to: lines[j - 1].n, count: j - i });
    i = j;
  }
  return out;
}

export function findHits(lines: LogLine[], query: string, matchCase: boolean, regex: boolean): number[] | "bad" {
  if (!query) return [];
  let test: (s: string) => boolean;
  if (regex) {
    try {
      const re = new RegExp(query, matchCase ? "" : "i");
      test = (s) => re.test(s);
    } catch {
      return "bad";
    }
  } else {
    const q = matchCase ? query : query.toLowerCase();
    test = (s) => (matchCase ? s : s.toLowerCase()).includes(q);
  }
  const hits: number[] = [];
  lines.forEach((l, i) => {
    if (test(l.text)) hits.push(i);
  });
  return hits;
}

// What each key does. The popover prints this table and the handler reads it, so they cannot differ.
export const HOTKEYS: { key: string; does: string; where: "log" | "anywhere" }[] = [
  { key: "?", does: "Show or hide this list", where: "anywhere" },
  { key: "/", does: "Search the log", where: "log" },
  { key: "n", does: "Next match", where: "log" },
  { key: "N", does: "Previous match", where: "log" },
  { key: "e", does: "Errors only on or off", where: "log" },
  { key: "g", does: "Jump to the first error", where: "log" },
  { key: "w", does: "Wrap long lines on or off", where: "log" },
  { key: "t", does: "Timestamps on or off", where: "log" },
  { key: "[", does: "Previous step", where: "log" },
  { key: "]", does: "Next step", where: "log" },
  { key: "Esc", does: "Close this list, or leave the log so the browser's search works", where: "log" },
];

export function isTextField(el: EventTarget | null): boolean {
  const e = el as HTMLElement | null;
  if (!e || !e.tagName) return false;
  return e.tagName === "INPUT" || e.tagName === "TEXTAREA" || e.tagName === "SELECT" || e.isContentEditable;
}
