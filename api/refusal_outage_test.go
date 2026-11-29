// Handlers must not answer a failed store read with the refusal a real miss gets:
// a bad invite link, no such user, not a teammate, no authenticator app, no team.
// Each test fails that one read and wants a 503 naming nothing about the store,
// and checks the real miss still gets the status and bytes it always did.
package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// wantStoreOutage wants a 503 carrying the store sentence and none of the driver's words.
func wantStoreOutage(t *testing.T, what string, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("%s: %d %s, want 503", what, w.Code, w.Body)
		return
	}
	body := w.Body.String()
	if strings.Contains(body, driverOutage.Error()) || !strings.Contains(body, errStoreUnavailable.Error()) {
		t.Errorf("%s: the 503 said %s, want the store sentence and none of the driver's words", what, body)
	}
}

// refusalJSON is the body writeError sends for msg.
func refusalJSON(t *testing.T, msg string) string {
	t.Helper()
	b, err := json.Marshal(map[string]string{"error": msg})
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(b) + "\n"
}

// The real miss, a passkey-only admin, is held by TestImpersonatePasskeyOnlyAdminRefusedByName.
func TestImpersonationTellsAnOutageFromNoAuthenticatorApp(t *testing.T) {
	ctx := context.Background()
	s, as, aud, secret := impServer(t)
	admin, _ := as.UserByEmail(ctx, "admin@test")
	target, _ := as.UserByEmail(ctx, "target@test")
	cookie := issueCookie(t, s, as, "admin@test")
	start := func() *httptest.ResponseRecorder {
		body := fmt.Sprintf(`{"targetUserId":%q,"mfaCode":%q}`, target.ID, totpCode(t, secret))
		return do(t, s, http.MethodPost, "/api/admin/impersonate", body, cookie)
	}

	failIdentityReads(s, as, "", "TOTPSecret")
	w := start()
	wantSignInOutage(t, "impersonation with the TOTP secret read failing", w)
	if sessionCookieFrom(w) != nil {
		t.Error("the secret read failed and an impersonation session was minted anyway")
	}
	events, err := aud.ListAudit(store.AuditFilter{OwnerID: admin.ID})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	for _, e := range events {
		if e.Action == auditActionImpersonateStart {
			t.Errorf("the outage filed %s/%s %s: a no_totp_enrolled row tells whoever reads the trail this admin has no authenticator app",
				e.Action, e.Outcome, e.Details)
		}
	}
	if n, _ := as.FailedStepUps(ctx, admin.ID, auth.MFAAccountWindow); n != 0 {
		t.Errorf("the outage charged %d step-up failures to the admin, want 0", n)
	}

	failIdentityReads(s, as, "")
	if w := start(); w.Code != http.StatusOK {
		t.Errorf("the same request once the read works again: %d %s, want 200", w.Code, w.Body)
	}
}

func TestDisableMFATellsAnOutageFromNoSecondFactor(t *testing.T) {
	ctx := context.Background()
	s, as := mfaServer()
	seedUser(t, as, "factor@test", "correct-horse")
	seedUser(t, as, "plain@test", "correct-horse")
	u, _ := as.UserByEmail(ctx, "factor@test")
	plain, _ := as.UserByEmail(ctx, "plain@test")
	secret, _ := enrollAndConfirm(t, s, u)
	disable := func(who auth.User) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.disableMFA(w, reqAsUser(http.MethodPost, fmt.Sprintf(`{"code":%q}`, totpCode(t, secret)), who))
		return w
	}

	if w := disable(plain); w.Code != http.StatusBadRequest || w.Body.String() != refusalJSON(t, "two-factor is not enabled") {
		t.Errorf("an account with no second factor: %d %q, want the 400 it always got", w.Code, w.Body)
	}
	failIdentityReads(s, as, "", "TOTPSecret")
	wantSignInOutage(t, "disabling two-factor with the secret read failing", disable(u))
	failIdentityReads(s, as, "")
	if n, _ := as.FailedStepUps(ctx, u.ID, auth.MFAAccountWindow); n != 0 {
		t.Errorf("the outage charged %d step-up failures, want 0", n)
	}
	if w := disable(u); w.Code != http.StatusOK {
		t.Errorf("the same code once the read works again: %d %s, want 200", w.Code, w.Body)
	}
}

func TestAcceptInviteTellsAnOutageFromABadLink(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	tid := createTeamAs(t, s, owner, "Acme")
	cr := reqAsUser(http.MethodPost, `{"email":"invitee@test","role":"editor"}`, owner)
	cr.SetPathValue("id", tid)
	cw := httptest.NewRecorder()
	s.createInvite(cw, cr)
	if cw.Code != http.StatusOK {
		t.Fatalf("createInvite: %d %s", cw.Code, cw.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(cw.Body.Bytes(), &res)
	link := fmt.Sprintf(`{"token":%q}`, tokenFromLink(t, res["link"]))
	accept := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.acceptInvite(w, reqAsUser(http.MethodPost, body, invitee))
		return w
	}

	if w := accept(`{"token":"not-a-real-token"}`); w.Code != http.StatusBadRequest || w.Body.String() != refusalJSON(t, "This invite has expired or was already used. Ask whoever invited you to send a new one.") {
		t.Errorf("a link that doesn't exist: %d %q, want the 400 it always got", w.Code, w.Body)
	}
	failIdentityReads(s, as, "", "InviteByHash")
	wantStoreOutage(t, "accepting an invite with the invite read failing", accept(link))
	failIdentityReads(s, as, "")
	// The retry an outage asks for has to find the invite unspent.
	if w := accept(link); w.Code != http.StatusOK {
		t.Errorf("the same link once the read works again: %d %s, want 200", w.Code, w.Body)
	}
}

func TestAddMemberTellsAnOutageFromNoSuchUser(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	mkTeamUser(t, as, "newcomer@test")
	tid := createTeamAs(t, s, owner, "Acme")
	add := func(email string) *httptest.ResponseRecorder {
		r := reqAsUser(http.MethodPost, fmt.Sprintf(`{"email":%q,"role":"editor"}`, email), owner)
		r.SetPathValue("id", tid)
		w := httptest.NewRecorder()
		s.addMember(w, r)
		return w
	}

	if w := add("nobody@test"); w.Code != http.StatusNotFound || w.Body.String() != refusalJSON(t, "No Dagweave account uses that email. Invite them instead.") {
		t.Errorf("an address with no account: %d %q, want the 404 it always got", w.Code, w.Body)
	}
	failIdentityReads(s, as, "", "UserByEmail")
	wantStoreOutage(t, "adding a member with the account read failing", add("newcomer@test"))
	failIdentityReads(s, as, "")
	if w := add("newcomer@test"); w.Code != http.StatusOK {
		t.Errorf("the same address once the read works again: %d %s, want 200", w.Code, w.Body)
	}
}

func TestAddGroupMemberTellsAnOutageFromNotATeammate(t *testing.T) {
	s, mem, as := groupsServer(t)
	gid := createGroupAs(t, s, "alice", "acme", "Ops")
	add := func(userID string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.addGroupMember(w, groupReq(http.MethodPost, fmt.Sprintf(`{"userId":%q}`, userID), "alice", "acme", gid, ""))
		return w
	}
	refused := func() int {
		t.Helper()
		events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme"})
		if err != nil {
			t.Fatalf("ListAudit: %v", err)
		}
		n := 0
		for _, e := range events {
			if e.Action == auditActionGroupMemberAdd && e.Outcome == store.AuditOutcomeDenied {
				n++
			}
		}
		return n
	}

	if w := add("carol"); w.Code != http.StatusNotFound || w.Body.String() != refusalJSON(t, "that user is not a member of this team") {
		t.Errorf("a user from another team: %d %q, want the 404 it always got", w.Code, w.Body)
	}
	if n := refused(); n != 1 {
		t.Fatalf("a real non-member filed %d refusals, want 1", n)
	}
	// Only bob's read fails, so alice still passes the manager check first.
	failIdentityReads(s, as, "bob", "GetMembership")
	wantStoreOutage(t, "adding a group member with the membership read failing", add("bob"))
	if n := refused(); n != 1 {
		t.Errorf("the outage filed a not_a_team_member refusal against bob, who is on the team")
	}
	failIdentityReads(s, as, "")
	if w := add("bob"); w.Code != http.StatusOK {
		t.Errorf("adding bob once the read works again: %d %s, want 200", w.Code, w.Body)
	}
}

// teamGone answers GetTeam with the miss, which the memory store can't give for a team that still has members.
type teamGone struct{ *auth.MemoryStore }

func (teamGone) GetTeam(context.Context, string) (auth.Team, error) {
	return auth.Team{}, auth.ErrTeamNotFound
}

func TestTeamSwitchReadsTellAnOutageFromNoTeam(t *testing.T) {
	for _, pane := range []struct {
		name, path string
		handler    func(*Server) http.HandlerFunc
	}{
		{"dispatch scoping", "/api/dispatch-scoping", func(s *Server) http.HandlerFunc { return s.getDispatchScoping }},
		{"run identity approval", "/api/sa-approval", func(s *Server) http.HandlerFunc { return s.getSAApproval }},
	} {
		t.Run(pane.name, func(t *testing.T) {
			s, _, as, _ := specServer(t)
			get := func() *httptest.ResponseRecorder {
				return call(t, s, pane.handler(s), http.MethodGet, pane.path, nil, "alice")
			}

			if w := get(); w.Code != http.StatusOK {
				t.Fatalf("with every read working: %d %s, want 200", w.Code, w.Body)
			}
			s.Auth.Store = teamGone{as}
			if w := get(); w.Code != http.StatusNotFound || w.Body.String() != refusalJSON(t, auth.ErrTeamNotFound.Error()) {
				t.Errorf("a team that isn't there: %d %q, want the 404 it always got", w.Code, w.Body)
			}
			failIdentityReads(s, as, "", "GetTeam")
			wantStoreOutage(t, pane.name+" with the team read failing", get())
		})
	}
}
