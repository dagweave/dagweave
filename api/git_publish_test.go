package api

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// fakeAppToken is a gitAppTokenSource double: it mints token for the repos in its
// reachable set, and reports ok=false (PAT fallback) for anything else.
type fakeAppToken struct {
	token     string
	reachable map[string]bool
}

func (f fakeAppToken) RepoInstallationToken(_ context.Context, owner, name string) (string, bool, error) {
	if f.reachable[owner+"/"+name] {
		return f.token, true, nil
	}
	return "", false, nil
}

// denyRepoWrite is an authz.Checker that permits every action except repo:write,
// so a publish test can exercise the App path's repo:write gate without also
// being blocked at workflow creation.
type denyRepoWrite struct{}

func (denyRepoWrite) Can(_ context.Context, _ authz.Subject, act authz.Action, _ authz.Object) (bool, error) {
	return act != authz.ActionRepoWrite, nil
}
func (denyRepoWrite) ListObjects(context.Context, authz.Subject, authz.Action, string) ([]string, error) {
	return nil, nil
}
func (denyRepoWrite) Grant(context.Context, authz.Object, string, authz.Subject) error  { return nil }
func (denyRepoWrite) Revoke(context.Context, authz.Object, string, authz.Subject) error { return nil }
func (denyRepoWrite) GrantsFor(context.Context, authz.Object) ([]authz.Grantee, error) {
	return nil, nil
}

// createHelloWorkflow seeds a workflow from the shared hello-world fixture and
// returns its id, so the publish tests have something to compile + push.
func createHelloWorkflow(t *testing.T, srvURL string) string {
	t.Helper()
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	var created struct{ ID string }
	postJSON(t, srvURL+"/api/workflows", ir, 200, &created)
	if created.ID == "" {
		t.Fatal("empty workflow id")
	}
	return created.ID
}

// TestPublishUsesAppToken: with the App configured and installed on the target repo,
// publish authenticates with the minted installation token and ignores the optional
// request PAT, so the user never pastes a credential.
func TestPublishUsesAppToken(t *testing.T) {
	pub := &fakePublisher{}
	src := fakeAppToken{token: "ghs_app_install", reachable: map[string]bool{"acme/widget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Publisher: pub, githubAppToken: src}).Handler())
	defer srv.Close()

	id := createHelloWorkflow(t, srv.URL)

	// No token in the request body: the App path supplies it.
	body := []byte(`{"repo":"acme/widget","path":"workflows/hello.yaml","branch":"main","mode":"pr"}`)
	var res struct{ URL string }
	postJSON(t, srv.URL+"/api/workflows/"+id+"/publish", body, 200, &res)
	if res.URL == "" {
		t.Fatal("no publish url")
	}
	if pub.got.Token != "ghs_app_install" {
		t.Fatalf("publisher token = %q, want the minted app install token", pub.got.Token)
	}
}

// TestPublishFallsBackToPAT: with the App configured but not installed on the target repo
// (ok=false), publish falls back to the request PAT.
func TestPublishFallsBackToPAT(t *testing.T) {
	pub := &fakePublisher{}
	src := fakeAppToken{token: "ghs_app_install", reachable: map[string]bool{"acme/widget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Publisher: pub, githubAppToken: src}).Handler())
	defer srv.Close()

	id := createHelloWorkflow(t, srv.URL)

	// acme/stranger is not App-reachable -> the request PAT must be used.
	body := []byte(`{"repo":"acme/stranger","path":"workflows/hello.yaml","branch":"main","mode":"pr","token":"ghp_customer"}`)
	var res struct{ URL string }
	postJSON(t, srv.URL+"/api/workflows/"+id+"/publish", body, 200, &res)
	if pub.got.Token != "ghp_customer" {
		t.Fatalf("publisher token = %q, want the request PAT (App cannot reach repo)", pub.got.Token)
	}
}

// TestPublishAppPathRequiresRepoWrite: on the App path, a caller without repo:write on the
// target repo is denied 403 before any push. RBAC governs the installation's authority.
func TestPublishAppPathRequiresRepoWrite(t *testing.T) {
	pub := &fakePublisher{}
	src := fakeAppToken{token: "ghs_app_install", reachable: map[string]bool{"acme/widget": true}}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Publisher: pub, githubAppToken: src, Authz: denyRepoWrite{}}).Handler())
	defer srv.Close()

	id := createHelloWorkflow(t, srv.URL)

	body := []byte(`{"repo":"acme/widget","path":"workflows/hello.yaml","branch":"main","mode":"pr"}`)
	postStatus(t, srv.URL+"/api/workflows/"+id+"/publish", body, 403)
	if pub.got.Repo != "" {
		t.Fatalf("publisher was called despite repo:write denial: %+v", pub.got)
	}
}

// TestPublishNoAppNoTokenIsBadRequest: with the App unconfigured and no PAT in the
// request, publish is a 400.
func TestPublishNoAppNoTokenIsBadRequest(t *testing.T) {
	pub := &fakePublisher{}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Publisher: pub}).Handler())
	defer srv.Close()

	id := createHelloWorkflow(t, srv.URL)
	body := []byte(`{"repo":"acme/widget","path":"workflows/hello.yaml","branch":"main","mode":"pr"}`)
	postStatus(t, srv.URL+"/api/workflows/"+id+"/publish", body, 400)
}

// TestGitStatusG3 reflects whether the App is configured: false when unconfigured
// (inert), true when a repo source is wired.
func TestGitStatusG3(t *testing.T) {
	off := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer off.Close()
	var got struct{ Configured bool }
	getJSON(t, off.URL+"/api/git/status", &got)
	if got.Configured {
		t.Fatal("configured = true, want false when App unconfigured")
	}

	on := httptest.NewServer((&Server{Store: store.NewMemory(), githubRepos: fakeRepoSource{}}).Handler())
	defer on.Close()
	getJSON(t, on.URL+"/api/git/status", &got)
	if !got.Configured {
		t.Fatal("configured = false, want true when a repo source is wired")
	}
}
