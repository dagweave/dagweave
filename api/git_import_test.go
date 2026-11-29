package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// fakeImportSource is a gitImportSource double: it reports which repos the App can
// reach and serves fixed file contents keyed by path, so the git-import handler is
// exercised without any network.
type fakeImportSource struct {
	reachable map[string]bool   // "owner/name" -> App-installed
	files     map[string]string // path -> raw YAML content
}

func (f fakeImportSource) RepoInstallationToken(_ context.Context, owner, name string) (string, bool, error) {
	if f.reachable[owner+"/"+name] {
		return "ghs_repo_token", true, nil
	}
	return "", false, nil
}

func (f fakeImportSource) ListRepoYAML(_ context.Context, _, _, _, _, _ string) ([]string, error) {
	paths := make([]string, 0, len(f.files))
	for p := range f.files {
		paths = append(paths, p)
	}
	return paths, nil
}

func (f fakeImportSource) FetchRepoFile(_ context.Context, _, _, _, path, _ string) ([]byte, error) {
	return []byte(f.files[path]), nil
}

func argoWT(name string) string {
	return "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: " + name +
		"\nspec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n" +
		"        image: alpine:3.20\n        command: [echo]\n        args: [\"hi\"]\n"
}

// TestGitImportInertWhenAppUnconfigured: with no GitHub App wired the endpoint is
// mounted and returns a clean 400 with a clear message, never a 500.
func TestGitImportInertWhenAppUnconfigured(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	var got struct{ Error string }
	postJSON(t, srv.URL+"/api/git/import", []byte(`{"repo":"acme/widget"}`), 400, &got)
	if got.Error != "the GitHub App isn't set up on this server" {
		t.Fatalf("error = %q, want the unconfigured message", got.Error)
	}
}

// TestGitImportAppNotInstalled: the App is configured but not installed on the
// target repo -> 404 so the caller can prompt the install (not a 500).
func TestGitImportAppNotInstalled(t *testing.T) {
	src := fakeImportSource{reachable: map[string]bool{"acme/widget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), githubImport: src}).Handler())
	defer srv.Close()

	postStatus(t, srv.URL+"/api/git/import", []byte(`{"repo":"acme/stranger"}`), 404)
}

// TestGitImportBadRepo: a malformed repo full name is a 400 before any App call.
func TestGitImportBadRepo(t *testing.T) {
	src := fakeImportSource{reachable: map[string]bool{"acme/widget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), githubImport: src}).Handler())
	defer srv.Close()

	postStatus(t, srv.URL+"/api/git/import", []byte(`{"repo":"not-a-repo"}`), 400)
}

// TestGitImportCreatesWorkflows: the happy path imports the repo's Argo manifests
// as workflows through the shared gated create path, skips a non-Argo file, and
// returns the bulk-import per-item results shape.
func TestGitImportCreatesWorkflows(t *testing.T) {
	src := fakeImportSource{
		reachable: map[string]bool{"acme/widget": true},
		files: map[string]string{
			"workflows/a.yaml": argoWT("alpha"),
			"workflows/b.yaml": argoWT("beta"),
			// A non-Argo YAML file must be skipped, not fail the import.
			"ci/config.yaml": "name: build\non: push\njobs: {}\n",
		},
	}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), githubImport: src}).Handler())
	defer srv.Close()

	var res importBulkResponse
	postJSON(t, srv.URL+"/api/git/import", []byte(`{"repo":"acme/widget","branch":"main"}`), 200, &res)

	if res.Imported != 2 {
		t.Fatalf("imported = %d, want 2 (the two Argo manifests)", res.Imported)
	}
	imported, skipped := 0, 0
	names := map[string]bool{}
	for _, r := range res.Results {
		switch r.Status {
		case importImported:
			imported++
			names[r.Name] = true
			if r.ID == "" {
				t.Errorf("imported %q has no id", r.Name)
			}
		case importSkipped:
			skipped++
		default:
			t.Errorf("unexpected status %q for %q", r.Status, r.Name)
		}
	}
	if imported != 2 || skipped != 1 {
		t.Fatalf("imported=%d skipped=%d, want 2 imported + 1 skipped: %+v", imported, skipped, res.Results)
	}
	if !names["alpha"] || !names["beta"] {
		t.Errorf("imported names = %v, want alpha + beta", names)
	}

	// The imports landed as saved workflows in the caller's workspace.
	var list []map[string]any
	getJSON(t, srv.URL+"/api/workflows", &list)
	if len(list) != 2 {
		t.Fatalf("workspace has %d workflows, want 2", len(list))
	}
}
