"use client";

import { useEffect, useState } from "react";
import { api } from "./api";
import {
  repoLoadFailedNotice,
  unreachableAccountNotice,
} from "./gitAccountNotice";
import type { GitRepo, GitStatus, WorkflowSummary } from "./types";

type Props = {
  // Opens the server setup steps, which only they are likely to act on.
  instanceAdmin: boolean;
  onImportFrom: (repo: string) => void;
  onDisconnected: () => void;
};

// Status and setup for the dagweave GitHub App (settings gear -> Git integration).
// Three states, not two: no App on this server, an App this team has claimed no
// installation of, and one or more claimed installations with their repositories
// behind them. The middle one is where every team starts, and while a team is in it
// none of the App's repositories are theirs and none of its deliveries fire their
// triggers.
export function GitIntegrationModal({ instanceAdmin, onImportFrom, onDisconnected }: Props) {
  const [status, setStatus] = useState<GitStatus | null>(null);
  const [repos, setRepos] = useState<GitRepo[]>([]);
  const [missing, setMissing] = useState<string | null>(null);
  // The same line the server draws at member:manage, so nobody is sent to a 403.
  const [canManage, setCanManage] = useState(false);
  const [isOwner, setIsOwner] = useState(false);
  const [confirming, setConfirming] = useState<{ id: number; account: string } | null>(null);
  // Disconnecting unlinks these, so the owner sees which ones first.
  const [linkedThere, setLinkedThere] = useState<WorkflowSummary[] | null>(null);
  const [done, setDone] = useState<string | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const [reload, setReload] = useState(0);

  useEffect(() => {
    let live = true;
    void (async () => {
      const [gitStatus, list, teams] = await Promise.all([
        api.gitStatus().catch(() => ({ configured: false }) as GitStatus),
        api.listGitRepos().catch(() => null),
        // Teams are off on a single-user server, where there is nothing to claim.
        api.listTeams().catch(() => null),
      ]);
      if (!live) return;
      setStatus(gitStatus);
      setRepos(list?.repos ?? []);
      setMissing(
        list ? unreachableAccountNotice(list.unreachable) : repoLoadFailedNotice,
      );
      const active = teams?.teams.find((t) => t.id === teams.activeTeamId);
      setCanManage(active?.can?.manage === true);
      setIsOwner(active?.role === "owner");
    })();
    return () => {
      live = false;
    };
  }, [reload]);

  async function ask(inst: { id: number; account: string }) {
    setConfirming(inst);
    setLinkedThere(null);
    setDone(null);
    setFailed(null);
    const all = await api.listWorkflows().catch(() => [] as WorkflowSummary[]);
    setLinkedThere(
      all.filter((w) => w.git && w.git.repo.split("/")[0].toLowerCase() === inst.account.toLowerCase()),
    );
  }

  async function disconnect(inst: { id: number; account: string }) {
    setFailed(null);
    try {
      const { unlinked } = await api.releaseGitInstallation(inst.id);
      setDone(
        unlinked > 0
          ? `Disconnected ${inst.account} and unlinked ${unlinked} workflow${unlinked === 1 ? "" : "s"}.`
          : `Disconnected ${inst.account}.`,
      );
      setConfirming(null);
      setReload((n) => n + 1);
      onDisconnected();
    } catch (e) {
      setFailed(e instanceof Error ? e.message : String(e));
    }
  }

  const accounts = status?.accounts ?? [];
  const unclaimed = !!status?.claimable && accounts.length === 0;

  return (
    <div className="settings-pane">
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <div className="code-header">
          <h2>Git integration</h2>
          <div className="code-actions">
          </div>
        </div>

        {done && <p className="modal-success">{done}</p>}
        {status === null ? (
          <p className="modal-hint">Checking git integration…</p>
        ) : !status.configured ? (
          <div className="modal-hint" data-testid="git-not-configured">
            <p>
              <span className="status-badge status-pending">Not configured</span> This server has
              no Dagweave GitHub App, so Push to Git asks for a personal access token each time.
              Ask whoever runs the server to set it up.
            </p>
            <details open={instanceAdmin}>
              <summary>Server setup steps</summary>
              <p>Setting the App up needs a GitHub App and access to the server&apos;s environment.</p>
              <ol>
                <li>Create a GitHub App on the account or organisation that owns your repositories.</li>
                <li>
                  Set <code>GITHUB_APP_ID</code> and either <code>GITHUB_APP_PRIVATE_KEY</code> or{" "}
                  <code>GITHUB_APP_PRIVATE_KEY_PATH</code> on the server.
                </li>
                <li>
                  To let people connect their own accounts, also set <code>GITHUB_APP_CLIENT_ID</code>{" "}
                  and <code>GITHUB_APP_CLIENT_SECRET</code>.
                </li>
                <li>Restart the server, then reopen this page.</li>
              </ol>
            </details>
            <p>
              <a href="https://docs.dagweave.com/publishing-to-git/#choose-a-repository" target="_blank" rel="noreferrer">
                Pushing with a token
              </a>
            </p>
          </div>
        ) : unclaimed ? (
          <>
            <p className="modal-hint">
              <span className="status-badge status-pending">Not connected</span> Connect
              a GitHub account to see its repositories here and in Push to Git, and
              to fire GitHub triggers.
            </p>
            {/* Read before the permission line: sending a viewer to find an admin who is equally stuck is its own dead end. */}
            {!status.canConnect ? (
              <p className="modal-error">
                Connecting GitHub accounts isn&apos;t set up on our side yet. Anything already
                connected keeps working.
              </p>
            ) : !canManage ? (
              <p className="modal-hint">
                Only an owner or admin can connect a GitHub account. Ask one of them
                to open this screen.
              </p>
            ) : status.installUrl ? (
              <>
                <a className="primary auth-submit" href={status.installUrl}>
                  Connect a GitHub account
                </a>
                <p className="modal-hint">
                  This opens GitHub. If the Dagweave app is already installed on
                  your account, you&apos;ll see that installation. Either way, you
                  come back here to finish.
                </p>
              </>
            ) : (
              <p className="modal-error">
                Couldn&apos;t get the install link from GitHub. Try again in a
                minute.
              </p>
            )}
          </>
        ) : (
          <>
            <p className="modal-hint">
              <span className="status-badge status-online">Connected</span>{" "}
              {accounts.length > 0
                ? `The Dagweave app is installed on ${accounts.join(", ")}.`
                : "The Dagweave GitHub App is installed."}{" "}
              Push to Git uses it, so you don&apos;t need a personal access token.
            </p>
            {canManage && status.installUrl && (
              <p className="modal-hint">
                Repositories under another GitHub org or user?{" "}
                <a href={status.installUrl}>Connect another account</a>. Your
                other accounts stay connected.
              </p>
            )}
            {(status.installations ?? []).length > 0 && (
              <ul className="workflow-list git-installations">
                {(status.installations ?? []).map((inst) => (
                  <li key={inst.id} className="git-repo-row">
                    <span className="connector-name">
                      <span className="workflow-name-text">{inst.account}</span>
                    </span>
                    {isOwner ? (
                      <button onClick={() => void ask(inst)}>Disconnect</button>
                    ) : (
                      <span className="connector-meta">Only an owner can disconnect an account.</span>
                    )}
                  </li>
                ))}
              </ul>
            )}
            {confirming && (
              <div className="git-disconnect" role="alert">
                <p className="modal-hint">
                  Disconnect {confirming.account}? Its repositories leave this team, and GitHub
                  triggers on them stop firing until someone connects it again.
                </p>
                {linkedThere === null ? (
                  <p className="modal-hint">Checking for linked workflows…</p>
                ) : linkedThere.length === 0 ? (
                  <p className="modal-hint">No workflow is linked to files on {confirming.account}.</p>
                ) : (
                  <>
                    <p className="modal-hint">
                      {linkedThere.length} workflow{linkedThere.length === 1 ? " is" : "s are"} linked
                      to files on {confirming.account}. Disconnecting unlinks them. They stay here
                      with their current steps but stop following Git.
                    </p>
                    <ul className="git-disconnect-list">
                      {linkedThere.map((w) => (
                        <li key={w.id}>
                          {w.name} <span className="connector-meta">{w.git?.repo} · {w.git?.path}</span>
                        </li>
                      ))}
                    </ul>
                  </>
                )}
                {failed && <p className="modal-error">{failed}</p>}
                <div className="git-changed-actions">
                  <button className="danger" disabled={linkedThere === null} onClick={() => void disconnect(confirming)}>
                    Disconnect {confirming.account}
                  </button>
                  <button onClick={() => setConfirming(null)}>Cancel</button>
                </div>
              </div>
            )}

            {missing && <p className="modal-error">{missing}</p>}
            {repos.length === 0 ? (
              missing ? null : (
                <p className="modal-hint">
                  No repositories yet. Grant the app access to a repository, then
                  it shows up here and in Push to Git.
                </p>
              )
            ) : (
              <ul className="workflow-list">
                {repos.map((r) => (
                  <li key={r.fullName} className="git-repo-row">
                    <span className="connector-name">
                      <span className="workflow-name-text">{r.fullName}</span>
                      {r.defaultBranch && (
                        <span className="connector-meta">{r.defaultBranch}</span>
                      )}
                    </span>
                    <a href={`https://github.com/${r.fullName}`} target="_blank" rel="noreferrer">
                      Open on GitHub
                    </a>
                    <button title="Import or link its Argo files" onClick={() => onImportFrom(r.fullName)}>
                      Import
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </>
        )}
      </div>
    </div>
  );
}
