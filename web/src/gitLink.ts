// Where a linked file lives on GitHub, at the commit Dagweave read.
export function gitFileUrl(repo: string, sha: string, path: string): string {
  return `https://github.com/${repo}/blob/${encodeURIComponent(sha)}/${path.split("/").map(encodeURIComponent).join("/")}`;
}

export function shortSha(sha: string): string {
  return sha.slice(0, 7);
}
