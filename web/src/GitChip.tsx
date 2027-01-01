"use client";

import { useEffect, useId, useRef, useState, type KeyboardEvent, type ReactNode } from "react";
import { createPortal } from "react-dom";
import { gitFileUrl, shortSha, type GitChipInput, type GitChipKind, type GitChipModel } from "./gitLink";
import { useDialog } from "./useDialog";
import { YamlDiff } from "./YamlDiff";

const ICON: Record<GitChipKind, string> = {
  sync: "\u2713",
  pr: "\u2713",
  changes: "\u25CF",
  conflict: "\u26A0",
  failed: "\u2715",
  behind: "\u25CF",
  missing: "\u26A0",
  unreadable: "\u26A0",
  none: "",
};
const TONE: Record<GitChipKind, string> = {
  sync: "ok",
  pr: "ok",
  changes: "chg",
  conflict: "chg",
  behind: "chg",
  failed: "bad",
  missing: "bad",
  unreadable: "bad",
  none: "none",
};

type Props = GitChipInput & {
  model: GitChipModel;
  // Opens the Push to Git panel, which is also where a push is retried and a link made.
  onPush: () => void;
  onPull: () => Promise<unknown> | void;
  // Resolves when the link is gone; a throw is shown in the confirm.
  onUnlink: () => Promise<void>;
  // The Git side, what a push would write, and a line saying which is which.
  loadChanges: () => Promise<{ before: string; after: string; legend: string }>;
};

// The Git state of the open workflow, in the header. The popover is not modal, except for the
// Unlink confirm, which makes the rest of the popover inert while it is open.
export function GitChip({ link, model, edited, pushed, pushError, onPush, onPull, onUnlink, loadChanges }: Props) {
  const [open, setOpen] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [unlinkError, setUnlinkError] = useState<string | null>(null);
  const [unlinking, setUnlinking] = useState(false);
  const [showChanges, setShowChanges] = useState(false);
  const [pulse, setPulse] = useState(false);
  const wrapRef = useRef<HTMLSpanElement>(null);
  const chipRef = useRef<HTMLButtonElement>(null);
  const unlinkBtnRef = useRef<HTMLButtonElement>(null);
  const cancelRef = useRef<HTMLButtonElement>(null);
  const confirmBtnRef = useRef<HTMLButtonElement>(null);
  const popId = useId();
  const confirmId = useId();
  const confirmTextId = useId();
  const reasonId = useId();
  const { kind, unpushed } = model;

  // A new local change pulses the chip once. prefers-reduced-motion drops the animation in CSS.
  const wasUnpushed = useRef(unpushed);
  useEffect(() => {
    if (unpushed && !wasUnpushed.current) setPulse(true);
    wasUnpushed.current = unpushed;
  }, [unpushed]);

  // Closing the popover always dismisses the confirm, so reopening never shows a stale one.
  const close = (returnFocus: boolean) => {
    setOpen(false);
    setConfirming(false);
    setUnlinkError(null);
    if (returnFocus) chipRef.current?.focus();
  };

  useEffect(() => {
    if (!open) return;
    const onDown = (e: PointerEvent) => {
      if (!wrapRef.current?.contains(e.target as Node)) close(false);
    };
    document.addEventListener("pointerdown", onDown);
    return () => document.removeEventListener("pointerdown", onDown);
  }, [open]);

  // Focus moves after the render, because the rest of the popover is inert while the confirm is open.
  const wasConfirming = useRef(false);
  useEffect(() => {
    if (confirming) cancelRef.current?.focus();
    else if (wasConfirming.current && open) unlinkBtnRef.current?.focus();
    wasConfirming.current = confirming;
  }, [confirming, open]);

  const onKeyDown = (e: KeyboardEvent) => {
    // The changes dialog is a portal, and its keys bubble here through React.
    if (!wrapRef.current?.contains(e.target as Node)) return;
    if (e.key === "Escape" && (open || confirming)) {
      e.preventDefault();
      e.stopPropagation();
      if (confirming) {
        setConfirming(false);
        setUnlinkError(null);
      } else {
        close(true);
      }
      return;
    }
    // The confirm keeps Tab to its two buttons.
    if (e.key === "Tab" && confirming) {
      const first = confirmBtnRef.current;
      const last = cancelRef.current;
      if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault();
        first?.focus();
      } else if (e.shiftKey && document.activeElement === first) {
        e.preventDefault();
        last?.focus();
      } else if (!wrapRef.current?.querySelector(".git-confirm")?.contains(document.activeElement)) {
        e.preventDefault();
        last?.focus();
      }
    }
  };

  // Tabbing out of the chip and the popover closes the popover. A click elsewhere has no
  // relatedTarget and is the pointer listener's.
  const onBlur = (e: React.FocusEvent) => {
    const next = e.relatedTarget as Node | null;
    if (open && next && !wrapRef.current?.contains(next)) close(false);
  };

  const unlink = async () => {
    setUnlinking(true);
    setUnlinkError(null);
    try {
      await onUnlink();
      close(true);
    } catch (e) {
      setUnlinkError(e instanceof Error ? e.message : String(e));
    } finally {
      setUnlinking(false);
    }
  };

  const here = link ? `${link.repo} \u00B7 ${link.ref}` : "";
  const canPush =
    kind === "changes" || kind === "failed" || kind === "missing" || kind === "unreadable";
  const pushReason =
    kind === "conflict"
      ? "Push is off: Git has a newer version. Pull first."
      : kind === "pr"
        ? "Push is off: your changes are already in the pull request."
        : kind === "behind"
          ? "Push is off: you have no changes here."
          : "Push is off: this file matches Git.";
  const pullPrimary = kind === "conflict" || kind === "behind";
  const prLine = link?.pullRequest && model.prOpen;

  let lead: ReactNode = null;
  if (link) {
    if (kind === "sync") lead = "This workflow matches Git. Nothing to push.";
    else if (kind === "changes") lead = "Your changes are saved here, not in Git yet. Git sees them when you push.";
    else if (kind === "failed")
      lead = `The push failed: ${pushError}. Your changes are still saved here, not in Git.`;
    else if (kind === "conflict")
      lead = `Git has a newer version (${shortSha(link.sha)}) and so do you. Pull and compare before you push.`;
    else if (kind === "behind") lead = "Git has a newer version of this file. Pull to get it.";
    else if (kind === "pr") lead = "Your changes are in that pull request. The file gets them when it merges.";
    else if (kind === "missing")
      lead = `${link.error || `This file is gone from ${link.ref}.`} You're looking at the last version dagweave read. Unlink it to keep it here, or push to write it back.`;
    else if (kind === "unreadable")
      lead = `Git has a version dagweave can't read: ${link.error} You're looking at the last one it could. Push to replace it.`;
  }

  return (
    <span className="git-wrap" ref={wrapRef} data-testid="git-link" onKeyDown={onKeyDown} onBlur={onBlur}>
      <button
        ref={chipRef}
        type="button"
        className={`git-chip git-chip-${TONE[kind]}${pulse ? " git-chip-pulse" : ""}`}
        data-testid="git-link-chip"
        data-git-state={kind}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-controls={open ? popId : undefined}
        title={link ? `${model.text} \u00B7 ${here}` : "Not linked to Git"}
        onAnimationEnd={() => setPulse(false)}
        onClick={() => (open ? close(false) : setOpen(true))}
      >
        {ICON[kind] && (
          <span className="git-chip-icon" aria-hidden="true">
            {ICON[kind]}
          </span>
        )}
        <span className="git-chip-label">{model.label}</span>
        {link && (
          <span className="git-chip-where">
            <span className="git-chip-repo">{link.repo}</span>
            <span className="git-chip-ref">&nbsp;&middot; {link.ref}</span>
          </span>
        )}
      </button>
      {open && (
        <div className="git-pop" id={popId} role="dialog" aria-label="Git status" aria-modal="false">
          <div inert={confirming}>
            <h4>{model.text}</h4>
            {!link && (
              <>
                <p>This workflow is not linked to Git. It is saved in dagweave only.</p>
                <div className="git-pop-actions">
                  <button type="button" className="git-btn git-btn-primary" onClick={() => { close(false); onPush(); }}>
                    Link to a Git repo...
                  </button>
                </div>
              </>
            )}
            {link && (
              <>
                <p>{lead}</p>
                {prLine && (
                  <p data-testid="git-link-pr">
                    Pull request open:{" "}
                    <a href={link.pullRequest} target="_blank" rel="noreferrer">
                      {link.pullRequest}
                    </a>
                  </p>
                )}
                {model.prOpen && edited && !pushed && (
                  <p>You've changed it since. Pushing again opens another pull request.</p>
                )}
                <p className="git-pop-where" title={here}>
                  <a href={gitFileUrl(link.repo, link.sha, link.path)} target="_blank" rel="noreferrer">
                    {link.repo} &middot; {link.path}
                  </a>{" "}
                  &middot; {link.ref} at <code>{shortSha(link.sha)}</code>
                </p>
                <div className="git-pop-actions">
                  <button
                    type="button"
                    className={`git-btn${canPush && !pullPrimary ? " git-btn-primary" : ""}`}
                    aria-disabled={canPush ? undefined : true}
                    aria-describedby={canPush ? undefined : reasonId}
                    onClick={() => {
                      if (!canPush) return;
                      close(false);
                      onPush();
                    }}
                  >
                    {kind === "failed" ? "Retry push" : "Push to Git"}
                  </button>
                  <button
                    type="button"
                    className={`git-btn${pullPrimary ? " git-btn-primary" : ""}`}
                    title={edited ? "Replaces the changes saved here with the version in Git" : undefined}
                    onClick={() => {
                      close(true);
                      // The reload remounts the header, so focus the chip again once it is back.
                      void Promise.resolve(onPull()).finally(() =>
                        requestAnimationFrame(() => document.querySelector<HTMLElement>('[data-testid="git-link-chip"]')?.focus()),
                      );
                    }}
                  >
                    Pull latest from Git
                  </button>
                  <button type="button" className="git-btn" onClick={() => setShowChanges(true)}>
                    See changes
                  </button>
                  <button
                    ref={unlinkBtnRef}
                    type="button"
                    className="git-btn git-btn-danger"
                    aria-haspopup="dialog"
                    aria-expanded={confirming}
                    aria-controls={confirmId}
                    onClick={() => setConfirming(true)}
                  >
                    Unlink...
                  </button>
                </div>
                {!canPush && (
                  <p className="git-pop-reason" id={reasonId}>
                    {pushReason}
                  </p>
                )}
              </>
            )}
          </div>
          {link && confirming && (
            <div className="git-confirm" id={confirmId} role="alertdialog" aria-modal="true" aria-label="Unlink from Git" aria-describedby={confirmTextId}>
              <b>Unlink from Git?</b>
              <p id={confirmTextId}>
                The file stays here as it is now, with its run history. dagweave stops reading and writing {link.repo}. You can
                link it again later.
              </p>
              {unlinkError && (
                <p className="modal-error" role="alert">
                  {unlinkError}
                </p>
              )}
              <div className="git-pop-actions">
                <button ref={confirmBtnRef} type="button" className="git-btn git-btn-danger" disabled={unlinking} onClick={() => void unlink()}>
                  Unlink
                </button>
                <button ref={cancelRef} type="button" className="git-btn" data-cancel onClick={() => { setConfirming(false); setUnlinkError(null); }}>
                  Cancel
                </button>
              </div>
            </div>
          )}
        </div>
      )}
      {/* The popover's own stacking would trap this fixed backdrop, so it renders on the body. */}
      {showChanges && createPortal(<ChangesModal
        load={loadChanges}
        onClose={() => {
          setShowChanges(false);
          // Focus entering the dialog closed the popover, so the button that opened it is gone.
          chipRef.current?.focus();
        }}
      />, document.body)}
    </span>
  );
}

function ChangesModal({
  load,
  onClose,
}: {
  load: () => Promise<{ before: string; after: string; legend: string }>;
  onClose: () => void;
}) {
  const dialog = useDialog(onClose);
  const [diff, setDiff] = useState<{ before: string; after: string; legend: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  useEffect(() => {
    let live = true;
    load()
      .then((d) => live && setDiff(d))
      .catch((e) => live && setError(e instanceof Error ? e.message : String(e)));
    return () => {
      live = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);
  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal code git-changes" ref={dialog.panel} tabIndex={-1} role="dialog" aria-modal="true" aria-label="Changes from Git" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Changes from Git</h2>
          <div className="code-actions">
            <button onClick={onClose}>Close</button>
          </div>
        </div>
        {error && <p className="modal-error">{error}</p>}
        {!diff && !error && <p className="modal-hint">Comparing…</p>}
        {diff &&
          (diff.before === diff.after ? (
            <p className="modal-hint">The canvas matches the file.</p>
          ) : (
            <YamlDiff before={diff.before} after={diff.after} legend={diff.legend} />
          ))}
      </div>
    </div>
  );
}
