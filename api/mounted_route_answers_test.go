// What the routes named in no other test answer, driven through the mux as
// somebody, destructive ones first.
package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// credIDOf is the id the API speaks for a raw authenticator id, which is what the
// listing returns and what the delete path carries.
func credIDOf(rawID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(rawID))
}

// passkeysThroughTheMount lists a caller's registered passkeys through the mux.
func passkeysThroughTheMount(t *testing.T, s *Server, session string) []passkeyResponse {
	t.Helper()
	w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/auth/mfa/webauthn/credentials", nil), session)
	if w.Code != http.StatusOK {
		t.Fatalf("GET credentials = %d, want 200: %s", w.Code, w.Body.String())
	}
	var out []passkeyResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode the passkey list: %v", err)
	}
	return out
}

// deletePasskeyThroughTheMount removes one credential id through the mux.
func deletePasskeyThroughTheMount(s *Server, session, credID string) *httptest.ResponseRecorder {
	return throughTheMount(s, httptest.NewRequest(http.MethodDelete, "/api/auth/mfa/webauthn/credentials/"+credID, nil), session)
}

// TestWebAuthnCredentialsThroughTheMountedRoute is the pair with the most to lose:
// a removal that does not remove leaves a stolen authenticator signing in, and one
// that removes too much locks its owner out. Both directions are only visible on
// the far side of the mount, because the handler takes the user it deletes for out
// of the request context and the route is the only thing that puts one there.
func TestWebAuthnCredentialsThroughTheMountedRoute(t *testing.T) {
	s, as := webauthnServer(t)
	ctx := context.Background()
	seedUser(t, as, "alice@test", "correct-horse-battery")
	seedUser(t, as, "mallory@test", "correct-horse-battery")
	alice, _ := as.UserByEmail(ctx, "alice@test")
	mallory, _ := as.UserByEmail(ctx, "mallory@test")
	insertPasskey(t, as, alice.ID, "alice-laptop")
	insertPasskey(t, as, alice.ID, "alice-phone")
	insertPasskey(t, as, mallory.ID, "mallory-key")

	aliceSession, err := s.Auth.Sessions.Issue(ctx, alice.ID)
	if err != nil {
		t.Fatalf("Issue alice: %v", err)
	}
	mallorySession, err := s.Auth.Sessions.Issue(ctx, mallory.ID)
	if err != nil {
		t.Fatalf("Issue mallory: %v", err)
	}

	if w := throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/auth/mfa/webauthn/credentials", nil), ""); w.Code != http.StatusUnauthorized {
		t.Errorf("list with no session: %d, want 401", w.Code)
	}
	if w := deletePasskeyThroughTheMount(s, "", credIDOf("alice-laptop")); w.Code != http.StatusUnauthorized {
		t.Errorf("delete with no session: %d, want 401", w.Code)
	}

	listed := passkeysThroughTheMount(t, s, aliceSession)
	if len(listed) != 2 {
		t.Fatalf("alice was listed %d passkeys, want her 2: %+v", len(listed), listed)
	}
	for _, c := range listed {
		if c.ID == credIDOf("mallory-key") {
			t.Fatal("alice was listed somebody else's authenticator")
		}
	}

	// Somebody else's credential id is not hers to revoke, and must survive the try.
	if w := deletePasskeyThroughTheMount(s, aliceSession, credIDOf("mallory-key")); w.Code != http.StatusNotFound {
		t.Errorf("alice deleting mallory's key: %d, want 404: %s", w.Code, w.Body.String())
	}
	if got := passkeysThroughTheMount(t, s, mallorySession); len(got) != 1 {
		t.Errorf("mallory holds %d passkeys after alice tried to remove hers, want 1", len(got))
	}

	// The revocation half: the removed key goes and the other one stays.
	if w := deletePasskeyThroughTheMount(s, aliceSession, credIDOf("alice-laptop")); w.Code != http.StatusOK {
		t.Fatalf("alice removing her own laptop key: %d, want 200: %s", w.Code, w.Body.String())
	}
	after := passkeysThroughTheMount(t, s, aliceSession)
	if len(after) != 1 || after[0].ID != credIDOf("alice-phone") {
		t.Fatalf("after removing the laptop key alice holds %+v, want only the phone", after)
	}
	if w := deletePasskeyThroughTheMount(s, aliceSession, credIDOf("alice-laptop")); w.Code != http.StatusNotFound {
		t.Errorf("removing the same key twice: %d, want 404", w.Code)
	}

	// The lockout half: with the last factor gone a password has to be enough again.
	if w := deletePasskeyThroughTheMount(s, aliceSession, credIDOf("alice-phone")); w.Code != http.StatusOK {
		t.Fatalf("alice removing her last passkey: %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := passkeysThroughTheMount(t, s, aliceSession); len(got) != 0 {
		t.Errorf("alice holds %+v after removing both, want none", got)
	}
	w := throughTheMount(s, credsReq("/api/auth/login", "alice@test", "correct-horse-battery"), "")
	if w.Code != http.StatusOK {
		t.Fatalf("alice signing in after removing her passkeys: %d, want 200: %s", w.Code, w.Body.String())
	}
	var login struct {
		MFARequired bool `json:"mfaRequired"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &login); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	if login.MFARequired {
		t.Error("alice removed every passkey and login still demands a second factor she no longer has")
	}
	if !hasSessionCookie(w) {
		t.Error("alice removed every passkey and login handed her no session")
	}
	// Mallory registered hers separately, so removing alice's may not have touched it.
	if got := passkeysThroughTheMount(t, s, mallorySession); len(got) != 1 {
		t.Errorf("mallory holds %d passkeys after alice emptied hers, want 1", len(got))
	}
	u, err := as.UserByEmail(ctx, "mallory@test")
	if err != nil {
		t.Fatalf("UserByEmail mallory: %v", err)
	}
	if !u.MFAEnabled {
		t.Error("mallory still holds a passkey but her MFA was turned off")
	}
}

// mountedTeamServer is groupsServer with sessions wired, so a request can arrive
// as a cookie instead of a context somebody built. Invites need a store too.
func mountedTeamServer(t *testing.T) (*Server, *store.Memory, *auth.MemoryStore) {
	t.Helper()
	s, mem, as := groupsServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	return s, mem, as
}

// sessionFor issues a cookie pinned to acme, which is the team every fixture here
// puts its people in.
func sessionFor(t *testing.T, s *Server, as *auth.MemoryStore, userID string) string {
	t.Helper()
	token, err := s.Auth.Sessions.Issue(context.Background(), userID)
	if err != nil {
		t.Fatalf("Issue %s: %v", userID, err)
	}
	if err := as.SetActiveTeam(context.Background(), auth.HashToken(token), "acme"); err != nil {
		t.Fatalf("SetActiveTeam %s: %v", userID, err)
	}
	return token
}

// TestGroupMemberRemoveThroughTheMountedRoute: taking somebody out of a group is a
// permission change, so the assertion is what the group holds afterwards and what
// the checker then answers, rather than the status code. The roles either side of
// the gate are here because a removal an editor can drive is a removal anybody on
// the team can drive.
func TestGroupMemberRemoveThroughTheMountedRoute(t *testing.T) {
	s, mem, as := mountedTeamServer(t)
	alice := sessionFor(t, s, as, "alice")
	bobSession := sessionFor(t, s, as, "bob")

	gs, _ := s.groupStore()
	ctx := context.Background()
	if err := gs.CreateGroup(ctx, auth.Group{ID: "g1", TeamID: "acme", Name: "oncall"}); err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	for _, uid := range []string{"bob", "dave"} {
		if err := gs.AddGroupMember(ctx, auth.GroupMember{GroupID: "g1", UserID: uid}); err != nil {
			t.Fatalf("AddGroupMember %s: %v", uid, err)
		}
	}
	// dave is a viewer, so anything he can run he can only run through the group.
	wfID, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	obj := ownedWorkflowObj(t, mem, wfID, "acme")
	if err := s.Authz.Grant(ctx, obj, authz.RelationRunner, authz.Subject{GroupID: "g1"}); err != nil {
		t.Fatalf("Grant to the group: %v", err)
	}
	if err := s.authorize(reqAsTeam(http.MethodGet, "", "dave", "acme"), authz.ActionWorkflowRun, obj); err != nil {
		t.Fatalf("dave cannot run through the group before anything was removed: %v", err)
	}
	path := "/api/teams/acme/groups/g1/members/"
	remove := func(session, userID string) *httptest.ResponseRecorder {
		return throughTheMount(s, httptest.NewRequest(http.MethodDelete, path+userID, nil), session)
	}
	members := func() []string {
		t.Helper()
		got, err := gs.ListGroupMembers(ctx, "g1")
		if err != nil {
			t.Fatalf("ListGroupMembers: %v", err)
		}
		ids := make([]string, 0, len(got))
		for _, m := range got {
			ids = append(ids, m.UserID)
		}
		return ids
	}

	if w := remove("", "bob"); w.Code != http.StatusUnauthorized {
		t.Errorf("remove with no session: %d, want 401", w.Code)
	}
	if w := remove(bobSession, "dave"); w.Code != http.StatusForbidden {
		t.Errorf("an editor removing somebody: %d, want 403", w.Code)
	}
	if got := members(); len(got) != 2 {
		t.Fatalf("the group holds %v after two refused removals, want both members", got)
	}

	if w := remove(alice, "dave"); w.Code != http.StatusNoContent {
		t.Fatalf("an admin removing a member: %d, want 204: %s", w.Code, w.Body.String())
	}
	got := members()
	if len(got) != 1 || got[0] != "bob" {
		t.Fatalf("the group holds %v after removing dave, want bob alone", got)
	}
	// The row going is half of it; the access it carried has to go with it.
	if err := s.authorize(reqAsTeam(http.MethodGet, "", "dave", "acme"), authz.ActionWorkflowRun, obj); err == nil {
		t.Error("dave was taken out of the group and can still run what the group could")
	}
	if err := s.authorize(reqAsTeam(http.MethodGet, "", "bob", "acme"), authz.ActionWorkflowRun, obj); err != nil {
		t.Errorf("bob is still in the group and lost the run dave's removal should not have touched: %v", err)
	}
	// The team membership is a different row, and the group removal may not take it.
	if _, err := as.GetMembership(ctx, "acme", "dave"); err != nil {
		t.Errorf("dave left acme when he was taken out of one of its groups: %v", err)
	}
}

// TestTeamInvitesThroughTheMountedRoute: an invite is a pending grant of access, so
// the listing has to show the ones outstanding and the revoke has to make one stop
// working. Revoking is the half worth driving, because a link that still redeems
// after somebody cancelled it is silent.
func TestTeamInvitesThroughTheMountedRoute(t *testing.T) {
	s, _, as := mountedTeamServer(t)
	alice := sessionFor(t, s, as, "alice")
	bobSession := sessionFor(t, s, as, "bob")

	create := func(email string) (id, token string) {
		t.Helper()
		body := strings.NewReader(`{"email":"` + email + `","role":"editor"}`)
		w := throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/teams/acme/invites", body), alice)
		if w.Code != http.StatusOK {
			t.Fatalf("createInvite %s: %d: %s", email, w.Code, w.Body.String())
		}
		var res map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode invite: %v", err)
		}
		return res["id"], tokenFromLink(t, res["link"])
	}
	list := func(session string) *httptest.ResponseRecorder {
		return throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/teams/acme/invites", nil), session)
	}

	first, firstToken := create("one@test")
	second, _ := create("two@test")

	if w := list(""); w.Code != http.StatusUnauthorized {
		t.Errorf("list invites with no session: %d, want 401", w.Code)
	}
	if w := list(bobSession); w.Code != http.StatusForbidden {
		t.Errorf("an editor listing pending invites: %d, want 403", w.Code)
	}
	w := list(alice)
	if w.Code != http.StatusOK {
		t.Fatalf("an admin listing invites: %d: %s", w.Code, w.Body.String())
	}
	var listed []inviteView
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode the invite list: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("the listing has %d invites, want the 2 just created: %+v", len(listed), listed)
	}
	for _, inv := range listed {
		if inv.Email == "" || inv.Role == "" || inv.ExpiresAt == "" {
			t.Errorf("an invite came back with a field missing: %+v", inv)
		}
	}

	revoke := func(session, id string) *httptest.ResponseRecorder {
		return throughTheMount(s, httptest.NewRequest(http.MethodDelete, "/api/teams/acme/invites/"+id, nil), session)
	}
	if w := revoke(bobSession, first); w.Code != http.StatusForbidden {
		t.Errorf("an editor revoking an invite: %d, want 403", w.Code)
	}
	if w := revoke(alice, first); w.Code != http.StatusNoContent {
		t.Fatalf("an admin revoking an invite: %d, want 204: %s", w.Code, w.Body.String())
	}
	after := list(alice)
	var remaining []inviteView
	if err := json.Unmarshal(after.Body.Bytes(), &remaining); err != nil {
		t.Fatalf("decode the listing after the revoke: %v", err)
	}
	if len(remaining) != 1 || remaining[0].ID != second {
		t.Fatalf("after revoking one invite the listing holds %+v, want the other one alone", remaining)
	}
	// Disappearing from the listing is not the point; the link has to stop working.
	seedUser(t, as, "one@test", "correct-horse-battery")
	one, err := as.UserByEmail(context.Background(), "one@test")
	if err != nil {
		t.Fatalf("UserByEmail one@test: %v", err)
	}
	oneSession, err := s.Auth.Sessions.Issue(context.Background(), one.ID)
	if err != nil {
		t.Fatalf("Issue one@test: %v", err)
	}
	accept := throughTheMount(s, httptest.NewRequest(http.MethodPost, "/api/invites/accept",
		strings.NewReader(`{"token":"`+firstToken+`"}`)), oneSession)
	if accept.Code == http.StatusOK {
		t.Fatal("a revoked invite link still joined its holder to the team")
	}
	if _, err := as.GetMembership(context.Background(), "acme", one.ID); err == nil {
		t.Error("the holder of a revoked invite is in acme")
	}
	// The store says not-found rather than refused so an id cannot be probed.
	for _, id := range []string{first, "no-such-invite"} {
		if w := revoke(alice, id); w.Code != http.StatusNotFound {
			t.Errorf("revoking %q, which is not there: %d, want 404: %s", id, w.Code, w.Body.String())
		}
	}
}

// TestDispatchScopingThroughTheMountedRoute drives the switch that decides whether
// a run may reach a connector. The read and the write have to agree: a mode the GET
// reports but the PUT never stored, or the other way, is a team that thinks it is
// enforcing and is not.
func TestDispatchScopingThroughTheMountedRoute(t *testing.T) {
	s, _, as, _, _ := scopeServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	alice := sessionFor(t, s, as, "alice")
	bobSession := sessionFor(t, s, as, "bob")

	get := func(session string) *httptest.ResponseRecorder {
		return throughTheMount(s, httptest.NewRequest(http.MethodGet, "/api/dispatch-scoping", nil), session)
	}
	put := func(session, mode string) *httptest.ResponseRecorder {
		body := strings.NewReader(`{"mode":"` + mode + `"}`)
		return throughTheMount(s, httptest.NewRequest(http.MethodPut, "/api/dispatch-scoping", body), session)
	}
	mode := func(w *httptest.ResponseRecorder) string {
		t.Helper()
		var res map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatalf("decode the mode: %v", err)
		}
		return res["mode"]
	}
	stored := func() string {
		t.Helper()
		tm, err := as.GetTeam(context.Background(), "acme")
		if err != nil {
			t.Fatalf("GetTeam: %v", err)
		}
		return tm.DispatchScoping
	}

	if w := get(""); w.Code != http.StatusUnauthorized {
		t.Errorf("read the mode with no session: %d, want 401", w.Code)
	}
	if w := put("", auth.DispatchScopingEnforce); w.Code != http.StatusUnauthorized {
		t.Errorf("set the mode with no session: %d, want 401", w.Code)
	}
	if w := put(bobSession, auth.DispatchScopingEnforce); w.Code != http.StatusForbidden {
		t.Errorf("an editor turning enforcement on: %d, want 403", w.Code)
	}
	if got := stored(); got == auth.DispatchScopingEnforce {
		t.Fatal("an editor turned enforcement on")
	}

	// A team nobody configured reads as off rather than as an empty string.
	if w := get(alice); w.Code != http.StatusOK || mode(w) != auth.DispatchScopingOff {
		t.Fatalf("an unconfigured team reads %d/%q, want 200/off", w.Code, mode(w))
	}
	if w := put(alice, "sometimes"); w.Code != http.StatusBadRequest {
		t.Errorf("a mode that is neither off nor enforce: %d, want 400", w.Code)
	}
	if w := put(alice, auth.DispatchScopingEnforce); w.Code != http.StatusOK || mode(w) != auth.DispatchScopingEnforce {
		t.Fatalf("turning enforcement on: %d/%q, want 200/enforce: %s", w.Code, mode(w), w.Body.String())
	}
	if got := stored(); got != auth.DispatchScopingEnforce {
		t.Fatalf("the team row holds %q after the switch went on, want enforce", got)
	}
	if w := get(alice); mode(w) != auth.DispatchScopingEnforce {
		t.Errorf("the read reports %q while the row holds enforce", mode(w))
	}
	if w := put(alice, auth.DispatchScopingOff); w.Code != http.StatusOK {
		t.Fatalf("turning enforcement off: %d: %s", w.Code, w.Body.String())
	}
	if got := stored(); got != auth.DispatchScopingOff {
		t.Fatalf("the team row holds %q after the switch went off, want off", got)
	}
	if w := get(alice); mode(w) != auth.DispatchScopingOff {
		t.Errorf("the read reports %q while the row holds off", mode(w))
	}
}
