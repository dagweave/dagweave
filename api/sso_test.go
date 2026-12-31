// The team-facing SSO routes, driven the way the settings pane will drive them.
// Two refusals matter most: enforcement before the domain is proved, which
// would lock out the whole team, and a second team claiming a domain the first
// already owns, which would give one address two answers.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// blipStore reads the way a store does mid-outage: not "there is no connection",
// which is a real answer, but no answer at all.
type blipStore struct {
	*auth.MemoryStore
	teamsErr error
	connErr  error
}

func (b blipStore) ListTeamsForUser(ctx context.Context, userID string) ([]auth.Team, error) {
	if b.teamsErr != nil {
		return nil, b.teamsErr
	}
	return b.MemoryStore.ListTeamsForUser(ctx, userID)
}

func (b blipStore) SSOConnectionByTeam(ctx context.Context, teamID string) (auth.SSOConnection, error) {
	if b.connErr != nil {
		return auth.SSOConnection{}, b.connErr
	}
	return b.MemoryStore.SSOConnectionByTeam(ctx, teamID)
}

func (b blipStore) SSOConnectionInForce(ctx context.Context, teamID string) (auth.SSOConnection, error) {
	if b.connErr != nil {
		return auth.SSOConnection{}, b.connErr
	}
	return b.MemoryStore.SSOConnectionInForce(ctx, teamID)
}

func TestSSOConnectionRoutes(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	call := func(method, body string, h http.HandlerFunc) *httptest.ResponseRecorder {
		t.Helper()
		r := reqAsUser(method, body, owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		h(w, r)
		return w
	}
	read := func() ssoConnectionView {
		t.Helper()
		w := call(http.MethodGet, "", s.getSSOConnection)
		if w.Code != http.StatusOK {
			t.Fatalf("get sso: status %d, body %s", w.Code, w.Body)
		}
		var v ssoConnectionView
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return v
	}

	// A team with no connection answers rather than 404ing, so the pane can draw its empty state.
	if v := read(); v.Domain != "" || v.Verified || v.Enforced {
		t.Fatalf("a team with no connection read back %+v", v)
	}

	if w := call(http.MethodPut, `{"domain":""}`, s.putSSOConnection); w.Code != http.StatusBadRequest {
		t.Fatalf("a blank domain was accepted: status %d, body %s", w.Code, w.Body)
	}

	if w := call(http.MethodPut, `{"domain":"  ACME.co.uk "}`, s.putSSOConnection); w.Code != http.StatusOK {
		t.Fatalf("put domain: status %d, body %s", w.Code, w.Body)
	}
	if v := read(); v.Domain != "acme.co.uk" {
		t.Fatalf("the domain was not normalised on the way in: %+v", v)
	}

	// The lockout guard: enforcement is refused until a round trip has proved the domain.
	w := call(http.MethodPut, `{"enforced":true}`, s.putSSOEnforced)
	if w.Code != http.StatusConflict {
		t.Fatalf("enforcement went on before the domain was proved: status %d, body %s", w.Code, w.Body)
	}
	if v := read(); v.Enforced {
		t.Fatal("the refusal still left the team enforced")
	}

	st, ok := s.Auth.Store.(auth.SSOStore)
	if !ok {
		t.Fatal("the test store does not carry the SSO seam")
	}
	if err := st.VerifySSOConnection(reqAsUser(http.MethodGet, "", owner).Context(), tid, time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if w := call(http.MethodPut, `{"enforced":true}`, s.putSSOEnforced); w.Code != http.StatusOK {
		t.Fatalf("enforcement refused after the proof: status %d, body %s", w.Code, w.Body)
	}
	if v := read(); !v.Enforced || !v.Verified {
		t.Fatalf("read back %+v after verifying and enforcing", v)
	}

	// Another team cannot take a domain the first already owns.
	other := mkTeamUser(t, as, "other@test")
	otherTeam := createTeamAs(t, s, other, "Globex")
	r := reqAsUser(http.MethodPut, `{"domain":"acme.co.uk"}`, other)
	r.SetPathValue("id", otherTeam)
	rec := httptest.NewRecorder()
	s.putSSOConnection(rec, r)
	if rec.Code != http.StatusConflict {
		t.Fatalf("globex claimed acme's domain: status %d, body %s", rec.Code, rec.Body)
	}

	// Only the team's managers may give the domain up.
	editor := mkTeamUser(t, as, "editor@test")
	addMemberDirect(t, as, tid, editor, auth.RoleEditor)
	r = reqAsUser(http.MethodDelete, "", editor)
	r.SetPathValue("id", tid)
	rec = httptest.NewRecorder()
	s.deleteSSOConnection(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("an editor removed the team's Google sign-in: status %d", rec.Code)
	}
	if v := read(); v.Domain != "acme.co.uk" {
		t.Fatalf("the editor's refused delete still removed it: %+v", v)
	}

	if w := call(http.MethodDelete, "", s.deleteSSOConnection); w.Code != http.StatusNoContent {
		t.Fatalf("delete: status %d, body %s", w.Code, w.Body)
	}
	if v := read(); v.Domain != "" || v.Enforced {
		t.Fatalf("the connection outlived its delete: %+v", v)
	}

	// Removing it is what releases the domain.
	r = reqAsUser(http.MethodPut, `{"domain":"acme.co.uk"}`, other)
	r.SetPathValue("id", otherTeam)
	rec = httptest.NewRecorder()
	s.putSSOConnection(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("the released domain could not be claimed: status %d, body %s", rec.Code, rec.Body)
	}
}

// Removing Google sign-in is a policy write, so a support session may not do it
// and the trail keeps the domain the team gave up.
func TestSSORemoveRefusedWhileImpersonatingAndAudited(t *testing.T) {
	s, as, aud, secret := impServer(t)
	s.Auth.Google = fakeOAuth{}
	s.TeamsEnabled = true
	target, _ := as.UserByEmail(context.Background(), "target@test")
	tid := createTeamAs(t, s, target, "Acme")
	if w := do(t, s, http.MethodPut, "/api/teams/"+tid+"/sso", `{"domain":"acme.test"}`, issueCookie(t, s, as, "target@test")); w.Code != http.StatusOK {
		t.Fatalf("put domain: %d %s", w.Code, w.Body)
	}

	imp := startImp(t, s, as, secret)
	if w := do(t, s, http.MethodDelete, "/api/teams/"+tid+"/sso", "", imp); w.Code != http.StatusForbidden {
		t.Fatalf("impersonated SSO removal: %d, want 403", w.Code)
	}

	if w := do(t, s, http.MethodDelete, "/api/teams/"+tid+"/sso", "", issueCookie(t, s, as, "target@test")); w.Code != http.StatusNoContent {
		t.Fatalf("owner SSO removal: %d %s", w.Code, w.Body)
	}
	ev, _ := aud.ListAudit(store.AuditFilter{OwnerID: tid, Action: auditActionSSORemove})
	if len(ev) != 1 || string(ev[0].Details) != `{"domain":"acme.test"}` {
		t.Fatalf("audit rows %+v, want one naming acme.test", ev)
	}
}

// The admin subject is the address domain-wide delegation impersonates, and this
// route is the only writer of the column. With it blank the fifteen-minute
// reconcile never runs.
func TestSSOAdminSubjectIsConfigurable(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	call := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		r := reqAsUser(http.MethodPut, body, owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.putSSOConnection(w, r)
		return w
	}
	stored := func() string {
		t.Helper()
		c, err := as.SSOConnectionByTeam(context.Background(), tid)
		if err != nil {
			t.Fatalf("read the connection: %v", err)
		}
		return c.AdminSubject
	}

	w := call(`{"domain":"acme.co.uk","adminSubject":"  Admin@ACME.co.uk "}`)
	if w.Code != http.StatusOK {
		t.Fatalf("put domain and subject: status %d, body %s", w.Code, w.Body)
	}
	if got := stored(); got != "admin@acme.co.uk" {
		t.Fatalf("stored admin subject = %q, want admin@acme.co.uk; blank is what stops the sync running at all", got)
	}
	var v ssoConnectionView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if v.AdminSubject != "admin@acme.co.uk" {
		t.Fatalf("view = %+v, want the subject back so the pane can show what is set", v)
	}

	// The domain form saves without a subject, and that must not clear one.
	if w := call(`{"domain":"acme.co.uk"}`); w.Code != http.StatusOK {
		t.Fatalf("re-save the domain alone: status %d, body %s", w.Code, w.Body)
	}
	if got := stored(); got != "admin@acme.co.uk" {
		t.Fatalf("stored admin subject = %q after saving the domain alone, want it kept", got)
	}

	// Google impersonates inside the domain, so an address outside it never works.
	if w := call(`{"domain":"acme.co.uk","adminSubject":"admin@globex.com"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("a subject outside the domain: status %d, want 400, body %s", w.Code, w.Body)
	}
	if got := stored(); got != "admin@acme.co.uk" {
		t.Fatalf("the refused subject still changed the row to %q", got)
	}
}

// The three answers ssoEnforcedFor has to keep apart. Only the middle one is a
// store saying no; a read that failed is not consent.
func TestSSOEnforcedForTellsNoConnectionFromNoAnswer(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@acme.co.uk")
	tid := createTeamAs(t, s, owner, "Acme")
	ctx := context.Background()

	if _, on, err := s.ssoEnforcedFor(ctx, owner); on || err != nil {
		t.Fatalf("a team with no connection answered on=%v err=%v; refusing a password there locks out every team that has no SSO", on, err)
	}
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: tid, HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	if err := as.VerifySSOConnection(ctx, tid, time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := as.SetSSOEnforced(ctx, tid, true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	if _, on, err := s.ssoEnforcedFor(ctx, owner); !on || err != nil {
		t.Fatalf("an enforced connection answered on=%v err=%v, want a refusal the store gave", on, err)
	}

	blip := errors.New("read tcp 10.0.0.2:5432: connection reset by peer")
	for name, st := range map[string]auth.Store{
		"the connection read": blipStore{MemoryStore: as, connErr: blip},
		"the team list":       blipStore{MemoryStore: as, teamsErr: blip},
	} {
		s.Auth.Store = st
		_, on, err := s.ssoEnforcedFor(ctx, owner)
		if !errors.Is(err, blip) {
			t.Fatalf("%s failed and came back as err=%v, so the caller cannot tell an outage from a policy", name, err)
		}
		if !on {
			t.Fatalf("%s failed and enforcement read as off, so a caller that skips the error lets a Postgres blip past the only control on this path", name)
		}
	}
}

// The same failure through the handler it protects: a password that would have
// been accepted during the blip is refused instead, as an outage and not as the
// team's rule, because nobody read the rule.
func TestPasswordLoginRefusedWhenTheSSOReadFails(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")
	ctx := context.Background()

	// No connection anywhere is the ordinary case, and it still takes a password.
	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "owner@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login with no SSO configured: status %d, want 200, body %s", w.Code, w.Body)
	}

	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: tid, HDDomain: "acme.co.uk"}); err != nil {
		t.Fatalf("connection: %v", err)
	}
	s.Auth.Store = blipStore{MemoryStore: as, connErr: errors.New("read tcp 10.0.0.2:5432: connection reset by peer")}

	w = httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "owner@test", "correct-horse"))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("login while the connection could not be read: status %d, want 503, body %s", w.Code, w.Body)
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("login while the connection could not be read still set %v", cookies)
	}
}

// The sync reconciles a team against Google, so it only runs for a team that
// signs in with Google. A connection with a subject and nothing else is half-built
// config, and reconciling against it takes the roster apart.
func TestGroupSyncWaitsForAConnectionInUse(t *testing.T) {
	s, _, as := groupsServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	dir := &countingDirectory{groups: []string{"platform@acme.co.uk"}}
	s.Directory = dir
	ctx := context.Background()

	// Without this the sync returns before the gate and every case below passes for the wrong reason.
	if _, ok := s.Auth.Store.(auth.SyncStore); !ok {
		t.Fatal("the test store does not carry the sync seam")
	}
	gid := createMappedGroupAs(t, s, "alice", "acme", "Platform", "platform@acme.co.uk", auth.RoleEditor.String())
	if err := as.SaveSSOConnection(ctx, auth.SSOConnection{
		TeamID: "acme", HDDomain: "acme.co.uk", AdminSubject: "admin@acme.co.uk",
	}); err != nil {
		t.Fatalf("connection: %v", err)
	}

	cookie := issueCookie(t, s, as, "bob@test")
	req := func() *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.AddCookie(cookie)
		return r
	}

	s.syncSSOGroups(req(), "acme")
	if got := dir.calls.Load(); got != 0 {
		t.Fatalf("an unverified connection asked Google %d times; a team still on passwords would lose everyone the directory has not heard of", got)
	}

	if err := as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	s.syncSSOGroups(req(), "acme")
	if got := dir.calls.Load(); got != 0 {
		t.Fatalf("a verified but unenforced connection asked Google %d times; enforcement is the step that makes Google the way in", got)
	}

	if err := as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	s.syncSSOGroups(req(), "acme")
	if got := dir.calls.Load(); got != 1 {
		t.Fatalf("a connection in use asked Google %d times, want 1", got)
	}
	ids, err := as.GroupIDsForUser(ctx, "acme", "bob")
	if err != nil {
		t.Fatalf("group ids: %v", err)
	}
	if len(ids) != 1 || ids[0] != gid {
		t.Fatalf("bob is in %v, want the mapped group %s the sync should have put him in", ids, gid)
	}
}
