"use client";

import { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { gitFileUrl, shortSha } from "./gitLink";
import type { GitLink } from "./types";
import { useDialog } from "./useDialog";
import { YamlDiff } from "./YamlDiff";

type Props = {
  link: GitLink;
  // The file version the canvas opened, so a newer one in Git can be offered.
  openedHash: string;
  // Edits on the canvas that aren't in Git yet.
  edited: boolean;
  // The canvas is what the open pull request carries.
  pushed: boolean;
  onReload: () => void;
  onPush: () => void;
  onUnlink: () => void;
  // The Git side, what a push would write, and a line saying which is which.
  loadChanges: () => Promise<{ before: string; after: string; legend: string }>;
};

// What the author dismissed the banner at, per workflow, so a reload keeps it away.
const dismissKey = (workflowId: string) => `dagweave:git-link-dismissed:${workflowId}`;
const readDismissed = (workflowId: string) => {
  try {
    return localStorage.getItem(dismissKey(workflowId));
  } catch {
    return null;
  }
};

// The line above a canvas whose workflow comes from Git.
export function GitLinkBanner({ link, openedHash, edited, pushed, onReload, onPush, onUnlink, loadChanges }: Props) {
  const [showChanges, setShowChanges] = useState(false);
  const [dismissedAt, setDismissedAt] = useState(() => readDismissed(link.workflowId));
  const ahead = link.state === "ok" && link.contentHash !== openedHash;
  // A merge changes the file, and the pull request line goes with it.
  const prOpen = !!link.pullRequest && link.pullRequestHash === link.contentHash;
  // The banner stays away only while nothing it says has changed: a new commit read, a file that
  // went missing or unreadable, or edits on the canvas that Git hasn't got. A missing or
  // unreadable file is never dismissable, since the author has to act on it.
  const unpushed = edited && !pushed;
  const stateNow = `${link.sha}|${link.contentHash}|${link.state}|${unpushed}`;
  const dismiss = () => {
    try {
      localStorage.setItem(dismissKey(link.workflowId), stateNow);
    } catch {
      // Storage refused: it hides for this visit and comes back on reload.
    }
    setDismissedAt(stateNow);
  };
  const restore = () => {
    try {
      localStorage.removeItem(dismissKey(link.workflowId));
    } catch {
      // Nothing was stored, so there is nothing to clear.
    }
    setDismissedAt(null);
  };
  // Put away, it leaves a one-line chip: Unlink and the Git notes live only here.
  if (link.state === "ok" && dismissedAt === stateNow) {
    return (
      <button className="git-link-chip" data-testid="git-link-chip" onClick={restore} title="Show the Git banner">
        From Git · {link.path} · Show
      </button>
    );
  }
  return (
    <div className="git-link-banner" role="status" data-testid="git-link" data-attention={link.state === "ok" ? undefined : ""}>
      <div className="git-link-where">
        <span>
          From Git:{" "}
          <a href={gitFileUrl(link.repo, link.sha, link.path)} target="_blank" rel="noreferrer">
            {link.repo} · {link.path}
          </a>{" "}
          on {link.ref} at <code>{shortSha(link.sha)}</code>
        </span>
        {link.state === "ok" && (
          <button className="git-link-dismiss" onClick={dismiss} aria-label="Dismiss the Git banner" title="Dismiss until Git or the canvas changes">
            ×
          </button>
        )}
      </div>
      {link.state === "missing" && (
        <div className="git-link-note">
          {link.error || `This file is gone from ${link.ref}.`} You&apos;re looking at the last
          version Dagweave read. Unlink it to keep it here, or push to write it back.
        </div>
      )}
      {link.state === "unreadable" && (
        <div className="git-link-note">
          Git has a version Dagweave can&apos;t read: {link.error} You&apos;re looking at the last
          one it could. Push to replace it.
        </div>
      )}
      {ahead && (
        <div className="git-link-note">
          Git has a newer version of this file.{" "}
          <button className="linklike" onClick={onReload}>
            Reload
          </button>
        </div>
      )}
      {prOpen && (
        <div className="git-link-note" data-testid="git-link-pr">
          Pull request open:{" "}
          <a href={link.pullRequest} target="_blank" rel="noreferrer">
            {link.pullRequest}
          </a>
        </div>
      )}
      <div className="git-link-note">
        {prOpen && pushed
          ? "Your changes are in that pull request. The file gets them when it merges."
          : prOpen && edited
            ? "You've changed it since. Pushing again opens another pull request."
            : edited
              ? "Your changes aren't in Git yet. Push to Git to send them as a pull request or commit."
              : "Git owns this file, so edits here aren't saved. They go to Git when you push."}{" "}
        {edited && (
          <>
            <button className="linklike" onClick={() => setShowChanges(true)}>
              See changes
            </button>{" "}
          </>
        )}
        <button className="linklike" onClick={onPush}>
          Push to Git
        </button>{" "}
        <button className="linklike" onClick={onUnlink}>
          Unlink
        </button>
      </div>
      {/* The banner's transform would trap this fixed backdrop inside it, so it renders on the body. */}
      {showChanges && createPortal(<ChangesModal load={loadChanges} onClose={() => setShowChanges(false)} />, document.body)}
    </div>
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
      <div className="modal code git-changes" onClick={(e) => e.stopPropagation()}>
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
