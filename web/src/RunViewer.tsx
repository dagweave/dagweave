"use client";

import { Fragment, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { api, ApiError } from "./api";
import { ConfirmDialog, type Confirmation } from "./ConfirmDialog";
import { LocalBadge, LocalRunLogs, ShareRunButton } from "./localRun";
import { RunOutputs } from "./RunOutputs";
import { RunGraph } from "./RunGraph";
import { RightSize } from "./RightSize";
import { gitFileUrl, shortSha } from "./gitLink";
import { decidedBy, fmtAt, noNameWords, phaseTitle, phaseWord, startedBy, stoppedBy, withToken, type Viewer } from "./runWords";
import { shortTriggerId, triggerSpec, triggerTypeName } from "./triggerWords";
import { routePath } from "./route";
import { useCan, VIEW_ONLY_WAITING, viewOnlyNote } from "./useCan";
import { NoWorkflowName } from "./NoWorkflowName";
import { fmtDuration as fmtSpan, elapsedSpan, podLogNodes } from "./runOverlay";
import { rowOffset, rowWindow } from "./rowWindow";
import { RunTree } from "./RunTree";
import { LogReader } from "./LogReader";
import { RerunDrawer } from "./RerunDrawer";
import { StepList } from "./StepList";
import { awaitsApproval, countRetriesOnce, failedStepCount, pendingSteps, progressLabel, stepTitle } from "./stepGroups";
import { timeAgo } from "./timeAgo";
import { StepExtras } from "./StepExtras";
import { seenAt, troubleOf, troubleWords, waitingWords } from "./clusterState";
import { YamlDiff } from "./YamlDiff";

import {
  buildTimeline,
  sortBars, unstartedOrder,
  type BarSort,
  type GapKind,
  type PartKind,
  type Timeline,
  type TimelineBar,
  type TimelineWork,
} from "./runTimeline";
import type {
  Connector,
  NodeLogResult,
  RunArtifact,
  RunDetail,
  RunDiff,
  RunEvent,
  RunLocal,
  RunNode,
  RunPhase,
  RunPlacement,
  RunQueueWait,
  RunQueueWaitCluster,
} from "./types";

type Props = {
  runId: string;
  // Who is signed in, so "Started by" can say "you".
  me: Viewer;
  onClose: () => void;
  // The team's clusters, so a run on one that has stopped answering says so.
  clusters?: Connector[];
  // Re-run this run's workflow with its original connector/params:
  // when provided, a "Re-run" action appears and calls back with the fresh run id so
  // the parent can open it. Omitted -> no re-run affordance (read-only view), and
  // an adopted run has none either way.
  onRerun?: (newRunId: string) => void;
  // Called instead of onClose once a queued run is cancelled, so the screen underneath can say so.
  onCancelled?: () => void;
  // The step to open on, from a click on its card on the canvas.
  initialStep?: string;
  // Where the details block links to. Each is absent when there is nowhere to go.
  onOpenWorkflow?: (workflowId: string) => void;
  onWorkflowRuns?: (workflowId: string, workflowName: string) => void;
  onOpenRun?: (runId: string) => void;
  onOpenClusters?: () => void;
  onOpenQueued?: () => void;
  onOpenTrigger?: (triggerId: string) => void;
  // The run lookup answered 404: the caller shows a not-found card instead.
  onMissing?: () => void;
  // Which tab the URL names, and the call that puts a step or tab in the URL.
  tab?: string;
  onRoute?: (to: { step?: string; tab?: string }) => void;
};

// The tabs are links to real URLs (?tab=changes); Logs is the page itself.
const RUN_TABS = [
  { id: "logs", label: "Logs" },
  { id: "overview", label: "Overview" },
  { id: "parameters", label: "Parameters" },
  { id: "outputs", label: "Outputs" },
  { id: "changes", label: "Changes" },
];

const TERMINAL: RunPhase[] = ["SUCCEEDED", "FAILED", "ERROR", "SUPERSEDED"];

// Loki is fed by an in-cluster Vector DaemonSet, so a just-finished step's logs
// land a few seconds after the node goes terminal. While the server reports
// "collecting" an open row re-polls every LOG_RETRY_BASE_MS for LOG_FAST_RETRIES
// tries, then backs off toward LOG_RETRY_MAX_MS, under two minutes in all and inside
// the backend's 5-minute collecting window (collectingWindow in logsource_loki.go).
// Past that it stops and offers a "Refresh logs" button.
const LOG_RETRY_BASE_MS = 2000;
const LOG_FAST_RETRIES = 10;
const LOG_RETRY_MAX_MS = 15000;
const LOG_MAX_RETRIES = 18;

const HOSTED_LOGS_DOCS = "https://docs.dagweave.com/connector/#step-logs-in-dagweave";

// How often an open row re-reads the logs of a step that is still running.
const LOG_LIVE_MS = 3000;

// What a step's log opens on, and the most the server will hand back (maxLogTail in api/logsource.go).
const LOG_TAIL = 200;
const LOG_TAIL_MAX = 5000;
// Past this many lines in the page, more is for the download: the view draws every line.
const LOG_VIEW_MAX = 50000;

// How long a run can show no steps before the wait line starts suggesting where to look.
const STUCK_HINT_MS = 2 * 60 * 1000;

// A run sitting in dagweave's queue changes nothing about itself, so it publishes
// no frames and its place in the line would sit frozen on screen. Re-read it on
// the release sweep's own cadence (api.NewRunQueue in cmd/server/main.go) so the
// count of what is ahead moves as the runs ahead go out.
const QUEUE_POLL_MS = 5000;
// How long a sent retry may go unreported before the page says so.
const RETRY_WAIT_MS = 20_000;
// While a run is not finished and the page is in view, its detail is fetched this often even if the stream is silent.
const RUN_REFETCH_MS = 15_000;

// Quick while the logs are most likely on their way, then easing off so a step that never logs stops costing Loki queries.
function retryDelay(retries: number): number {
  if (retries < LOG_FAST_RETRIES) return LOG_RETRY_BASE_MS;
  return Math.min(LOG_RETRY_BASE_MS * Math.pow(1.5, retries - LOG_FAST_RETRIES + 1), LOG_RETRY_MAX_MS);
}

// safeHref allowlists artifact URLs before they are rendered as an <a href>. A
// connector supplies the artifact URL, so a hostile one could inject a
// `javascript:`/`data:`/`vbscript:` scheme that executes on click. Only
// absolute http(s), protocol-relative, and scheme-less relative URLs are allowed;
// anything else returns null and is rendered as inert text. ASCII control chars
// and whitespace are stripped first because browsers ignore them inside a scheme
// (defeating `java\tscript:` style bypasses).
function safeHref(raw: string): string | null {
  // Strip ASCII whitespace and control chars (U+0000-U+0020, U+007F): browsers
  // ignore them inside a scheme, so keeping them would let `java\tscript:` through.
  // eslint-disable-next-line no-control-regex
  const url = raw.replace(/[\x00- \x7f]/g, "");
  if (/^(https?:)?\/\//i.test(url)) return url; // http(s):// or //host
  if (/^[a-z][a-z0-9+.-]*:/i.test(url)) return null; // any other explicit scheme
  return url; // scheme-less relative path
}

// nodeTraceHref finishes the per-node trace deep-link the server half-expanded
// (it fills the workflow's namespace and name; only the node id is left). It goes
// through safeHref for the same reason artifact URLs do: the template is authored
// in the user's cluster, not here.
function nodeTraceHref(template: string | undefined, nodeId: string): string | null {
  if (!template) return null;
  return safeHref(template.replaceAll("{nodeId}", encodeURIComponent(nodeId)));
}

// traceNote explains a run with no trace links on it. Argo ships with tracing
// off, so an operator who expected links and got none is the ordinary case, not
// the edge one, and an empty space tells them nothing about which of the two
// halves they still have to set up. Null once there is a link to show.
function traceNote(run: RunDetail): string | null {
  if (run.tracingState === "disabled") {
    return "Traces are turned off for this cluster. Ask whoever manages it to turn them on.";
  }
  if (!run.nodeTraceUrlTemplate && !run.runTraceUrl) {
    return "Traces are not set up for this cluster. Ask whoever manages it to set them up.";
  }
  return null;
}

// The clock time alone for today, else the date with it.
function bannerTime(iso: string | undefined): string {
  if (!iso) return "";
  const d = new Date(iso);
  return d.toDateString() === new Date().toDateString() ? d.toLocaleTimeString() : fmtAt(iso, true);
}

// The same without seconds, for a decision.
function clock(iso: string): string {
  const d = new Date(iso);
  return d.toDateString() === new Date().toDateString()
    ? d.toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })
    : fmtAt(iso);
}

// The step an artifact came from. Argo keys a step's files as <workflow>/<pod>/<file>, so the pod
// segment names the step; an artifact stored with no key names none.
function artifactLabel(a: { name: string; key?: string }, nodes?: { id: string; name: string }[]): string {
  const segments = (a.key ?? "").split("/");
  // A pod is named <workflow>-<template>-<hash>, and its node id <workflow>-<hash>.
  const pods = podLogNodes((nodes ?? []) as RunNode[]);
  const node =
    pods.find((n) => segments.includes(n.id) || segments.includes(n.name)) ??
    pods.find((n) => segments.some((s) => s.endsWith(n.id.slice(n.id.lastIndexOf("-")))  && n.id.includes("-")));
  return node ? `${stepTitle(pods, node)} / ${a.name}` : a.name;
}

// artifactNote explains a run whose artifacts have no link on them. Three causes
// put a bare name on the row and there is nothing in the row to tell them apart:
// the cluster signs no links at all, the signing failed, or the signature has
// run out since. Null once every artifact has a link.
function artifactNote(run: RunDetail): { text: string; setup: boolean } | null {
  const arts = run.artifacts ?? [];
  if (arts.length === 0 || arts.every((a) => a.url)) return null;
  if (run.artifactsState === "disabled") {
    return {
      setup: true,
      text:
        "Artifact downloads are off on this cluster. Set features.artifacts=true in the " +
        "connector's Helm values and upgrade the chart.",
    };
  }
  if (arts.some((a) => a.urlExpired)) {
    return {
      setup: false,
      text:
        "Download links expire an hour after the run reports. Renew link asks your connector " +
        "to sign a new one. The files are still in your bucket under the same keys.",
    };
  }
  return {
    setup: true,
    text:
      "These artifacts have no download link. The connector signs links with the " +
      "artifactRepoRef Secret on its ArgoConnection when features.artifacts is on. Its log " +
      "shows whether it couldn't read the Secret or the store refused the signature.",
  };
}

// The extensions the serving handler will render. It decides on the bytes and
// refuses a name that contradicts them, so the name is all the browser can go on
// before it asks, and a key with no extension is left to the download link
// and not framed on a guess.
const RENDERABLE_EXT = [
  ".html",
  ".htm",
  ".xhtml",
  ".png",
  ".jpg",
  ".jpeg",
  ".gif",
  ".webp",
  // Neither of these is drawn by the browser: the handler wraps them in a document that draws them.
  ".pdf",
  ".svg",
  // The plain-text family. A run writes far more of these than it writes HTML,
  // and none of them needs a renderer.
  ".txt",
  ".log",
  ".json",
  ".csv",
  ".tsv",
  ".yaml",
  ".yml",
  ".md",
];

// Binary units, to read against the 20 MiB render cap and not against a
// cloud bill, which is what the decimal formatter elsewhere is for.
function artifactSize(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  const units = ["KiB", "MiB", "GiB", "TiB"];
  let v = bytes / 1024;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${v < 10 ? v.toFixed(1) : Math.round(v)} ${units[i]}`;
}

// framable reports whether this artifact gets a View control: something to
// render, an object to name in the capability, and a deployment that serves
// artifact bytes to a caller holding run:artifacts. The server folds the
// permission into artifactViewer, so there is one answer and not two.
function framable(run: RunDetail, a: RunArtifact): boolean {
  if (!run.artifactViewer || !a.bucket || !a.key) return false;
  const key = a.key.toLowerCase();
  return RENDERABLE_EXT.some((ext) => key.endsWith(ext));
}

// artifactRenderCap in api/artifact_serve.go: past it the artifact origin refuses the object instead of serving it.
const ARTIFACT_SERVE_CAP = 20 * 1024 * 1024;

// downloadable reports whether an artifact with nothing to frame can still come
// through the artifact origin as a download. The signed link beside it names the
// store's own endpoint, which a browser outside the cluster may not resolve.
function downloadable(run: RunDetail, a: RunArtifact): boolean {
  if (!run.artifactViewer || !a.bucket || !a.key || framable(run, a)) return false;
  return a.sizeBytes === undefined || a.sizeBytes <= ARTIFACT_SERVE_CAP;
}

// Live view of a single run: streams GET /api/runs/{id}/events and merges each
// frame's live status onto the run until it reaches a terminal phase, then stops.
// Renders the phase badge, message / progress, per-node status, artifacts as
// download links, and log locations.
export function RunViewer({
  runId,
  onMissing,
  onClose,
  clusters = [],
  onRerun,
  onCancelled,
  initialStep,
  onOpenWorkflow,
  onWorkflowRuns,
  onOpenRun,
  onOpenClusters,
  onOpenQueued,
  onOpenTrigger,
  tab,
  onRoute,
  me,
}: Props) {
  const [run, setRun] = useState<RunDetail | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [loadTick, setLoadTick] = useState(0);
  const missingRef = useRef(onMissing);
  useEffect(() => {
    missingRef.current = onMissing;
  });
  // Re-run state: whether a re-dispatch is in flight, and any error it returned
  // (workflow deleted, connector offline, …), shown persistently in the header.
  const [rerunOpen, setRerunOpen] = useState(false);
  const [startedRun, setStartedRun] = useState<string | null>(null);
  const rerunButton = useRef<HTMLButtonElement>(null);
  const [cancelError, setCancelError] = useState<string | null>(null);
  const [stopError, setStopError] = useState<string | null>(null);
  const [shareError, setShareError] = useState<string | null>(null);
  const [stopSent, setStopSent] = useState(false);
  // A retry from here: sent, and after RETRY_WAIT_MS with no report of it, late. Null again once the run's new state is in.
  const [retry, setRetry] = useState<"sent" | "late" | "seen" | null>(null);
  const actionErrorRef = useRef<HTMLParagraphElement>(null);
  const stripRef = useRef<HTMLDivElement>(null);
  const { status: capabilities, can } = useCan();
  // What the other actions on a live or failed run last said, and when they fail.
  const [actionError, setActionError] = useState<string | null>(null);
  const [approving, setApproving] = useState(false);
  // The step the last approval named, shown in a toast until it is dismissed.
  const [approved, setApproved] = useState<string | null>(null);
  // asks names what the open dialog is about, so it can close when that stops being true.
  const [confirming, setConfirming] = useState<(Confirmation & { asks: string }) | null>(null);
  const sending = useRef(false);
  // Minted on the click, not per artifact up front: a capability lasts minutes.
  const [viewing, setViewing] = useState<{ key: string; url: string } | null>(null);
  const [viewError, setViewError] = useState<string | null>(null);
  // Links the connector has signed afresh since the run loaded, by object key. Never stored: a renewed link lives an hour like the first.
  const [renewed, setRenewed] = useState<Record<string, string>>({});
  const [renewing, setRenewing] = useState<string | null>(null);
  const [renewError, setRenewError] = useState<string | null>(null);
  // Expansion lives here, not in the rows, so the failed step can open itself.
  const [openIds, setOpenIds] = useState<string[]>([]);
  const [selectedId, setSelectedId] = useState<string | null>(null);
  // undefined until the reader picks a step: then the failed one (or the one the link names) is open.
  const [stepId, setStepId] = useState<string | null | undefined>(undefined);
  const [jumpTick, setJumpTick] = useState(0);
  const [, setTick] = useState(0);
  const autoOpened = useRef(false);

  // Opening also selects: the row you just opened is the one being read.
  const toggleOpen = (id: string) => {
    setOpenIds((ids) => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id]));
    setSelectedId((cur) => (cur === id ? null : id));
  };

  const toggleArtifact = (bucket: string, key: string) => {
    if (viewing?.key === key) {
      setViewing(null);
      return;
    }
    setViewing(null);
    setViewError(null);
    api
      .mintArtifactToken(runId, bucket, key)
      .then((t) => setViewing({ key, url: t.url }))
      .catch((e: unknown) => setViewError(e instanceof Error ? e.message : String(e)));
  };

  // The origin answers with an attachment, so the browser saves the file and the page stays put.
  const downloadArtifact = (bucket: string, key: string) => {
    setViewError(null);
    api
      .mintArtifactToken(runId, bucket, key)
      .then((t) => window.location.assign(t.url))
      .catch((e: unknown) => setViewError(e instanceof Error ? e.message : String(e)));
  };

  const renewArtifact = (bucket: string, key: string) => {
    setRenewing(key);
    setRenewError(null);
    api
      .renewArtifactLink(runId, bucket, key)
      .then((l) => setRenewed((cur) => ({ ...cur, [key]: l.url })))
      .catch((e: unknown) => setRenewError(e instanceof Error ? e.message : String(e)))
      .finally(() => setRenewing(null));
  };

  useEffect(() => {
    setRerunOpen(false);
    setStartedRun(null);
  }, [runId]);
  const closeRerun = () => {
    setRerunOpen(false);
    window.requestAnimationFrame(() => rerunButton.current?.focus());
  };

  // A cancelled run is gone and is not parked in a phase: it never executed, so
  // there is nothing left to look at and the viewer closes on success.
  const askCancel = () =>
    setConfirming({
      asks: "cancel",
      title: "Cancel this queued run?",
      body: "It hasn't reached a cluster yet. It comes out of the queue and won't count against this month's runs.",
      action: "Cancel run",
      dismiss: "Keep it queued",
      run: async () => {
        setCancelError(null);
        try {
          await api.cancelRun(runId);
          (onCancelled ?? onClose)();
        } catch (e) {
          setCancelError(e instanceof Error ? e.message : String(e));
        }
      },
    });

  // Retry, suspend and resume ask nothing first: each can be undone or repeated. Terminate asks.
  const doAction = async (label: string, call: () => Promise<void>, after?: () => void) => {
    setActionError(null);
    try {
      await call();
      after?.();
    } catch (e) {
      setActionError(`Couldn't ${label}: ${e instanceof Error ? e.message : String(e)}`);
    }
  };

  // The run is finished and its stream closed, so ask until the cluster reports the retry, then load it afresh.
  const finishedAt = run?.finishedAt;
  const retryPending = retry === "sent" || retry === "late";
  useEffect(() => {
    if (!retryPending) return;
    const late = window.setTimeout(() => setRetry("late"), RETRY_WAIT_MS);
    const poll = window.setInterval(() => {
      void api
        .getRun(runId)
        .then((r) => {
          if (TERMINAL.includes(r.phase) && r.finishedAt === finishedAt) return;
          setRun(r);
          setRetry("seen");
          setLoadTick((t) => t + 1);
        })
        .catch(() => undefined);
    }, 2000);
    return () => {
      window.clearTimeout(late);
      window.clearInterval(poll);
    };
  }, [retryPending, runId, finishedAt]);
  const retryWith = (label: string, call: () => Promise<void>) => void doAction(label, call, () => setRetry("sent"));

  const askStop = () =>
    setConfirming({
      asks: "stop",
      title: "Stop this run?",
      body: "Steps in progress are stopped and the run is marked Failed. Exit handlers still run. You can re-run it afterwards.",
      action: "Stop run",
      dismiss: "Keep running",
      option: {
        label: "Skip exit handlers",
        checkedBody: "The run ends at once and is marked Failed. Exit handlers do not run. You can re-run it afterwards.",
        run: async (skipExitHandlers) => {
          if (skipExitHandlers) {
            await doAction("terminate the run", () => api.terminateRun(runId), () => setStopSent(true));
            return;
          }
          setStopError(null);
          try {
            await api.stopRun(runId);
            setStopSent(true);
          } catch (e) {
            setStopError(e instanceof Error ? e.message : String(e));
          }
        },
      },
    });

  // Fetch the full detail once (source, artifacts, logs, which the event frames
  // don't carry), then stream GET /api/runs/{id}/events, merging each frame's live
  // status (phase, progress, nodes) onto it. On terminal, close and re-fetch once so
  // artifacts and final logs land. If the stream errors (a buffering proxy), fall
  // back to the ~2s poll so the view never stalls.
  useEffect(() => {
    let alive = true;
    let es: EventSource | null = null;
    let timer: number | undefined;
    let retryTimer: number | undefined;
    let terminal = false;

    const loadDetail = (retry = false): Promise<void> =>
      api
        .getRun(runId)
        .then((r) => {
          if (!alive) return;
          setRun(r);
          setError(null);
          if (TERMINAL.includes(r.phase)) {
            terminal = true;
            es?.close();
          }
        })
        .catch((e: unknown) => {
          if (!alive) return;
          if (e instanceof ApiError && e.status === 404) return missingRef.current?.();
          setError(e instanceof Error ? e.message : String(e));
          // The last fetch is the one that carries the final badge: try it once more.
          if (retry) retryTimer = window.setTimeout(() => void loadDetail(), 2000);
        });

    // Poll fallback (the pre-SSE behaviour): full detail every ~2s until terminal.
    const startPoll = () => {
      if (!alive || timer !== undefined) return;
      const tick = () => {
        api
          .getRun(runId)
          .then((r) => {
            if (!alive) return;
            setRun(r);
            setError(null);
            if (TERMINAL.includes(r.phase)) terminal = true;
            else timer = window.setTimeout(tick, 2000);
          })
          .catch((e: unknown) => {
            if (!alive) return;
            setError(e instanceof Error ? e.message : String(e));
            timer = window.setTimeout(tick, 2000);
          });
      };
      tick();
    };

    void loadDetail();

    try {
      es = new EventSource(api.runEventsUrl(runId), { withCredentials: true });
    } catch {
      startPoll();
      return () => {
        alive = false;
      };
    }

    const onRun = (m: MessageEvent) => {
      let ev: RunEvent;
      try {
        ev = JSON.parse(m.data as string) as RunEvent;
      } catch {
        return;
      }
      if (!alive) return;
      setError(null);
      // Merge only the live-changing fields; source/artifacts/logs stay from the
      // detail fetch, which the event frame does not carry.
      setRun((prev) =>
        prev
          ? {
              ...prev,
              phase: ev.phase,
              progress: ev.progress ?? prev.progress,
              nodes: ev.nodes ?? prev.nodes,
              // Sent on every frame and empty once nothing waits, so it replaces.
              awaitingStep: ev.awaitingStep ?? "",
              rejection: ev.rejection,
              suspended: ev.suspended,
              stopped: ev.stopped,
              startedAt: ev.startedAt ?? prev.startedAt,
              finishedAt: ev.finishedAt ?? prev.finishedAt,
              // The frame that releases a run is what closes its queue wait, and
              // it replaces the live one and does not merge: position and reason
              // describe a run that is still waiting, and this one is not.
              queueWait: ev.queueWait ?? prev.queueWait,
            }
          : prev,
      );
      if (TERMINAL.includes(ev.phase)) {
        terminal = true;
        es?.close();
        void loadDetail(true); // final detail so artifacts + final logs appear
      }
    };
    es.addEventListener("run", onRun as EventListener);
    es.onerror = () => {
      if (!alive) return;
      es?.close();
      startPoll();
    };

    // A phone that sleeps can leave the stream open and silent, with no frame and no error.
    // Ask again every 15 s while the page is in view, and on return to it or to the network.
    const wake = () => {
      if (!alive || terminal) return;
      void loadDetail();
      if (es && es.readyState !== EventSource.OPEN) startPoll();
    };
    const onVisible = () => {
      if (document.visibilityState === "visible") wake();
    };
    const safety = window.setInterval(() => {
      if (document.visibilityState === "visible" && !terminal) void loadDetail();
    }, RUN_REFETCH_MS);
    document.addEventListener("visibilitychange", onVisible);
    window.addEventListener("online", wake);

    return () => {
      alive = false;
      es?.removeEventListener("run", onRun as EventListener);
      es?.close();
      if (timer !== undefined) window.clearTimeout(timer);
      if (retryTimer !== undefined) window.clearTimeout(retryTimer);
      window.clearInterval(safety);
      document.removeEventListener("visibilitychange", onVisible);
      window.removeEventListener("online", wake);
    };
  }, [runId, loadTick]);

  // A queued run publishes no frames, so its place in the line only moves if we ask.
  const queued = run?.phase === "QUEUED";
  useEffect(() => {
    if (!queued) return;
    const t = window.setInterval(() => {
      void api
        .getRun(runId)
        .then(setRun)
        .catch(() => undefined);
    }, QUEUE_POLL_MS);
    return () => window.clearInterval(t);
  }, [queued, runId]);

  // The failing node (if any): its logs start expanded so a failed run opens on
  // the output that explains the failure, and it feeds the root-cause banner.
  // Over the step rows, since Argo fails the root too and names it after the run.
  const failedNode = podLogNodes(run?.nodes ?? []).find(
    (n) => n.phase === "FAILED" || n.phase === "ERROR",
  );
  const failedNodeId = failedNode?.id;
  const failed = run?.phase === "FAILED" || run?.phase === "ERROR";
  // What the banner prints, so the line under the id does not print it twice.
  // The server's note that an earlier verdict was replaced says what happened before, not why the run failed.
  const wasRetried = /^a later report replaced an earlier (FAILED|ERROR) /.test(run?.message ?? "");
  const stopped = run?.stopped ? stoppedBy(run.stopped, me) : "";
  const causeMessage = failed ? failedNode?.message || (wasRetried ? undefined : run?.message) : undefined;
  // The span formatter the timeline axis below already uses, so the two agree.
  // While its cluster is silent, an unfinished run stands as it did at the last message, clock included.
  const trouble = run && !TERMINAL.includes(run.phase) && run.phase !== "QUEUED" ? troubleOf(clusters, run.connectorId) : null;
  const neverStarted = run?.phase === "PENDING" && !run.startedAt;
  const heldAt = trouble && !neverStarted ? trouble.lastSeenAt : undefined;
  const durationLabel = elapsedSpan(run?.startedAt, run?.finishedAt ?? heldAt);
  // Only a finished run's parts hold still long enough to add up on the line above the steps.
  const done = !!run && TERMINAL.includes(run.phase) && !!run.finishedAt;
  const runClock = useMemo(
    () =>
      done && run
        ? buildTimeline(run.nodes, Date.parse(run.finishedAt ?? ""), {
            startedAt: run.startedAt,
            finishedAt: run.finishedAt,
          })
        : null,
    [done, run],
  );
  const [linkCopied, setLinkCopied] = useState(false);
  const copyLink = async () => {
    try {
      await navigator.clipboard.writeText(window.location.href);
      setLinkCopied(true);
      window.setTimeout(() => setLinkCopied(false), 2000);
    } catch (e) {
      setActionError(`Couldn't copy the link: ${e instanceof Error ? e.message : String(e)}`);
    }
  };
  const runTrace = run?.runTraceUrl ? safeHref(run.runTraceUrl) : null;
  // Its advice is about a cluster's ArgoConnection, which a laptop does not have.
  const noTrace = run && !run.local ? traceNote(run) : null;
  // A link opens the trigger's edit panel, webhook address and secret controls included, so
  // it is for people who can edit triggers, and never shown before that is known.
  const triggerRef = (id: string) => {
    const short = (
      <span className="run-mono" title={id}>
        {shortTriggerId(id)}
      </span>
    );
    if (!run?.trigger || capabilities === "loading" || !can.write) return short;
    return (
      <a
        href={routePath({ page: "triggers", trigger: id })}
        onClick={(e) => {
          if (e.metaKey || e.ctrlKey || e.shiftKey || !onOpenTrigger) return;
          e.preventDefault();
          onOpenTrigger(id);
        }}
      >
        {short}
      </a>
    );
  };

  const noArtifactLink = run ? artifactNote(run) : null;

  // Open the step it was asked for, else the root cause once it is known, then leave the rows to the user.
  const askedStep = initialStep && run?.nodes?.some((n) => n.id === initialStep) ? initialStep : undefined;
  useEffect(() => {
    const open = askedStep ?? failedNodeId;
    if (autoOpened.current || !open) return;
    autoOpened.current = true;
    setSelectedId(open);
    setOpenIds([open]);
  }, [askedStep, failedNodeId]);

  // ---- The page: header, a status strip that never changes height, the steps and the log ----
  const stepNodes = podLogNodes(run?.nodes ?? []);
  const selectedStep = stepId === undefined ? (askedStep ?? failedNodeId ?? null) : stepId;
  const selectedNodes = selectedStep
    ? stepNodes.filter((n) => n.id === selectedStep)
    : // A Suspend step runs no pod, so there is no log to ask for.
      stepNodes.filter((n) => n.type !== "Suspend");
  const selectedNode = selectedStep ? stepNodes.find((n) => n.id === selectedStep) : undefined;
  // A retried step's parent ran no pod: its logs are its attempts', which Argo numbers from (0).
  const attemptNo = (n: RunNode) => Number(/\((\d+)\)$/.exec(n.name)?.[1]);
  const attempts =
    selectedNode?.type === "Retry"
      ? stepNodes
          .filter((n) => n.name.startsWith(selectedNode.name + "(") && /^\(\d+\)$/.test(n.name.slice(selectedNode.name.length)))
          .sort((a, b) => attemptNo(a) - attemptNo(b))
      : [];
  const id8 = (run?.id ?? runId).slice(0, 8);
  // An adopted run has no workflow id; one with an id and no name has lost its workflow.
  const title = run?.workflowName ?? (run?.workflowId ? noNameWords(run.source, run.deletedWorkflowName) : "Run");
  const live = !!run && !TERMINAL.includes(run.phase);
  const failedCount = failedStepCount(stepNodes);
  // The server's say on whether this caller may run this run's workflow again. Unknown means ask nothing of it.
  const viewOnly = run?.canRun === false;
  const lockedBy = viewOnly ? "rp-strip-viewonly" : undefined;
  const retryReason = !run
    ? ""
    : run.controlsUnavailable
      ? run.controlsUnavailable
      : failedCount === 0
        ? "Retry is off: nothing failed."
        : "";
  const pickStep = (id: string | null) => {
    setStepId(id);
    // A jump is asked for once: the next step opened leaves the page where it is.
    setJumpTick(0);
    onRoute?.({ step: id ?? undefined, tab: "logs" });
  };
  const stepBy = (delta: number) => {
    const ids: (string | null)[] = [null, ...stepNodes.map((n) => n.id)];
    const at = Math.max(0, ids.indexOf(selectedStep));
    const next = ids[Math.max(0, Math.min(ids.length - 1, at + delta))];
    if (next !== selectedStep) pickStep(next);
  };
  const activeTab = RUN_TABS.some((t) => t.id === tab) ? (tab as string) : "logs";
  const tabHref = (id: string) =>
    "/runs/" + encodeURIComponent(runId) + (id === "logs" ? "" : "?tab=" + id) + (id === "logs" && selectedStep ? "?step=" + encodeURIComponent(selectedStep) : "");
  // A Suspend step with no duration holds the run for an approval. The server names it; the nodes say how many.
  // Rejected counts from the moment it is recorded, before the cluster has stopped the run.
  const waiting = !!run?.awaitingStep && !run.rejection && (run.phase === "RUNNING" || run.phase === "PENDING");
  const awaitingSteps = waiting
    ? (run?.nodes ?? []).filter(awaitsApproval).map((n) => n.name || n.id)
    : [];
  const approveName = waiting ? run!.awaitingStep! : "";
  const suspended = !!run?.suspended && !waiting && (run.phase === "RUNNING" || run.phase === "PENDING");
  const setSuspended = (on: boolean) => setRun((prev) => (prev ? { ...prev, suspended: on } : prev));
  const approveCount = Math.max(awaitingSteps.length, 1);
  const approveWhat = approveCount > 1 ? "Approve " + approveCount + " steps" : "Approve " + approveName;
  const refetchRun = () => {
    void api
      .getRun(runId)
      .then(setRun)
      .catch(() => undefined);
  };
  // A frame names the waiting step but not what approving it runs, which only the detail carries.
  const awaiting = run?.awaitingStep;
  useEffect(() => {
    if (!awaiting) return;
    void api
      .getRun(runId)
      .then(setRun)
      .catch(() => undefined);
  }, [awaiting, runId]);
  // Once the reader's decision is answered the buttons that had the focus go, so it moves to what replaced them.
  const answered = useRef(false);
  useEffect(() => {
    if (waiting || !answered.current) return;
    answered.current = false;
    (actionErrorRef.current ?? stripRef.current)?.focus();
  }, [waiting]);
  // Somebody else decided first: say so in the server's words and show the run as it is now.
  const alreadyDecided = (e: unknown) => {
    if (!(e instanceof ApiError && e.status === 409)) return false;
    setActionError(e.message);
    answered.current = true;
    refetchRun();
    return true;
  };
  const approve = async () => {
    setActionError(null);
    setApproving(true);
    const what = approveName;
    try {
      await api.resumeRun(runId, what);
      setApproved(what);
      refetchRun();
      window.setTimeout(refetchRun, 2000);
    } catch (e) {
      if (!alreadyDecided(e)) setActionError(`Couldn't approve the run: ${e instanceof Error ? e.message : String(e)}`);
    } finally {
      setApproving(false);
    }
  };
  const after = (waiting && run?.afterApproval) || [];
  const afterLine = after.length
    ? "After approval: " + after.slice(0, 3).join(", ") + (after.length > 3 ? " and " + (after.length - 3) + " more" : "") + "."
    : "";
  const afterSteps = (waiting && run?.afterApprovalSteps) || [];
  const afterList = afterSteps.some((s) => s.image || s.command) ? (
    <div className="rp-after">
      <span>After approval, these steps run:</span>
      <ul>
        {afterSteps.slice(0, 3).map((s) => (
          <li key={s.name}>
            {s.name}
            {s.image && " · " + s.image}
            {s.command && (
              <>
                {" · "}
                <code>{s.command}</code>
              </>
            )}
          </li>
        ))}
      </ul>
      {afterSteps.length > 3 && <span>and {afterSteps.length - 3} more</span>}
    </div>
  ) : null;
  const about = waiting && run?.workflowDescription ? <p className="rp-about">{run.workflowDescription}</p> : null;
  const runParams = Object.entries(run?.params ?? {});
  // Read at each draw, so an open dialog picks up the step names when they arrive.
  const approveWords = {
    details: (about || afterList) && (
      <div className="confirm-details" tabIndex={0} role="group" aria-label="What approving does">
        {about}
        {afterList}
      </div>
    ),
    body: (afterList ? "" : (afterLine || "The run goes on past this step and starts the steps after it.") + " ") + "This can't be undone. Your name is recorded as the approver.",
  };
  const askApprove = () =>
    setConfirming({
      asks: "approve " + approveName,
      title: approveCount > 1 ? "Approve " + approveCount + " steps?" : "Approve " + approveName + "?",
      action: "Approve",
      dismiss: "Not yet",
      focusDismiss: true,
      run: approve,
    });
  // A reason whose request failed, offered again on the next Reject.
  const unsentReason = useRef("");
  useEffect(() => {
    unsentReason.current = "";
  }, [runId]);
  const askReject = () =>
    setConfirming({
      asks: "reject " + approveName,
      title: "Reject and end this run?",
      body: "The run is marked Rejected and ends as soon as the cluster has stopped its steps. You can re-run it afterwards. The reason is shown on the run to everyone who can see it.",
      field: { label: "Reason (optional)", hint: "Up to 500 characters", maxLength: 500, initial: unsentReason.current },
      action: "Reject",
      dismiss: "Not yet",
      focusDismiss: true,
      run: async (typed) => {
        const steps = approveName;
        const reason = typed.trim() || undefined;
        unsentReason.current = typed;
        setActionError(null);
        sending.current = true;
        try {
          await api.terminateRun(runId, steps, reason);
          unsentReason.current = "";
          const by = me?.status === "authed" ? me.email : "";
          setRun((prev) => prev && { ...prev, rejection: { by, at: new Date().toISOString(), steps, reason } });
          answered.current = true;
        } catch (e) {
          if (!alreadyDecided(e)) setActionError(`Couldn't reject the run: ${e instanceof Error ? e.message : String(e)}`);
        } finally {
          sending.current = false;
        }
      },
    });
  const rejection = run?.rejection;
  const rejected = !!rejection && live;
  // Somebody or something else can settle what the dialog asks while it is open.
  const asks = confirming?.asks;
  const stale =
    !!run &&
    !!asks &&
    (asks === "cancel"
      ? run.phase !== "QUEUED"
      : asks === "stop"
        ? rejected || (run.phase !== "PENDING" && run.phase !== "RUNNING")
        : !waiting || asks.slice(asks.indexOf(" ") + 1) !== approveName);
  useEffect(() => {
    // An answer already on its way is the server's to settle.
    if (!stale || sending.current || approving) return;
    setConfirming(null);
    if (asks === "stop") return;
    if (asks === "cancel") {
      if (run?.phase !== "PENDING" && run?.phase !== "RUNNING") return;
      setActionError("The run has started, so it was not cancelled. Use Stop run.");
    } else
      setActionError(
        waiting
          ? "The steps waiting for approval have changed. Nothing was sent."
          : "This step is no longer waiting for approval. Nothing was sent.",
      );
    window.requestAnimationFrame(() => actionErrorRef.current?.focus());
  }, [stale, asks, approving, waiting, run?.phase]);
  // Argo's own count once the run is over, and when the workflow's steps are not known.
  const pending = live ? pendingSteps(run?.plannedSteps ?? [], run?.nodes ?? []) : [];
  const counted = countRetriesOnce(run?.progress, run?.nodes);
  const progress = live && run?.plannedSteps ? progressLabel(counted, pending, !!run.stepsOpen) : counted && counted + " steps";
  const waitedSince = (run?.nodes ?? []).filter(awaitsApproval).map((n) => n.startedAt ?? "").filter(Boolean).sort()[0];
  const waited = elapsedSpan(waitedSince, undefined);
  // Who let a finished run past its approvals. A rejection says its own line.
  const approvals = !live && !rejection ? (run?.approvals ?? []) : [];
  const stripText = !run
    ? ""
    : rejection
      ? decidedBy("Rejected", rejection, me) + " at " + rejection.steps + "." + (live ? " The run ends as soon as the cluster has stopped its steps." : "")
    : waiting
      ? "Waiting for approval at " + approveName + (waited ? ", " + waited : "") + "."
      : suspended
      ? "Suspended. No new steps start until the run is resumed."
      : run.phase === "QUEUED"
      ? "Queued. It is waiting in Dagweave's queue and has not reached a cluster."
      : run.phase === "PENDING"
        ? trouble && neverStarted ? waitingWords(trouble) + "." : (trouble ? "Last known: w" : "W") + "aiting for the cluster to start the first step."
        : run.phase === "RUNNING"
          ? (trouble ? "Last known: " : "") + "Running, " + (durationLabel ?? "just started") + (progress ? ", " + progress : "")
          : run.phase === "SUCCEEDED"
            ? "Succeeded" + (durationLabel ? " in " + durationLabel : "") + ". " + retryReason
            : run.phase === "SUPERSEDED"
              ? "A newer push replaced this run before any step started. Retry is off, use Re-run."
              : stopped
              ? stopped + "." + (retryReason ? " " + retryReason : "")
              : (failedNode ? stepTitle(podLogNodes(run?.nodes ?? []), failedNode) + " failed" : run.phase === "ERROR" ? "Run hit an error" : "Run failed") +
                (causeMessage ? ": " + causeMessage : "") +
                (retryReason ? " " + retryReason : "");
  // Said once in the strip and pointed at by every control a viewer cannot use on this run.
  // While it waits there is nothing to run again.
  const viewOnlyText = waiting ? VIEW_ONLY_WAITING : viewOnlyNote("run this again");

  useEffect(() => {
    if (!live) return;
    const t = window.setInterval(() => setTick((x) => x + 1), 1000);
    return () => window.clearInterval(t);
  }, [live]);
  const baseTitle = useRef(typeof document === "undefined" ? "" : document.title);
  useEffect(() => {
    if (!run) return;
    const word = waiting ? "Needs approval" : rejection ? "Rejected" : phaseWord(run.phase);
    const what = live ? word + (durationLabel ? " " + durationLabel : "") : word + (durationLabel ? " in " + durationLabel : "");
    document.title = title + " · " + what + " · " + run.id.slice(0, 8);
  });
  useEffect(() => {
    const base = baseTitle.current;
    return () => {
      document.title = base;
    };
  }, []);

  return (
    <div className="rp" data-testid="run-page">
      <header className="rp-head">
        <h1 className="rp-sr">
          Run {id8}
          {run?.workflowName ? " of " + run.workflowName : run?.deletedWorkflowName ? " of " + noNameWords(run.source, run.deletedWorkflowName) : ""}
        </h1>
        <nav className="rp-crumb" aria-label="Breadcrumb">
          <a
            href="/runs"
            onClick={(e) => {
              e.preventDefault();
              onClose();
            }}
          >
            Runs
          </a>
          <span aria-hidden="true">/</span>
          {run?.workflowName && run.workflowId && onWorkflowRuns ? (
            <button className="rp-crumb-link" title={run.workflowName} onClick={() => onWorkflowRuns(run.workflowId, run.workflowName ?? "")}>
              {run.workflowName}
            </button>
          ) : run?.workflowId && !run.workflowName ? (
            <NoWorkflowName source={run.source} deletedName={run.deletedWorkflowName} />
          ) : (
            <span title={title}>{title}</span>
          )}
          <span aria-hidden="true">/</span>
          <span className="run-mono" aria-current="page">
            {id8}
          </span>
        </nav>
        {run && (
          <span
            className={waiting || suspended ? "phase-badge phase-APPROVAL" : `phase-badge phase-${rejection ? "SUPERSEDED" : run.phase}`}
            title={waiting ? "The run is paused at " + approveName + " until someone approves it." : rejection ? undefined : phaseTitle(run.phase)}
          >
            {waiting ? "Needs approval" : rejection ? "Rejected" : suspended ? "Suspended" : phaseWord(run.phase)}
          </span>
        )}
            {run?.source === "test" && (
                          <span
                            className="src-badge src-test"
                            title="Test run. It ran for real on the cluster, but isn't counted in your health metrics."
                          >
                            TEST
                          </span>
                        )}
                        {run?.local && <LocalBadge local={run.local} />}
                        {run?.adopted && !run.local && (
                          <span
                            className="src-badge"
                            title={`Dagweave didn't start this run. It was found on the cluster${
                              run.argoNamespace ? ` in ${run.argoNamespace}` : ""
                            }. ${
                              run.workflowId
                                ? "It came from a schedule deployed from Dagweave"
                                : "It isn't linked to a workflow here"
                            } and isn't counted in your health metrics.`}
                          >
                            ADOPTED
                          </span>
                        )}

        {durationLabel && <span className="rp-dur">{durationLabel}{wasRetried || retry === "seen" ? " including the retry" : ""}{heldAt && ` at ${seenAt(heldAt)}`}</span>}
        {(run?.startedAt || run?.createdAt) && (
          <span className="rp-started">
            {run.startedAt ? "started" : "created"} {timeAgo(run.startedAt || run.createdAt!)}
          </span>
        )}
        <div className="rp-actions">
            {run && (
              <button onClick={() => void copyLink()}>
                <span aria-live="polite">{linkCopied ? "Copied" : "Copy link"}</span>
              </button>
            )}
            {run?.local && (
              <ShareRunButton
                runId={run.id}
                local={run.local}
                onChange={(local) => setRun((prev) => (prev ? { ...prev, local } : prev))}
                onError={setShareError}
              />
            )}
            {runTrace && (
              <a className="run-trace-btn" href={runTrace} target="_blank" rel="noreferrer">
                Trace
              </a>
            )}
            {run?.archived && (
              <span className="archived-badge" title="Read from Argo's workflow archive. Its cluster no longer holds it.">
                Archived
              </span>
            )}
            {run && !run.adopted && !run.rejection && (run.phase === "PENDING" || run.phase === "RUNNING") && (
              <>
                {/* A run waiting at a Suspend step is approved from the strip, and is already held. */}
                {!suspended && !waiting && (
                  <button
                    onClick={() => {
                      if (!viewOnly) doAction("suspend the run", () => api.suspendRun(runId), () => setSuspended(true));
                    }}
                    aria-disabled={viewOnly ? true : undefined}
                    aria-describedby={lockedBy}
                    // The server refuses a suspend once a stop or terminate is on the run, so the button goes with it.
                    disabled={stopSent}
                    title="Hold the run where it is. Steps already running finish; no new ones start."
                  >
                    Suspend run
                  </button>
                )}
                {suspended && (
                  <button
                    onClick={() => {
                      if (!viewOnly) doAction("resume the run", () => api.resumeRun(runId), () => setSuspended(false));
                    }}
                    aria-disabled={viewOnly ? true : undefined}
                    aria-describedby={lockedBy}
                    disabled={!!run.controlsUnavailable}
                    title={run.controlsUnavailable ?? "Let the run go on past its suspend step."}
                  >
                    Resume run
                  </button>
                )}
              </>
            )}
            {run && !run.adopted && !run.rejection && (run.phase === "FAILED" || run.phase === "ERROR" || run.phase === "SUCCEEDED") && (
              <button
                className={run.phase === "SUCCEEDED" ? "rp-off" : "rp-primary"}
                aria-disabled={retryReason || viewOnly ? true : undefined}
                aria-describedby={[retryReason && "rp-strip-text", lockedBy].filter(Boolean).join(" ") || undefined}
                disabled={retry === "sent"}
                onClick={() => {
                  if (!retryReason && !viewOnly) retryWith("retry the run", () => api.retryRun(runId));
                }}
                title={
                  retryReason ||
                  (failedCount > 1
                    ? "Run the " + failedCount + " failed steps again on this same run. Steps that succeeded are kept."
                    : "Run the failed step again on this same run. Steps that succeeded are kept.")
                }
              >
                {failedCount > 1 ? "Retry " + failedCount + " failed steps" : "Retry failed steps"}
              </button>
            )}
            {onRerun && run && !run.adopted && (
              <button
                className={"run-rerun-btn" + (run.rejection || run.phase === "SUCCEEDED" || run.phase === "SUPERSEDED" ? " rp-primary" : "")}
                ref={rerunButton}
                onClick={() => {
                  if (!viewOnly) setRerunOpen(true);
                }}
                aria-disabled={viewOnly ? true : undefined}
                aria-describedby={lockedBy}
                aria-haspopup="dialog"
                aria-expanded={rerunOpen}
                title="Start a new run from step one on the same cluster, with the same parameters or changed ones"
              >
                Re-run
              </button>
            )}
            {run?.phase === "QUEUED" && (
              <button
                className="run-cancel-btn danger rp-primary"
                onClick={viewOnly ? undefined : askCancel}
                aria-disabled={viewOnly ? true : undefined}
                aria-describedby={lockedBy}
                title="Remove this run from the queue. It hasn't reached a cluster yet."
              >
                Cancel run
              </button>
            )}
            {run && !run.adopted && !run.rejection && (run.phase === "PENDING" || run.phase === "RUNNING") && (
              <button
                className="run-stop-btn danger rp-primary"
                onClick={viewOnly ? undefined : askStop}
                aria-disabled={viewOnly ? true : undefined}
                aria-describedby={lockedBy}
                disabled={stopSent}
                title="Ask the cluster to stop this run. Argo marks it Failed."
              >
                {stopSent ? "Stopping…" : "Stop run"}
              </button>
            )}

        </div>
      </header>
      {rerunOpen && run && (
        <RerunDrawer
          runId={runId}
          params={run.params ?? {}}
          workflowId={run.workflowId}
          sourceFailed={failed}
          onClose={closeRerun}
          onStarted={(id) => {
            setRerunOpen(false);
            setStartedRun(id);
            onRerun?.(id);
            window.requestAnimationFrame(() => rerunButton.current?.focus());
          }}
        />
      )}
      {retry && (retryPending || live) && (
        <p className="modal-hint rp-retry-note" role="status">
          {retry === "late" ? "The cluster has not reported the retry yet." : "Retrying the failed steps. This page follows the run."}
        </p>
      )}
      {approved !== null && live && !rejection && (
        <div className="rp-run-toast" role="status">
          <span className="rp-run-toast-msg">Approved {approved}. The run is going on.</span>
          <button type="button" className="rp-btn" onClick={() => setApproved(null)} aria-label="Dismiss">
            Dismiss
          </button>
        </div>
      )}
      {startedRun && (
        <div className="rp-run-toast" role="status">
          <span className="rp-run-toast-msg">
            Started a new run.{" "}
            <a
              href={"/runs/" + encodeURIComponent(startedRun)}
              onClick={(e) => {
                if (e.metaKey || e.ctrlKey || e.shiftKey || !onOpenRun) return;
                e.preventDefault();
                onOpenRun(startedRun);
              }}
            >
              Open the new run
            </a>
          </span>
          <button type="button" className="rp-btn" onClick={() => setStartedRun(null)} aria-label="Dismiss">
            Dismiss
          </button>
        </div>
      )}
        {failed && !rejection && onRerun && !run?.adopted && (
          <p className="modal-hint run-retry-hint">
            Retry failed steps runs only the failed steps again, with the same inputs and the workflow as it was when this run started. Re-run starts a new run from step one with the workflow as it is saved now.
          </p>
        )}
        {cancelError && <p className="modal-error">Couldn&apos;t cancel the run: {cancelError}</p>}
        {stopError && <p className="modal-error">Couldn&apos;t stop the run: {stopError}</p>}
        {actionError && (
          <p className="modal-error" role="alert" tabIndex={-1} ref={actionErrorRef}>
            {actionError}
          </p>
        )}
        {shareError && <p className="modal-error">{shareError}</p>}
        {stopSent && !TERMINAL.includes(run?.phase ?? "RUNNING") && (
          <p className="modal-hint run-stop-sent" role="status">
            Stopping. The run will show as Failed once the cluster has stopped its steps.
          </p>
        )}
        {error && run && <p className="modal-error">{error}</p>}
      <div
        className="rp-strip"
        data-phase={rejection ? "SUPERSEDED" : run?.phase}
        data-waiting={waiting ? "" : undefined}
        data-approved={approvals.length ? "" : undefined}
        data-tall={viewOnly || rejection?.reason ? "" : undefined}
        role={rejection && live ? "status" : undefined}
        tabIndex={-1}
        ref={stripRef}
      >
        <div className="rp-strip-info">
          <span className="rp-strip-text" id="rp-strip-text">{stripText}</span>
          {rejection?.reason && <span className="rp-strip-reason">Reason: {rejection.reason}</span>}
          {viewOnly && (
            <span className="rp-strip-viewonly" id="rp-strip-viewonly">
              {viewOnlyText}
            </span>
          )}
          {waiting && run && (
            <div className="rp-strip-by">
              {!run.adopted && (
                <span>
                  {startedBy(run.source, run.actorEmail, me)} at {bannerTime(run.startedAt || run.createdAt)}.
                </span>
              )}
              {runParams.slice(0, 3).map(([name, value]) => (
                <code key={name} className="rp-strip-param" title={value}>
                  {name}={value}
                </code>
              ))}
              {runParams.length > 3 && (
                <a
                  href={tabHref("parameters")}
                  onClick={(e) => {
                    e.preventDefault();
                    onRoute?.({ tab: "parameters", step: selectedStep ?? undefined });
                  }}
                >
                  and {runParams.length - 3} more
                </a>
              )}
            </div>
          )}
          {about}
          {approvals.map((a, i) => (
            <div key={i} className="rp-strip-approved">
              {decidedBy("Approved", a, me)} at {a.steps}, {clock(a.at)}.
            </div>
          ))}
          {afterList ?? (afterLine && <span className="rp-strip-after">{afterLine}</span>)}
        </div>
        {waiting && (
          <span className="rp-strip-actions">
            <button
              className="rp-btn rp-primary"
              onClick={viewOnly ? undefined : askApprove}
              aria-disabled={viewOnly ? true : undefined}
              aria-describedby={lockedBy}
              disabled={approving || !!run?.controlsUnavailable}
              title={run?.controlsUnavailable}
              aria-label={approving ? undefined : approveWhat}
            >
              {approving ? (
                "Approving…"
              ) : approveCount > 1 ? (
                approveWhat
              ) : (
                <>
                  Approve <span className="rp-approve-step">{approveName}</span>
                </>
              )}
            </button>
            <button
              className="rp-btn"
              onClick={viewOnly ? undefined : askReject}
              aria-disabled={viewOnly ? true : undefined}
              aria-describedby={lockedBy}
              disabled={approving}
            >
              Reject
            </button>
          </span>
        )}
        {failed && !rejection && (
          <span className="rp-strip-actions">
            <button
              className="rp-btn"
              onClick={() => {
                if (failedNodeId) setStepId(failedNodeId);
                onRoute?.({ step: failedNodeId, tab: "logs" });
                setJumpTick((t) => t + 1);
                document.querySelector(".rp-pane")?.scrollIntoView({ block: "nearest" });
              }}
            >
              {failedNodeId ? "Jump to the failure" : "Jump to first error"}
            </button>
            <a
              className="rp-btn"
              href={tabHref("changes")}
              onClick={(e) => {
                e.preventDefault();
                onRoute?.({ tab: "changes", step: selectedStep ?? undefined });
              }}
            >
              Compare with last success
            </a>
          </span>
        )}
      </div>
      {trouble && !neverStarted && (
        <p className="cluster-note" role="status">
          {troubleWords(trouble)}.{heldAt && ` This is how the run stood at ${seenAt(heldAt)}, and it may have moved on since.`}
        </p>
      )}
      {!run && !error && (
        <div className="rp-loading" role="status" aria-busy="true">
          <span className="rp-sr">Loading run…</span>
          <div className="rp-skel rp-skel-wide" aria-hidden="true" />
          <div className="rp-skel" aria-hidden="true" />
          <div className="rp-skel" aria-hidden="true" />
        </div>
      )}
      {!run && error && (
        <div className="rp-load-error" role="alert">
          <h2>Could not load this run.</h2>
          <button
            className="rp-btn"
            onClick={() => {
              setError(null);
              setLoadTick((t) => t + 1);
            }}
          >
            Retry
          </button>
          <p className="rp-detail">Reason: {error}</p>
        </div>
      )}
      {run && (
        <div className="rp-body">
          {stepNodes.length > 0 || pending.length > 0 ? (
            <StepList
              pending={pending.map((p) => p.name)}
              rejected={rejected}
              nodes={stepNodes}
              selectedId={selectedStep}
              onSelect={pickStep}
              retryLockedBy={lockedBy}
              onRetry={
                !run.adopted && !run.archived && !run.rejection && !run.controlsUnavailable && (run.phase === "FAILED" || run.phase === "ERROR")
                  ? (nodeId) => retryWith("retry the step", () => api.retryRunNode(runId, nodeId))
                  : undefined
              }
            />
          ) : (
            <div className="rp-steps rp-steps-none">
              <h2>Steps</h2>
              <p>No steps yet. They appear here when the cluster starts them.</p>
            </div>
          )}
          <div className="rp-main" id="rp-content" tabIndex={-1}>
          <nav className="rp-tabs" aria-label="Run sections">
            {RUN_TABS.map((t) => (
              <a
                key={t.id}
                href={tabHref(t.id)}
                aria-current={activeTab === t.id ? "page" : undefined}
                onClick={(e) => {
                  if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
                  e.preventDefault();
                  onRoute?.({ tab: t.id, step: selectedStep ?? undefined });
                }}
              >
                {t.label}
              </a>
            ))}
          </nav>

            {activeTab === "logs" && (
              stepNodes.length === 0 ? (
                <p className="rp-empty">There is no log yet because no step has started.</p>
              ) : selectedNode?.type === "Suspend" ? (
                <div className="rp-empty">
                  <p>
                    This step has no log.{" "}
                    {rejected && awaitsApproval(selectedNode)
                      ? "The run was rejected here."
                      : "It pauses the run " + (selectedNode.suspendDuration ? "for a set time." : "until someone approves it.")}
                  </p>
                  {selectedNode.message && <p>Message from the workflow: {selectedNode.message}</p>}
                </div>
              ) : selectedNode && !selectedNode.phase ? (
                <p className="rp-empty">
                  This step was skipped, so it has no log.{selectedNode.message ? " Reason: " + selectedNode.message : ""}
                </p>
              ) : attempts.length > 1 ? (
                <div className="rp-empty">
                  <p>This step ran {attempts.length} times. Each attempt has its own log.</p>
                  <div className="rp-attempts">
                    {attempts.map((n, i) => (
                      <button key={n.id} className="rp-btn" onClick={() => pickStep(n.id)}>
                        Attempt {i + 1} ({phaseWord(n.phase)})
                      </button>
                    ))}
                  </div>
                </div>
              ) : run.local && selectedNode ? (
                <LocalRunLogs runId={run.id} nodeId={selectedNode.id} local={run.local} />
              ) : (
                <LogReader
                  runId={run.id}
                  nodes={attempts.length === 1 ? attempts : selectedNodes}
                  label={selectedNode ? stepTitle(stepNodes, selectedNode) : "All steps"}
                  failedStepId={failedNodeId}
                  jumpTick={jumpTick}
                  onStep={stepBy}
                  silent={trouble ? troubleWords(trouble) : undefined}
                />
              )
            )}
            {activeTab === "overview" && (
              <div className="rp-panel run-detail">
            {run.phase === "ERROR" && (
              <p className="modal-hint run-error-note">
                Argo couldn&apos;t run a step. That&apos;s usually a pod, volume or controller
                problem on the cluster, not a bug in the step&apos;s code.
              </p>
            )}
            <p className="modal-hint">
              <span className="run-mono">{run.id}</span>
              {live && run.plannedSteps ? ` · ${progress}` : counted ? ` · ${counted}` : ""}
            </p>
            {(run.approvals ?? []).map((a, i) => (
              <p key={i} className="modal-hint run-approved">
                {decidedBy("Approved", a, me)} · {a.steps} · {fmtAt(a.at)}
              </p>
            ))}
            {rejection && (
              <p className="modal-hint run-rejected">
                {decidedBy("Rejected", rejection, me)} · {rejection.steps} · {fmtAt(rejection.at)}
              </p>
            )}
            {rejection?.reason && <p className="modal-hint run-rejected-reason">Reason: {rejection.reason}</p>}
            {run.startedAt && (
              <p className="modal-hint run-times">
                Started {fmtAt(run.startedAt)}
                {run.finishedAt ? ` · Finished ${fmtAt(run.finishedAt)}` : ""}
                {durationLabel ? ` · ${run.finishedAt ? "Took" : "Running for"} ${durationLabel}` : ""}
                {runClock && runClock.gaps.length > 0 && <RunTotals timeline={runClock} />}
              </p>
            )}
            {/* Above the steps: it happened before any of them, and a run that
                queued here and then hit an Argo lock has to show this line and
                the step's in that order. */}
            {run.queueWait && (
              <QueueWaitLine
                wait={run.queueWait}
                queued={queued}
                onOpenQueued={onOpenQueued}
                onOpenClusters={onOpenClusters}
              />
            )}
            {/* After the wait and before the steps, which is the order it
                happened in: the run was held, then it was placed, then it ran. */}
            {run.placement && <PlacementLine placement={run.placement} />}
            {!run.adopted && (
              <p className="modal-hint run-started-by">
                {run.trigger?.type === "cron" ? "Started by schedule" : startedBy(run.source, run.actorEmail, me)}
                {run.triggeredBy?.kind === "api-token" && withToken(run.actorEmail, run.triggeredBy.name)}
                {run.triggerDeleted && " · its trigger has been deleted"}
                {run.triggerId && run.trigger?.type === "cron" && (
                  <>
                    {" "}
                    {triggerRef(run.triggerId)}
                    {triggerSpec(run.trigger) && ` (${triggerSpec(run.trigger)})`}
                  </>
                )}
                {run.triggerId && !run.triggerDeleted && run.trigger?.type !== "cron" && (
                  <>
                    {" "}
                    {run.source === "webhook" ? "trigger" : `through ${run.trigger ? `${run.trigger.type === "s3" || run.trigger.type === "sns" ? "an" : "a"} ${triggerTypeName(run.trigger.type)} trigger` : "trigger"}`}{" "}
                    {triggerRef(run.triggerId)}
                    {run.trigger && triggerSpec(run.trigger) && ` (${triggerSpec(run.trigger)})`}
                  </>
                )}
              </p>
            )}
            {run.git && (
              <p className="modal-hint" data-testid="run-git">
                Git{" "}
                <a href={gitFileUrl(run.git.repo, run.git.sha, run.git.path)} target="_blank" rel="noreferrer">
                  <span className="run-mono">{shortSha(run.git.sha)}</span>
                </a>{" "}
                of {run.git.path} on {run.git.ref}
              </p>
            )}
            {run.message && run.message !== causeMessage && !rejection && !stopped && (
              <p className="modal-hint">
                {wasRetried ? "This run failed at first and was retried." : run.message}
              </p>
            )}
            {run.deviceNote && <p className="modal-error run-device-note">{run.deviceNote}</p>}
            {noTrace && <p className="modal-hint run-trace-note">{noTrace}</p>}

            {/* Where the steps would be, when there are none and nothing else
                has spoken for the wait. */}
            {run.phase === "PENDING" &&
              podLogNodes(run.nodes ?? []).length === 0 &&
              !run.queueWait &&
              !trouble && (
                <NothingBackYetLine
                  createdAt={run.createdAt}
                  cluster={run.connectorName}
                  onOpenClusters={onOpenClusters}
                />
              )}

            <RunTree runId={run.id} rev={run.phase + (run.nodes?.length ?? 0)} onOpenRun={onOpenRun} />

            <RunGraph nodes={run.nodes ?? []} onSelect={toggleOpen} />

            {podLogNodes(run.nodes ?? []).length > 0 && (
              <RunSteps
                runId={run.id}
                nodes={run.nodes}
                live={!TERMINAL.includes(run.phase)}
                openIds={openIds}
                selectedId={selectedId}
                onToggle={toggleOpen}
                traceTemplate={run.nodeTraceUrlTemplate}
                local={run.local}
                runStartedAt={run.startedAt}
                runFinishedAt={TERMINAL.includes(run.phase) ? run.finishedAt : undefined}
                events={!!run.podEvents}
                retryLockedBy={lockedBy}
                rejected={rejected}
                onRetryStep={
                  !run.adopted && !run.archived && !run.rejection && !run.controlsUnavailable && (run.phase === "FAILED" || run.phase === "ERROR")
                    ? (nodeId) => retryWith("retry the step", () => api.retryRunNode(runId, nodeId))
                    : undefined
                }
              />
            )}

              </div>
            )}
            {activeTab === "parameters" && <div className="rp-panel run-detail">
            <RunDetails
              run={run}
              onOpenWorkflow={onOpenWorkflow}
              onWorkflowRuns={onWorkflowRuns}
              onOpenClusters={onOpenClusters}
            />
            </div>}
            {activeTab === "outputs" && <div className="rp-panel run-detail">
            <RunOutputs outputs={run.outputs} />
            {!(run.artifacts && run.artifacts.length > 0) &&
              !(run.outputs?.parameters?.length || run.outputs?.nodes?.some((n) => n.parameters.length > 0)) && (
                <p className="modal-hint run-no-outputs">This run produced no outputs.</p>
              )}

            {run.artifacts && run.artifacts.length > 0 && (
              <>
                <h3 className="run-section">Artifacts</h3>
                {/* Always on, because nothing on this page ever re-reads the store. */}
                <p className="modal-hint run-artifact-scope">
                  These files live in your own storage, not in Dagweave. If one is deleted from
                  your bucket, it stays listed here but won&apos;t open.
                </p>
                {noArtifactLink && !noArtifactLink.setup && (
                  <p className="modal-hint run-artifact-note">{noArtifactLink.text}</p>
                )}
                {noArtifactLink?.setup && can.manage && (
                  <details className="modal-hint">
                    <summary>Setup</summary>
                    <p className="run-artifact-note">{noArtifactLink.text}</p>
                  </details>
                )}
                <table className="run-artifact-table run-artifact-files">
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Location</th>
                      <th className="num">Size</th>
                      <th>Type</th>
                      <th />
                    </tr>
                  </thead>
                  <tbody>
                  {run.artifacts.map((a) => {
                    const fresh = renewed[a.key ?? ""];
                    const href = fresh ? safeHref(fresh) : a.url ? safeHref(a.url) : null;
                    const framed = viewing !== null && viewing.key === a.key;
                    return (
                    <Fragment key={`${a.name}-${a.key ?? ""}`}>
                    <tr>
                      <td>
                        <span className="connector-name">
                          {href ? (
                            <a href={href} target="_blank" rel="noreferrer">
                              {artifactLabel(a, run.nodes)}
                            </a>
                          ) : (
                            <span className="workflow-name-text">{artifactLabel(a, run.nodes)}</span>
                          )}
                          {a.urlExpired && !fresh && (
                            <span className="connector-meta">link expired</span>
                          )}
                        </span>
                      </td>
                      <td className="run-mono">{a.bucket ? `${a.bucket}/${a.key}` : "Not stored"}</td>
                      {/* Nothing is drawn when the store said nothing, so an old connector shows no size and not 0 B. */}
                      <td className="num">{a.sizeBytes !== undefined && artifactSize(a.sizeBytes)}</td>
                      <td>{a.contentType}</td>
                      <td className="run-artifact-actions">
                        {a.urlExpired && !fresh && (
                          <button
                            className="run-artifact-view"
                            disabled={renewing === a.key}
                            onClick={() => renewArtifact(a.bucket ?? "", a.key ?? "")}
                          >
                            {renewing === a.key ? "Renewing" : "Renew link"}
                          </button>
                        )}
                        {framable(run, a) && (
                          <button
                            className="run-artifact-view"
                            onClick={() => toggleArtifact(a.bucket ?? "", a.key ?? "")}
                          >
                            {framed ? "Close" : "View"}
                          </button>
                        )}
                        {downloadable(run, a) && (
                          <button
                            className="run-artifact-view"
                            onClick={() => downloadArtifact(a.bucket ?? "", a.key ?? "")}
                          >
                            Download
                          </button>
                        )}
                      </td>
                    </tr>
                    {framed && viewing && (
                      <tr className="run-artifact-frame-row">
                        <td colSpan={5}>
                          {/* allow-same-origin never joins allow-scripts: a document that shares this page's origin reaches up and removes the attribute sandboxing it. */}
                          <iframe
                            className="run-artifact-frame"
                            title={a.name}
                            sandbox="allow-scripts"
                            src={viewing.url}
                          />
                        </td>
                      </tr>
                    )}
                    </Fragment>
                    );
                  })}
                  </tbody>
                </table>
                {viewError && <p className="modal-error">{viewError}</p>}
                {renewError && <p className="modal-error">{renewError}</p>}
              </>
            )}
            </div>}
            {activeTab === "changes" && <div className="rp-panel run-detail">
            <RunChanges runId={run.id} onOpenRun={onOpenRun} />

            </div>}
          </div>
        </div>
      )}
      {confirming && (
        <ConfirmDialog
          confirmation={confirming.asks.startsWith("approve ") ? { ...confirming, ...approveWords } : confirming}
          onClose={() => setConfirming(null)}
        />
      )}
    </div>
  );
}

// Quarter ticks: the axis the bars are measured against, labelled at each one.
const TICKS = [0, 0.25, 0.5, 0.75, 1];

// The step row has no width for the phase word, and about one man in twelve cannot
// tell the green mark from the red one, so each phase gets its own shape. ✗ is the
// cause banner's mark and ◷ the wait line's, so the same trouble looks the same
// wherever it turns up.
const PHASE_MARK: Record<RunPhase, string> = {
  SUCCEEDED: "✓",
  FAILED: "✗",
  ERROR: "✗",
  RUNNING: "◐",
  PENDING: "◷",
  // No step is ever queued; only a whole run is, and it has no steps yet.
  QUEUED: "◷",
  // Not a failure, so not the cross.
  SUPERSEDED: "–",
};

// What the pod wait column prints. A connector that did not say leaves it empty.
function podWaitCell(b: TimelineBar): string {
  if (b.queue === "noPod") return "No pod";
  if (b.queue === "unknown") return "";
  return fmtWait(b.split?.queueMs ?? 0);
}

function fmtWait(ms: number): string {
  if (ms === 0) return "0s";
  return ms < 1000 ? "<1s" : fmtSpan(ms / 1000);
}

// The row's hover title says the same in a sentence.
function podWaitSentence(b: TimelineBar): string {
  if (b.queue === "noPod") return "ran no pod of its own";
  if (b.queue === "unknown") return "";
  if (!b.split) return "started straight away";
  const took = `waited ${fmtWait(b.split.queueMs)} for its pod`;
  const parts = podWaitParts(b).map((p) => `${p.label.toLowerCase()} ${fmtWait(p.ms)}`);
  return parts.length > 0 ? `${took} (${parts.join(", ")})` : took;
}

// The three parts of a pod's wait, in the order they happen, as far as they were reported.
function podWaitParts(b: TimelineBar): { label: string; ms: number }[] {
  const w = b.podWait;
  if (!w) return [];
  const out: { label: string; ms: number }[] = [];
  if (w.createMs !== undefined) out.push({ label: "Creating the pod", ms: w.createMs });
  if (w.placeMs !== undefined) out.push({ label: "Finding a node", ms: w.placeMs });
  if (w.startMs !== undefined) out.push({ label: "Starting containers", ms: w.startMs });
  return out;
}

const GAP_LABEL: Record<GapKind, string> = {
  starting: "Before the first step",
  between: "Between steps",
  finishing: "After the last step",
};

const GAP_TITLE: Record<GapKind, string> = {
  starting: "Argo setting up the run before its first step started.",
  between: "No step was running. Argo was between steps.",
  finishing: "Argo wrapping up after the last step ended, then marking the run done.",
};

const PART_LABEL: Record<PartKind, string> = {
  podCreation: "Pod creation",
  artifactLoad: "Artifact load",
  artifactSave: "Artifact save",
  logSave: "Log save",
};

// A part timed at zero was timed: the connector rounds anything under a
// millisecond down, so it has to read as a measurement and not as a blank.
function fmtMs(ms: number): string {
  if (ms === 0) return "<1ms";
  if (ms < 1000) return `${Math.round(ms)}ms`;
  return fmtSpan(ms / 1000);
}

// The parts in words, for the row's hover title and for the open row's legend.
function workNotes(work: TimelineWork): string[] {
  const notes = work.parts.map((p) => `${PART_LABEL[p.kind]} ${fmtMs(p.ms)}`);
  if (work.overrun) notes.push("the parts add up to more than the step's run time");
  else if (work.unexplainedMs > 0) notes.push(`${fmtMs(work.unexplainedMs)} unexplained`);
  return notes;
}

// The legend for the tints on the bar, under the open row. Only measured parts
// appear: a part nobody timed is missing and not dashed, because a dash in a
// row of durations reads as a zero.
function WorkLegend({ work }: { work: TimelineWork }) {
  return (
    <span className="connector-meta rtl-work-legend">
      {work.parts.map((p) => (
        <span key={p.kind} className="rtl-work-item">
          <span className={`rtl-work-swatch rtl-part-${p.kind}`} aria-hidden="true" />
          {PART_LABEL[p.kind]} {fmtMs(p.ms)}
        </span>
      ))}
      {work.overrun ? (
        <span className="rtl-work-item unexplained">the parts add up to more than the step's run time</span>
      ) : work.unexplainedMs > 0 ? (
        <span className="rtl-work-item unexplained">{fmtMs(work.unexplainedMs)} unexplained</span>
      ) : null}
    </span>
  );
}

// Stands in until a row has been drawn and measured: .rtl-row is 2.25rem.
const ROW_ESTIMATE_PX = 36;
// Drawn either side of the viewport, so a flick of the wheel lands on real rows.
const OVERSCAN_PX = 600;
// Where a step scrolled to lands, far enough down to read as part of a list.
const SELECT_MARGIN_PX = 120;

// The nearest ancestor that is actually scrolling, which is not always the one
// styled to: a modal and the panel inside it can both be overflow:auto.
function scrollingAncestor(el: HTMLElement | null): HTMLElement | null {
  for (let p = el?.parentElement; p; p = p.parentElement) {
    const overflow = getComputedStyle(p).overflowY;
    if ((overflow === "auto" || overflow === "scroll") && p.scrollHeight > p.clientHeight) {
      return p;
    }
  }
  return null;
}

// One list. Every step is a bar on the run's own clock and the same row opens
// that step's logs, so the names are not printed twice under two headings with
// two click-for-logs hints. Order is the reader's: the order the run reached the
// steps, or longest first when hunting the one that ate the run. A step the
// connector gave no start for has no place on the clock, so it draws no bar and
// sits after the ones that do.
function RunSteps({
  runId,
  nodes,
  live,
  openIds,
  selectedId,
  onToggle,
  traceTemplate,
  local,
  runStartedAt,
  runFinishedAt,
  events,
  onRetryStep,
  retryLockedBy,
  rejected,
}: {
  runId: string;
  nodes: RunNode[] | undefined;
  live: boolean;
  openIds: string[];
  selectedId: string | null;
  onToggle: (id: string) => void;
  traceTemplate: string | undefined;
  // Set on a run from a user's machine, whose logs only the machine holds.
  local?: RunLocal;
  runStartedAt?: string;
  runFinishedAt?: string;
  events: boolean;
  // Set when a failed step of this run can be retried on its own.
  onRetryStep?: (nodeId: string) => void;
  retryLockedBy?: string;
  rejected?: boolean;
}) {
  const [now, setNow] = useState(() => Date.now());
  const [sort, setSort] = useState<BarSort>("run");
  const [query, setQuery] = useState("");
  const list = useRef<HTMLUListElement>(null);
  // Where the viewport sits over the list, in the list's own coordinates.
  const [view, setView] = useState({ top: 0, height: 0 });
  const measured = useRef(new Map<string, number>());
  // The plain row, measured and not assumed, so a bigger root font still lands.
  const unit = useRef(0);
  const [remeasured, setRemeasured] = useState(0);

  const steps = useMemo(() => podLogNodes(nodes ?? []), [nodes]);
  const byId = useMemo(() => new Map(steps.map((n) => [n.id, n])), [steps]);
  // A live run whose steps have all stopped has nothing left for a clock to grow.
  const growing = useMemo(() => steps.some((n) => n.startedAt && !n.finishedAt), [steps]);

  // The open bars, and the gap after the last step of a live run, only grow if something re-renders them.
  useEffect(() => {
    if (!live || (!growing && !runStartedAt)) return;
    const h = window.setInterval(() => setNow(Date.now()), 1000);
    return () => window.clearInterval(h);
  }, [live, growing, runStartedAt]);

  // Memoised so a scroll costs a window and not another pass over every node.
  const timeline = useMemo(
    () => buildTimeline(nodes, now, { startedAt: runStartedAt, finishedAt: runFinishedAt }),
    [nodes, now, runStartedAt, runFinishedAt],
  );
  const bars = useMemo(() => (timeline ? sortBars(timeline.bars, sort) : []), [timeline, sort]);
  const rows = useMemo<{ node: RunNode; bar: TimelineBar | null }[]>(() => {
    const timed = new Set(bars.map((b) => b.id));
    return [
      ...bars.map((bar) => ({ node: byId.get(bar.id)!, bar })),
      ...unstartedOrder(nodes ?? [], steps.filter((n) => !timed.has(n.id))).map((node) => ({ node, bar: null })),
    ];
  }, [bars, byId, steps, nodes]);

  // Over every step, not the ones drawn, and on the name the row prints.
  const needle = query.trim().toLowerCase();
  const shown = useMemo(
    () =>
      needle
        ? rows.filter((r) => (r.node.name || r.node.id).toLowerCase().includes(needle))
        : rows,
    [rows, needle],
  );

  const estimate = unit.current || ROW_ESTIMATE_PX;
  const heights = useMemo(
    () => shown.map((r) => measured.current.get(r.node.id) ?? 0),
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [shown, remeasured],
  );
  const win = rowWindow(heights, estimate, view.top, view.height, OVERSCAN_PX);

  // Any ancestor may be the one that scrolls, so read the geometry and do not name it.
  const read = useCallback(() => {
    const el = list.current;
    if (!el) return;
    const top = -el.getBoundingClientRect().top;
    const height = window.innerHeight;
    setView((v) => (v.top === top && v.height === height ? v : { top, height }));
  }, []);

  useLayoutEffect(() => {
    read();
    window.addEventListener("scroll", read, true);
    window.addEventListener("resize", read);
    return () => {
      window.removeEventListener("scroll", read, true);
      window.removeEventListener("resize", read);
    };
  }, [read]);

  // A shorter list has moved under the viewport a frame before the scroll event says so.
  useLayoutEffect(read, [read, shown.length]);

  // Where a row reports its height; half a pixel of slack, so it cannot loop.
  const noteHeight = (id: string, h: number) => {
    if (h <= 0 || Math.abs((measured.current.get(id) ?? 0) - h) <= 0.5) return;
    measured.current.set(id, h);
    if (unit.current === 0 || h < unit.current) unit.current = h;
    setRemeasured((n) => n + 1);
  };

  // Selecting an undrawn step leaves the row's own scrollIntoView nothing to move.
  useEffect(() => {
    if (!selectedId) return;
    const i = shown.findIndex((r) => r.node.id === selectedId);
    if (i < 0) return;
    const y = rowOffset(heights, estimate, i);
    if (y >= view.top && y < view.top + view.height) return;
    const scroller = scrollingAncestor(list.current);
    if (!scroller) return;
    const under = scroller.getBoundingClientRect().top + SELECT_MARGIN_PX;
    scroller.scrollTop += y - view.top - under;
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [selectedId]);

  return (
    <>
      <div className="run-section-head">
        <h3 className="run-section">Steps</h3>
        {rows.length > 1 && (
          <input
            className="rtl-filter"
            type="search"
            placeholder="Filter steps by name"
            aria-label="Filter steps by name"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
        )}
        {/* A filter matching nothing reads as a list that failed to load without it. */}
        {needle !== "" && (
          <span className="rtl-count">
            {shown.length} of {rows.length} steps
          </span>
        )}
        {bars.length > 1 && (
          <div className="rtl-sort">
            <button
              type="button"
              className={sort === "run" ? "exec-tab active" : "exec-tab"}
              aria-pressed={sort === "run"}
              onClick={() => setSort("run")}
            >
              Run order
            </button>
            <button
              type="button"
              className={sort === "duration" ? "exec-tab active" : "exec-tab"}
              aria-pressed={sort === "duration"}
              onClick={() => setSort("duration")}
            >
              Duration
            </button>
          </div>
        )}
      </div>
      <div className="run-timeline">
        {timeline && (
          <div className="rtl-scale">
            {TICKS.map((t) => (
              <span
                key={t}
                className={`rtl-tick-label${t === 1 ? " rtl-tick-last" : ""}`}
                style={{ "--tick": `${t * 100}%` } as React.CSSProperties}
              >
                {fmtSpan((timeline.windowMs * t) / 1000)}
              </span>
            ))}
            <span className="rtl-col-head rtl-col-took" title="How long each step took, from Argo creating it to it ending.">
              Took
            </span>
            <span
              className="rtl-col-head rtl-col-wait"
              title="How long the step waited for its pod to start. Empty when the cluster did not report it."
            >
              Pod wait
            </span>
          </div>
        )}
        {/* data-step-count is what the list lays out, filtered or not; the rows are what is in view. */}
        <ul className="rtl-rows" ref={list} data-step-count={shown.length}>
          {timeline && (
            <span className="rtl-grid" aria-hidden="true">
              {/* The whole run as a strip along the top, gaps cut out, and the same gaps as bands down every row. */}
              <span className="rtl-run-bar" />
              {timeline.gaps.map((g) => (
                <Fragment key={`${g.kind}-${g.offsetPct}`}>
                  <span
                    className="rtl-gap"
                    style={{ left: `${g.offsetPct}%`, width: `${g.widthPct}%` }}
                  />
                  <span
                    className="rtl-gap-band"
                    style={{ left: `${g.offsetPct}%`, width: `${g.widthPct}%` }}
                  />
                </Fragment>
              ))}
            </span>
          )}
          {win.padTop > 0 && (
            <li className="rtl-pad" aria-hidden="true" style={{ height: win.padTop }} />
          )}
          {shown.slice(win.start, win.end).map(({ node, bar }) => (
            <RunStepRow
              key={node.id}
              runId={runId}
              node={node}
              bar={bar}
              open={openIds.includes(node.id)}
              selected={node.id === selectedId}
              onToggle={() => onToggle(node.id)}
              traceHref={nodeTraceHref(traceTemplate, node.id)}
              onMeasure={noteHeight}
              local={local}
              events={events}
              retryLockedBy={retryLockedBy}
              rejected={rejected}
              onRetry={
                onRetryStep && (node.phase === "FAILED" || node.phase === "ERROR")
                  ? () => onRetryStep(node.id)
                  : undefined
              }
            />
          ))}
          {win.padBottom > 0 && (
            <li className="rtl-pad" aria-hidden="true" style={{ height: win.padBottom }} />
          )}
        </ul>
        {needle !== "" && shown.length === 0 && (
          <p className="modal-hint rtl-none">No step matches "{query.trim()}".</p>
        )}
      </div>
    </>
  );
}

// What the run ran with and where: its workflow, its cluster and the Argo object
// it is on the cluster, and its parameters, which Re-run promises to reuse.
function RunDetails({
  run,
  onOpenWorkflow,
  onWorkflowRuns,
  onOpenClusters,
}: {
  run: RunDetail;
  onOpenWorkflow?: (workflowId: string) => void;
  onWorkflowRuns?: (workflowId: string, workflowName: string) => void;
  onOpenClusters?: () => void;
}) {
  const params = Object.entries(run.params ?? {});
  const name = run.workflowName;
  return (
    <dl className="run-details" data-testid="run-details">
      {run.workflowId && (
        <>
          <dt>Workflow</dt>
          <dd>
            {name ? (
              <strong>{name}</strong>
            ) : run.deletedWorkflowName ? (
              <NoWorkflowName source={run.source} deletedName={run.deletedWorkflowName} />
            ) : run.source === "test" ? (
              <GoneNote label="Never saved" what="this workflow was not saved when it was test run" />
            ) : (
              <GoneNote what="this workflow was deleted after the run" />
            )}
            {name && onOpenWorkflow && (
              <button type="button" className="link-button" onClick={() => onOpenWorkflow(run.workflowId)}>
                Open workflow
              </button>
            )}
            {name && onWorkflowRuns && (
              <button type="button" className="link-button" onClick={() => onWorkflowRuns(run.workflowId, name)}>
                Runs for this workflow
              </button>
            )}
          </dd>
        </>
      )}
      {run.connectorId && (
        <>
          <dt>{run.local ? "Machine" : "Cluster"}</dt>
          <dd>
            {run.connectorName || (
              <GoneNote what={`this ${run.local ? "machine" : "cluster"} was removed after the run`} />
            )}
            {run.argoNamespace && (
              <>
                {" · namespace "}
                <span className="run-mono">{run.argoNamespace}</span>
              </>
            )}
            {run.argoName && (
              <>
                {" · Argo workflow "}
                <span className="run-mono">{run.argoName}</span>
              </>
            )}
            {!run.local && onOpenClusters && (
              <button type="button" className="link-button" onClick={onOpenClusters}>
                Clusters
              </button>
            )}
          </dd>
        </>
      )}
      {!run.adopted && (
        <>
          <dt>Parameters</dt>
          <dd>
            {params.length === 0 ? (
              <span className="run-none">No values passed</span>
            ) : (
              <ul className="run-params">
                {params.map(([k, v]) => (
                  <li key={k}>
                    <span className="run-mono">{k}</span> = <span className="run-mono">{v}</span>
                  </li>
                ))}
              </ul>
            )}
          </dd>
        </>
      )}
    </dl>
  );
}

// GoneNote marks a workflow or cluster that was deleted after the run. A muted fact, not an
// error: nothing is wrong with the run.
function GoneNote({ what, label = "No longer exists" }: { what: string; label?: string }) {
  return (
    <span className="run-gone" title={what}>
      {label}
      <span className="sr-only"> ({what})</span>
    </span>
  );
}

// RunTotals follows the run's duration with its parts: the time a step was
// running and the gaps when none was, which add up to it.
function RunTotals({ timeline }: { timeline: Timeline }) {
  const { totals } = timeline;
  const parts: { key: string; label: string; title?: string }[] = [
    { key: "steps", label: `${fmtWait(totals.stepsMs)} running steps` },
  ];
  for (const kind of ["starting", "between", "finishing"] as const) {
    const ms = totals[`${kind}Ms`];
    if (ms > 0) {
      parts.push({ key: kind, label: `${fmtWait(ms)} ${GAP_LABEL[kind].toLowerCase()}`, title: GAP_TITLE[kind] });
    }
  }
  return (
    <span className="rtl-run-legend">
      {parts.map((p) => (
        <span key={p.key} className={`rtl-run-part rtl-run-part-${p.key}`} title={p.title}>
          {" · "}
          {p.label}
        </span>
      ))}
    </span>
  );
}

// What is different about this run compared with the one before it. Three
// answers are kept apart on screen, because collapsing them is how a diff lies:
// a list of changes, "nothing we can compare moved", and "we cannot tell". The
// last one is usually empty: dagweave keeps the manifest each run was
// submitted with, so images, resources and the pod spec are all comparable. It
// still fills in for a run dispatched without one, which has nothing to compare.
function RunChanges({ runId, onOpenRun }: { runId: string; onOpenRun?: (runId: string) => void }) {
  const [diff, setDiff] = useState<RunDiff | null>(null);
  const [failed, setFailed] = useState(false);
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    let live = true;
    setDiff(null);
    setFailed(false);
    api
      .runDiff(runId)
      .then((d) => {
        if (live) setDiff(d);
      })
      .catch(() => {
        if (live) setFailed(true);
      });
    return () => {
      live = false;
    };
  }, [runId, attempt]);

  const heading = <h3 className="run-section">Changes since the last successful run</h3>;
  if (failed)
    return (
      <>
        {heading}
        <p className="modal-hint" role="alert">
          Couldn't compare with the last successful run.{" "}
          <button type="button" className="link-button" onClick={() => setAttempt((n) => n + 1)}>
            Try again
          </button>
        </p>
      </>
    );
  if (!diff || !diff.previousRunId)
    return (
      <>
        {heading}
        <p className="modal-hint" role="status">
          {diff ? "No earlier successful run to compare with." : "Comparing with the last successful run…"}
        </p>
      </>
    );
  const previousId = diff.previousRunId;
  const previous = (
    <>
      {onOpenRun ? (
        <button type="button" className="link-button run-mono" onClick={() => onOpenRun(previousId)}>
          #{previousId.slice(0, 8)}
        </button>
      ) : (
        <span className="run-mono">#{previousId.slice(0, 8)}</span>
      )}
      {diff.previousAt ? `, ${fmtAt(diff.previousAt)}` : ""}
    </>
  );

  return (
    <>
      {heading}
      <p className="modal-hint run-diff-previous">The last successful run was {previous}.</p>
      {diff.changes.length === 0 ? (
        <p className="modal-hint">
          No change in {joinList(diff.compared)} since then.
        </p>
      ) : diff.changes.every((c) => c.kind === "definition") ? null : (
        <ul className="workflow-list run-diff-list">
          {diff.changes.filter((c) => c.kind !== "definition").map((c) => (
            <li key={`${c.kind}-${c.name}`}>
              <span className="run-diff-row">
                <span className="run-diff-kind">{c.kind}</span>
                <span className="run-diff-name">{c.name}</span>
                <span className="run-diff-to">{c.to || "removed"}</span>
                <span className="run-diff-from">
                  {c.from ? `was ${c.from}` : "added"}
                </span>
              </span>
            </li>
          ))}
        </ul>
      )}
      {diff.changes
        .filter((c) => c.kind === "definition")
        .map((c) => (
          <div className="run-diff-definition" key={c.kind}>
            <h4 className="run-section">Workflow definition changed</h4>
            {(["changed", "added", "removed"] as const).map((change) => {
              const names = (c.steps ?? []).filter((s) => s.change === change).map((s) => s.name);
              return names.length === 0 ? null : (
                <p className="run-diff-steps" key={change}>
                  {change[0].toUpperCase() + change.slice(1)}: {names.join(", ")}
                </p>
              );
            })}
            {c.before && c.before === c.after ? (
              <p className="modal-hint">Its steps are the same. Only its layout or settings changed.</p>
            ) : c.before && c.after ? (
              <YamlDiff
                before={c.before}
                after={c.after}
                label="Workflow definition changes"
                legend="Lines with - are from the last successful run. Lines with + are from this run."
              />
            ) : (
              <p className="modal-hint">The earlier definition is no longer stored.</p>
            )}
          </div>
        ))}
      {diff.unknown.length > 0 && (
        <p className="modal-hint run-diff-unknown">
          Not compared: {diff.unknown.join("; ")}.
        </p>
      )}
    </>
  );
}

// "a, b and c": an Oxford-comma-free list so the copy reads as a sentence.
function joinList(items: string[]): string {
  if (items.length === 0) return "nothing";
  if (items.length === 1) return items[0];
  return `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`;
}

// formatNodeResources renders a node's requested/limit/actual resources as one
// compact muted line, e.g. "cpu 100m req/200m lim/5m peak · mem 128Mi req/40Mi
// peak". A connector too old to send the peak gets its one sample labelled
// "last seen". Returns null when nothing is set (non-pod nodes, pods with no
// declared resources and no sampled usage) so the row stays clean.
function formatNodeResources(resources: RunNode["resources"]): string | null {
  if (!resources) return null;
  const { requests, limits, usage, peak } = resources;
  const part = (label: string, key: "cpu" | "memory"): string | null => {
    const req = requests?.[key];
    const lim = limits?.[key];
    const top = peak?.[key];
    const use = usage?.[key];
    if (!req && !lim && !top && !use) return null;
    const bits = [
      req ? `${req} req` : null,
      lim ? `${lim} lim` : null,
      top ? `${normalizeUsage(key, top)} peak` : use ? `${normalizeUsage(key, use)} last seen` : null,
    ].filter(Boolean);
    return `${label} ${bits.join("/")}`;
  };
  const line = [part("cpu", "cpu"), part("mem", "memory")].filter(Boolean).join(" · ");
  return line || null;
}

// normalizeUsage makes metrics-server's raw usage quantities readable: it reports
// CPU in nanocores (e.g. "1302363n") and memory in KiB (e.g. "19208Ki"), which are
// unreadable next to the pod spec's "100m"/"128Mi". Convert nanocores -> millicores
// and Ki -> Mi; fall back to the raw string for any other unit.
function normalizeUsage(kind: "cpu" | "memory", raw: string): string {
  if (kind === "cpu") {
    const n = /^(\d+)n$/.exec(raw);
    if (n) return `${Math.max(1, Math.round(Number(n[1]) / 1e6))}m`;
    return raw;
  }
  const ki = /^(\d+)Ki$/.exec(raw);
  if (ki) return `${Math.max(1, Math.round(Number(ki[1]) / 1024))}Mi`;
  return raw;
}

// parseQty converts a k8s cpu/memory quantity to a comparable number: cpu to
// millicores, memory to MiB, or null if absent/unparseable. Used only to classify
// provisioning; display keeps the canonical strings.
function parseQty(kind: "cpu" | "memory", raw?: string): number | null {
  if (!raw) return null;
  if (kind === "cpu") {
    const m = /^(\d+(?:\.\d+)?)(n|u|m)?$/.exec(raw);
    if (!m) return null;
    const v = Number(m[1]);
    return m[2] === "n" ? v / 1e6 : m[2] === "u" ? v / 1e3 : m[2] === "m" ? v : v * 1000;
  }
  const m = /^(\d+(?:\.\d+)?)(Ki|Mi|Gi|Ti)?$/.exec(raw);
  if (!m) return null;
  const v = Number(m[1]);
  return m[2] === "Ki" ? v / 1024 : m[2] === "Gi" ? v * 1024 : m[2] === "Ti" ? v * 1048576 : v;
}

// resourceFlag judges a step's provisioning from its peak: at
// 90% of a limit or more it risks throttling or an OOM kill, and at 30% of the
// request or less most of the reservation sits idle. Near limit wins. A last
// sample alone can still say near limit, since the peak was at least that high,
// but never over-provisioned. A step still running isn't judged over-provisioned
// either: its peak so far isn't its peak.
function resourceFlag(
  node: RunNode,
): { kind: "over" | "under"; label: string; title: string } | null {
  const r = node.resources;
  const seen = r?.peak ?? r?.usage;
  if (!r || !seen) return null;
  for (const key of ["cpu", "memory"] as const) {
    const use = parseQty(key, seen[key]);
    const lim = parseQty(key, r.limits?.[key]);
    if (use != null && lim != null && lim > 0 && use / lim >= 0.9) {
      const then =
        key === "memory"
          ? "Raise the limit before the step is killed for running out of memory."
          : "Raise the limit before the step is throttled.";
      return {
        kind: "under",
        label: `${key} near limit`,
        title: r.peak
          ? `The peak reached 90% of the limit. ${then}`
          : `The last sample reached 90% of the limit, so the peak did too. ${then}`,
      };
    }
  }
  if (!r.peak || !node.finishedAt) return null;
  for (const key of ["cpu", "memory"] as const) {
    const use = parseQty(key, r.peak[key]);
    const req = parseQty(key, r.requests?.[key]);
    if (use != null && req != null && req > 0 && use / req <= 0.3) {
      return {
        kind: "over",
        label: `${key} over-provisioned`,
        title: "The peak stayed under 30% of the request, so most of what this step reserves sits idle.",
      };
    }
  }
  return null;
}

// What each blocked-cluster token says out loud; an unknown one goes unworded.
const QUEUE_CLUSTER_REASON: Record<string, string> = {
  gone: "removed",
  "not-enrolled": "not finished enrolling",
  offline: "not heard from",
  "not-served": "no longer serving this namespace",
  unhealthy: "the connector cannot reach it",
  "not-permitted": "no dispatch access",
  full: "already running as much as this team runs at once",
  "argo-too-old": "an older Argo than this run's settings need",
  "no-cluster-templates": "namespace-scoped Argo, which cannot read a ClusterWorkflowTemplate",
  "no-dra": "no resource.k8s.io API, so the device this run claims cannot be allocated",
  "missing-template": "a WorkflowTemplate this workflow needs isn't in this namespace",
};

// 1st, 2nd, 3rd, then regular. Nobody ranks twenty-one clusters.
const ORDINAL = ["", "1st", "2nd", "3rd"];
function ordinal(n: number): string {
  return ORDINAL[n] ?? `${n}th`;
}

// skipWhy words one cluster the run went past. The refusals are the tokens above,
// which each name a state the reader can go and look at.
//
// "busier" is not one of them and must never be worded as one: that cluster could
// have taken the run and was passed over on a measurement, so the sentence carries
// what it was waiting and what the cluster that took the run was waiting. Missing
// either, it says nothing at all: "we found you a quieter cluster" is a claim
// nobody can check, which the two numbers prevent.
function skipWhy(c: RunQueueWaitCluster, took: number | undefined): string {
  if (c.reason === "busier") {
    if (c.podWaitSeconds === undefined || took === undefined) return "";
    return `pods here were waiting a median ${c.podWaitSeconds}s for a node, against ${took}s where it ran`;
  }
  return QUEUE_CLUSTER_REASON[c.reason] ?? "unavailable";
}

// PlacementLine answers "why did this run go to staging when I asked for prod",
// which the row it sits above cannot: the row names staging and stops.
//
// It covers both ways a run leaves its first choice, and they read differently.
// A cluster that could not take the run gets the state that stopped it;
// one that could have taken it gets the two waits it lost on.
function PlacementLine({ placement }: { placement: RunPlacement }) {
  return (
    <p className="connector-meta run-placement">
      Ran on your {ordinal(placement.choice)} choice, {placement.name} (
      {placement.namespace}).
      {placement.skipped.map((c) => {
        const why = skipWhy(c, placement.podWaitSeconds);
        if (!why) return null;
        return (
          <span key={`${c.name}|${c.namespace}`} className="run-placement-skip">
            {c.name} ({c.namespace}) — {why}
          </span>
        );
      })}
    </p>
  );
}

// QueueWaitLine says why dagweave is holding a whole run and how many of the
// team's runs go before it. Argo publishes no ordering for a semaphore, so
// NodeWaitLine below never says what is ahead. This queue is ours, so we can
// count it, and the line stops there and does not reach over to Argo's.
//
// Order is plain FIFO, which is what the copy says. There is no priority and no
// fair share, so nothing here may hint that a run was overtaken.
// The third wait: QueueWaitLine covers a hold in dagweave's own queue and
// NodeWaitLine covers an Argo lock on a step, but a run that is past the queue
// and has had nothing reported back yet is neither: no queueWait to describe,
// no node to hang a line on.
//
// It claims nothing about why, because nothing here knows. It says how long,
// which is the part the screen can be sure of, and it is the same shape and mark
// as its two siblings so the same trouble looks the same wherever it turns up.
function NothingBackYetLine({
  createdAt,
  cluster,
  onOpenClusters,
}: {
  createdAt?: string;
  cluster?: string;
  onOpenClusters?: () => void;
}) {
  const waited = elapsedSpan(createdAt, undefined);
  const long = !!createdAt && Date.now() - new Date(createdAt).getTime() > STUCK_HINT_MS;
  return (
    <p className="connector-meta run-node-wait">
      <span className="run-node-wait-mark" aria-hidden="true">
        ◷
      </span>
      No step has been reported yet{waited ? `, ${waited} so far` : ""}.
      {long && (
        <>
          {" "}
          Check that {cluster ? <strong>{cluster}</strong> : "this cluster"} is online and read its
          connector&apos;s logs, both under{" "}
          {onOpenClusters ? (
            <button type="button" className="link-button" onClick={onOpenClusters}>
              Clusters
            </button>
          ) : (
            "Settings, Clusters"
          )}
          .{" "}
          <a href="https://docs.dagweave.com/stuck-runs/" target="_blank" rel="noreferrer">
            What else to check
          </a>
        </>
      )}
    </p>
  );
}

function QueueWaitLine({
  wait,
  queued,
  onOpenQueued,
  onOpenClusters,
}: {
  wait: RunQueueWait;
  queued: boolean;
  onOpenQueued?: () => void;
  onOpenClusters?: () => void;
}) {
  if (!queued) {
    const waited = elapsedSpan(wait.queuedAt, wait.releasedAt);
    return (
      <p className="connector-meta run-node-wait run-queue-wait">
        <span className="run-node-wait-mark" aria-hidden="true">
          ◷
        </span>
        Waited {waited ? `${waited} ` : ""}in Dagweave&apos;s queue before this run was sent.
      </p>
    );
  }

  const waiting = elapsedSpan(wait.queuedAt, undefined);
  const ahead = wait.position ? wait.position - 1 : null;
  // Waiting on its clusters and not on a slot: a different wait, worded apart.
  if (wait.reason === "no-cluster") {
    return (
      <p className="connector-meta run-node-wait run-queue-wait">
        <span className="run-node-wait-mark" aria-hidden="true">
          ◷
        </span>
        Waiting{waiting ? ` for ${waiting}` : ""} for one of the clusters you
        ranked. It will not run anywhere else.
        {(wait.clusters ?? []).map((c) => (
          <span key={`${c.name}|${c.namespace}`} className="run-queue-wait-cluster">
            {c.name} ({c.namespace}) — {QUEUE_CLUSTER_REASON[c.reason] ?? "unavailable"}
          </span>
        ))}
        {onOpenClusters && (
          <button type="button" className="link-button run-queue-wait-cluster" onClick={onOpenClusters}>
            Open Clusters
          </button>
        )}
      </p>
    );
  }

  // A reason this build cannot name is one it cannot word, so the sentence goes.
  return (
    <p className="connector-meta run-node-wait run-queue-wait">
      <span className="run-node-wait-mark" aria-hidden="true">
        ◷
      </span>
      Waiting in Dagweave&apos;s queue{waiting ? ` for ${waiting}` : ""}.{" "}
      {ahead === null ? (
        ""
      ) : ahead === 0 ? (
        "It is next in line. "
      ) : (
        <>
          {onOpenQueued ? (
            <button type="button" className="link-button" onClick={onOpenQueued}>
              {ahead} of your team&apos;s runs
            </button>
          ) : (
            `${ahead} of your team's runs`
          )}{" "}
          {ahead === 1 ? "is" : "are"} ahead of it.{" "}
        </>
      )}
      {wait.reason === "team-ceiling" && wait.unlimited
        ? "This team has no limit on runs at once, so it goes out in a few seconds."
        : ""}
    </p>
  );
}

// NodeWaitLine says why a step is sitting at PENDING. Argo gives us the lock and
// its current holder but never the queue order, so this names who has the lock
// and never claims a position in the queue.
function NodeWaitLine({ node }: { node: RunNode }) {
  const wait = node.wait;
  if (!wait) return null;
  // A pending node's startedAt is when Argo created it, so this is the wait so far.
  const waited = elapsedSpan(node.startedAt, undefined);
  const lock = wait.lock ? (
    <>
      {wait.kind} <span className="run-mono">{wait.lock}</span>
    </>
  ) : null;

  return (
    <span className="connector-meta run-node-wait">
      <span className="run-node-wait-mark" aria-hidden="true">
        ◷
      </span>
      {lock ? <>Waiting on {lock}</> : "No node can take this pod"}
      {waited && <> for {waited}</>}
      {!lock && (
        <>
          . The cluster may be out of CPU or memory, or a node selector or toleration may
          not match any node
        </>
      )}
      {wait.holder && (
        <>
          , held by <span className="run-mono">{wait.holder}</span>
        </>
      )}
    </span>
  );
}

// A container killed by signal N exits 128+N, which is the runtime's convention
// and not a guess about the program, so these three can be named. Nothing else
// can: an application's own 1 or 2 means whatever that application decided, and
// putting a word to it would be inventing one.
const SIGNAL_EXIT: Record<number, { label: string; note: string }> = {
  137: {
    label: "killed (SIGKILL), usually out of memory",
    note: "The process was killed. On Kubernetes that almost always means it ran out of memory, so try a higher memory limit.",
  },
  139: {
    label: "segmentation fault (SIGSEGV)",
    note: "The process crashed on an invalid memory access.",
  },
  143: {
    label: "stopped (SIGTERM)",
    note: "The process was asked to stop and did. Cancelled and timed-out runs end this way.",
  },
};

// The exit code, and only when there is something to learn from it. Absent means
// nobody reported one, which is every DAG and steps group. Zero is a code, but
// the row's ✓ already said it and a line on every step buries the one that failed.
function ExitCodeLine({ node }: { node: RunNode }) {
  if (node.exitCode === undefined || node.exitCode === 0) return null;
  const signal = SIGNAL_EXIT[node.exitCode];
  return (
    <span
      className="connector-meta run-node-exit"
      title={
        signal?.note ??
        "The exit code from this step's program. What it means depends on the program."
      }
    >
      exit <span className="run-mono">{node.exitCode}</span>
      {signal ? ` · ${signal.label}` : ""}
    </span>
  );
}

// One step: its bar on the run's clock, and on click everything else about it:
// the wait reason, the trace link, the message, the resource line
// and the logs, fetched lazily on first expand so the 2s run poll never spams the
// log endpoint. The server decides the log backend: a "pointer" (an artifact
// location) or inline "content". Clicking the step to see what it did is the
// discoverable model; a second list of the same names beside it is not.
function RunStepRow({
  runId,
  node,
  bar,
  open,
  selected,
  onToggle,
  traceHref = null,
  onMeasure,
  local,
  events,
  onRetry,
  retryLockedBy,
  rejected,
}: {
  runId: string;
  node: RunNode;
  bar: TimelineBar | null;
  open: boolean;
  selected: boolean;
  onToggle: () => void;
  traceHref?: string | null;
  onMeasure: (id: string, height: number) => void;
  local?: RunLocal;
  events: boolean;
  onRetry?: () => void;
  retryLockedBy?: string;
  rejected?: boolean;
}) {
  const row = useRef<HTMLLIElement>(null);
  const [result, setResult] = useState<NodeLogResult | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // Default to the step's own "main" container; the rest of the pod is opt-in.
  const [allContainers, setAllContainers] = useState(false);
  // How many times we've auto-re-polled while the server reports "collecting".
  const [retries, setRetries] = useState(0);
  // Only a finished step that ran a pod can be missing its log for good.
  const notHosted = !!result?.notHosted && ["SUCCEEDED", "FAILED", "ERROR"].includes(node.phase) && node.hasPod !== false;
  const [tail, setTail] = useState(LOG_TAIL);

  const load = (all: boolean, lines = tail) => {
    setLoading(true);
    setError(null);
    api
      .getNodeLogs(runId, node.id, { tail: lines, allContainers: all })
      .then((r) => setResult(r))
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLoading(false));
  };

  // The page of lines before what is showing, put in front of it.
  const loadEarlier = () => {
    if (!result?.earlier) return;
    setLoading(true);
    setError(null);
    api
      .getNodeLogs(runId, node.id, { tail: LOG_TAIL_MAX, allContainers, before: result.earlier })
      .then((older) =>
        setResult((cur) =>
          cur && older.kind === "content"
            ? {
                ...cur,
                content: `${older.content ?? ""}\n${cur.content ?? ""}`,
                earlier: older.earlier,
              }
            : cur,
        ),
      )
      .catch((e: unknown) => setError(e instanceof Error ? e.message : String(e)))
      .finally(() => setLoading(false));
  };

  // Logs are fetched the first time the row is open, whoever opened it.
  useEffect(() => {
    if (open && !local && !result && !loading) {
      setRetries(0);
      load(allContainers);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  // A bar can open a step that is far below the fold, so bring it into view.
  useEffect(() => {
    if (selected) row.current?.scrollIntoView({ block: "nearest" });
  }, [selected]);

  // Its own height, because loaded logs grow it long after the list drew it.
  useLayoutEffect(() => {
    onMeasure(node.id, row.current?.getBoundingClientRect().height ?? 0);
  });

  // Past the fast retries a finished step stops looking like it is loading.
  const ended = TERMINAL.includes(node.phase);
  const settled = ended && retries >= LOG_FAST_RETRIES;
  const printedNothing =
    result?.reason === "printed-nothing" && (result.kind === "none" || settled);

  // Auto-retry while the server says logs are still being collected (Vector -> Loki
  // ingest lag). Bounded so a step that never ships logs settles onto the static
  // "collecting" copy instead of polling forever.
  useEffect(() => {
    if (!open || result?.kind !== "collecting" || retries >= LOG_MAX_RETRIES) return;
    if (printedNothing) return;
    const t = window.setTimeout(() => {
      setRetries((n) => n + 1);
      load(allContainers);
    }, retryDelay(retries));
    return () => window.clearTimeout(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, result, retries]);

  // An open row on a running step keeps its log current, one read every LOG_LIVE_MS.
  const running = node.phase === "RUNNING";
  useEffect(() => {
    if (!open || local || !running || result?.kind === "collecting") return;
    const t = window.setInterval(() => load(allContainers), LOG_LIVE_MS);
    return () => window.clearInterval(t);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, local, running, allContainers, result?.kind]);

  // The moment it ends, one more read picks up its last lines without waiting for the next tick.
  useEffect(() => {
    if (!open || local || !ended || !result) return;
    setRetries(0);
    load(allContainers);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ended]);

  const toggleContainers = () => {
    const next = !allContainers;
    setAllContainers(next);
    setRetries(0);
    load(next);
  };

  const name = node.name || node.id;
  const waited = bar ? podWaitSentence(bar) : "";
  const title = bar
    ? `${name} · ${fmtSpan(bar.durationMs / 1000)}${waited ? ` · ${waited}` : ""}${
        bar.split ? `, then ran for ${fmtSpan(bar.split.workMs / 1000)}` : ""
      }${bar.running ? ", still going" : ""}${
        bar.work ? ` · ${workNotes(bar.work).join(", ")}` : ""
      }`
    : `${name} · no timing reported`;

  return (
    <li
      className={`run-node-row${selected ? " selected" : ""}`}
      ref={row}
      data-row-id={node.id}
    >
      <button
        type="button"
        className={`rtl-row${selected ? " selected" : ""}`}
        onClick={onToggle}
        aria-expanded={open}
        title={title}
      >
        <span className={`run-node-caret${open ? " open" : ""}`} aria-hidden="true">
          ›
        </span>
        {/* Shape says the phase, colour sharpens it, and the word still reads aloud. */}
        <span className={`phase-mark phase-mark-${node.phase}`}>
          <span aria-hidden="true">{PHASE_MARK[node.phase]}</span>
          <span className="sr-only">{awaitsApproval(node) ? (rejected ? "Rejected" : "Waiting for approval") : phaseWord(node.phase)}</span>
        </span>
        <span className="rtl-name">{name}</span>
        <span className="rtl-track">
          {bar && (
            <span
              className={`rtl-bar phase-${bar.phase}${bar.running ? " rtl-open" : ""}`}
              style={{ left: `${bar.offsetPct}%`, width: `${bar.widthPct}%` }}
            >
              {bar.split && (
                <span className="rtl-queue" style={{ width: `${bar.split.queuePct}%` }} />
              )}
              {/* Nothing is drawn for the rest: bare bar is time no span accounted for. */}
              {bar.work?.parts.map((p) => (
                <span
                  key={p.kind}
                  className={`rtl-part rtl-part-${p.kind}${p.ms === 0 ? " zero" : ""}`}
                  style={{ left: `${p.offsetPct}%`, width: `${p.widthPct}%` }}
                />
              ))}
            </span>
          )}
        </span>
        <span className="rtl-dur run-mono">
          {bar ? fmtSpan(bar.durationMs / 1000) : "—"}
        </span>
        <span
          className={`rtl-queue-note${bar?.queue === "noPod" ? " no-pod" : ""}`}
          title={
            bar?.queue === "noPod"
              ? "This step has no pod of its own, so there was nothing to wait for. Step groups, retries and cached results work this way."
              : undefined
          }
        >
          {bar ? podWaitCell(bar) : "no timing reported"}
        </span>
      </button>
      {/* Under a closed row, only what says the step is not fine: the chart's ticks
          run through this band and a line on every row would saw them apart. */}
      <div className="rtl-detail">
        <NodeWaitLine node={node} />
        <ExitCodeLine node={node} />
        {node.message && <span className="connector-meta run-node-msg">{node.message}</span>}
        {open && bar && podWaitParts(bar).length > 0 && (
          <span className="connector-meta rtl-work-legend rtl-wait-legend">
            <span className="rtl-work-item">Pod wait {fmtWait(bar.split?.queueMs ?? 0)}</span>
            {podWaitParts(bar).map((p) => (
              <span key={p.label} className="rtl-work-item">
                {p.label} {fmtWait(p.ms)}
              </span>
            ))}
          </span>
        )}
        {open && bar?.work && <WorkLegend work={bar.work} />}
        {open && traceHref && (
          <a className="run-node-trace" href={traceHref} target="_blank" rel="noreferrer">
            View trace
          </a>
        )}
        {open && formatNodeResources(node.resources) && (
          <span className="connector-meta run-node-msg">
            {formatNodeResources(node.resources)}
            {(() => {
              const flag = resourceFlag(node);
              return flag ? (
                <span className={`res-flag res-flag-${flag.kind}`} title={flag.title}>
                  {flag.label}
                </span>
              ) : null;
            })()}
          </span>
        )}
        {open && <RightSize node={node} />}
        {open && <StepExtras runId={runId} nodeId={node.id} events={events} onRetry={onRetry} lockedBy={retryLockedBy} />}
        {open && local && <LocalRunLogs runId={runId} nodeId={node.id} local={local} />}
        {open && (node.type === "Suspend" || !node.phase) && (
          <span className="connector-meta run-node-msg">
            {node.phase ? "This step has no log." : "This step was skipped, so it has no log."}
          </span>
        )}
        {open && !local && node.type !== "Suspend" && !!node.phase && (
          <div className="run-node-logs">
            {loading && !result && <span className="connector-meta">Loading logs…</span>}
            {error && <span className="connector-meta">{error}</span>}
            {result?.kind === "content" && (
              <>
                <div className="run-log-toolbar">
                  <button className="run-log-toggle" onClick={toggleContainers} disabled={loading}>
                    {allContainers ? "Main container only" : "Show all containers"}
                  </button>
                  <a
                    className="run-log-toggle"
                    href={api.nodeLogDownloadUrl(runId, node.id, allContainers)}
                    download
                  >
                    Download full log
                  </a>
                </div>
                {(result.earlier || logLineCount(result.content ?? "") >= tail) && (
                  <p className="connector-meta run-log-cut" data-testid="run-log-cut">
                    Showing the last {logLineCount(result.content ?? "").toLocaleString()} lines, not the whole
                    log.
                    {tail < LOG_TAIL_MAX ? (
                      <>
                        {" "}
                        <button
                          className="run-log-toggle"
                          onClick={() => {
                            setTail(LOG_TAIL_MAX);
                            load(allContainers, LOG_TAIL_MAX);
                          }}
                          disabled={loading}
                        >
                          Load up to {LOG_TAIL_MAX.toLocaleString()} lines
                        </button>
                      </>
                    ) : result.earlier && logLineCount(result.content ?? "") < LOG_VIEW_MAX ? (
                      <>
                        {" "}
                        <button className="run-log-toggle" onClick={loadEarlier} disabled={loading}>
                          Load earlier lines
                        </button>
                      </>
                    ) : null}
                  </p>
                )}
                <LogContent text={result.content ?? ""} />
              </>
            )}
            {result?.kind === "pointer" && (
              <span className="connector-meta run-mono">Logs stored at {result.location}</span>
            )}
            {notHosted && (
              <p className="connector-meta run-node-not-hosted">
                {result.message}{" "}
                <a href={HOSTED_LOGS_DOCS} target="_blank" rel="noreferrer">
                  How to send step logs to your Dagweave server
                </a>
              </p>
            )}
            {printedNothing && (
              <div className="run-node-collecting-box run-node-printed-nothing">
                <span className="connector-meta">This step printed nothing.</span>
                <button className="run-log-toggle" onClick={toggleContainers} disabled={loading}>
                  Show all containers
                </button>
              </div>
            )}
            {result?.kind === "collecting" && !notHosted && !printedNothing && (
              <div className="run-node-collecting-box">
                <span
                  className={`connector-meta${
                    retries < LOG_MAX_RETRIES && !settled ? " run-node-collecting" : ""
                  }`}
                >
                  {retries < LOG_MAX_RETRIES && !settled ? "Loading logs…" : "No logs yet."}
                </span>
                <button
                  className="run-log-toggle"
                  onClick={() => {
                    setRetries(0);
                    load(allContainers);
                  }}
                  disabled={loading}
                  title="Fetch this step's logs again now"
                >
                  Refresh logs
                </button>
              </div>
            )}
            {(result?.kind === "expired" ||
              (result?.kind === "none" && !result.notHosted && !printedNothing) ||
              result?.kind === "offline") && (
              <span className="connector-meta">{result.message}</span>
            )}
            {!loading && !error && !result && (
              <span className="connector-meta">No logs for this step.</span>
            )}
          </div>
        )}
      </div>
    </li>
  );
}

// LogContent renders raw log text line-by-line with light colouring so a wall of
// output is scannable: error/warn lines stand out, and the argoexec wrapper's own
// structured "level=info" / "time=" chatter is dimmed so the step's real output
// reads as the foreground. Lines are plain React text nodes (escaped), never
// dangerouslySetInnerHTML.
function LogContent({ text }: { text: string }) {
  const lines = text.replace(/\n+$/, "").split("\n");
  return (
    <pre className="run-log-content">
      {lines.map((line, i) => (
        <div key={i} className={`log-line${logLineClass(line)}`}>
          {line || " "}
        </div>
      ))}
    </pre>
  );
}

function logLineCount(text: string): number {
  return text ? text.replace(/\n+$/, "").split("\n").length : 0;
}

// logLineClass keys off the logfmt level the argoexec executor emits. Error/warn
// colour; info/debug + a leading "time=" timestamp dim (executor chatter); a plain
// line (the step's own stdout) keeps the default colour so it reads as foreground.
function logLineClass(line: string): string {
  if (/\blevel=(error|fatal|panic)\b/i.test(line)) return " log-error";
  if (/\blevel=(warn|warning)\b/i.test(line)) return " log-warn";
  if (/\blevel=(info|debug)\b/i.test(line) || /^time=/.test(line)) return " log-meta";
  return "";
}
