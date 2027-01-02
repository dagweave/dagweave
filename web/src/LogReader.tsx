import type { ClipboardEvent as ReactClipboardEvent, KeyboardEvent as ReactKeyboardEvent, ReactElement } from "react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api } from "./api";
import type { NodeLogRange, RunNode } from "./types";
import { unstartedOrder } from "./runTimeline";
import { groupSteps } from "./stepGroups";
import {
  COPY_MAX,
  FALLBACK_LINES,
  HOTKEYS,
  capLine,
  copyText,
  errorsOnly,
  isArgoNoise,
  findHits,
  firstErrorIndex,
  ansiParts,
  isTextField,
  parseLines,
  withContinuations,
  type LogLine,
} from "./logReader";

// A finished failed step opens on 5,000 lines so the first error is found over more than the tail.
const LOG_TAIL = 200;
const LOG_TAIL_MAX = 5000;
// Lines in one window the reader asks for around a first error or a hit, and in each Load earlier or Load later.
const LOG_WINDOW = 500;
const SEARCH_DELAY_MS = 250;
const LOG_LIVE_MS = 3000;
const LOG_MAX_RETRIES = 18;
const CONTEXT_ROWS = 3;
const HOSTED_LOGS_DOCS = "https://docs.dagweave.com/connector/#step-logs-in-dagweave";

const retryDelay = (n: number) => (n < 10 ? 2000 : Math.min(15000, 2000 + (n - 9) * 2000));
const ended = (n: RunNode) => ["SUCCEEDED", "FAILED", "ERROR", "SUPERSEDED"].includes(n.phase);
// A step the run's end caught before its pod: Argo gives it this message and no time of its own.
const neverStarted = (n: RunNode) =>
  /^workflow shutdown with strategy/.test(n.message ?? "") && !n.containerStartedAt && n.startedAt === n.finishedAt;

type Props = {
  runId: string;
  // One node, or every step for the merged stream.
  nodes: RunNode[];
  label: string;
  // The step the run failed in: its log opens on the first error.
  failedStepId?: string;
  // Bumped by "Jump to first error" so the reader scrolls to it again.
  jumpTick: number;
  onStep: (delta: number) => void;
  // "<cluster> isn't responding" or "is offline", when nothing more can come from it.
  silent?: string;
};

// Splits a line's text at the matches of the search, so they can be drawn as mark elements.
function marked(text: string, re: RegExp | null, current: boolean) {
  if (!re) return text;
  const out: (string | ReactElement)[] = [];
  let last = 0;
  re.lastIndex = 0;
  for (let m = re.exec(text); m; m = re.exec(text)) {
    if (m[0] === "") {
      re.lastIndex++;
      continue;
    }
    if (m.index > last) out.push(text.slice(last, m.index));
    out.push(
      <mark key={m.index} className={current ? "rp-hit-current" : undefined}>
        {m[0]}
      </mark>,
    );
    last = m.index + m[0].length;
  }
  if (last === 0) return text;
  if (last < text.length) out.push(text.slice(last));
  return out;
}

export function LogReader({ runId, nodes, label, failedStepId, jumpTick, onStep, silent }: Props) {
  const single = nodes.length === 1 ? nodes[0] : null;
  // The run is polled and hands down new node objects each time: what reloads the log keys on the id, not the object.
  const sid = single?.id;
  const nodesRef = useRef(nodes);
  nodesRef.current = nodes;
  const key = nodes.map((n) => n.id).join(",");
  const pane = useRef<HTMLDivElement>(null);
  const search = useRef<HTMLInputElement>(null);
  const keysButton = useRef<HTMLButtonElement>(null);
  const popover = useRef<HTMLDivElement>(null);
  const returnTo = useRef<"log" | "button">("button");

  const [result, setResult] = useState<NodeLogRange | null>(null);
  const [merged, setMerged] = useState<LogLine[] | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [allContainers, setAllContainers] = useState(false);
  const [retries, setRetries] = useState(0);
  const [tail, setTail] = useState(LOG_TAIL);

  const [query, setQuery] = useState("");
  const [matchCase, setMatchCase] = useState(false);
  const [regex, setRegex] = useState(false);
  // What the server says of the whole log for the query: every matching line number, not only the loaded ones.
  const [found, setFound] = useState<{ lines: number[]; total: number; bad: boolean } | null>(null);
  const [cur, setCur] = useState(0);
  const [onlyErrors, setOnlyErrors] = useState(false);
  const [openGaps, setOpenGaps] = useState<number[]>([]);
  const [showTs, setShowTs] = useState(false);
  const [showArgo, setShowArgo] = useState(false);
  // The server's words when the merged stream is empty because a cluster ships no logs here.
  const [notHosted, setNotHosted] = useState<string | null>(null);
  const [wrap, setWrap] = useState(true);
  const [follow, setFollow] = useState(false);
  const [pausedAt, setPausedAt] = useState<number | null>(null);
  const [expanded, setExpanded] = useState<number[]>([]);
  const [keys, setKeys] = useState(false);
  const [status, setStatus] = useState("");
  const [toast, setToast] = useState("");
  // The line a #L<n> link named, drawn like the current match.
  const [anchor, setAnchor] = useState<number | null>(null);
  const deepLine = useRef<number | null>(null);
  const deepDone = useRef(false);
  const finishPending = useRef(false);

  const failedHere = !!single && single.id === failedStepId;
  const running = !!single && single.phase === "RUNNING";
  const notStarted = !!single && single.phase === "PENDING" && !single.startedAt;

  // Fetches one window of a single step's log. It replaces what is held unless merge says which side it joins.
  const fetchRange = useCallback(
    (
      opts: { tail?: number; from?: number; limit?: number; openAtError?: boolean },
      all: boolean,
      merge?: "before" | "after",
    ) => {
      if (!sid) return Promise.resolve();
      setLoading(true);
      setError(null);
      return api
        .getNodeLogRange(runId, sid, { ...opts, allContainers: all })
        .then((r) =>
          setResult((c) => {
            if (!merge || !c || c.kind !== "content" || r.kind !== "content") return r;
            const had = (c.content ?? "").split("\n");
            const got = (r.content ?? "").split("\n");
            let first = c.first ?? 1;
            let rows: string[];
            if (merge === "before") {
              rows = [...got, ...had];
              first = r.first ?? first;
              // The browser holds LOG_TAIL_MAX lines: the far side is let go.
              if (rows.length > LOG_TAIL_MAX) rows = rows.slice(0, LOG_TAIL_MAX);
            } else {
              rows = [...had, ...got];
              if (rows.length > LOG_TAIL_MAX) {
                first += rows.length - LOG_TAIL_MAX;
                rows = rows.slice(rows.length - LOG_TAIL_MAX);
              }
            }
            return { ...r, content: rows.join("\n"), first };
          }),
        )
        .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
        .finally(() => setLoading(false));
    },
    [runId, sid],
  );

  // One window of a single step, or the tail of every step in run order.
  const load = useCallback(
    (lines: number, all: boolean, atError = false) => {
      if (sid) {
        void fetchRange(atError ? { openAtError: true, limit: LOG_WINDOW } : { tail: lines }, all);
        return;
      }
      setLoading(true);
      setError(null);
      // In the order the steps started, ties in graph order, with the attempts of one step together.
      const at = (n: RunNode) => (n.startedAt ? Date.parse(n.startedAt) : Infinity);
      const ran = nodesRef.current.filter((n) => n.phase);
      const all_ = groupSteps(unstartedOrder(nodesRef.current, ran).sort((a, b) => at(a) - at(b) || 0)).flatMap((e) =>
        e.kind === "step" ? [e.node] : e.nodes,
      );
      // The range read says where each tail starts, so a line keeps the number it has in its own step.
      Promise.all(all_.map((n) => api.getNodeLogRange(runId, n.id, { tail: lines, allContainers: all }).catch(() => null)))
        .then((rs) => {
          const all: LogLine[] = [];
          rs.forEach((r, i) => {
            if (r?.kind !== "content") return;
            const name = all_[i].name || all_[i].id;
            parseLines(r.content ?? "", r.first ?? 1, name).forEach((l) =>
              all.push({ ...l, n: all.length + 1, from: { stepId: all_[i].id, n: l.n } }),
            );
          });
          setMerged(all);
          setNotHosted(rs.find((r) => r?.notHosted)?.message ?? null);
        })
        .finally(() => setLoading(false));
    },
    [runId, sid, fetchRange],
  );

  const placed = useRef("");
  // A line to scroll to once the window that holds it has loaded.
  const pendingLine = useRef<number | null>(null);
  useEffect(() => {
    setResult(null);
    setMerged(null);
    setNotHosted(null);
    setError(null);
    setRetries(0);
    setPausedAt(null);
    setExpanded([]);
    setOpenGaps([]);
    setFound(null);
    setCur(0);
    setAnchor(null);
    setStatus("");
    if (!deepDone.current) {
      const m = /^#L(\d+)$/.exec(window.location.hash);
      deepLine.current = m ? Number(m[1]) : null;
    }
    placed.current = "";
    pendingLine.current = null;
    const lines = LOG_TAIL;
    setTail(lines);
    if (!notStarted) load(lines, allContainers, failedHere);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [key, allContainers]);

  // Logs land in Loki a few seconds after a step ends: keep asking while the server says collecting.
  useEffect(() => {
    if (result?.kind !== "collecting" || retries >= LOG_MAX_RETRIES) return;
    const t = window.setTimeout(() => {
      setRetries((n) => n + 1);
      load(tail, allContainers);
    }, retryDelay(retries));
    return () => window.clearTimeout(t);
  }, [result, retries, tail, allContainers, load]);

  useEffect(() => {
    if (!running) return;
    const t = window.setInterval(() => load(tail, allContainers), LOG_LIVE_MS);
    return () => window.clearInterval(t);
  }, [running, tail, allContainers, load]);

  const wasRunning = useRef(false);
  useEffect(() => {
    if (wasRunning.current && single && ended(single)) {
      finishPending.current = true;
      load(tail, allContainers);
    }
    wasRunning.current = running;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [running]);

  const first = single ? (result?.first ?? 1) : 1;
  const lines = useMemo(() => {
    if (merged) return merged;
    if (result?.kind !== "content") return [];
    return withContinuations(parseLines(result.content ?? "", first));
  }, [result, merged, first]);
  const total = single ? (result?.total ?? 0) : lines.length;
  // A search or a #L link names lines by number, so nothing is left out then.
  const showsAll = !!query || anchor !== null;
  const argoCount = useMemo(() => lines.filter((l) => isArgoNoise(l.text)).length, [lines]);
  const shown = useMemo(
    () => (showArgo || showsAll ? lines : lines.filter((l) => !isArgoNoise(l.text))),
    [lines, showArgo, showsAll],
  );
  // Where each step that has earlier lines unloaded says so: above its first line on screen.
  const earlierAbove = useMemo(() => {
    const cutSteps = new Set<string>();
    const seen = new Set<string>();
    for (const l of lines) {
      if (!l.from || seen.has(l.from.stepId)) continue;
      seen.add(l.from.stepId);
      if (l.from.n > 1) cutSteps.add(l.from.stepId);
    }
    const out = new Set<number>();
    for (const l of shown) if (l.from && cutSteps.delete(l.from.stepId)) out.add(l.n);
    return out;
  }, [lines, shown]);
  const lastLoaded = lines.length ? lines[lines.length - 1].n : 0;
  // In the merged stream: some step's earlier lines are not held.
  const cut = !single && lines.some((l) => (l.from?.n ?? 1) > 1);
  const count = total.toLocaleString() + (cut ? " loaded lines" : " lines");
  const showing = () =>
    !lines.length
      ? ""
      : single
        ? "Showing lines " + lines[0].n.toLocaleString() + " to " + lastLoaded.toLocaleString() + " of " + total.toLocaleString() + "."
        : "Showing " + count + ".";

  // The server searches the whole log of a single step. The merged stream is only what it holds.
  useEffect(() => {
    if (!sid || !query) {
      setFound(null);
      return;
    }
    const ctl = new AbortController();
    const t = window.setTimeout(() => {
      api
        .getNodeLogRange(runId, sid, { limit: 1, q: query, matchCase, regex, allContainers }, ctl.signal)
        .then((r) => setFound({ lines: r.hits ?? [], total: r.hitsTotal ?? 0, bad: !!r.badQuery }))
        .catch(() => undefined);
    }, SEARCH_DELAY_MS);
    return () => {
      window.clearTimeout(t);
      ctl.abort();
    };
  }, [sid, runId, query, matchCase, regex, allContainers]);

  const clientHits = useMemo(() => (single ? [] : findHits(lines, query, matchCase, regex)), [single, lines, query, matchCase, regex]);
  const bad = single ? !!found?.bad : clientHits === "bad";
  const hitLines = useMemo(
    () => (single ? (found?.lines ?? []) : clientHits === "bad" ? [] : clientHits.map((i) => lines[i].n)),
    [single, found, clientHits, lines],
  );
  const hitTotal = single ? (found?.total ?? 0) : hitLines.length;
  // A running log or a cut one may have more matches than the count says.
  const moreHits = running || !!result?.truncated || hitTotal > hitLines.length;
  const re = useMemo(() => {
    if (!query || bad) return null;
    try {
      return new RegExp(regex ? query : query.replace(/[.*+?^${}()|[\]\\]/g, "\\$&"), matchCase ? "g" : "gi");
    } catch {
      return null;
    }
  }, [query, matchCase, regex, bad]);
  const hitNums = useMemo(() => new Set(hitLines), [hitLines]);
  const currentLine = hitLines.length ? hitLines[Math.min(cur, hitLines.length - 1)] : -1;

  // What scrolls the log: the pane, or on a narrow screen the page it sits in.
  const scroller = useCallback(() => {
    const p = pane.current;
    return p && window.matchMedia("(max-width: 800px), (max-height: 500px)").matches ? (p.closest<HTMLElement>(".rp") ?? p) : p;
  }, []);
  const scrollToLine = useCallback((n: number, context = CONTEXT_ROWS) => {
    const el = pane.current?.querySelector<HTMLElement>("[data-n=\"" + n + "\"]");
    if (!el || !pane.current) return false;
    const box = scroller()!;
    const top = box === pane.current ? el.offsetTop : box.scrollTop + el.getBoundingClientRect().top - box.getBoundingClientRect().top;
    box.scrollTop = Math.max(0, top - context * (el.offsetHeight || 19));
    return true;
  }, [scroller]);
  const scrollToEnd = useCallback(() => {
    const p = pane.current;
    const box = scroller();
    if (!p || !box) return;
    if (box === p) p.scrollTop = p.scrollHeight;
    else box.scrollTop += p.getBoundingClientRect().bottom - box.getBoundingClientRect().bottom;
  }, [scroller]);

  // Shows line n: scrolls to it when it is held, else loads the window around it first.
  const jumpTo = useCallback(
    (n: number, context = CONTEXT_ROWS) => {
      setOnlyErrors(false);
      if (!single || (n >= first && n <= lastLoaded)) {
        window.requestAnimationFrame(() => scrollToLine(n, context));
        return;
      }
      pendingLine.current = n;
      void fetchRange({ from: Math.max(1, n - Math.floor(LOG_WINDOW / 2)), limit: LOG_WINDOW }, allContainers);
    },
    [single, first, lastLoaded, fetchRange, allContainers, scrollToLine],
  );
  useLayoutEffect(() => {
    const n = pendingLine.current;
    if (n !== null && scrollToLine(n)) pendingLine.current = null;
  }, [lines, anchor, scrollToLine]);

  const firstErrorLine = single ? (result?.firstError?.line ?? null) : (() => {
    const i = firstErrorIndex(lines);
    return i === null ? null : lines[i].n;
  })();

  // A failed step's failure is at its end; an early ERROR that the step went on from is noise.
  const lastErrorLine = !failedHere ? null : single ? (result?.lastError?.line ?? null) : (() => {
    for (let i = lines.length - 1; i >= 0; i--) if (lines[i].level === "error") return lines[i].n;
    return null;
  })();
  const targetLine = lastErrorLine ?? firstErrorLine;
  const openedAt = (n: number) =>
    !single
      ? "Opened at the first error, in " + lines[n - 1].step + " at line " + lines[n - 1].from!.n.toLocaleString() + "."
      : lastErrorLine !== null
      ? "Opened at line " + n.toLocaleString() + " of " + total.toLocaleString() + ", the last error. Use Errors only to see earlier ones."
      : "Opened at the first error: line " + n.toLocaleString() + " of " + total.toLocaleString() + ".";

  const openAtFirstError = useCallback(
    (announce = true) => {
      if (targetLine === null) {
        scrollToEnd();
        if (announce) setStatus("No error line found, showing the end of the log.");
        return;
      }
      jumpTo(targetLine);
      if (announce) setStatus(openedAt(targetLine));
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [targetLine, total, scrollToEnd, jumpTo, lastErrorLine],
  );

  // Where a log opens: the first error of the failed step, else the end. Once per step.
  useLayoutEffect(() => {
    if (!lines.length || placed.current === key) return;
    placed.current = key;
    deepDone.current = true;
    const deep = deepLine.current;
    deepLine.current = null;
    // A bare #L<n> says no step, so it names no line in the merged stream.
    if (single && deep !== null && deep >= 1) {
      setAnchor(deep);
      // A line left out until the anchor shows it is scrolled to on the next draw.
      if (deep >= first && deep <= lastLoaded) pendingLine.current = scrollToLine(deep) ? null : deep;
      else {
        pendingLine.current = deep;
        void fetchRange({ from: Math.max(1, deep - Math.floor(LOG_WINDOW / 2)), limit: LOG_WINDOW }, allContainers);
      }
      setStatus("Opened at line " + deep.toLocaleString() + (total ? " of " + total.toLocaleString() : "") + ".");
      return;
    }
    // Opening a log leaves a narrow screen's page where it is, unless the reader asked to jump.
    if (scroller() !== pane.current && !jumpTick) return;
    if (failedHere) {
      if (targetLine === null) {
        scrollToEnd();
        setStatus("No error line found, showing the last " + Math.min(FALLBACK_LINES, lines.length) + " lines.");
      } else {
        if (lastErrorLine !== null) jumpTo(targetLine);
        else scrollToLine(targetLine);
        setStatus(openedAt(targetLine));
      }
    } else {
      scrollToEnd();
      setStatus("Opened at the end of the log, " + count + ".");
    }
  }, [lines, key, failedHere, scroller, jumpTick, targetLine, lastErrorLine, jumpTo, total, count, scrollToEnd, scrollToLine, single, first, lastLoaded, fetchRange, allContainers]);

  // What the one status line says follows the log: a failed or waiting step, a finished run, a cleared search.
  useEffect(() => {
    if (error) setStatus("Could not load this log.");
    else if (notStarted) setStatus("This step has not started. Its log appears here when it does.");
    else setStatus((s) => (/^(Could not load|This step has not started)/.test(s) ? "" : s));
  }, [error, notStarted, key]);
  useEffect(() => {
    if (finishPending.current && result?.kind === "content") {
      finishPending.current = false;
      setStatus("The step finished. " + (result.total ?? 0).toLocaleString() + " lines.");
    }
  }, [result]);
  // A running step keeps growing: the count in the status line follows it.
  useEffect(() => {
    if (!running) return;
    setStatus((s) =>
      /^(Opened at the end of the log|Jumped to the latest line), /.test(s) ? s.replace(/[\d,]+ lines\.$/, total.toLocaleString() + " lines.") : s,
    );
  }, [running, total]);
  const hadQuery = useRef(false);
  useEffect(() => {
    if (query) hadQuery.current = true;
    else if (hadQuery.current) {
      hadQuery.current = false;
      setStatus(showing());
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query]);

  useEffect(() => {
    if (jumpTick > 0) openAtFirstError();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [jumpTick]);

  // Follow keeps the end in view until the reader scrolls up.
  useLayoutEffect(() => {
    if (follow && running && pausedAt === null) scrollToEnd();
  }, [lines, follow, running, pausedAt, scrollToEnd]);
  const onScroll = () => {
    const p = pane.current;
    const box = scroller();
    if (!p || !box || !follow || !running) return;
    const atEnd =
      box === p ? p.scrollHeight - p.scrollTop - p.clientHeight < 40 : p.getBoundingClientRect().bottom - box.getBoundingClientRect().bottom < 40;
    if (!atEnd && pausedAt === null) setPausedAt(lastLoaded);
    if (atEnd && pausedAt !== null) setPausedAt(null);
  };
  useEffect(() => {
    if (!follow) setPausedAt(null);
  }, [follow]);
  useEffect(() => {
    const box = scroller();
    if (!box || box === pane.current) return;
    box.addEventListener("scroll", onScroll);
    return () => box.removeEventListener("scroll", onScroll);
  });

  const goHit = (delta: number) => {
    if (!hitLines.length) return;
    const next = (Math.min(cur, hitLines.length - 1) + delta + hitLines.length) % hitLines.length;
    setCur(next);
    jumpTo(hitLines[next]);
  };
  // A new answer to the query starts at its first match.
  useEffect(() => {
    setCur(0);
    if (hitLines.length) jumpTo(hitLines[0]);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [found, query, matchCase, regex]);

  useEffect(() => {
    if (!query) return;
    if (bad) setStatus("That is not a valid pattern.");
    else if (single && found === null) setStatus("Searching the whole log.");
    else if (hitTotal === 0) setStatus(single ? "No matches in the whole log." : "No matches in the " + lines.length.toLocaleString() + " loaded lines.");
    else setStatus(hitTotal.toLocaleString() + (moreHits ? "+" : "") + " matches" + (single ? " in the whole log." : "."));
  }, [bad, found, single, hitTotal, query, lines.length, moreHits]);

  const flash = (m: string) => {
    setToast(m);
    window.setTimeout(() => setToast((t) => (t === m ? "" : t)), 3500);
  };
  const write = async (text: string, done: string) => {
    try {
      await navigator.clipboard.writeText(text);
      flash(done);
    } catch {
      flash("Could not copy. The browser refused clipboard access.");
    }
  };

  // The pane copies from its data, one line per row, never from the cells it drew.
  const onCopy = (e: ReactClipboardEvent) => {
    const sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0 || !pane.current) return;
    const range = sel.getRangeAt(0);
    if (!pane.current.contains(range.commonAncestorContainer)) return;
    const picked: number[] = [];
    pane.current.querySelectorAll<HTMLElement>("[data-n]").forEach((el) => {
      if (range.intersectsNode(el)) picked.push(Number(el.dataset.n));
    });
    if (!picked.length) return;
    const byN = new Map(lines.map((l) => [l.n, l]));
    let chosen = picked.map((n) => byN.get(n)).filter((l): l is LogLine => !!l);
    const cut = chosen.length > COPY_MAX;
    if (cut) chosen = chosen.slice(0, COPY_MAX);
    e.clipboardData.setData("text/plain", copyText(chosen, showTs));
    e.preventDefault();
    if (cut) flash("Copied the first " + COPY_MAX.toLocaleString() + " lines of the selection. The browser holds no more.");
  };

  const copyVisible = () => {
    const p = pane.current;
    if (!p) return;
    const box = scroller()!.getBoundingClientRect();
    const seen: LogLine[] = [];
    const byN = new Map(lines.map((l) => [l.n, l]));
    p.querySelectorAll<HTMLElement>("[data-n]").forEach((el) => {
      const r = el.getBoundingClientRect();
      const l = byN.get(Number(el.dataset.n));
      if (l && r.bottom > box.top && r.top < box.bottom) seen.push(l);
    });
    void write(copyText(seen, showTs), "Copied " + seen.length + " visible lines");
  };
  const copyStep = async () => {
    if (!single) return copyVisible();
    try {
      const res = await fetch(api.nodeLogDownloadUrl(runId, single.id, allContainers), { credentials: "include" });
      if (!res.ok) throw new Error(String(res.status));
      await write(await res.text(), "Copied the whole log of " + label);
    } catch {
      flash("Could not read the whole log to copy it. Download it instead.");
    }
  };
  // What a line is called: by its own step's number in the merged stream.
  const lineName = (l: LogLine | undefined, n: number) => (l?.from ? "line " + l.from.n + " of " + l.step : "line " + n);
  const copyLink = (n: number) => {
    const u = new URL(window.location.href);
    const from = single ? undefined : lines[n - 1]?.from;
    u.hash = "L" + (from?.n ?? n);
    u.searchParams.set("step", single?.id ?? from!.stepId);
    void write(u.toString(), "Copied link to " + lineName(single ? undefined : lines[n - 1], n));
  };

  // "?" works anywhere outside a text field. Esc closes the list and gives focus back to where "?" was pressed.
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === "?" && !isTextField(e.target) && !e.ctrlKey && !e.metaKey) {
        e.preventDefault();
        setKeys((k) => {
          if (!k) returnTo.current = pane.current?.contains(document.activeElement) ? "log" : "button";
          return !k;
        });
      }
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  useEffect(() => {
    if (keys) popover.current?.focus();
  }, [keys]);
  const closeKeys = () => {
    setKeys(false);
    window.requestAnimationFrame(() => (returnTo.current === "log" ? pane.current : keysButton.current)?.focus());
  };

  const onPaneKey = (e: ReactKeyboardEvent) => {
    if (isTextField(e.target) || e.ctrlKey || e.metaKey || e.altKey) {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "f") {
        e.preventDefault();
        search.current?.focus();
        search.current?.select();
      }
      return;
    }
    switch (e.key) {
      case "/":
        e.preventDefault();
        search.current?.focus();
        break;
      case "n":
        goHit(1);
        break;
      case "N":
        goHit(-1);
        break;
      case "l": {
        const top = scroller()?.getBoundingClientRect().top ?? 0;
        let n = currentLine;
        if (n < 0)
          for (const el of Array.from(pane.current?.querySelectorAll<HTMLElement>("[data-n]") ?? [])) {
            if (el.getBoundingClientRect().bottom > top) {
              n = Number(el.dataset.n);
              break;
            }
          }
        if (n > 0) copyLink(n);
        break;
      }
      case "e":
        setOnlyErrors((v) => !v);
        break;
      case "g":
        openAtFirstError();
        break;
      case "w":
        setWrap((v) => !v);
        break;
      case "t":
        setShowTs((v) => !v);
        break;
      case "[":
        onStep(-1);
        break;
      case "]":
        onStep(1);
        break;
      case "Escape":
        pane.current?.blur();
        break;
    }
  };

  const view = useMemo(() => (onlyErrors ? errorsOnly(shown, CONTEXT_ROWS) : null), [onlyErrors, shown]);

  const sawErrorsToggle = useRef(false);
  useEffect(() => {
    if (!sawErrorsToggle.current) {
      sawErrorsToggle.current = true;
      return;
    }
    if (view) {
      const hidden = view.reduce((s, v) => s + (v.kind === "gap" ? v.count : 0), 0);
      setStatus("Errors only: " + hidden.toLocaleString() + " lines hidden in the loaded part of the log.");
    } else setStatus(showing());
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onlyErrors]);

  const row = (l: LogLine) => {
    const isHit = hitNums.has(l.n);
    const capped = capLine(l.text);
    const more = expanded.includes(l.n);
    return (
      <div
        key={l.n}
        id={single ? "L" + l.n : undefined}
        data-n={l.n}
        className={"rp-line" + (l.level ? " rp-" + l.level : "") + (l.n === currentLine || l.n === anchor ? " rp-current" : "")}
      >
        <button className="rp-ln" tabIndex={-1} onClick={() => copyLink(l.n)} aria-label={"Copy link to " + lineName(l, l.n)} title="Copy link to this line">
          {l.from?.n ?? l.n}
        </button>
        {showTs && <span className="rp-ts">{l.ts}</span>}
        <span className="rp-text">
          {l.step && <span className="rp-prefix">[{l.step}] </span>}
          {l.ansi && !more && capped.hidden === 0
            ? ansiParts(l.ansi).map((p, i) => (
                <span key={i} className={p.cls || undefined}>
                  {marked(p.text, isHit ? re : null, l.n === currentLine)}
                </span>
              ))
            : marked(more ? l.text : capped.shown, isHit ? re : null, l.n === currentLine)}
          {capped.hidden > 0 && !more && (
            <button className="rp-more" onClick={() => setExpanded((x) => [...x, l.n])}>
              show {capped.hidden.toLocaleString()} more characters
            </button>
          )}
        </span>
      </div>
    );
  };

  // A row of the merged stream, under a note when it is the first one held of a step that printed more before it.
  const noted = (l: LogLine) => [
    earlierAbove.has(l.n) && (
      <p key={"earlier" + l.n} className="rp-earlier">
        Earlier lines of {l.step} are not loaded. Open {l.step} to read them.
      </p>
    ),
    row(l),
  ];

  const hostedHelp = (message: string | undefined) => (
    <>
      {message}{" "}
      <a href={HOSTED_LOGS_DOCS} target="_blank" rel="noreferrer">
        How to send step logs to your Dagweave server
      </a>
    </>
  );

  const empty = (() => {
    if (notStarted) return <>This step has not started. Its log appears here when it does.</>;
    if (error)
      return (
        <>
          Could not load this log.{" "}
          <button className="rp-btn" onClick={() => load(tail, allContainers)}>
            Retry
          </button>
        </>
      );
    if (loading && !result && !merged) return <>Loading logs…</>;
    if (merged && merged.length === 0) {
      if (notHosted && !nodes.some((n) => n.phase === "RUNNING" || n.phase === "PENDING")) return hostedHelp(notHosted);
      return <>No step has printed anything yet.</>;
    }
    if (!result) return null;
    // Only a finished step that ran a pod can be missing its log for good.
    if (result.notHosted && single && !(ended(single) && single.hasPod !== false)) return <>Logs are on the way.</>;
    if (single && neverStarted(single)) return <>This step never started, so it has no log.</>;
    if (result.notHosted) return hostedHelp(result.message);
    if (result.reason === "printed-nothing" && result.kind !== "content")
      return (
        <>
          This step printed nothing.{" "}
          <button className="rp-btn" onClick={() => setAllContainers(true)}>
            Show all containers
          </button>
        </>
      );
    if (result.kind === "collecting")
      return (
        <>
          {silent ? `${silent}, so no new log lines can arrive.` : retries < LOG_MAX_RETRIES ? "Logs are still arriving." : "No logs yet."}{" "}
          <button
            className="rp-btn"
            onClick={() => {
              setRetries(0);
              load(tail, allContainers);
            }}
          >
            Refresh logs
          </button>
        </>
      );
    if (result.kind === "pointer") return <span className="rp-mono">Logs stored at {result.location}</span>;
    if (result.kind === "expired" || result.kind === "none" || result.kind === "offline") return <>{result.message}</>;
    return null;
  })();

  const hitLabel = !query
    ? ""
    : bad
      ? "Not a valid pattern"
      : single && found === null
        ? "Searching"
        : hitTotal === 0
          ? "No matches"
          : Math.min(cur, hitLines.length - 1) + 1 + " of " + hitTotal.toLocaleString() + (moreHits ? "+" : "");

  // The whole log as slices, errors red and warnings amber, hits marked. Clicking one opens that part of the log.
  const slices = single ? (result?.slices ?? []) : [];
  const mini = slices.length > 0 && total > 0 && (
    <div
      className="rp-mini"
      role="img"
      aria-label={"Map of the whole log: " + slices.filter((s) => s & 1).length + " parts with errors, " + slices.filter((s) => s & 2).length + " with warnings"}
      onClick={(e) => {
        const box = e.currentTarget.getBoundingClientRect();
        const at = Math.min(1, Math.max(0, (e.clientX - box.left) / (box.width || 1)));
        const n = Math.min(total, Math.floor(at * total) + 1);
        jumpTo(n, 0);
        setStatus("Moved to line " + n.toLocaleString() + " of " + total.toLocaleString() + ".");
      }}
    >
      {slices.map((s, i) => (
        <span key={i} className={"rp-mini-cell" + (s & 1 ? " rp-mini-error" : s & 2 ? " rp-mini-warn" : "")} />
      ))}
      {hitLines.map((n) => (
        <span key={"h" + n} className="rp-mini-hit" style={{ left: ((n - 1) / total) * 100 + "%" }} />
      ))}
    </div>
  );

  return (
    <section className="rp-log">
      <div className="rp-tools">
        <div className="rp-tools-row">
          <h3 className="rp-log-title">{label}</h3>
          <input
            ref={search}
            className="rp-search"
            type="search"
            placeholder="Search the log"
            aria-label="Search the log"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Enter") {
                e.preventDefault();
                goHit(e.shiftKey ? -1 : 1);
              } else if (e.key === "Escape") {
                e.stopPropagation();
                pane.current?.focus();
              }
            }}
          />
          <button className="rp-btn" aria-pressed={matchCase} onClick={() => setMatchCase((v) => !v)} title="Match case">
            Aa
          </button>
          <button className="rp-btn" aria-pressed={regex} onClick={() => setRegex((v) => !v)} title="Regular expression">
            .*
          </button>
          <span className="rp-hits">{hitLabel}</span>
          <button className="rp-btn" onClick={() => goHit(-1)} disabled={!hitLines.length} aria-label="Previous match">
            ↑
          </button>
          <button className="rp-btn" onClick={() => goHit(1)} disabled={!hitLines.length} aria-label="Next match">
            ↓
          </button>
        </div>
        <div className="rp-tools-row">
          <button className="rp-btn" aria-pressed={onlyErrors} onClick={() => setOnlyErrors((v) => !v)}>
            Errors only
          </button>
          {argoCount > 0 && (
            <button
              className="rp-btn"
              aria-pressed={showArgo || showsAll}
              disabled={showsAll}
              onClick={() => setShowArgo((v) => !v)}
            >
              Argo lines ({argoCount.toLocaleString()})
            </button>
          )}
          <button className="rp-btn" aria-pressed={showTs} onClick={() => setShowTs((v) => !v)}>
            Timestamps
          </button>
          <button className="rp-btn" aria-pressed={wrap} onClick={() => setWrap((v) => !v)}>
            Wrap
          </button>
          {running && (
            <label className="rp-follow">
              <input type="checkbox" checked={follow} onChange={(e) => setFollow(e.target.checked)} /> Follow
            </label>
          )}
          {single && (
            <label className="rp-container">
              Container
              <select value={allContainers ? "all" : "main"} onChange={(e) => setAllContainers(e.target.value === "all")}>
                <option value="main">main</option>
                <option value="all">all containers</option>
              </select>
            </label>
          )}
          <span className="rp-spacer" />
          <button className="rp-btn" onClick={copyVisible} disabled={!lines.length}>
            Copy visible
          </button>
          <button className="rp-btn" onClick={() => void copyStep()} disabled={!lines.length}>
            Copy step log
          </button>
          {single && (
            <a className="rp-btn" href={api.nodeLogDownloadUrl(runId, single.id, allContainers)} download>
              Download
            </a>
          )}
          <button
            ref={keysButton}
            className="rp-btn rp-keys-btn"
            aria-haspopup="dialog"
            aria-expanded={keys}
            onClick={() => {
              returnTo.current = "button";
              setKeys((k) => !k);
            }}
          >
            Keyboard shortcuts
          </button>
          {keys && (
            <div
              ref={popover}
              className="rp-keys"
              role="dialog"
              aria-label="Keyboard shortcuts"
              tabIndex={-1}
              onKeyDown={(e) => {
                if (e.key === "Escape") {
                  e.stopPropagation();
                  closeKeys();
                }
              }}
            >
              <h4>Keyboard shortcuts</h4>
              <dl>
                {HOTKEYS.map((h) => (
                  <div key={h.key} className="rp-key-row">
                    <dt>
                      <kbd>{h.key}</kbd>
                    </dt>
                    <dd>
                      {h.does}
                      {h.where === "log" ? " (with the log focused)" : " (anywhere outside a text box)"}
                    </dd>
                  </div>
                ))}
                <div className="rp-key-row">
                  <dt>
                    <kbd>Ctrl+F</kbd>
                  </dt>
                  <dd>Search the log (with the log focused)</dd>
                </div>
              </dl>
            </div>
          )}
        </div>
      </div>
      {follow && running && pausedAt !== null && (
        <div className="rp-paused" role="status">
          Paused: you scrolled up. {Math.max(0, lastLoaded - pausedAt).toLocaleString()} new lines.{" "}
          <button
            className="rp-btn"
            onClick={() => {
              setPausedAt(null);
              scrollToEnd();
              setStatus("Jumped to the latest line, " + total.toLocaleString() + " lines.");
            }}
          >
            Jump to latest
          </button>
        </div>
      )}
      {mini}
      <div
        ref={pane}
        className={"rp-pane" + (wrap ? " rp-wrap" : "")}
        role="region"
        aria-label={"Log of " + label}
        tabIndex={0}
        onKeyDown={onPaneKey}
        onCopy={onCopy}
        onScroll={onScroll}
      >
        {lines.length === 0 && <p className="rp-empty">{empty}</p>}
        {lines.length > 0 && single && first > 1 && (
          <p className="rp-earlier">
            Lines 1 to {(first - 1).toLocaleString()} are not loaded.{" "}
            <button
              className="rp-btn"
              onClick={() => {
                const from = Math.max(1, first - LOG_WINDOW);
                void fetchRange({ from, limit: first - from }, allContainers, "before");
              }}
              disabled={loading}
            >
              Load earlier
            </button>
          </p>
        )}
        {lines.length > 0 && shown.length === 0 && (
          <p className="rp-empty">Only Argo&apos;s own lines here. Press Argo lines to read them.</p>
        )}
        {view
          ? view.map((v) => {
              if (v.kind === "line") return noted(v.line);
              const gap = shown.filter((l) => l.n >= v.from && l.n <= v.to);
              if (openGaps.includes(v.from)) return gap.map(noted);
              return [
                // A step that starts inside the fold still says its earlier lines are missing.
                ...gap.map((l) => noted(l)[0]),
                <button key={"gap" + v.from} className="rp-gap" onClick={() => setOpenGaps((g) => [...g, v.from])}>
                  … {v.count.toLocaleString()} lines hidden
                  {single ? " (" + v.from.toLocaleString() + " to " + v.to.toLocaleString() + ")" : ""} · click to show
                </button>,
              ];
            })
          : shown.map(noted)}
        {lines.length > 0 && single && !running && lastLoaded < total && (
          <p className="rp-later">
            Lines {(lastLoaded + 1).toLocaleString()} to {total.toLocaleString()} are not loaded.{" "}
            <button
              className="rp-btn"
              onClick={() => void fetchRange({ from: lastLoaded + 1, limit: LOG_WINDOW }, allContainers, "after")}
              disabled={loading}
            >
              Load later
            </button>
          </p>
        )}
        {toast && (
          <div className="rp-toast" role="status">
            {toast}
          </div>
        )}
      </div>
      <p className="rp-status" aria-live="polite">
        {status}
      </p>
    </section>
  );
}
