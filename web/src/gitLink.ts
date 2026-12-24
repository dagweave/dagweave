import type { GitLink } from "./types";

// Where a linked file lives on GitHub, at the commit Dagweave read.
export function gitFileUrl(repo: string, sha: string, path: string): string {
  return `https://github.com/${repo}/blob/${encodeURIComponent(sha)}/${path.split("/").map(encodeURIComponent).join("/")}`;
}

export function shortSha(sha: string): string {
  return sha.slice(0, 7);
}

export type GitChipKind = "sync" | "pr" | "changes" | "conflict" | "failed" | "behind" | "missing" | "unreadable" | "none";

export type GitChipInput = {
  // Null when the workflow is saved but not linked.
  link: GitLink | null;
  // The file version the canvas opened, so a newer one in Git can be offered.
  openedHash: string;
  // Edits on the canvas that aren't in Git yet.
  edited: boolean;
  // The canvas is what the open pull request carries.
  pushed: boolean;
  // Why the last push failed, until a push works or the file is reloaded.
  pushError: string | null;
};

export type GitChipModel = {
  kind: GitChipKind;
  // The chip's own word.
  label: string;
  // The sentence the header shows and the popover opens with.
  text: string;
  ahead: boolean;
  prOpen: boolean;
  unpushed: boolean;
};

// Which of the chip's states a workflow is in. The header text and the chip both read it.
export function gitChipModel({ link, openedHash, edited, pushed, pushError }: GitChipInput): GitChipModel {
  if (!link) return { kind: "none", label: "Not linked", text: "Saved", ahead: false, prOpen: false, unpushed: false };
  const ahead = link.state === "ok" && link.contentHash !== openedHash;
  // A merge changes the file, and the pull request line goes with it.
  const prOpen = !!link.pullRequest && link.pullRequestHash === link.contentHash;
  const unpushed = edited && !pushed;
  const m = (kind: GitChipKind, label: string, text: string) => ({ kind, label, text, ahead, prOpen, unpushed });
  if (link.state === "missing") return m("missing", "File missing", "The file is gone from Git");
  if (link.state === "unreadable") return m("unreadable", "Unreadable", "Git has a version dagweave can't read");
  if (ahead && unpushed) return m("conflict", "Conflict", "Conflict with Git");
  if (pushError && unpushed) return m("failed", "Push failed", "Changes saved here, not in Git: the push failed");
  if (ahead) return m("behind", "Git is newer", "Git has a newer version");
  if (unpushed) return m("changes", "Changes", "Changes saved here, not in Git");
  if (edited && pushed) return m("pr", "In a pull request", "Changes are in a pull request");
  return m("sync", "In sync", "In sync with Git");
}
