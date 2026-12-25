"use client";

import {
  Fragment,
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
import { routePath } from "./route";
import type { ThemeMode } from "./useTheme";

// The autosave indicator shown beside the workflow name.
// blocked is the email-verification cap: nothing failed, but the canvas is not being saved.
export type SaveState = "idle" | "saving" | "saved" | "error" | "blocked";

// The contextual actions the primary CTA + its caret offer. Which one is primary
// depends on the canvas kind (Deploy schedule for a CronWorkflow, else Run); the
// rest live under the caret so nothing is lost.
type ActionKey = "yaml" | "git" | "run" | "deploy";

type EditorBarProps = {
  // The first-run tour is pointing at the Run caret.
  tourRing?: boolean;
  name: string;
  onNameChange: (name: string) => void;
  // Autosave replaces the old Save button; this drives the "Saving… / Saved"
  // text beside the name.
  saveState: SaveState;
  onRetrySave: () => void;
  // Absent when nothing is open.
  onCloseWorkflow?: () => void;
  // Publish the current canvas as a named, reusable WorkflowTemplate.
  onPublishTemplate: () => void;

  // The one contextual primary action (+ its caret alternatives).
  onGetYaml: () => void;
  onSyncToGit: () => void;
  onRun: () => void;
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
  // Who changed this workflow, and when.
  onWorkflowHistoryClick: () => void;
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
const UNSAVED_RUNS = "This workflow hasn't been saved yet, so it has no runs.";

const ACTION_LABEL: Record<ActionKey, string> = {
  yaml: "Get YAML",
  git: "Push to Git",
  run: "Run",
  deploy: "Deploy schedule",
};

export function EditorBar({
  tourRing,
  name,
  onNameChange,
  saveState,
  onRetrySave,
  onCloseWorkflow,
  onPublishTemplate,
  onGetYaml,
  onSyncToGit,
  onRun,
  hideRun,
  machines,
  onRunOnMachine,
  machineRunBlockedReason,
  onTest,
  onDeploySchedule,
  deployedTo,
  onRemoveSchedule,
  isCron,
  canPublish,
  canRun,
  runBlockedReason,
  runInvalidReason,
  onWorkflowSettingsClick,
  onWorkflowRunsClick,
  onWorkflowHistoryClick,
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

  // reason is the sentence a disabled action owes the reader; the caret menu prints it.
  const action: Record<
    ActionKey,
    { fire: () => void; disabled: boolean; reason: string | null }
  > = {
    yaml: { fire: onGetYaml, disabled: false, reason: null },
    git: {
      fire: onSyncToGit,
      disabled: !canPublish,
      reason: canPublish ? null : "Push to Git needs a saved workflow. This one saves itself once it has a step.",
    },
    run: { fire: onRun, disabled: !canRun, reason: runBlockedReason },
    deploy: { fire: onDeploySchedule, disabled: !canRun, reason: runBlockedReason },
  };
  // Run is the app's core verb, so it is normally the visible primary action.
  // A CronWorkflow canvas has no one-shot run: its verb is Deploy schedule, which
  // becomes primary while Run drops to the caret. With no connector enrolled either
  // CTA opens the "connect your cluster" just-in-time nudge. Get YAML and Push to Git
  // always ride the caret.
  const primary: ActionKey = isCron ? "deploy" : "run";
  // deploy is a CronWorkflow-only action; it never appears on a non-cron canvas.
  // Run stays available either way (primary when non-cron, caret item when cron).
  const rest = (["yaml", "git", "run", "deploy"] as ActionKey[]).filter(
    (a) => a !== primary && (a !== "deploy" || isCron),
  );

  const saveLabel = gitStatusText
    ? gitStatusText
    : saveState === "saving"
      ? "Saving…"
      : saveState === "saved"
        ? "Saved"
        : saveState === "error"
          ? "Save failed"
          : saveState === "blocked"
            ? "Not saved"
            : "";

  return (
    <div className="editorbar" ref={barRef}>
      <span className="tb-name">
        <input
          className="name-input"
          title={name}
          value={name}
          placeholder="Workflow name"
          onChange={(e) => onNameChange(e.target.value)}
        />
        {onCloseWorkflow && (
          <button
            type="button"
            className="tb-close"
            onClick={onCloseWorkflow}
            title="Close workflow"
            aria-label="Close workflow"
          >
            <span className="tb-close-text">Close workflow</span>
            <span className="tb-close-glyph" aria-hidden="true">
              ×
            </span>
          </button>
        )}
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
            <button role="menuitem" onClick={() => run(onWorkflowHistoryClick)} disabled={!hasSavedWorkflow}>
              History
            </button>
            {!hasSavedWorkflow && <p className="tb-dropdown-why">{UNSAVED_RUNS}</p>}
            <button role="menuitem" onClick={() => run(onPublishTemplate)}>
              Publish as WorkflowTemplate
            </button>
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

      {!hideRun && (
      <>
      {/* One contextual primary CTA + caret with the alternatives. */}
      {(
        <div className="tb-cta tb-menu">
          <button
            className={
              "tb-cta-main primary" +
              // An invalid (but not gate-disabled) workflow keeps Run clickable (the
              // click surfaces the "what's broken" banner) but drops the confident
              // accent fill so the CTA doesn't read as "ready" when it isn't.
              (runInvalidReason && !action[primary].disabled ? " invalid" : "")
            }
            {...gateProps(() => run(action[primary].fire))}
            // A blocked Run/Deploy says why in the popover. An invalid-but-enabled
            // Run explains itself on hover.
            title={action[primary].disabled ? undefined : (runInvalidReason ?? undefined)}
          >
            {ACTION_LABEL[primary]}
          </button>
          <button
            className="tb-cta-caret primary"
            aria-label="More actions"
            data-tour-target={tourRing ? "true" : undefined}
            aria-haspopup="menu"
            aria-expanded={open === "cta"}
            onClick={() => setOpen(open === "cta" ? null : "cta")}
          >
            <CaretGlyph />
          </button>
          {open === "cta" && (
            <div className="tb-dropdown tb-dropdown-right" role="menu">
              {isCron && deployedTo && (
                <>
                  <p className="tb-dropdown-why tb-deployed">Deployed to {deployedTo}</p>
                  <button role="menuitem" onClick={() => run(onRemoveSchedule)}>
                    Remove schedule
                  </button>
                  <div className="tb-dropdown-sep" />
                </>
              )}
              {/* A schedule needs a cluster that is always on, so a CronWorkflow offers no laptop. */}
              {!isCron && machines.length > 0 && (
                <>
                  {machines.map((m) => (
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
                  {machineRunBlockedReason ? (
                    <p className="tb-dropdown-why">{machineRunBlockedReason}</p>
                  ) : (
                    machines.some((m) => !m.online) && (
                      <p className="tb-dropdown-why">Run dagweave listen on a machine to bring it online.</p>
                    )
                  )}
                  <div className="tb-dropdown-sep" />
                </>
              )}
              {rest.map((a) => (
                <Fragment key={a}>
                  <button
                    role="menuitem"
                    onClick={() => run(action[a].fire)}
                    disabled={action[a].disabled}
                  >
                    {ACTION_LABEL[a]}
                  </button>
                  {action[a].disabled && action[a].reason && (
                    <p className="tb-dropdown-why">{action[a].reason}</p>
                  )}
                </Fragment>
              ))}
            </div>
          )}
        </div>
      )}

      </>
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
  // The window the count is over, in the Runs screen's own words.
  runsFailedWindow: string;
  // Opens the ranked cluster picker: first choice, second, third.
  onRankClusters: () => void;
  // The cluster runs go to first: its name, or "Choose a cluster".
  runWhere: string;
  // The clusters the chip's popover switches between, and the one runs go to first.
  clusters: { id: string; name: string; status: ConnectorStatus }[];
  activeClusterId: string | null;
  onPickCluster: (id: string) => void;
  onConnectorsClick: () => void;
  onAnalysisClick: () => void;
  onResourcesClick: () => void;
  onGitIntegrationClick: () => void;
  onAuditClick: () => void;
  onAdminClick: () => void;
  onSetupClick: () => void;
  onTeamsClick: () => void;
  onSecurityClick: () => void;
  onApiTokensClick: () => void;
  onHelpClick: () => void;
  themeMode: ThemeMode;
  onThemeChange: (mode: ThemeMode) => void;
  // Present only when auth is enabled and signed in; null when auth is off.
  user: AuthUser | null;
  onLogout: () => void;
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
  runsFailedWindow,
  onRankClusters,
  runWhere,
  clusters,
  activeClusterId,
  onPickCluster,
  onConnectorsClick,
  onAnalysisClick,
  onResourcesClick,
  onGitIntegrationClick,
  onAuditClick,
  onAdminClick,
  onSetupClick,
  onTeamsClick,
  onSecurityClick,
  onApiTokensClick,
  onHelpClick,
  themeMode,
  onThemeChange,
  user,
  onLogout,
}: TopBarProps) {
  const [open, setOpen] = useState<"new" | "cluster" | "account" | null>(null);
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
  const health = active?.status ?? "none";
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
          onClick={() => setOpen(open === "new" ? null : "new")}
        >
          New workflow
          <CaretGlyph />
        </button>
        {open === "new" && (
          <div className="tb-dropdown" role="menu" onKeyDown={menuKeys}>
            <button role="menuitem" onClick={() => run(onNew)}>
              Blank workflow
            </button>
            <button role="menuitem" onClick={() => run(onImportClick)}>
              Import
            </button>
            <button role="menuitem" onClick={() => run(onTemplatesClick)}>
              WorkflowTemplates
            </button>
            <button role="menuitem" onClick={() => run(onLibraryClick)}>
              Library
            </button>
          </div>
        )}
      </span>

      <span className="topbar-spacer" />

      <span className="tb-menu">
        {/* At 1280 the name drops out of the box and the dot stays, so the label carries both. */}
        <button
          type="button"
          className="tb-where"
          title="Where this runs"
          aria-label={"Cluster " + runWhere + (active ? ", " + active.status : "")}
          aria-haspopup="menu"
          aria-expanded={open === "cluster"}
          onClick={() => setOpen(open === "cluster" ? null : "cluster")}
        >
          <span className="tb-dot" data-health={health} aria-hidden="true" />
          <span className="tb-where-name">{runWhere}</span>
        </button>
        {open === "cluster" && (
          <div className="tb-dropdown tb-dropdown-right" role="menu" onKeyDown={menuKeys}>
            {clusters.map((c) => (
              <button
                key={c.id}
                role="menuitemradio"
                aria-checked={c.id === activeClusterId}
                title={c.status}
                onClick={() => run(() => onPickCluster(c.id))}
              >
                <span className="tb-dot" data-health={c.status} aria-hidden="true" />
                {c.name}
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

      <span className="tb-menu">
        <button
          type="button"
          className="tb-avatar"
          aria-label="Account menu"
          title={user ? user.email : "Menu"}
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
            <button role="menuitem" onClick={() => run(onConnectorsClick)}>
              Clusters
            </button>
            <button role="menuitem" onClick={() => run(onAnalysisClick)}>
              Analysis
            </button>
            <button role="menuitem" onClick={() => run(onResourcesClick)}>
              Resources
            </button>
            <button role="menuitem" onClick={() => run(onGitIntegrationClick)}>
              Git integration
            </button>
            {/* Team settings and the rest are auth-only: their routes are unmounted when auth is off. */}
            {user && (
              <button role="menuitem" onClick={() => run(onTeamsClick)}>
                Team settings
              </button>
            )}
            {/* Password for everyone signed in, two-factor too when the server has MFA on. */}
            {user && (
              <button role="menuitem" onClick={() => run(onSecurityClick)}>
                Security
              </button>
            )}
            {user && (
              <button role="menuitem" onClick={() => run(onApiTokensClick)}>
                API tokens
              </button>
            )}
            {user && (
              <button role="menuitem" onClick={() => run(onAuditClick)}>
                Audit log
              </button>
            )}
            {/* Cross-team admin dashboard: superadmin-only. The server enforces the same gate. */}
            {user?.isSuperadmin && (
              <button role="menuitem" onClick={() => run(onAdminClick)}>
                Admin stats
              </button>
            )}
            {/* Sign-in provider and install checks: instance admins only, and the server checks again. */}
            {user?.isInstanceAdmin && (
              <button role="menuitem" onClick={() => run(onSetupClick)}>
                Setup
              </button>
            )}
            <div className="tb-dropdown-sep" />
            <button role="menuitem" onClick={() => run(onHelpClick)}>
              Help and tour
            </button>
            <a
              role="menuitem"
              className="tb-dropdown-link"
              href="https://docs.dagweave.com"
              target="_blank"
              rel="noreferrer"
              onClick={() => setOpen(null)}
            >
              Documentation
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
