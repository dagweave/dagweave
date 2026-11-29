"use client";

import type { GitStatus } from "./types";

// Shown by Push to Git and Import when the Dagweave GitHub App reaches none of this team's repositories.
export function GitConnectPrompt({
  status,
  canManage,
  lead,
  onUseToken,
}: {
  status: GitStatus;
  canManage: boolean;
  lead: string;
  onUseToken?: () => void;
}) {
  const unclaimed = !!status.claimable && (status.accounts ?? []).length === 0;
  return (
    <div className="git-connect">
      {unclaimed ? (
        <>
          <p className="modal-hint">{lead}</p>
          {!canManage ? (
            <p className="modal-hint">Only a team owner or admin can connect GitHub. Ask one of them to do it.</p>
          ) : status.canConnect && status.installUrl ? (
            <a className="primary auth-submit" href={status.installUrl}>
              Connect GitHub
            </a>
          ) : (
            <p className="modal-hint">Connecting GitHub is not available on this deployment yet.</p>
          )}
        </>
      ) : (
        <>
          <p className="modal-hint">
            The Dagweave GitHub app can&apos;t reach any repositories yet. Give it access to one on GitHub.
          </p>
          {status.installUrl && (
            <a className="primary auth-submit" href={status.installUrl}>
              Choose repositories on GitHub
            </a>
          )}
        </>
      )}
      {onUseToken && (
        <button type="button" className="link-button" onClick={onUseToken}>
          Use a personal access token instead
        </button>
      )}
    </div>
  );
}
