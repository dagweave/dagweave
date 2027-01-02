"use client";

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type KeyboardEvent as ReactKeyboardEvent,
  type MouseEvent as ReactMouseEvent,
  type ReactNode,
  type RefObject,
} from "react";
import type { AuthUser } from "./api";
import type { ConnectorStatus } from "./types";
import { Logo } from "./Logo";
import { TeamChip, TeamMenuSection, type TeamsState } from "./TeamMenu";
import { useNarrow } from "./useNarrow";
import { routePath } from "./route";
import { timeAgo } from "./timeAgo";
import { useLastFailedRun } from "./useLastFailedRun";
import { useCan, VIEW_ONLY_NOTE } from "./useCan";
import { ViewOnlyNote } from "./ViewOnlyNote";
import type { ThemeMode } from "./useTheme";

// The autosave indicator shown beside the workflow name.
// blocked is the email-verification cap: nothing failed, but the canvas is not being saved.
export type SaveState = "idle" | "saving" | "saved" | "error" | "blocked";

// The contextual actions the primary CTA + its caret offer. Which one is primary
// depends on the canvas kind (Deploy schedule for a CronWorkflow, else Run); the
// rest live under the caret so nothing is lost.
type ActionKey = "git" | "run" | "deploy";

const RUN_ONCE = "Run it once now. The schedule is not changed.";

type EditorBarProps = {
  // Set while a run page covers the editor.
  inert?: boolean;
  name: string;
  onNameChange: (name: string) => void;
  // Someone who may look but not change this workflow: no rename, no edit actions in the menu.
  viewOnly?: boolean;
  // May run the open workflow, which a view-only reader with a Can run share may.
  mayRun?: boolean;
  // Autosave replaces the old Save button; this drives the "Saving… / Saved"
  // text beside the name.
  saveState: SaveState;
  onRetrySave: () => void;
  // Absent when nothing is open.
  onCloseWorkflow: () => void;
  onOpenRun: (id: string) => void;
  // The saved workflow on the canvas, for its last run.
  workflowId: string | null;
  // Publish the current canvas as a named, reusable WorkflowTemplate.
  onPublishTemplate: () => void;

  // The one contextual primary action (+ its caret alternatives).
  onGetYaml: () => void;
  onSyncToGit: () => void;
  onRun: () => void;
  // The line under the bar saying what starts the workflow.
  startsLine?: ReactNode;
  // The screen shows a not-found card: no workflow to run or test, so neither is offered.
  hideRun?: boolean;
  // The caller's own machines running Dagweave Local. One that isn't listening
  // is listed and can't be picked.
  machines: { id: string; name: string; online: boolean }[];
  onRunOnMachine: (id: string) => void;
  // Why a run on a machine can't start; machines are unmetered, so it is never a quota.
  machineRunBlockedReason: string | null;
  // Open the "test with sample data" drawer: run the workflow on a pasted sample as
  // a clearly-labelled test run. Sits beside Run.
  onTest: () => void;
  // Deploy the current CronWorkflow document to a cluster (only meaningful when
  // isCron); becomes the primary CTA in place of Run for a CronWorkflow canvas.
  onDeploySchedule: () => void;
  // Run or Deploy schedule has been pressed and is still on its way.
  placing: string | null;
  // Where this CronWorkflow is deployed, in words, or null when it isn't.
  deployedTo: string | null;
  onRemoveSchedule: () => void;
  isCron: boolean;
  canPublish: boolean;
  canRun: boolean;
  // When Run/Test are disabled, the human reason to show on them (accessible
  // title + aria-label), so a disabled button never sits there unexplained.
  // null when the workflow is runnable.
  runBlockedReason: string | null;
  // A validity problem (compile error / missing required field) that Run doesn't
  // disable (clicking still surfaces the banner) but should explain on hover so
  // the accent CTA isn't silently lying about being ready. null when the workflow
  // is valid.
  runInvalidReason: string | null;

  // Settings gear.
  onWorkflowSettingsClick: () => void;
  // Opens the same runs view, cut to the workflow on the canvas.
  onWorkflowRunsClick: () => void;
  onWorkflowTriggersClick: () => void;
  // Who changed this workflow, and when.
  // Absent for someone who may not read the audit log, which History is.
  onWorkflowHistoryClick?: () => void;
  // Absent for someone who may not change the workflow.
  onShareClick?: () => void;
  // A canvas that has never autosaved has no id, so there are no runs to ask for.
  hasSavedWorkflow: boolean;

  status: string | null;
  // The Git chip and the sentence that stands in for the autosave label beside the name.
  gitChip?: ReactNode;
  gitStatusText?: string | null;
  onDismissStatus: () => void;
  // The whole message when `status` shows a shortened one.
  statusTitle?: string | null;
};

// Why the scoped half is off before the first autosave.
const UNSAVED_RUNS = "This workflow hasn't been saved yet, so it has no runs";

const ACTION_LABEL: Record<ActionKey, string> = {
  git: "Push to Git",
  run: "Run",
  deploy: "Deploy schedule",
};

export function EditorBar({
  inert,
  name,
  onNameChange,
  viewOnly,
  mayRun,
  saveState,
  onRetrySave,
  onCloseWorkflow,
  onOpenRun,
  workflowId,
  onPublishTemplate,
  onGetYaml,
  onSyncToGit,
  onRun,
  startsLine,
  hideRun,
  machines,
  onRunOnMachine,
  machineRunBlockedReason,
  onTest,
  onDeploySchedule,
  placing,
  deployedTo,
  onRemoveSchedule,
  isCron,
  canPublish,
  canRun,
  runBlockedReason,
  runInvalidReason,
  onWorkflowSettingsClick,
  onWorkflowRunsClick,
  onWorkflowTriggersClick,
  onWorkflowHistoryClick,
  onShareClick,
  hasSavedWorkflow,
  status,
  gitChip,
  gitStatusText,
  onDismissStatus,
  statusTitle,
}: EditorBarProps) {
  // Only one dropdown is open at a time.
  const [open, setOpen] = useState<"act" | "cta" | null>(null);
  const barRef = useRef<HTMLDivElement>(null);

  const close = useCallback(() => setOpen(null), []);

  // Run and Test (or Deploy schedule) stay focusable while blocked and say why in a
  // popover, so a keyboard or a finger gets the reason a title only gave a mouse.
  const gated = !canRun;
  const gateReason = gated ? runBlockedReason : null;
  const [overGate, setOverGate] = useState(false);
  const [overPop, setOverPop] = useState(false);
  const [focusGate, setFocusGate] = useState(false);
  const [tapped, setTapped] = useState(false);
  const [dismissed, setDismissed] = useState(false);
  const [announce, setAnnounce] = useState("");
  const leaveTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  const gateShown = !!gateReason && !dismissed && (overGate || overPop || focusGate || tapped);
  const gateEnter = () => {
    clearTimeout(leaveTimer.current);
    setDismissed(false);
    setOverGate(true);
  };
  // A short grace so the pointer can cross the gap between the button and the popover.
  const gateLeave = () => {
    clearTimeout(leaveTimer.current);
    leaveTimer.current = setTimeout(() => {
      setOverGate(false);
      setOverPop(false);
    }, 200);
  };
  const gateFocus = () => {
    setDismissed(false);
    setFocusGate(true);
  };
  const gateActivate = () => {
    if (!gateReason) return;
    setDismissed(false);
    setTapped(true);
    // Cleared first so a repeat press is announced again.
    setAnnounce("");
    setTimeout(() => setAnnounce(gateReason), 50);
  };
  const gateProps = (fire: () => void) =>
    gated
      ? {
          "aria-disabled": true as const,
          "aria-describedby": gateReason ? "run-gate-reason" : undefined,
          onClick: gateActivate,
          onPointerEnter: gateEnter,
          onPointerLeave: gateLeave,
          onFocus: gateFocus,
          onBlur: () => setFocusGate(false),
        }
      : { onClick: fire };

  // Escape and a tap elsewhere dismiss it; a menu opening takes its place.
  useEffect(() => {
    if (!gateShown) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setDismissed(true);
    const onDown = (e: PointerEvent) => {
      const t = e.target as Element | null;
      if (t?.closest(".tb-test, .tb-cta-main, #run-gate-reason")) return;
      setDismissed(true);
      setTapped(false);
    };
    document.addEventListener("keydown", onKey);
    document.addEventListener("pointerdown", onDown);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.removeEventListener("pointerdown", onDown);
    };
  }, [gateShown]);
  useEffect(() => {
    if (open) setDismissed(true);
  }, [open]);
  useEffect(() => {
    if (!gated) {
      setTapped(false);
      setAnnounce("");
    }
  }, [gated]);

  // Close any open dropdown on an outside click or Escape.
  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (barRef.current && !barRef.current.contains(e.target as Node)) close();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      barRef.current?.querySelector<HTMLElement>('[aria-expanded="true"]')?.focus();
      close();
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, close]);

  useMenuFocus(barRef, open);

  const run = (fn: () => void) => {
    close();
    fn();
  };

  // reason is the sentence a disabled action owes the reader; the actions menu prints it.
  const action: Record<
    ActionKey,
    { fire: () => void; disabled: boolean; reason: string | null }
  > = {
    git: {
      fire: onSyncToGit,
      disabled: !canPublish,
      reason: canPublish ? null : "Push to Git needs a saved workflow. This one saves itself once it has a step.",
    },
    run: { fire: onRun, disabled: !canRun, reason: runBlockedReason },
    deploy: { fire: onDeploySchedule, disabled: !canRun, reason: runBlockedReason },
  };
  // Run is the app's core verb, so it is the one visible primary action. A CronWorkflow
  // canvas has no one-shot run: its verb is Deploy schedule, which becomes primary while
  // Run, one run now, sits beside it. With no connector enrolled either button opens
  // the "connect your cluster" just-in-time nudge.
  const primary: ActionKey = isCron ? "deploy" : "run";

  const lastRun = useLastFailedRun(workflowId);

  const saveLabel = gitStatusText
    ? gitStatusText
    : saveState === "saving"
      ? "Saving…"
      : saveState === "saved"
        ? "Saved"
        : saveState === "error"
          ? "Save failed"
          : saveState === "blocked"
            ? "Unsaved changes"
            : "";

  return (
    <>
    <div className="editorbar" ref={barRef} inert={inert}>
      <span className="tb-name">
        <nav className="tb-crumbs" aria-label="Breadcrumb">
          <button type="button" className="link-button tb-crumb" onClick={onCloseWorkflow}>
            Workflows
          </button>
          <span className="tb-crumb-sep" aria-hidden="true">
            /
          </span>
          <input
            className="name-input"
            title={name}
            value={name}
            placeholder="Workflow name"
            aria-label="Workflow name"
            readOnly={viewOnly}
            onChange={(e) => onNameChange(e.target.value)}
          />
        </nav>
        {saveLabel && (
          <span
            className={`tb-save tb-save-${gitStatusText ? "saved tb-save-git" : saveState}`}
            aria-live="polite"
            title={
              gitStatusText
                ? gitStatusText
                : saveState === "blocked"
                ? "Verify your email to keep saving. Until then you can save one workflow of up to ten steps."
                : undefined
            }
          >
            <span className="tb-save-dot" />
            {saveLabel}
            {saveState === "error" && !gitStatusText && (
              <button type="button" className="link-button" onClick={onRetrySave}>
                Retry
              </button>
            )}
          </span>
        )}
      </span>

      {gitChip}

      {lastRun && (
        <button
          type="button"
          className="link-button tb-lastrun"
          title={`Run ${lastRun.id.slice(0, 8)}, failed ${timeAgo(lastRun.at)}`}
          onClick={() => onOpenRun(lastRun.id)}
        >
          Last run failed {timeAgo(lastRun.at)}
        </button>
      )}

      <span className="tb-menu">
        <button
          type="button"
          className="tb-icon-btn"
          aria-label="Workflow actions"
          aria-haspopup="menu"
          aria-expanded={open === "act"}
          onClick={() => setOpen(open === "act" ? null : "act")}
        >
          <MoreGlyph />
        </button>
        {open === "act" && (
          <div className="tb-dropdown" role="menu" onKeyDown={menuKeys}>
            <button role="menuitem" onClick={() => run(onWorkflowSettingsClick)}>
              Workflow settings
            </button>
            {/* The open canvas's own runs. */}
            <button role="menuitem" onClick={() => run(onWorkflowRunsClick)} disabled={!hasSavedWorkflow}>
              Runs for this workflow
            </button>
            {hasSavedWorkflow && (
              <button role="menuitem" onClick={() => run(onWorkflowTriggersClick)}>
                Triggers for this workflow
              </button>
            )}
            {onWorkflowHistoryClick && (
              <button role="menuitem" onClick={() => run(onWorkflowHistoryClick)} disabled={!hasSavedWorkflow}>
                History
              </button>
            )}
            {onShareClick && (
              <button role="menuitem" onClick={() => run(onShareClick)} disabled={!hasSavedWorkflow}>
                Share
              </button>
            )}
            {!hasSavedWorkflow && (
              <p className="tb-dropdown-why">
                {UNSAVED_RUNS}
                {onShareClick ? " and can't be shared yet." : "."}
              </p>
            )}
            {!viewOnly && (
              <button role="menuitem" onClick={() => run(onPublishTemplate)}>
                Publish as WorkflowTemplate
              </button>
            )}
            <div className="tb-dropdown-sep" />
            {isCron && deployedTo && (
              <>
                <p className="tb-dropdown-why tb-deployed">Deployed to {deployedTo}</p>
                {!viewOnly && (
                  <button role="menuitem" onClick={() => run(onRemoveSchedule)}>
                    Remove schedule
                  </button>
                )}
              </>
            )}
            {/* A schedule needs a cluster that is always on, so a CronWorkflow offers no laptop. */}
            {!isCron &&
              machines.map((m) => (
                <button
                  key={m.id}
                  role="menuitem"
                  onClick={() => run(() => onRunOnMachine(m.id))}
                  disabled={!m.online || machineRunBlockedReason !== null}
                >
                  On {m.name}
                  {!m.online && <span className="tb-machine-offline"> offline</span>}
                </button>
              ))}
            {!isCron &&
              machines.length > 0 &&
              (machineRunBlockedReason ? (
                <p className="tb-dropdown-why">{machineRunBlockedReason}</p>
              ) : (
                machines.some((m) => !m.online) && (
                  <p className="tb-dropdown-why">Run dagweave listen on a machine to bring it online.</p>
                )
              ))}
            {!viewOnly && (
              <button
                role="menuitem"
                onClick={() => !action.git.disabled && run(action.git.fire)}
                aria-disabled={action.git.disabled || undefined}
                className={action.git.disabled ? "is-disabled" : undefined}
              >
                Push to Git
              </button>
            )}
            {!viewOnly && action.git.disabled && action.git.reason && (
              <p className="tb-dropdown-why">{action.git.reason}</p>
            )}
          </div>
        )}
      </span>

      <span className="topbar-spacer" />
      {status && (
        <span className="status" role="status">
          <span className="status-text" title={statusTitle ?? status}>
            {status}
          </span>
          <button
            type="button"
            className="status-dismiss"
            aria-label="Dismiss message"
            onClick={onDismissStatus}
          >
            ×
          </button>
        </span>
      )}

      {/* Test with sample data: a secondary action beside Run on
          a one-shot workflow. A CronWorkflow's verb is Deploy schedule, not a sample
          test, so it is hidden there. */}
      {!isCron && !hideRun && (
        <button className="tb-test" {...gateProps(onTest)}>
          Test
        </button>
      )}

      <button type="button" className="tb-yaml" onClick={onGetYaml}>
        YAML
      </button>

      {/* One run now, beside Deploy schedule. */}
      {isCron && !hideRun && (
        <button
          className="tb-test tb-run"
          title={gated ? undefined : RUN_ONCE}
          aria-description={RUN_ONCE}
          {...gateProps(onRun)}
        >
          Run
        </button>
      )}

      {!hideRun && (
        <button
          className={
            "tb-cta-main primary" +
            // An invalid (but not gate-disabled) workflow keeps Run clickable (the
            // click surfaces the "what's broken" banner) but drops the confident
            // accent fill so the button doesn't read as "ready" when it isn't.
            (runInvalidReason && !action[primary].disabled ? " invalid" : "")
          }
          {...gateProps(() => run(action[primary].fire))}
          aria-busy={placing ? true : undefined}
          // A blocked Run/Deploy says why in the popover. An invalid-but-enabled
          // Run explains itself on hover.
          title={action[primary].disabled ? undefined : (runInvalidReason ?? undefined)}
        >
          {placing ?? ACTION_LABEL[primary]}
        </button>
      )}

      {gateReason && (
        <>
          <div
            id="run-gate-reason"
            className={"run-gate-reason" + (gateShown ? " shown" : "")}
            onPointerEnter={() => {
              clearTimeout(leaveTimer.current);
              setOverPop(true);
            }}
            onPointerLeave={gateLeave}
          >
            {gateReason}
          </div>
          <span id="run-gate-live" className="sr-only" aria-live="polite">
            {announce}
          </span>
        </>
      )}
    </div>
    {viewOnly && <ViewOnlyNote viewOnly canRun={mayRun} />}
    {startsLine}
    </>
  );
}

function CaretGlyph() {
  return (
    <svg width="12" height="12" viewBox="0 0 12 12" fill="none" aria-hidden="true">
      <path
        d="M3 4.5 6 7.5 9 4.5"
        stroke="currentColor"
        strokeWidth="1.5"
        strokeLinecap="round"
        strokeLinejoin="round"
      />
    </svg>
  );
}

// A clock face with a counter-clockwise arrow, the conventional "history" mark,
// for the Runs button.
export function HistoryGlyph({ size = 15 }: { size?: number }) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 3v5h5" />
      <path d="M3.05 13A9 9 0 1 0 6 5.3L3 8" />
      <path d="M12 7v5l3 2" />
    </svg>
  );
}

// Arrow keys, Home and End walk a menu's items; Tab leaves it (and the outside-click effect closes it).
function menuKeys(e: ReactKeyboardEvent<HTMLElement>) {
  const items = Array.from(
    e.currentTarget.querySelectorAll<HTMLElement>('[role^="menuitem"]:not(:disabled)'),
  );
  const at = items.indexOf(document.activeElement as HTMLElement);
  let to = -1;
  if (e.key === "ArrowDown") to = (at + 1) % items.length;
  else if (e.key === "ArrowUp") to = (at <= 0 ? items.length : at) - 1;
  else if (e.key === "Home") to = 0;
  else if (e.key === "End") to = items.length - 1;
  if (to < 0 || items.length === 0) return;
  e.preventDefault();
  items[to].focus();
}

// A menu that opens lands focus on its first item, so the keyboard that opened it can walk it.
function useMenuFocus(bar: RefObject<HTMLElement | null>, open: string | null) {
  useEffect(() => {
    if (!open) return;
    bar.current?.querySelector<HTMLElement>('.tb-dropdown [role^="menuitem"]:not(:disabled)')?.focus();
  }, [bar, open]);
}

// Opens a page link in the app, but leaves a new-tab click to the browser.
function appLink(go: () => void) {
  return (e: ReactMouseEvent<HTMLAnchorElement>) => {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    go();
  };
}

type TopBarProps = {
  // The page that is up, so its tab says so.
  page: "workflows" | "runs" | "triggers" | null;
  onNew: () => void;
  onWorkflowsClick: () => void;
  onImportClick: () => void;
  onTemplatesClick: () => void;
  onLibraryClick: () => void;
  onRunsClick: () => void;
  onTriggersClick: () => void;
  // Opens Runs on its Failed filter: the list the badge counted.
  onFailedRunsClick: () => void;
  runsFailedCount: number;
  runsApprovalCount?: number;
  onApprovalRunsClick?: () => void;
  // The window the count is over, in the Runs screen's own words.
  runsFailedWindow: string;
  // Opens the ranked cluster picker: first choice, second, third.
  onRankClusters: () => void;
  // The cluster runs go to first: its name, "Choose a cluster", or "Connect a cluster" when there is none.
  runWhere: string | null;
  // The clusters the chip's popover switches between, and the one runs go to first.
  clusters: { id: string; name: string; status: ConnectorStatus; unresponsive?: boolean }[];
  activeClusterId: string | null;
  onPickCluster: (id: string) => void;
  onConnectorsClick: () => void;
  onSettingsClick: () => void;
  // With no cluster at all the chip goes straight to connecting one.
  onConnectCluster: () => void;
  themeMode: ThemeMode;
  onThemeChange: (mode: ThemeMode) => void;
  // Present only when auth is enabled and signed in; null when auth is off.
  user: AuthUser | null;
  onLogout: () => void;
  // The caller's teams, for the chip (desktop) and the avatar menu section (phone). Absent when there is nothing to show.
  teams?: { state: TeamsState; reload: () => void };
};

const THEMES: { value: ThemeMode; label: string }[] = [
  { value: "light", label: "Light theme" },
  { value: "dark", label: "Dark theme" },
  { value: "system", label: "System theme" },
];

// The header every page shares: three tabs, the New workflow menu, the cluster chip and the
// account menu. Nothing in it belongs to one workflow; the editor's own controls are EditorBar.
export function TopBar({
  page,
  onNew,
  onWorkflowsClick,
  onImportClick,
  onTemplatesClick,
  onLibraryClick,
  onRunsClick,
  onTriggersClick,
  onFailedRunsClick,
  runsFailedCount,
  runsApprovalCount = 0,
  onApprovalRunsClick,
  runsFailedWindow,
  onRankClusters,
  runWhere,
  clusters,
  activeClusterId,
  onPickCluster,
  onConnectorsClick,
  onSettingsClick,
  onConnectCluster,
  themeMode,
  onThemeChange,
  user,
  onLogout,
  teams,
}: TopBarProps) {
  const [open, setOpen] = useState<"new" | "cluster" | "account" | "team" | null>(null);
  const narrow = useNarrow();
  const { can } = useCan();
  const teamState = teams?.state;
  const activeTeam = teamState?.status === "ready" ? teamState.teams.find((t) => t.id === teamState.activeTeamId) : undefined;
  const barRef = useRef<HTMLElement>(null);
  const close = useCallback(() => setOpen(null), []);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (barRef.current && !barRef.current.contains(e.target as Node)) close();
    };
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape") return;
      barRef.current?.querySelector<HTMLElement>('[aria-expanded="true"]')?.focus();
      close();
    };
    document.addEventListener("mousedown", onDown);
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      document.removeEventListener("keydown", onKey);
    };
  }, [open, close]);
  useMenuFocus(barRef, open);

  const run = (fn: () => void) => {
    close();
    fn();
  };
  const active = clusters.find((c) => c.id === activeClusterId);
  const noCluster = clusters.length === 0;
  // With one cluster that is not online, a run waits for that one even before an order picks it.
  const target = active ?? (clusters.length === 1 && (clusters[0].status !== "online" || clusters[0].unresponsive) ? clusters[0] : undefined);
  const noneOnline = !noCluster && !clusters.some((c) => c.status === "online");
  const silent = target?.status === "online" && target.unresponsive ? target : undefined;
  const health = silent ? "unresponsive" : (target?.status ?? (noneOnline ? (clusters.some((c) => c.status === "offline") ? "offline" : "pending") : "none"));
  const whereWords = noCluster
    ? "Connect a cluster"
    : silent
      ? `! ${silent.name} not responding`
      : target?.status === "pending"
      ? `Waiting for ${target.name}`
      : target?.status === "offline"
        ? `Offline: ${target.name}`
        : !target && noneOnline
          ? "No cluster online"
          : (runWhere ?? "Choose a cluster");
  const failedLabel = runsFailedCount + (runsFailedCount === 1 ? " failed run" : " failed runs") + " in the last " + runsFailedWindow;

  return (
    <header className="topbar" ref={barRef}>
      <span className="brand">
        <Logo className="brand-logo" />
        dagweave
      </span>

      <nav className="tb-nav" aria-label="Main">
        <a
          className="tb-tab tb-workflows"
          href={routePath({ page: "workflows" })}
          aria-current={page === "workflows" ? "page" : undefined}
          onClick={appLink(onWorkflowsClick)}
        >
          Workflows
        </a>
        {/* Runs and its failure count are two links in one box: the count opens the Failed filter. */}
        <span className="tb-runs-group">
          <a
            className="tb-tab tb-runs"
            href={routePath({ page: "runs" })}
            aria-current={page === "runs" ? "page" : undefined}
            onClick={appLink(onRunsClick)}
            title={
              runsFailedCount > 0
                ? "Run history and logs. " + runsFailedCount + " failed in the last " + runsFailedWindow
                : "Run history and logs"
            }
          >
            Runs
          </a>
          {/* The badge clamps at 99+, so its label carries the count the screen shows. */}
          {runsFailedCount > 0 && (
            <a
              className="tb-runs-badge"
              href={routePath({ page: "runs", phase: "failed" })}
              onClick={appLink(onFailedRunsClick)}
              aria-label={failedLabel}
              title="Show the failed runs"
            >
              <span className="tb-runs-badge-pill">{runsFailedCount > 99 ? "99+" : runsFailedCount}</span>
            </a>
          )}
        </span>
        {runsApprovalCount > 0 && (
          <a
            className="tb-approval-pill"
            href={routePath({ page: "runs", phase: "approval" })}
            onClick={appLink(() => onApprovalRunsClick?.())}
            aria-label={runsApprovalCount + " waiting for approval"}
            title="Show the runs that need approval"
          >
            <span className="tb-approval-full">{runsApprovalCount > 99 ? "99+" : runsApprovalCount} need approval</span>
            <span className="tb-approval-compact" aria-hidden="true">
              {runsApprovalCount > 9 ? "9+" : runsApprovalCount} waiting
            </span>
          </a>
        )}
        <a
          className="tb-tab tb-triggers"
          href={routePath({ page: "triggers" })}
          aria-current={page === "triggers" ? "page" : undefined}
          onClick={appLink(onTriggersClick)}
        >
          Triggers
        </a>
      </nav>

      <span className="tb-menu tb-new-menu">
        <button
          type="button"
          className="tb-new"
          aria-haspopup="menu"
          aria-expanded={open === "new"}
          aria-disabled={can.create ? undefined : true}
          title={can.create ? undefined : VIEW_ONLY_NOTE}
          onClick={() => {
            if (can.create) setOpen(open === "new" ? null : "new");
          }}
        >
          New workflow
          <CaretGlyph />
        </button>
        {open === "new" && (
          <div className="tb-dropdown" role="menu" onKeyDown={menuKeys}>
            {!narrow && (
              <button role="menuitem" onClick={() => run(onNew)}>
                Blank workflow
              </button>
            )}
            <button role="menuitem" onClick={() => run(onImportClick)}>
              Import
            </button>
            <button role="menuitem" onClick={() => run(onTemplatesClick)}>
              WorkflowTemplates
            </button>
            <button role="menuitem" onClick={() => run(onLibraryClick)}>
              Start from an example
            </button>
          </div>
        )}
      </span>

      <span className="topbar-spacer" />

      <span className="tb-menu">
        {/* On a narrow bar the name drops out of the box and the dot stays, so the label carries both. */}
        <button
          type="button"
          className="tb-where"
          title={silent ? `${silent.name} isn't responding` : "Where this runs"}
          aria-label={silent ? `${silent.name} isn't responding` : noCluster ? whereWords : `Where this runs: ${whereWords}${health === "online" ? ", online" : ""}`}
          aria-haspopup={noCluster ? undefined : "menu"}
          aria-expanded={noCluster ? undefined : open === "cluster"}
          data-none={noCluster || undefined}
          onClick={() => (noCluster ? run(onConnectCluster) : setOpen(open === "cluster" ? null : "cluster"))}
        >
          <span className="tb-dot" data-health={health} aria-hidden="true" />
          <span className="tb-where-name">{whereWords}</span>
        </button>
        {open === "cluster" && (
          <div className="tb-dropdown tb-dropdown-right" role="menu" onKeyDown={menuKeys}>
            {clusters.map((c) => (
              <button
                key={c.id}
                role="menuitemradio"
                aria-checked={c.id === activeClusterId}
                title={c.unresponsive ? "not responding" : c.status}
                onClick={() => run(() => onPickCluster(c.id))}
              >
                <span className="tb-dot" data-health={c.unresponsive ? "unresponsive" : c.status} aria-hidden="true" />
                {c.name}{" "}
                {(c.status !== "online" || c.unresponsive) && (
                  <small className="tb-where-state">{c.unresponsive ? "not responding" : c.status === "offline" ? "offline" : "waiting"}</small>
                )}
              </button>
            ))}
            {clusters.length > 0 && <div className="tb-dropdown-sep" role="separator" />}
            <button role="menuitem" onClick={() => run(onRankClusters)}>
              Run order
            </button>
            <button role="menuitem" onClick={() => run(onConnectorsClick)}>
              Manage clusters
            </button>
          </div>
        )}
      </span>

      {teams && teamState?.status === "ready" && !narrow && (
        <TeamChip
          teams={teamState}
          reload={teams.reload}
          open={open === "team"}
          onToggle={() => setOpen(open === "team" ? null : "team")}
          onSettings={() => run(onSettingsClick)}
          onKeyDown={menuKeys}
          plain={!!user?.impersonating}
        />
      )}

      <span className="tb-menu">
        <button
          type="button"
          className="tb-avatar"
          aria-label="Account menu"
          title={user ? user.email + (narrow && activeTeam ? ", team " + activeTeam.name : "") : "Menu"}
          aria-haspopup="menu"
          aria-expanded={open === "account"}
          onClick={() => setOpen(open === "account" ? null : "account")}
        >
          {user ? user.email.slice(0, 1).toUpperCase() : <MoreGlyph />}
        </button>
        {open === "account" && (
          <div className="tb-dropdown tb-dropdown-right" role="menu" onKeyDown={menuKeys}>
            {user && (
              <p className="tb-dropdown-why user-email" title={user.email}>
                {user.email}
              </p>
            )}
            {narrow && teams && <TeamMenuSection state={teams.state} reload={teams.reload} plain={!!user?.impersonating} />}
            <button role="menuitem" onClick={() => run(onSettingsClick)}>
              Settings
            </button>
            <div className="tb-dropdown-sep" />
            <a
              role="menuitem"
              className="tb-dropdown-link"
              href="https://docs.dagweave.com/"
              target="_blank"
              rel="noreferrer"
              onClick={() => setOpen(null)}
            >
              Help
            </a>
            <div className="tb-dropdown-sep" />
            {THEMES.map((t) => (
              <button
                key={t.value}
                role="menuitemradio"
                aria-checked={themeMode === t.value}
                onClick={() => onThemeChange(t.value)}
              >
                {t.label}
              </button>
            ))}
            {user && (
              <>
                <div className="tb-dropdown-sep" />
                <button role="menuitem" onClick={() => run(onLogout)}>
                  Sign out
                </button>
              </>
            )}
          </div>
        )}
      </span>
    </header>
  );
}

function MoreGlyph() {
  return (
    <svg width="16" height="16" viewBox="0 0 16 16" fill="currentColor" aria-hidden="true">
      <circle cx="3.5" cy="8" r="1.4" />
      <circle cx="8" cy="8" r="1.4" />
      <circle cx="12.5" cy="8" r="1.4" />
    </svg>
  );
}
