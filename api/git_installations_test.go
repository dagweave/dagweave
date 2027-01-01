package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sort"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/store"
)

// The installations these tests are built on. 100 is the victim's, holding a private repo;
// 101 is the victim's second, on a different GitHub account; 200 is the attacker's,
// holding one of their own; 300 is on an account nobody has claimed, which is the state
// every installation starts in.
const (
	victimInstallation    = int64(100)
	victimOrgInstallation = int64(101)
	attackerInstallation  = int64(200)
	unclaimedInstallation = int64(300)
	appInstallToken       = "ghs_app_install"
)

// tenantWorld is a two-owner server: victim and attacker each have a claimed installation,
// an enrolled connector and a workflow, and the GitHub App can see both accounts' repos.
// Auth is non-nil because that is what tells the server it has more than one owner to keep
// apart; nothing in these paths calls through it.
type tenantWorld struct {
	srv *Server
	st  *store.Memory
	pub *fakePublisher
	// Workflow and connector ids per owner, so a trigger can be created for either.
	workflow  map[string]string
	connector map[string]string
}

func newTenantWorld(t *testing.T) *tenantWorld {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()

	// AccessibleRepos is the union of every account, which is what nothing may fall back to.
	victimRepo := ghapp.Repo{Owner: "victim", Name: "private", DefaultBranch: "main"}
	victimOrgRepo := ghapp.Repo{Owner: "victim-org", Name: "tools", DefaultBranch: "main"}
	attackerRepo := ghapp.Repo{Owner: "attacker", Name: "toy", DefaultBranch: "main"}
	unclaimedRepo := ghapp.Repo{Owner: "nobody", Name: "unclaimed", DefaultBranch: "main"}
	src := fakeRepoSource{
		repos: []ghapp.Repo{victimRepo, victimOrgRepo, attackerRepo, unclaimedRepo},
		byInstallation: map[int64][]ghapp.Repo{
			victimInstallation:    {victimRepo},
			victimOrgInstallation: {victimOrgRepo},
			attackerInstallation:  {attackerRepo},
			unclaimedInstallation: {unclaimedRepo},
		},
	}
	// The App itself reaches every one of them; that reach is the thing being fenced.
	appReach := map[string]bool{"victim/private": true, "victim-org/tools": true,
		"attacker/toy": true, "nobody/unclaimed": true}

	pub := &fakePublisher{}
	s := &Server{
		Store: st, Connectors: st, Runs: st, Triggers: st, Installations: st,
		Dispatcher: d, githubRepos: src, GitHubWebhookSecret: githubTestSecret,
		Publisher:      pub,
		githubAppToken: fakeAppToken{token: appInstallToken, reachable: appReach},
		githubImport: fakeImportSource{reachable: appReach,
			files: map[string]string{"workflows/a.yaml": argoWT("alpha")}},
		Auth: &Auth{},
	}

	w := &tenantWorld{srv: s, st: st, pub: pub,
		workflow: map[string]string{}, connector: map[string]string{}}
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"victim", "attacker"} {
		connID, _ := enrolledOwnedConnector(t, st, owner)
		wfID, _ := st.Create(ir, "hello-world", "", owner)
		w.connector[owner], w.workflow[owner] = connID, wfID
	}
	// The victim holds two, on two accounts; nothing keys a team to one installation.
	for _, inst := range []store.GitHubInstallation{
		{ID: victimInstallation, OwnerID: "victim", AccountLogin: "victim", ClaimedBy: "victim"},
		{ID: victimOrgInstallation, OwnerID: "victim", AccountLogin: "victim-org", ClaimedBy: "victim"},
		{ID: attackerInstallation, OwnerID: "attacker", AccountLogin: "attacker", ClaimedBy: "attacker"},
	} {
		if err := st.ClaimGitHubInstallation(inst); err != nil {
			t.Fatalf("ClaimGitHubInstallation(%d): %v", inst.ID, err)
		}
	}
	return w
}

// reposFor is the repo list GET /api/git/repos offers owner, as sorted full names.
func (w *tenantWorld) reposFor(t *testing.T, owner string) []string {
	t.Helper()
	rec := httptest.NewRecorder()
	w.srv.listGitRepos(rec, reqAs(http.MethodGet, "", owner))
	var got gitRepoListView
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode repos for %s: %v (%s)", owner, err, rec.Body.String())
	}
	names := []string{}
	for _, r := range got.Repos {
		names = append(names, r.FullName)
	}
	sort.Strings(names)
	return names
}

// createTriggerAs posts a github trigger binding owner's workflow to repo, and returns the status and body.
func (w *tenantWorld) createTriggerAs(t *testing.T, owner, repo string) (int, string) {
	t.Helper()
	body := fmt.Sprintf(`{"workflowId":%q,"connectorId":%q,"namespace":"argo","type":"github",`+
		`"enabled":true,"gitRepo":%q,"gitBranch":"main","gitEvent":"push"}`,
		w.workflow[owner], w.connector[owner], repo)
	rec := httptest.NewRecorder()
	w.srv.createTrigger(rec, reqAs(http.MethodPost, body, owner))
	return rec.Code, rec.Body.String()
}

// publishAs publishes owner's workflow to repo with no PAT in the body, so the
// only credential that can reach the publisher is one the App minted. It returns
// the status and the request the publisher saw.
func (w *tenantWorld) publishAs(t *testing.T, owner, repo string) (int, git.Request) {
	t.Helper()
	w.pub.got = git.Request{}
	body := fmt.Sprintf(`{"repo":%q,"path":"workflows/hello.yaml","branch":"main","mode":"pr"}`, repo)
	r := reqAs(http.MethodPost, body, owner)
	r.SetPathValue("id", w.workflow[owner])
	rec := httptest.NewRecorder()
	w.srv.publish(rec, r)
	return rec.Code, w.pub.got
}

// importAs imports repo as owner, and returns the status and body.
func (w *tenantWorld) importAs(t *testing.T, owner, repo string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	w.srv.gitImport(rec, reqAs(http.MethodPost, fmt.Sprintf(`{"repo":%q,"branch":"main"}`, repo), owner))
	return rec.Code, rec.Body.String()
}

// TestGithubTriggerCannotBindAnotherTenantsRepo is the create-time half of the isolation
// boundary: the attacker holds a valid installation of their own, and the App can see the
// victim's private repo, but that repo is reachable only through an installation the
// attacker did not claim. Binding it must be refused, and the attacker's own repo must
// still work, or the gate would be refusing everything.
func TestGithubTriggerCannotBindAnotherTenantsRepo(t *testing.T) {
	w := newTenantWorld(t)

	code, body := w.createTriggerAs(t, "attacker", "victim/private")
	if code != http.StatusForbidden {
		t.Fatalf("binding victim/private as the attacker = %d %s, want 403: a repo reached only "+
			"through the victim's installation is not the attacker's to trigger on", code, body)
	}
	if n := len(triggersOf(t, w.st, "attacker")); n != 0 {
		t.Fatalf("the refused bind still wrote %d trigger rows", n)
	}

	if code, body := w.createTriggerAs(t, "attacker", "attacker/toy"); code != http.StatusOK {
		t.Fatalf("binding the attacker's own repo = %d %s, want 200", code, body)
	}
	if code, body := w.createTriggerAs(t, "victim", "victim/private"); code != http.StatusOK {
		t.Fatalf("binding the victim's own repo as the victim = %d %s, want 200", code, body)
	}
}

// TestPublishCannotUseAnotherTenantsInstallation is the cross-team write. RBAC is off here
// (Authz nil), so authorize() passes the repo:write gate and the installation binding is
// the only thing left. The App can reach the victim's private repo, but only through an
// installation the attacker never claimed, so no token may be minted and the push finds
// nothing to authenticate with. The attacker's own repo still mints, so the gate is not
// refusing everything.
func TestPublishCannotUseAnotherTenantsInstallation(t *testing.T) {
	w := newTenantWorld(t)

	code, got := w.publishAs(t, "attacker", "victim/private")
	if got.Token == appInstallToken {
		t.Fatalf("publishing to victim/private as the attacker pushed with the installation token: a repo "+
			"reached only through the victim's installation is not the attacker's to write (status %d)", code)
	}
	if got.Repo != "" {
		t.Fatalf("the publisher was called at all for victim/private: %+v", got)
	}
	if code != http.StatusBadRequest {
		t.Fatalf("publishing to victim/private as the attacker = %d, want 400: with the App path closed "+
			"and no PAT in the body there is no credential to publish with", code)
	}

	code, got = w.publishAs(t, "attacker", "attacker/toy")
	if code != http.StatusOK || got.Token != appInstallToken {
		t.Fatalf("publishing to the attacker's own repo = %d with token %q, want 200 with the installation token", code, got.Token)
	}
}

// TestGitImportCannotReadAnotherTenantsRepo is the read half, also with RBAC off:
// importing from a repo behind the victim's installation is refused before the token is
// minted, and nothing lands in the attacker's workspace. Their own repo still imports.
func TestGitImportCannotReadAnotherTenantsRepo(t *testing.T) {
	w := newTenantWorld(t)
	before := len(mustList(t, w.st, "attacker"))

	code, body := w.importAs(t, "attacker", "victim/private")
	if code != http.StatusForbidden {
		t.Fatalf("importing victim/private as the attacker = %d %s, want 403: a repo reached only through "+
			"the victim's installation is not the attacker's to read", code, body)
	}
	if n := len(mustList(t, w.st, "attacker")) - before; n != 0 {
		t.Fatalf("the refused import wrote %d workflow(s) out of the victim's repo into the attacker's workspace", n)
	}

	if code, body := w.importAs(t, "attacker", "attacker/toy"); code != http.StatusOK {
		t.Fatalf("importing the attacker's own repo = %d %s, want 200", code, body)
	}
	if n := len(mustList(t, w.st, "attacker")) - before; n != 1 {
		t.Fatalf("importing the attacker's own repo added %d workflows, want 1", n)
	}
}

// TestUnclaimedInstallationIsNobodysToPublishOrImport pins the rule that an unclaimed
// installation grants nobody anything: installation 300 is claimed by neither team, and
// the App can reach its repo, so a gate that only compared the two teams would hand it to
// whoever asked first. Both are refused.
func TestUnclaimedInstallationIsNobodysToPublishOrImport(t *testing.T) {
	w := newTenantWorld(t)

	for _, owner := range []string{"victim", "attacker"} {
		code, got := w.publishAs(t, owner, "nobody/unclaimed")
		if got.Token == appInstallToken {
			t.Fatalf("publishing to nobody/unclaimed as %s pushed with the installation token (status %d): "+
				"an installation no team has claimed is nobody's to write through", owner, code)
		}
		if code, body := w.importAs(t, owner, "nobody/unclaimed"); code != http.StatusForbidden {
			t.Fatalf("importing nobody/unclaimed as %s = %d %s, want 403: an installation no team has "+
				"claimed is nobody's to read through", owner, code, body)
		}
	}
}

// TestSingleTenantPublishAndImportNeedNoClaim covers a self-hosted install: auth off means
// one owner, so there is no boundary to cross and no claim flow to have run. The table is
// empty and both paths still work on every repo the App can reach.
func TestSingleTenantPublishAndImportNeedNoClaim(t *testing.T) {
	st := store.NewMemory()
	pub := &fakePublisher{}
	reach := map[string]bool{"acme/widget": true}
	// Auth nil is what makes this single-tenant; Installations is wired and empty.
	s := &Server{Store: st, Installations: st, Publisher: pub,
		githubAppToken: fakeAppToken{token: appInstallToken, reachable: reach},
		githubImport: fakeImportSource{reachable: reach,
			files: map[string]string{"workflows/a.yaml": argoWT("alpha")}}}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}

	// No user in the context at all, which is what an auth-off request looks like.
	anon := func(body string) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(body)))
	}

	r := anon(`{"repo":"acme/widget","path":"workflows/hello.yaml","branch":"main","mode":"pr"}`)
	r.SetPathValue("id", wfID)
	rec := httptest.NewRecorder()
	s.publish(rec, r)
	if rec.Code != http.StatusOK || pub.got.Token != appInstallToken {
		t.Fatalf("single-tenant publish = %d with token %q, want 200 with the installation token: "+
			"a self-host install has no claim flow and must not need one", rec.Code, pub.got.Token)
	}

	rec = httptest.NewRecorder()
	s.gitImport(rec, anon(`{"repo":"acme/widget","branch":"main"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("single-tenant git-import = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if n := len(mustList(t, st, store.GlobalOwner)); n != 2 {
		t.Fatalf("single-tenant workspace holds %d workflows, want 2 (the seeded one plus the import)", n)
	}
}

// TestCrossTenantRepoRefusalIsAudited: the three gates are where one team reaches for
// another's repository, so a refusal must leave an audit row. Each gate gets its own
// world, because one refusal is all each must leave behind.
func TestCrossTenantRepoRefusalIsAudited(t *testing.T) {
	cases := []struct {
		name   string
		action string
		refuse func(t *testing.T, w *tenantWorld)
	}{
		{"publish", "repo.write", func(t *testing.T, w *tenantWorld) {
			if code, _ := w.publishAs(t, "attacker", "victim/private"); code != http.StatusBadRequest {
				t.Fatalf("publishing victim/private as the attacker = %d, want 400", code)
			}
		}},
		{"git-import", "repo.read", func(t *testing.T, w *tenantWorld) {
			if code, body := w.importAs(t, "attacker", "victim/private"); code != http.StatusForbidden {
				t.Fatalf("importing victim/private as the attacker = %d %s, want 403", code, body)
			}
		}},
		{"trigger-create", "repo.write", func(t *testing.T, w *tenantWorld) {
			if code, body := w.createTriggerAs(t, "attacker", "victim/private"); code != http.StatusForbidden {
				t.Fatalf("binding victim/private as the attacker = %d %s, want 403", code, body)
			}
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := newTenantWorld(t)
			w.srv.Audit = w.st
			tc.refuse(t, w)

			e := onlyEvent(t, w.st, "attacker")
			if e.Outcome != store.AuditOutcomeDenied {
				t.Errorf("outcome %q, want %q: a refusal by policy must not be filed among the 500s",
					e.Outcome, store.AuditOutcomeDenied)
			}
			if e.Action != tc.action || e.ObjectType != "repo" || e.ObjectID != "victim/private" {
				t.Errorf("event = %q on %s/%s, want %s on the repo that was asked for",
					e.Action, e.ObjectType, e.ObjectID, tc.action)
			}
			if e.ActorUserID != "attacker" {
				t.Errorf("actor = %q, want the caller who was refused", e.ActorUserID)
			}
			if d := detailsOf(t, e); d["reason"] != reasonRepoNotInCallerInstallations {
				t.Errorf("details = %v, want reason %q", d, reasonRepoNotInCallerInstallations)
			}
			// The row belongs to the caller, who typed the repo name. The victim is told nothing.
			if ev, _ := w.st.ListAudit(store.AuditFilter{OwnerID: "victim"}); len(ev) != 0 {
				t.Errorf("the refusal put %d row(s) in the victim's trail, want none", len(ev))
			}
		})
	}
}

// TestSingleTenantRepoGatesAuditNothing is the other half. With auth off there is one
// owner and no boundary, so a gate saying no means the App cannot reach that repo. That is
// not a refusal and does not belong in a self-hosted install's audit log.
func TestSingleTenantRepoGatesAuditNothing(t *testing.T) {
	st := store.NewMemory()
	reach := map[string]bool{"acme/widget": true}
	// Auth nil is what makes this single-tenant. The App sees one repo; every call below names another.
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Installations: st,
		Dispatcher: NewDispatcher(), Audit: st, Publisher: &fakePublisher{},
		githubRepos:    fakeRepoSource{repos: []ghapp.Repo{{Owner: "acme", Name: "widget", DefaultBranch: "main"}}},
		githubAppToken: fakeAppToken{token: appInstallToken, reachable: reach},
		githubImport:   fakeImportSource{reachable: reach}}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)

	// No user in the context at all, which is what an auth-off request looks like.
	anon := func(body string) *http.Request {
		return httptest.NewRequest(http.MethodPost, "/", bytes.NewReader([]byte(body)))
	}

	r := anon(`{"repo":"other/repo","path":"workflows/hello.yaml","branch":"main","mode":"pr"}`)
	r.SetPathValue("id", wfID)
	rec := httptest.NewRecorder()
	s.publish(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("single-tenant publish to an unreachable repo = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.gitImport(rec, anon(`{"repo":"other/repo","branch":"main"}`))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("single-tenant import of an unreachable repo = %d %s, want 404", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.createTrigger(rec, anon(fmt.Sprintf(
		`{"workflowId":%q,"connectorId":%q,"namespace":"argo","type":"github",`+
			`"enabled":true,"gitRepo":"other/repo","gitBranch":"main","gitEvent":"push"}`, wfID, connID)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("single-tenant github trigger on an unreachable repo = %d %s, want 403", rec.Code, rec.Body.String())
	}

	ev, err := st.ListAudit(store.AuditFilter{OwnerID: store.GlobalOwner})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(ev) != 0 {
		t.Fatalf("a single-tenant install wrote %d refusal row(s) (%+v), want none: with one tenant "+
			"there is no boundary to cross and nothing to record crossing it", len(ev), ev)
	}
}

// TestGithubWebhookDoesNotDispatchAcrossTenants is the delivery-time half, and it
// assumes the create-time gate has already been beaten: the attacker's trigger row
// on the victim's repo is written straight into the store. A push on the victim's
// installation must fire the victim's trigger and nothing of the attacker's.
func TestGithubWebhookDoesNotDispatchAcrossTenants(t *testing.T) {
	w := newTenantWorld(t)

	attackerTrigger := w.plantGithubTrigger(t, "attacker", "victim/private")
	victimTrigger := w.plantGithubTrigger(t, "victim", "victim/private")

	rec := httptest.NewRecorder()
	body := []byte(fmt.Sprintf(
		`{"ref":"refs/heads/main","after":"c0ffee","repository":{"full_name":"victim/private"},"installation":{"id":%d}}`,
		victimInstallation))
	w.srv.githubWebhookHandler().ServeHTTP(rec, signedGithubRequest(t, "push", "d-cross", body))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push delivery = %d, want 202", rec.Code)
	}

	if runs, _ := w.st.ListRuns("attacker"); len(runs) != 0 {
		t.Fatalf("the victim's push dispatched %d run(s) for the attacker (trigger %s): a delivery "+
			"may only fire triggers owned by the team that claimed its installation", len(runs), attackerTrigger)
	}
	if runs, _ := w.st.ListRuns("victim"); len(runs) != 1 {
		t.Fatalf("the victim's own trigger %s produced %d runs, want 1", victimTrigger, len(runs))
	}
}

// TestGithubWebhookUnclaimedInstallationDispatchesNothing pins the migration's failure
// mode: every installation is unclaimed until a team claims it, and a delivery for one
// fires nobody's triggers rather than everybody's.
func TestGithubWebhookUnclaimedInstallationDispatchesNothing(t *testing.T) {
	w := newTenantWorld(t)
	w.plantGithubTrigger(t, "victim", "victim/private")

	rec := httptest.NewRecorder()
	body := []byte(`{"ref":"refs/heads/main","after":"c0ffee","repository":{"full_name":"victim/private"},"installation":{"id":999}}`)
	w.srv.githubWebhookHandler().ServeHTTP(rec, signedGithubRequest(t, "push", "d-unclaimed", body))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push delivery = %d, want 202 (the ack never says whether anything matched)", rec.Code)
	}
	if runs, _ := w.st.ListRuns("victim"); len(runs) != 0 {
		t.Fatalf("a delivery for unclaimed installation 999 dispatched %d run(s)", len(runs))
	}
}

// TestSecondInstallationWidensOneTeamOnly is the second-installation case. The victim
// holds installations on two GitHub accounts, so their repo list is the union and both
// accounts mint. The attacker holds a real installation of their own and must reach
// neither: resolution is per account, so a team taking a second one widens that team only.
func TestSecondInstallationWidensOneTeamOnly(t *testing.T) {
	w := newTenantWorld(t)

	want := []string{"victim-org/tools", "victim/private"}
	if got := w.reposFor(t, "victim"); !slices.Equal(got, want) {
		t.Fatalf("the victim's repos = %v, want %v: a team's repos are the union over "+
			"every installation it has claimed, not the first one", got, want)
	}
	if got := w.reposFor(t, "attacker"); !slices.Equal(got, []string{"attacker/toy"}) {
		t.Fatalf("the attacker's repos = %v, want [attacker/toy]: the victim's second "+
			"installation is the victim's, and the App's reach is not anybody's list", got)
	}

	// The settings modal names what the team is bound to, here two accounts.
	rec := httptest.NewRecorder()
	w.srv.gitStatus(rec, reqAs(http.MethodGet, "", "victim"))
	var status gitStatusView
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode git status: %v (%s)", err, rec.Body.String())
	}
	sort.Strings(status.Accounts)
	if !slices.Equal(status.Accounts, []string{"victim", "victim-org"}) {
		t.Fatalf("status accounts = %v, want [victim victim-org]: the screen names the accounts a "+
			"team holds, and cannot name one it is not told about", status.Accounts)
	}

	// A repo behind the second installation mints its token.
	if code, got := w.publishAs(t, "victim", "victim-org/tools"); code != http.StatusOK || got.Token != appInstallToken {
		t.Fatalf("the victim publishing to their second account = %d with token %q, want 200 with "+
			"the installation token", code, got.Token)
	}

	code, got := w.publishAs(t, "attacker", "victim-org/tools")
	if got.Token == appInstallToken {
		t.Fatalf("publishing to victim-org/tools as the attacker pushed with the installation token: "+
			"a repo reached only through the victim's second installation is not the attacker's to "+
			"write (status %d)", code)
	}
	if code != http.StatusBadRequest {
		t.Fatalf("publishing to victim-org/tools as the attacker = %d, want 400: with the App path "+
			"closed and no PAT in the body there is no credential to publish with", code)
	}
	if code, body := w.importAs(t, "attacker", "victim-org/tools"); code != http.StatusForbidden {
		t.Fatalf("importing victim-org/tools as the attacker = %d %s, want 403", code, body)
	}
	if code, body := w.createTriggerAs(t, "attacker", "victim-org/tools"); code != http.StatusForbidden {
		t.Fatalf("binding victim-org/tools as the attacker = %d %s, want 403", code, body)
	}
}

// TestGithubWebhookRoutesEachInstallationToItsOwnTeam is the delivery half, on the
// account a team claimed second. It assumes the create-time gate has been beaten:
// the attacker's trigger on victim-org/tools is written straight into the store. A
// delivery names its installation, so the second one resolves exactly as the first
// does, and the attacker's row fires nothing.
func TestGithubWebhookRoutesEachInstallationToItsOwnTeam(t *testing.T) {
	w := newTenantWorld(t)

	attackerTrigger := w.plantGithubTrigger(t, "attacker", "victim-org/tools")
	victimTrigger := w.plantGithubTrigger(t, "victim", "victim-org/tools")

	rec := httptest.NewRecorder()
	body := []byte(fmt.Sprintf(
		`{"ref":"refs/heads/main","after":"c0ffee","repository":{"full_name":"victim-org/tools"},"installation":{"id":%d}}`,
		victimOrgInstallation))
	w.srv.githubWebhookHandler().ServeHTTP(rec, signedGithubRequest(t, "push", "d-second", body))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("push delivery on the victim's second installation = %d, want 202", rec.Code)
	}

	if runs, _ := w.st.ListRuns("attacker"); len(runs) != 0 {
		t.Fatalf("a push on the victim's second installation dispatched %d run(s) for the attacker "+
			"(trigger %s): a delivery may only fire triggers owned by the team that claimed its "+
			"installation", len(runs), attackerTrigger)
	}
	if runs, _ := w.st.ListRuns("victim"); len(runs) != 1 {
		t.Fatalf("the victim's own trigger %s on their second account produced %d runs, want 1: "+
			"a second installation that dispatches nothing is a second installation that does nothing",
			victimTrigger, len(runs))
	}
}

// TestClaimInstallationNeedsGitHubsWord covers the claim gate: an id GitHub does
// not list for the caller is refused, the one it does list is bound, and a second
// team cannot take it over.
func TestClaimInstallationNeedsGitHubsWord(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Installations: st, Auth: &Auth{},
		githubClaims: fakeClaimSource{byCode: map[string][]ghapp.Installation{
			"attacker-code": {{ID: attackerInstallation, Account: "attacker"}},
			"victim-code":   {{ID: victimInstallation, Account: "victim"}},
		}}}

	claim := func(uid, code string, id int64) (int, string) {
		rec := httptest.NewRecorder()
		s.claimInstallation(rec, reqAs(http.MethodPost,
			fmt.Sprintf(`{"installationId":%d,"code":%q}`, id, code), uid))
		return rec.Code, rec.Body.String()
	}

	// Knowing the id buys nothing: GitHub does not list it for this caller.
	if code, body := claim("attacker", "attacker-code", victimInstallation); code != http.StatusForbidden {
		t.Fatalf("claiming the victim's installation with the attacker's code = %d %s, want 403", code, body)
	}
	if _, err := st.GitHubInstallationOwner(victimInstallation); err == nil {
		t.Fatal("the refused claim bound the installation anyway")
	}

	if code, body := claim("victim", "victim-code", victimInstallation); code != http.StatusOK {
		t.Fatalf("the victim claiming their own installation = %d %s, want 200", code, body)
	}
	owner, err := st.GitHubInstallationOwner(victimInstallation)
	if err != nil || owner != "victim" {
		t.Fatalf("installation owner = %q (%v), want victim", owner, err)
	}

	// Even with a code GitHub honours, a second team cannot take a bound installation.
	s.githubClaims = fakeClaimSource{byCode: map[string][]ghapp.Installation{
		"attacker-code": {{ID: victimInstallation, Account: "victim"}},
	}}
	if code, body := claim("attacker", "attacker-code", victimInstallation); code != http.StatusConflict {
		t.Fatalf("a second team claiming a bound installation = %d %s, want 409", code, body)
	}
	if owner, _ := st.GitHubInstallationOwner(victimInstallation); owner != "victim" {
		t.Fatalf("installation owner is now %q, want victim", owner)
	}
}

// TestGitStatusTellsUnclaimedFromConnected covers the distinction the settings modal
// needs: both teams sit on a server with the App configured, but the team whose github
// triggers have all stopped firing must not be told "configured".
func TestGitStatusTellsUnclaimedFromConnected(t *testing.T) {
	const installURL = "https://github.com/apps/dagweave/installations/new"
	st := store.NewMemory()
	if err := st.ClaimGitHubInstallation(store.GitHubInstallation{
		ID: victimInstallation, OwnerID: "victim", AccountLogin: "victim", ClaimedBy: "victim",
	}); err != nil {
		t.Fatalf("ClaimGitHubInstallation: %v", err)
	}
	// A server whose App is wired is wired for all three: one client, one configuration.
	s := &Server{Store: st, Installations: st, Auth: &Auth{}, TeamsEnabled: true,
		githubRepos: fakeRepoSource{}, githubInstallURL: fakeInstallURL(installURL),
		githubClaims: fakeClaimSource{}}

	status := func(team string) gitStatusView {
		t.Helper()
		rec := httptest.NewRecorder()
		s.gitStatus(rec, reqAsTeam(http.MethodGet, "", team, team))
		var got gitStatusView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode status for %s: %v", team, err)
		}
		return got
	}

	claimed := status("victim")
	if len(claimed.Accounts) != 1 || claimed.Accounts[0] != "victim" {
		t.Fatalf("the claiming team's accounts = %v, want [victim]", claimed.Accounts)
	}

	unclaimed := status("nobody")
	if !unclaimed.Configured {
		t.Fatal("configured = false on a box whose App is wired: the App is the deployment's, not the team's")
	}
	if len(unclaimed.Accounts) != 0 {
		t.Fatalf("a team that has claimed nothing reports accounts %v, want none", unclaimed.Accounts)
	}
	if !unclaimed.Claimable || unclaimed.InstallURL != installURL {
		t.Fatalf("claimable=%v installUrl=%q, want true and %q: the team with nothing claimed is the one that needs the link",
			unclaimed.Claimable, unclaimed.InstallURL, installURL)
	}

	// Single-tenant has nobody to keep apart, so there is no claim to make and no link to offer.
	single := &Server{Store: st, Installations: st, githubRepos: fakeRepoSource{},
		githubInstallURL: fakeInstallURL(installURL), githubClaims: fakeClaimSource{}}
	rec := httptest.NewRecorder()
	single.gitStatus(rec, httptest.NewRequest(http.MethodGet, "/api/git/status", nil))
	var off gitStatusView
	if err := json.Unmarshal(rec.Body.Bytes(), &off); err != nil {
		t.Fatalf("decode single-tenant status: %v", err)
	}
	if off.Claimable || off.InstallURL != "" {
		t.Fatalf("auth off reports claimable=%v installUrl=%q, want false and empty", off.Claimable, off.InstallURL)
	}
}

// TestClaimInstallationIsAdminsOnly pins the gate the claim rides on. GitHub's word is
// checked in the test above, but on its own it would let any member of any team bind that
// team to an account: the code proves who you are on GitHub, not what you may do here.
// Binding is a membership-shaped decision, so it sits behind member:manage: an editor
// holding a code GitHub honours is still refused, and the same code from an admin binds
// it.
func TestClaimInstallationIsAdminsOnly(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for user, role := range map[string]authz.Role{"alice": auth.RoleAdmin, "bob": auth.RoleEditor} {
		if err := as.CreateUser(ctx, auth.User{ID: user, Email: user + "@test"}); err != nil {
			t.Fatalf("CreateUser %s: %v", user, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", user, err)
		}
	}

	st := store.NewMemory()
	s := &Server{
		Store: st, Audit: st, Installations: st,
		Auth: &Auth{Store: as}, TeamsEnabled: true,
		Authz: BuildEmbeddedChecker(as, true, st),
		githubClaims: fakeClaimSource{byCode: map[string][]ghapp.Installation{
			// One code, honoured for both callers: the only thing that differs is the role.
			"acme-code": {{ID: victimInstallation, Account: "acme"}},
		}},
	}
	claim := func(uid string) (int, string) {
		rec := httptest.NewRecorder()
		s.claimInstallation(rec, reqAsTeam(http.MethodPost,
			fmt.Sprintf(`{"installationId":%d,"code":"acme-code"}`, victimInstallation), uid, "acme"))
		return rec.Code, rec.Body.String()
	}

	if code, body := claim("bob"); code != http.StatusForbidden {
		t.Fatalf("an editor claiming his own team's installation = %d %s, want 403: "+
			"a code GitHub honours is not permission to bind the team to an account", code, body)
	}
	if owner, err := st.GitHubInstallationOwner(victimInstallation); err == nil {
		t.Fatalf("the editor's refused claim bound the installation to %q anyway", owner)
	}

	if code, body := claim("alice"); code != http.StatusOK {
		t.Fatalf("an admin claiming with the same code = %d %s, want 200", code, body)
	}
	if owner, err := st.GitHubInstallationOwner(victimInstallation); err != nil || owner != "acme" {
		t.Fatalf("installation owner = %q (%v), want acme", owner, err)
	}
}

// TestRepoWriteResolvesThroughTheClaimedInstallation is the RBAC half. Both users are
// editors of their own team, and ownership comes from the account the repo belongs to, so
// an editor does not pass repo:write for a repo the App can see only through someone
// else's installation.
func TestRepoWriteResolvesThroughTheClaimedInstallation(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	for _, u := range []string{"victim", "attacker"} {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: u, UserID: u, Role: authz.RoleEditor}); err != nil {
			t.Fatalf("AddMember(%s): %v", u, err)
		}
	}
	st := store.NewMemory()
	for _, u := range []string{"victim", "attacker"} {
		if err := st.ClaimGitHubInstallation(store.GitHubInstallation{
			ID: int64(len(u)), OwnerID: u, AccountLogin: u, ClaimedBy: u,
		}); err != nil {
			t.Fatalf("ClaimGitHubInstallation(%s): %v", u, err)
		}
	}
	checker := BuildEmbeddedChecker(as, false, st)

	// The caller rides in the context the way a request puts them there.
	can := func(uid, repo string) bool {
		callerCtx := contextWithUser(ctx, auth.User{ID: uid})
		ok, err := checker.Can(callerCtx, authz.Subject{UserID: uid},
			authz.ActionRepoWrite, authz.Object{Type: "repo", ID: repo})
		if err != nil {
			t.Fatalf("Can(%s, %s): %v", uid, repo, err)
		}
		return ok
	}

	if can("attacker", "victim/private") {
		t.Error("an editor of their own team passed repo:write on a repo belonging to the victim's installation")
	}
	if !can("victim", "victim/private") {
		t.Error("the victim's own editor was refused repo:write on their own installation's repo")
	}
	if can("victim", "nobody/unclaimed") {
		t.Error("repo:write passed on a repo no installation claims; an unowned repo is nobody's to write")
	}
}

// plantGithubTrigger writes an enabled github trigger for owner straight into the
// store, skipping the create-time gate the way a bug or an older row would.
func (w *tenantWorld) plantGithubTrigger(t *testing.T, owner, repo string) string {
	t.Helper()
	id, err := w.st.CreateTrigger(store.Trigger{
		OwnerID: owner, WorkflowID: w.workflow[owner], ConnectorID: w.connector[owner],
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: repo, GitBranch: "main", GitEvent: store.GitEventPush,
	})
	if err != nil {
		t.Fatalf("CreateTrigger(%s): %v", owner, err)
	}
	return id
}

// triggersOf lists one owner's triggers.
func triggersOf(t *testing.T, st *store.Memory, owner string) []store.Trigger {
	t.Helper()
	ts, err := st.ListTriggers(owner)
	if err != nil {
		t.Fatalf("ListTriggers(%s): %v", owner, err)
	}
	return ts
}

// signedGithubRequest builds an in-process delivery signed the way GitHub signs
// one: HMAC-SHA256 over the raw body and nothing else.
func signedGithubRequest(t *testing.T, event, delivery string, body []byte) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(githubTestSecret))
	mac.Write(body)
	r := httptest.NewRequest(http.MethodPost, "/api/webhooks/github", bytes.NewReader(body))
	r.Header.Set(githubEventHeader, event)
	r.Header.Set(githubDeliveryHeader, delivery)
	r.Header.Set(githubSignatureHeader, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return r
}

// fakeInstallURL stands in for GitHub's answer to "where does this App live?".
type fakeInstallURL string

func (f fakeInstallURL) InstallURL(context.Context) (string, error) { return string(f), nil }

// fakeClaimSource stands in for GitHub's answer to "which installations may this
// user administer?", keyed by the code they came back with.
type fakeClaimSource struct {
	byCode map[string][]ghapp.Installation
	// noOAuth stands the server up with the App's user-to-server pair missing. The zero value
	// is the configured one.
	noOAuth bool
}

func (f fakeClaimSource) UserInstallations(_ context.Context, code string) ([]ghapp.Installation, error) {
	// What the real client does with no pair, so a test that skips the guard sees the 502 rather than a pass.
	if f.noOAuth {
		return nil, ghapp.ErrOAuthUnconfigured
	}
	return f.byCode[code], nil
}

func (f fakeClaimSource) OAuthConfigured() bool { return !f.noOAuth }

// TestClaimInstallationHoldsWithRBACOff covers what the test above cannot. It builds the
// same team and the same honoured code with Authz nil, a deployment running with
// RBAC_ENABLED off. s.authorize skips its Can call in that state, so authorize alone would
// leave this route ungated: any authenticated member, viewer included, could bind the team
// to a GitHub App installation. The other two member:manage routes mount only when s.Authz
// != nil, so the flag drops the route along with the check. This one mounts
// unconditionally.
func TestClaimInstallationHoldsWithRBACOff(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for user, role := range map[string]authz.Role{"alice": auth.RoleAdmin, "carol": auth.RoleViewer} {
		if err := as.CreateUser(ctx, auth.User{ID: user, Email: user + "@test"}); err != nil {
			t.Fatalf("CreateUser %s: %v", user, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", user, err)
		}
	}

	st := store.NewMemory()
	s := &Server{
		Store: st, Audit: st, Installations: st,
		Auth: &Auth{Store: as}, TeamsEnabled: true,
		// Nil: this is the case under test.
		Authz: nil,
		githubClaims: fakeClaimSource{byCode: map[string][]ghapp.Installation{
			"acme-code": {{ID: victimInstallation, Account: "acme"}},
		}},
	}
	claim := func(uid string) (int, string) {
		rec := httptest.NewRecorder()
		s.claimInstallation(rec, reqAsTeam(http.MethodPost,
			fmt.Sprintf(`{"installationId":%d,"code":"acme-code"}`, victimInstallation), uid, "acme"))
		return rec.Code, rec.Body.String()
	}

	if code, body := claim("carol"); code != http.StatusForbidden {
		t.Fatalf("a viewer claiming with RBAC off = %d %s, want 403: the flag that "+
			"turns off the check does not turn off the route, so it cannot be the only gate", code, body)
	}
	if owner, err := st.GitHubInstallationOwner(victimInstallation); err == nil {
		t.Fatalf("the viewer's refused claim bound the installation to %q anyway", owner)
	}

	// The other direction, so this cannot pass by refusing everybody.
	if code, body := claim("alice"); code != http.StatusOK {
		t.Fatalf("an admin claiming with RBAC off = %d %s, want 200", code, body)
	}
	if owner, err := st.GitHubInstallationOwner(victimInstallation); err != nil || owner != "acme" {
		t.Fatalf("installation owner = %q (%v), want acme", owner, err)
	}
}
