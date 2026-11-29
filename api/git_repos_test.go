package api

import (
	"context"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// fakeRepoSource is a githubRepoSource test double. repos is what the App can
// reach across every installation; byInstallation is what each one reaches on its
// own, which is the split the installation boundary is drawn on.
type fakeRepoSource struct {
	repos          []ghapp.Repo
	byInstallation map[int64][]ghapp.Repo
	err            error
}

func (f fakeRepoSource) AccessibleRepos(context.Context) ([]ghapp.Repo, []ghapp.UnreachableInstallation, error) {
	return f.repos, nil, f.err
}

func (f fakeRepoSource) Repositories(_ context.Context, installationID int64) ([]ghapp.Repo, error) {
	return f.byInstallation[installationID], f.err
}

// fakeRepoChecker is an authz.Checker that grants repo:write only for the repos
// in its writable set, so the handler's RBAC filter can be exercised without the
// full auth/membership wiring.
type fakeRepoChecker struct{ writable map[string]bool }

func (f fakeRepoChecker) Can(_ context.Context, _ authz.Subject, act authz.Action, obj authz.Object) (bool, error) {
	if act == authz.ActionRepoWrite && obj.Type == "repo" {
		return f.writable[obj.ID], nil
	}
	return false, nil
}
func (f fakeRepoChecker) ListObjects(context.Context, authz.Subject, authz.Action, string) ([]string, error) {
	return nil, nil
}
func (f fakeRepoChecker) Grant(context.Context, authz.Object, string, authz.Subject) error {
	return nil
}
func (f fakeRepoChecker) Revoke(context.Context, authz.Object, string, authz.Subject) error {
	return nil
}
func (f fakeRepoChecker) GrantsFor(context.Context, authz.Object) ([]authz.Grantee, error) {
	return nil, nil
}

// TestGitReposInertWhenAppUnconfigured: with no GitHub App wired the endpoint is
// still mounted and returns an empty array (200), never a 404/500.
func TestGitReposInertWhenAppUnconfigured(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	var got gitRepoListView
	getJSON(t, srv.URL+"/api/git/repos", &got)
	if len(got.Repos) != 0 {
		t.Fatalf("repos = %+v, want empty array when App unconfigured", got)
	}
}

// TestGitReposRBACOffReturnsFullList: RBAC disabled (Authz nil) returns every
// App-accessible repo unfiltered, carrying fullName + defaultBranch.
func TestGitReposRBACOffReturnsFullList(t *testing.T) {
	src := fakeRepoSource{repos: []ghapp.Repo{
		{Owner: "acme", Name: "widget", DefaultBranch: "main"},
		{Owner: "acme", Name: "gadget", DefaultBranch: "trunk"},
	}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), githubRepos: src}).Handler())
	defer srv.Close()

	var got gitRepoListView
	getJSON(t, srv.URL+"/api/git/repos", &got)
	if len(got.Repos) != 2 {
		t.Fatalf("repos = %+v, want both repos with RBAC off", got)
	}
	if got.Repos[0].FullName != "acme/widget" || got.Repos[0].DefaultBranch != "main" {
		t.Errorf("repo[0] = %+v, want acme/widget@main", got.Repos[0])
	}
}

// TestGitReposRBACOnFiltersToWritable: RBAC enabled keeps only the repos the
// caller may write to (repo:write), dropping the rest.
func TestGitReposRBACOnFiltersToWritable(t *testing.T) {
	src := fakeRepoSource{repos: []ghapp.Repo{
		{Owner: "acme", Name: "widget"},
		{Owner: "acme", Name: "gadget"},
		{Owner: "acme", Name: "secret"},
	}}
	checker := fakeRepoChecker{writable: map[string]bool{"acme/widget": true, "acme/gadget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), githubRepos: src, Authz: checker}).Handler())
	defer srv.Close()

	var got gitRepoListView
	getJSON(t, srv.URL+"/api/git/repos", &got)
	if len(got.Repos) != 2 {
		t.Fatalf("repos = %+v, want only the two writable repos", got)
	}
	for _, rp := range got.Repos {
		if rp.FullName == "acme/secret" {
			t.Fatalf("non-writable repo acme/secret leaked into %+v", got)
		}
	}
}
