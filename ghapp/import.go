package ghapp

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// Import bounds. A repo import walks a repo's YAML on a branch and pulls each
// file down; these caps keep a pathological repo (thousands of manifests, a huge
// file) from flooding the importer. They are generous for a real
// GitOps repo yet finite.
const (
	// maxRepoYAMLFiles caps how many YAML files one import considers.
	maxRepoYAMLFiles = 200
	// maxRepoFileSize caps a single fetched file's decoded size (1 MiB), matching
	// the API's request-body cap. Larger blobs are skipped at listing time.
	maxRepoFileSize = 1 << 20
)

// ListRepoYAML lists the .yaml/.yml file paths in owner/name on branch, via the
// git tree API (GET /repos/{owner}/{repo}/git/trees/{branch}?recursive=1). token
// is a repo-scoped installation token (from RepoInstallationToken). subpath, when
// non-empty, restricts results to files under it (a leading/trailing slash is
// tolerated). Files larger than maxRepoFileSize are dropped here, and the result
// is capped at maxRepoYAMLFiles so a huge repo cannot flood an import.
func (c *Client) ListRepoYAML(ctx context.Context, token, owner, name, branch, subpath string) ([]string, error) {
	if strings.TrimSpace(branch) == "" {
		branch = "HEAD"
	}
	var out struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
			Size int64  `json:"size"`
		} `json:"tree"`
	}
	// The tree_sha path segment accepts a branch name; recursive walks subtrees.
	treeURL := fmt.Sprintf("%s/repos/%s/%s/git/trees/%s?recursive=1",
		c.baseURL, owner, name, url.PathEscape(branch))
	if err := c.do(ctx, http.MethodGet, treeURL, token, &out); err != nil {
		return nil, err
	}

	prefix := strings.Trim(strings.TrimSpace(subpath), "/")
	paths := make([]string, 0, len(out.Tree))
	for _, e := range out.Tree {
		if e.Type != "blob" || !isYAMLPath(e.Path) {
			continue
		}
		if e.Size > maxRepoFileSize {
			continue
		}
		if prefix != "" && !underPrefix(e.Path, prefix) {
			continue
		}
		paths = append(paths, e.Path)
		if len(paths) >= maxRepoYAMLFiles {
			break
		}
	}
	return paths, nil
}

// FetchRepoFile fetches the raw content of path in owner/name at ref branch, via
// the contents API (GET /repos/{owner}/{repo}/contents/{path}?ref={branch}),
// base64-decoding the payload. token is a repo-scoped installation token. It
// errors when the file exceeds maxRepoFileSize or GitHub declines to inline it
// (too large), so the caller reports that one file as failed and moves on.
func (c *Client) FetchRepoFile(ctx context.Context, token, owner, name, path, branch string) ([]byte, error) {
	var out struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
		Size     int64  `json:"size"`
	}
	contentsURL := fmt.Sprintf("%s/repos/%s/%s/contents/%s",
		c.baseURL, owner, name, escapePath(path))
	if strings.TrimSpace(branch) != "" {
		contentsURL += "?ref=" + url.QueryEscape(branch)
	}
	if err := c.do(ctx, http.MethodGet, contentsURL, token, &out); err != nil {
		return nil, err
	}
	if out.Size > maxRepoFileSize {
		return nil, fmt.Errorf("ghapp: %s is %d bytes, over the %d-byte import cap", path, out.Size, maxRepoFileSize)
	}
	if out.Encoding != "base64" {
		// GitHub returns encoding "none" (empty content) for a blob too large to
		// inline; the git blob API would be needed, which import does not use.
		return nil, fmt.Errorf("ghapp: %s not returned as base64 (encoding %q)", path, out.Encoding)
	}
	// The contents API wraps the base64 payload at 60 columns, so strip newlines.
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
	if err != nil {
		return nil, fmt.Errorf("ghapp: decode %s: %w", path, err)
	}
	return decoded, nil
}

// isYAMLPath reports whether a repo path names a YAML file.
func isYAMLPath(p string) bool {
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".yaml") || strings.HasSuffix(lower, ".yml")
}

// underPrefix reports whether path is the prefix itself (a single file) or lives
// under it as a directory, so "workflows" matches "workflows/a.yaml" but not
// "workflows-old/a.yaml".
func underPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// escapePath percent-escapes each segment of a repo path while preserving the
// slashes GitHub's contents endpoint uses to walk directories.
func escapePath(p string) string {
	segments := strings.Split(p, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return strings.Join(segments, "/")
}
