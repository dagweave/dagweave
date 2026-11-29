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

// The line above a canvas whose workflow comes from Git.
export function GitLinkBanner({ link, openedHash, edited, pushed, onReload, onPush, onUnlink, loadChanges }: Props) {
  const [showChanges, setShowChanges] = useState(false);
  const ahead = link.state === "ok" && link.contentHash !== openedHash;
  // A merge changes the file, and the pull request line goes with it.
  const prOpen = !!link.pullRequest && link.pullRequestHash === link.contentHash;
  return (
    <div className="git-link-banner" role="status" data-testid="git-link">
      <div className="git-link-where">
        From Git:{" "}
        <a href={gitFileUrl(link.repo, link.sha, link.path)} target="_blank" rel="noreferrer">
          {link.repo} · {link.path}
        </a>{" "}
        on {link.ref} at <code>{shortSha(link.sha)}</code>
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
