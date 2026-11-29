package git

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// TestGitHubPublishCommit exercises the REST choreography for direct-commit mode
// against a stub GitHub API: check-then-create the file, return the commit URL.
func TestGitHubPublishCommit(t *testing.T) {
	mux := http.NewServeMux()
	// File does not exist yet.
	mux.HandleFunc("GET /repos/acme/repo/contents/workflows/hello.yaml", func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	})
	// Create returns a commit with an html_url.
	var wrotePath, wroteBranch bool
	mux.HandleFunc("PUT /repos/acme/repo/contents/workflows/hello.yaml", func(w http.ResponseWriter, r *http.Request) {
		wrotePath = true
		body := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		wroteBranch = strings.Contains(string(body), `"branch":"main"`)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"commit":{"html_url":"https://github.com/acme/repo/commit/abc123"}}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	base, _ := url.Parse(ts.URL + "/")
	g := &GitHub{baseURL: base}

	res, err := g.Publish(context.Background(), Request{
		Repo:   "acme/repo",
		Path:   "workflows/hello.yaml",
		Branch: "main",
		Mode:   ModeCommit,
		Token:  "test-token",
	}, []byte("kind: WorkflowTemplate\n"))
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != "https://github.com/acme/repo/commit/abc123" {
		t.Fatalf("url = %q", res.URL)
	}
	if !wrotePath || !wroteBranch {
		t.Fatalf("wrotePath=%v wroteBranch=%v", wrotePath, wroteBranch)
	}
}

// TestGitHubPublishFilesCommit exercises the Git Data API choreography for a
// multi-file atomic commit: read base ref + commit, create a tree with every
// file, create a commit, fast-forward the branch. Returns the commit URL.
func TestGitHubPublishFilesCommit(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/acme/repo/git/ref/heads/main", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ref":"refs/heads/main","object":{"sha":"base-sha","type":"commit"}}`))
	})
	mux.HandleFunc("GET /repos/acme/repo/git/commits/base-sha", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"sha":"base-sha","tree":{"sha":"base-tree"}}`))
	})
	var treePaths int
	mux.HandleFunc("POST /repos/acme/repo/git/trees", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		treePaths = strings.Count(string(body), `"path"`)
		if !strings.Contains(string(body), `"base_tree":"base-tree"`) {
			t.Errorf("tree not based on base-tree: %s", body)
		}
		_, _ = w.Write([]byte(`{"sha":"new-tree"}`))
	})
	var committedTree, committedParent bool
	mux.HandleFunc("POST /repos/acme/repo/git/commits", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		committedTree = strings.Contains(string(body), `"tree":"new-tree"`)
		committedParent = strings.Contains(string(body), `"base-sha"`)
		_, _ = w.Write([]byte(`{"sha":"new-commit","html_url":"https://github.com/acme/repo/commit/new-commit"}`))
	})
	var updatedRef bool
	mux.HandleFunc("PATCH /repos/acme/repo/git/refs/heads/main", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		updatedRef = strings.Contains(string(body), `"new-commit"`)
		_, _ = w.Write([]byte(`{"ref":"refs/heads/main","object":{"sha":"new-commit"}}`))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	base, _ := url.Parse(ts.URL + "/")
	g := &GitHub{baseURL: base}

	res, err := g.PublishFiles(context.Background(), Request{
		Repo:   "acme/repo",
		Branch: "main",
		Mode:   ModeCommit,
		Token:  "test-token",
	}, []File{
		{Path: "workflows/hello.yaml", Content: []byte("kind: Workflow\n")},
		{Path: "workflows/hello/step-v1.yaml", Content: []byte("kind: WorkflowTemplate\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.URL != "https://github.com/acme/repo/commit/new-commit" {
		t.Fatalf("url = %q", res.URL)
	}
	if treePaths != 2 {
		t.Fatalf("tree had %d file paths, want 2", treePaths)
	}
	if !committedTree || !committedParent || !updatedRef {
		t.Fatalf("committedTree=%v committedParent=%v updatedRef=%v", committedTree, committedParent, updatedRef)
	}
}
