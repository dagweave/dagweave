"use client";

import { useEffect, useState } from "react";
import { api, GateError } from "./api";
import { useDialog } from "./useDialog";
import { GitConnectPrompt } from "./GitConnectPrompt";
import {
  repoLoadFailedNotice,
  unreachableAccountNotice,
} from "./gitAccountNotice";
import type { GitLink, GitRepo, GitStatus, PublishRequest } from "./types";
import { copyText, downloadYaml, yamlFilename } from "./yamlActions";

type Props = {
  workflowName: string;
  // Set for a workflow linked to a file in Git: the push goes to that file only.
  link?: GitLink;
  // The canvas as the YAML a push would write, for keeping a copy.
  yaml: string;
  onClose: () => void;
  onPublish: (req: PublishRequest) => Promise<string>;
  onReload: () => void;
  // Links this workflow to the file it was pushed to. Absent until the workflow is saved.
  onLink?: (target: { repo: string; ref: string; path: string }) => Promise<void>;
};

// Push to Git for a linked workflow. Where it goes is fixed; only how is a choice.
function LinkedPublish({
  link,
  yaml,
  workflowName,
  onClose,
  onPublish,
  onReload,
}: Required<Pick<Props, "link" | "yaml" | "workflowName" | "onClose" | "onPublish" | "onReload">>) {
  const dialog = useDialog(onClose);
  const [mode, setMode] = useState<"pr" | "commit">("pr");
  const [busy, setBusy] = useState(false);
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [changed, setChanged] = useState(false);
  const [copied, setCopied] = useState(false);
  const prOpen = !!link.pullRequest && link.pullRequestHash === link.contentHash;

  async function submit(overwrite = false) {
    setBusy(true);
    setError(null);
    setUrl(null);
    try {
      setUrl(
        await onPublish({ repo: link.repo, path: link.path, branch: link.ref, mode, decompose: false, overwrite }),
      );
      setChanged(false);
    } catch (e) {
      if (e instanceof GateError && e.code === "git_changed") setChanged(true);
      else setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <h2>Push to Git</h2>
        <p className="modal-hint">
          This workflow comes from <strong>{link.path}</strong> in {link.repo}, on {link.ref}. Your
          change goes back to that file.
        </p>
        <label>
          Mode
          <select value={mode} onChange={(e) => setMode(e.target.value as "pr" | "commit")}>
            <option value="pr">Pull request</option>
            <option value="commit">Direct commit</option>
          </select>
        </label>
        <p className="modal-hint">
          Dagweave writes the file in its own layout, so comments in it are lost. The diff shows
          everything that changes.
        </p>
        {prOpen && mode === "pr" && !url && (
          <p className="modal-hint">
            A pull request is already open for this file:{" "}
            <a href={link.pullRequest} target="_blank" rel="noreferrer">
              {link.pullRequest}
            </a>
            . Pushing again opens a second one.
          </p>
        )}
        {changed && (
          <div className="git-changed" role="alert">
            <p className="modal-error">
              The file changed in Git since you opened it. Reloading brings in the new version and
              throws away your edits, so keep a copy first.
            </p>
            <div className="git-changed-actions">
              <button
                onClick={() => {
                  void copyText(yaml).then(() => setCopied(true));
                }}
              >
                {copied ? "Copied" : "Copy my YAML"}
              </button>
              <button onClick={() => downloadYaml(yaml, yamlFilename(workflowName))}>Download my YAML</button>
              <button onClick={onReload}>Reload from Git</button>
            </div>
            {mode === "pr" ? (
              <p className="modal-hint">
                Or open the pull request anyway. Its diff shows what your version would replace.{" "}
                <button className="primary" disabled={busy} onClick={() => void submit(true)}>
                  Open the pull request anyway
                </button>
              </p>
            ) : (
              <p className="modal-hint">
                A commit can&apos;t go over it. A pull request can, because its diff shows what it
                replaces. Switch Mode to Pull request.
              </p>
            )}
          </div>
        )}
        {error && <p className="modal-error">{error}</p>}
        {url && (
          <p className="modal-success">
            {mode === "pr" ? "Pull request opened:" : "Committed:"}{" "}
            <a href={url} target="_blank" rel="noreferrer">
              {url}
            </a>
          </p>
        )}
        <div className="modal-actions">
          <button onClick={onClose}>Close</button>
          <button className="primary" disabled={busy} onClick={() => void submit()}>
            {busy ? "Pushing…" : mode === "pr" ? "Open pull request" : `Commit to ${link.ref}`}
          </button>
        </div>
      </div>
    </div>
  );
}

// Outside .github/workflows, where GitHub Actions would try to run every YAML file.
export function defaultPushPath(workflowName: string): string {
  return `argo/${yamlFilename(workflowName)}`;
}

export function PublishModal(props: Props) {
  const { link } = props;
  if (link) return <LinkedPublish {...props} link={link} />;
  return <UnlinkedPublish {...props} />;
}

function UnlinkedPublish({ workflowName, onClose, onPublish, onLink }: Props) {
  const dialog = useDialog(onClose);
  // null while we check which repos the GitHub App can reach. A non-empty list
  // switches to the repo dropdown (App auth, no PAT); an empty list falls back to
  // the free-text repo + PAT form (the App is unconfigured or reaches none).
  const [repos, setRepos] = useState<GitRepo[] | null>(null);
  // Why the list is short, or why there is none: the PAT form looks the same either way.
  const [missing, setMissing] = useState<string | null>(null);
  const [repo, setRepo] = useState("");
  const [path, setPath] = useState(() => defaultPushPath(workflowName));
  const [branch, setBranch] = useState("main");
  const [mode, setMode] = useState<"pr" | "commit">("pr");
  const [decompose, setDecompose] = useState(true);
  const [token, setToken] = useState("");
  const [status, setStatus] = useState<GitStatus | null>(null);
  const [canManage, setCanManage] = useState(true);
  const [tokenChosen, setTokenChosen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [url, setUrl] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [keepLinked, setKeepLinked] = useState(false);
  const [linkState, setLinkState] = useState<"linked" | "after-merge" | null>(null);

  // On open, discover the App-accessible repos. A failed lookup is treated as
  // "none" so the PAT fallback always remains available (never a dead modal).
  useEffect(() => {
    let live = true;
    api
      .gitStatus()
      .then((s) => live && setStatus(s))
      .catch(() => live && setStatus({ configured: false }));
    api
      .listTeams()
      .then(({ teams, activeTeamId }) => {
        const role = teams.find((t) => t.id === activeTeamId)?.role;
        if (live) setCanManage(role === "owner" || role === "admin");
      })
      .catch(() => {});
    api
      .listGitRepos()
      .then(({ repos: list, unreachable }) => {
        if (!live) return;
        setRepos(list);
        setMissing(unreachableAccountNotice(unreachable));
        if (list.length > 0) {
          setRepo(list[0].fullName);
          setBranch(list[0].defaultBranch || "main");
        }
      })
      .catch(() => {
        if (!live) return;
        setRepos([]);
        setMissing(repoLoadFailedNotice);
      });
    return () => {
      live = false;
    };
  }, []);

  // In dropdown mode, picking a repo defaults the branch to that repo's default.
  function pickRepo(fullName: string) {
    setRepo(fullName);
    const match = repos?.find((r) => r.fullName === fullName);
    if (match) setBranch(match.defaultBranch || "main");
  }

  const usingDropdown = repos !== null && repos.length > 0;
  const noRepos = repos !== null && repos.length === 0;
  // With the GitHub App on this server, connecting it leads and a pasted token is the fallback.
  const appOffer = noRepos && !!status?.configured && !missing;
  const usingFallback = noRepos && (!appOffer || tokenChosen);

  async function submit() {
    setBusy(true);
    setError(null);
    setUrl(null);
    try {
      const req: PublishRequest = { repo, path, branch, mode, decompose };
      // Only the PAT-fallback form carries a token; the App path mints one server-side.
      if (usingFallback) req.token = token;
      const result = await onPublish(req);
      setUrl(result);
      if (canLink && keepLinked) {
        if (mode === "commit") await link();
        else setLinkState("after-merge");
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy(false);
    }
  }

  // Linking reads the file through the GitHub App, so a token push can't be linked.
  const canLink = !!onLink && usingDropdown;

  async function link() {
    setError(null);
    try {
      await onLink!({ repo, ref: branch, path });
      setLinkState("linked");
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    }
  }

  const canSubmit =
    !busy &&
    !!repo &&
    !!path &&
    !!branch &&
    (usingDropdown || (usingFallback && !!token));

  return (
    <div className="modal-backdrop" {...dialog.backdrop}>
      <div className="modal" onClick={(e) => e.stopPropagation()}>
        <h2>Push to Git</h2>
        <p className="modal-hint">
          Push this workflow's YAML to a Git repo. Your GitOps tool syncs it to
          your cluster from there.
        </p>

        {(repos === null || status === null) && (
          <p className="modal-hint">Checking connected repositories…</p>
        )}

        {status !== null && appOffer && !tokenChosen && (
          <GitConnectPrompt
            status={status}
            canManage={canManage}
            lead="Connect GitHub to push through the Dagweave app, with no token to paste."
            onUseToken={() => setTokenChosen(true)}
          />
        )}

        {missing && <p className="modal-error">{missing}</p>}

        {usingDropdown && (
          <label>
            Repository
            <select value={repo} onChange={(e) => pickRepo(e.target.value)}>
              {repos.map((r) => (
                <option key={r.fullName} value={r.fullName}>
                  {r.fullName}
                </option>
              ))}
            </select>
          </label>
        )}

        {usingFallback && (
          <label>
            Repo (owner/name)
            <input
              value={repo}
              placeholder="owner/name"
              onChange={(e) => setRepo(e.target.value)}
            />
          </label>
        )}

        {(usingDropdown || usingFallback) && (
          <>
            <label>
              Path
              <input value={path} onChange={(e) => setPath(e.target.value)} />
            </label>
            <p className="modal-hint">
              Where the YAML goes in the repo.
              {decompose &&
                " Each WorkflowTemplate goes in a folder next to it, named after the file."}
            </p>
            {/^\.github\/workflows\//.test(path.trim()) && (
              <p className="modal-error">
                GitHub Actions would try to run this file as one of its own
                workflows. Pick another folder.
              </p>
            )}

            <label>
              Branch
              <input value={branch} onChange={(e) => setBranch(e.target.value)} />
            </label>

            <label>
              Mode
              <select
                value={mode}
                onChange={(e) => setMode(e.target.value as "pr" | "commit")}
              >
                <option value="pr">Pull request</option>
                <option value="commit">Direct commit</option>
              </select>
            </label>

            <label>
              Layout
              <select
                value={decompose ? "versioned" : "single"}
                onChange={(e) => setDecompose(e.target.value === "versioned")}
              >
                <option value="versioned">Split into WorkflowTemplates (several files)</option>
                <option value="single">Single file</option>
              </select>
            </label>
            <p className="modal-hint">
              {decompose
                ? "Each reusable step becomes its own versioned WorkflowTemplate, and the workflow references them."
                : "The whole workflow in one file, every step inline."}
            </p>
            {canLink && (
              <>
                <label className="import-sync">
                  <input
                    type="checkbox"
                    checked={keepLinked && !decompose}
                    disabled={decompose}
                    onChange={(e) => setKeepLinked(e.target.checked)}
                  />
                  Keep this workflow linked to the file
                </label>
                <p className="modal-hint">
                  {decompose
                    ? "Choose Single file to link it. A split workflow writes several files."
                    : "A linked workflow follows the file. Pushes to it show up here, and your edits go back to Git as a pull request or commit."}
                </p>
              </>
            )}
          </>
        )}

        {usingFallback && (
          <label>
            GitHub token
            <input
              type="password"
              value={token}
              placeholder="ghp_… (repo scope, never stored)"
              onChange={(e) => setToken(e.target.value)}
            />
          </label>
        )}

        {usingDropdown && (
          <p className="modal-hint">
            Pushing through the Dagweave GitHub App. No token needed.
          </p>
        )}

        {error && <p className="modal-error">{error}</p>}
        {url && (
          <p className="modal-success">
            {mode === "pr" ? "Pull request opened:" : "Committed:"}{" "}
            <a href={url} target="_blank" rel="noreferrer">
              {url}
            </a>
          </p>
        )}
        {linkState === "linked" && (
          <p className="modal-success">Linked. Edits to this workflow now go back to {path}.</p>
        )}
        {linkState === "after-merge" && (
          <p className="modal-hint">
            {path} lands on {branch} when the pull request merges. Link it after that:{" "}
            <button onClick={() => void link()}>Link to {path}</button>
          </p>
        )}

        <div className="modal-actions">
          <button onClick={onClose}>Close</button>
          {(usingDropdown || usingFallback) && (
            <button className="primary" disabled={!canSubmit} onClick={submit}>
              {busy ? "Pushing…" : mode === "pr" ? "Open pull request" : `Commit to ${branch || "branch"}`}
            </button>
          )}
        </div>
      </div>
    </div>
  );
}
