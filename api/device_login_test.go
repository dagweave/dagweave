package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// deviceFixture is a team, acme, with alice as its owner and bob as a member.
type deviceFixture struct {
	s          *Server
	as         *auth.MemoryStore
	ms         *store.Memory
	alice, bob auth.User
}

func newDeviceFixture(t *testing.T) deviceFixture {
	t.Helper()
	as := auth.NewMemoryStore()
	ms := store.NewMemory()
	ctx := context.Background()
	f := deviceFixture{
		s: &Server{
			Store: ms, Audit: ms, Connectors: ms,
			Auth:         &Auth{Sessions: auth.NewSessions(as, 0), Store: as},
			TeamsEnabled: true,
		},
		as: as, ms: ms,
		alice: mkTeamUser(t, as, "alice@test"),
		bob:   mkTeamUser(t, as, "bob@test"),
	}
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("create team: %v", err)
	}
	for _, m := range []auth.TeamMember{
		{TeamID: "acme", UserID: f.alice.ID, Role: auth.RoleOwner},
		{TeamID: "acme", UserID: f.bob.ID, Role: auth.RoleEditor},
	} {
		if err := as.AddMember(ctx, m); err != nil {
			t.Fatalf("add member: %v", err)
		}
	}
	return f
}

// session signs u in to acme, through provider when it is not blank.
func (f deviceFixture) session(t *testing.T, u auth.User, provider string) *http.Cookie {
	t.Helper()
	token, err := f.s.Auth.Sessions.IssueVia(context.Background(), u.ID, provider)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}
	if err := f.as.SetActiveTeam(context.Background(), auth.HashToken(token), "acme"); err != nil {
		t.Fatalf("pin session to acme: %v", err)
	}
	return &http.Cookie{Name: sessionCookie, Value: token}
}

type deviceStart struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

func (f deviceFixture) start(t *testing.T) deviceStart {
	t.Helper()
	w := httptest.NewRecorder()
	f.s.startDeviceLogin(w, httptest.NewRequest(http.MethodPost, "/api/device/code", strings.NewReader(`{"machine_name":"bobs-laptop"}`)))
	if w.Code != http.StatusOK {
		t.Fatalf("start: status %d, body %s", w.Code, w.Body)
	}
	var d deviceStart
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("decode start: %v", err)
	}
	return d
}

// poll answers the RFC error code, or "" and the body on success.
func (f deviceFixture) poll(t *testing.T, deviceCode string) (string, map[string]string) {
	t.Helper()
	w := httptest.NewRecorder()
	f.s.pollDeviceLogin(w, httptest.NewRequest(http.MethodPost, "/api/device/token", strings.NewReader(`{"device_code":"`+deviceCode+`"}`)))
	var body map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if w.Code == http.StatusOK {
		return "", body
	}
	if w.Code != http.StatusBadRequest {
		t.Fatalf("poll: status %d, body %s", w.Code, w.Body)
	}
	return body["error"], body
}

func (f deviceFixture) decide(t *testing.T, verb, userCode string, c *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	return do(t, f.s, http.MethodPost, "/api/device/"+verb, `{"code":"`+userCode+`"}`, c)
}

func (f deviceFixture) audited(t *testing.T, action string) bool {
	t.Helper()
	events, err := f.ms.ListAudit(store.AuditFilter{OwnerID: "acme"})
	if err != nil {
		t.Fatalf("list audit: %v", err)
	}
	for _, e := range events {
		if e.Action == action {
			return true
		}
	}
	return false
}

func TestDeviceLoginEnrolsAMachineOwnedByWhoeverApproved(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.start(t)
	if d.VerificationURI == "" || d.Interval != 5 || d.ExpiresIn != 600 || len(d.UserCode) != 9 {
		t.Fatalf("the start answer is not what the CLI reads: %+v", d)
	}
	if code, _ := f.poll(t, d.DeviceCode); code != "authorization_pending" {
		t.Fatalf("an unapproved poll answered %q, want authorization_pending", code)
	}

	bob := f.session(t, f.bob, "")
	// Typed the way a person might, lower case and without the dash.
	w := do(t, f.s, http.MethodGet, "/api/device?code="+strings.ToLower(strings.ReplaceAll(d.UserCode, "-", "")), "", bob)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"machineName":"bobs-laptop"`) || !strings.Contains(w.Body.String(), `"teamName":"Acme"`) {
		t.Fatalf("lookup: status %d, body %s", w.Code, w.Body)
	}
	if w := f.decide(t, "approve", d.UserCode, bob); w.Code != http.StatusNoContent {
		t.Fatalf("approve: status %d, body %s", w.Code, w.Body)
	}

	code, got := f.poll(t, d.DeviceCode)
	if code != "" || got["enrollment_token"] == "" {
		t.Fatalf("the approved poll answered %q %v, want an enrolment token", code, got)
	}
	// The token is spent by the same Enroll a cluster uses, so the Local binary needs nothing new.
	cs := NewConnectorService(f.ms, f.ms, nil, nil)
	pub := make([]byte, 32)
	pub[0] = 1
	res, err := cs.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{
		EnrollmentToken: got["enrollment_token"], ConnectorPublicKey: pub, ClusterId: "bobs-laptop",
	}))
	if err != nil || res.Msg.GetConnectorId() != got["connector_id"] {
		t.Fatalf("Enroll with the login's token: %v, %v", res, err)
	}
	c, err := f.ms.GetConnector(got["connector_id"], "acme")
	if err != nil {
		t.Fatalf("the machine is not in acme: %v", err)
	}
	if c.Kind != store.ConnectorKindLocal || c.OwnerUserID != f.bob.ID || c.Name != "bobs-laptop" {
		t.Fatalf("the machine is %+v, want kind local owned by bob", c)
	}

	// A spent code collects nothing a second time.
	if code, _ := f.poll(t, d.DeviceCode); code != "invalid_grant" {
		t.Fatalf("polling a spent code answered %q, want invalid_grant", code)
	}
	if w := f.decide(t, "approve", d.UserCode, bob); w.Code != http.StatusGone {
		t.Fatalf("approving a spent code answered %d, want 410", w.Code)
	}
	for _, a := range []string{auditActionMachineApprove, auditActionMachineEnrol} {
		if !f.audited(t, a) {
			t.Errorf("no %s in acme's audit trail", a)
		}
	}
}

func TestDeviceLoginDenied(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.start(t)
	bob := f.session(t, f.bob, "")
	if w := f.decide(t, "deny", d.UserCode, bob); w.Code != http.StatusNoContent {
		t.Fatalf("deny: status %d, body %s", w.Code, w.Body)
	}
	if code, _ := f.poll(t, d.DeviceCode); code != "access_denied" {
		t.Fatalf("a denied poll answered %q, want access_denied", code)
	}
	if w := f.decide(t, "approve", d.UserCode, bob); w.Code != http.StatusGone {
		t.Fatalf("approving after a denial answered %d, want 410", w.Code)
	}
	if !f.audited(t, auditActionMachineDeny) {
		t.Error("no machine.deny in acme's audit trail")
	}
}

func TestDeviceLoginExpires(t *testing.T) {
	f := newDeviceFixture(t)
	deviceCode, userCode, err := f.ms.CreateDeviceAuth("bobs-laptop", -time.Second)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if code, _ := f.poll(t, deviceCode); code != "expired_token" {
		t.Fatalf("an expired poll answered %q, want expired_token", code)
	}
	bob := f.session(t, f.bob, "")
	if w := do(t, f.s, http.MethodGet, "/api/device?code="+userCode, "", bob); w.Code != http.StatusGone {
		t.Fatalf("looking up an expired code answered %d, want 410", w.Code)
	}
	if w := f.decide(t, "approve", userCode, bob); w.Code != http.StatusGone {
		t.Fatalf("approving an expired code answered %d, want 410", w.Code)
	}
	if code, _ := f.poll(t, "not-a-code"); code != "invalid_grant" {
		t.Fatalf("an unknown device code answered %q, want invalid_grant", code)
	}
}

// A team that signs in with Google keeps its laptops on Google too. The owner who
// turned enforcement on keeps the password session they did it from, which is
// the session this has to refuse.
func TestDeviceLoginRefusesAPasswordSessionInAnSSOTeam(t *testing.T) {
	f := newDeviceFixture(t)
	ctx := context.Background()
	// The domain alice's address is in, since a connection binds nobody outside its own.
	if err := f.as.SaveSSOConnection(ctx, auth.SSOConnection{TeamID: "acme", HDDomain: "test"}); err != nil {
		t.Fatalf("save connection: %v", err)
	}
	if err := f.as.VerifySSOConnection(ctx, "acme", time.Now()); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := f.as.SetSSOEnforced(ctx, "acme", true); err != nil {
		t.Fatalf("enforce: %v", err)
	}
	d := f.start(t)

	w := f.decide(t, "approve", d.UserCode, f.session(t, f.alice, ""))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "Google") {
		t.Fatalf("a password session approved a machine in an SSO team: status %d, body %s", w.Code, w.Body)
	}
	if code, _ := f.poll(t, d.DeviceCode); code != "authorization_pending" {
		t.Fatalf("the refused approval still moved the flow on: %q", code)
	}
	// GitHub is not the team's way in either.
	if w := f.decide(t, "approve", d.UserCode, f.session(t, f.alice, auth.ProviderGitHub)); w.Code != http.StatusForbidden {
		t.Fatalf("a GitHub session approved a machine in a Google team: status %d", w.Code)
	}
	if w := f.decide(t, "approve", d.UserCode, f.session(t, f.alice, auth.ProviderGoogle)); w.Code != http.StatusNoContent {
		t.Fatalf("a Google session could not approve: status %d, body %s", w.Code, w.Body)
	}
}

func TestRemovingAMemberRevokesTheirMachines(t *testing.T) {
	f := newDeviceFixture(t)
	machine, _, err := f.ms.CreateMachine("acme", f.bob.ID, "bobs-laptop")
	if err != nil {
		t.Fatalf("create machine: %v", err)
	}
	alicesMachine, _, _ := f.ms.CreateMachine("acme", f.alice.ID, "alices-laptop")
	cluster, _, _ := f.ms.CreateConnector("acme", "prod")

	w := do(t, f.s, http.MethodDelete, "/api/teams/acme/members/"+f.bob.ID, "", f.session(t, f.alice, ""))
	if w.Code != http.StatusNoContent {
		t.Fatalf("remove bob: status %d, body %s", w.Code, w.Body)
	}
	if _, err := f.ms.GetConnectorByID(machine); err == nil {
		t.Fatal("bob left the team and his machine is still enrolled in it")
	}
	for _, id := range []string{alicesMachine, cluster} {
		if _, err := f.ms.GetConnectorByID(id); err != nil {
			t.Fatalf("removing bob took %s with him: %v", id, err)
		}
	}
	if !f.audited(t, auditActionMachineRevoke) {
		t.Error("no machine.revoke in acme's audit trail")
	}
}

// Signing the same machine in again keeps its row, so its runs stay attached and the plan does not count it twice.
func TestDeviceLoginAgainReusesTheMachine(t *testing.T) {
	f := newDeviceFixture(t)
	bob := f.session(t, f.bob, "")
	cs := NewConnectorService(f.ms, f.ms, nil, nil)
	var ids []string
	for i := byte(1); i <= 2; i++ {
		d := f.start(t)
		if w := f.decide(t, "approve", d.UserCode, bob); w.Code != http.StatusNoContent {
			t.Fatalf("approve %d: status %d, body %s", i, w.Code, w.Body)
		}
		_, got := f.poll(t, d.DeviceCode)
		pub := make([]byte, 32)
		pub[0] = i
		if _, err := cs.Enroll(context.Background(), connect.NewRequest(&connectorv1.EnrollRequest{
			EnrollmentToken: got["enrollment_token"], ConnectorPublicKey: pub, ClusterId: "bobs-laptop",
		})); err != nil {
			t.Fatalf("enrol %d: %v", i, err)
		}
		ids = append(ids, got["connector_id"])
	}
	if ids[0] != ids[1] {
		t.Fatalf("signing in again made a second machine: %v", ids)
	}
	c, _ := f.ms.GetConnectorByID(ids[0])
	if !c.Enrolled || c.PublicKey[0] != 2 {
		t.Fatalf("the machine did not take the new key: %+v", c)
	}
}

// Approved, then removed before the CLI polled: there is no team left to put the machine in.
func TestDeviceLoginRefusesSomebodyRemovedBeforeThePoll(t *testing.T) {
	f := newDeviceFixture(t)
	d := f.start(t)
	if w := f.decide(t, "approve", d.UserCode, f.session(t, f.bob, "")); w.Code != http.StatusNoContent {
		t.Fatalf("approve: status %d", w.Code)
	}
	if err := f.as.RemoveMember(context.Background(), "acme", f.bob.ID); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if code, _ := f.poll(t, d.DeviceCode); code != "access_denied" {
		t.Fatalf("a removed member's machine answered %q, want access_denied", code)
	}
}

// Somebody with no account tried Google from the approval page, so the CLI says so rather than waiting out ten minutes.
func TestDeviceLoginHearsThereIsNoAccount(t *testing.T) {
	f := newDeviceFixture(t)
	f.s.Auth.SignupClosed = true
	f.s.Auth.Google = fakeOAuth{id: "g-stranger", email: "stranger@elsewhere.test"}
	d := f.start(t)

	w := httptest.NewRecorder()
	f.s.oauthLogin(auth.ProviderGoogle)(w, httptest.NewRequest(http.MethodGet, "/api/auth/google?device="+d.UserCode, nil))
	r := httptest.NewRequest(http.MethodGet, "/api/auth/google/callback?code=c&state=", nil)
	var state string
	for _, c := range w.Result().Cookies() {
		r.AddCookie(c)
		if c.Name == f.s.oauthStateCookieName(auth.ProviderGoogle) {
			state = c.Value
		}
	}
	r.URL.RawQuery = "code=c&state=" + state
	w = httptest.NewRecorder()
	f.s.oauthCallback(auth.ProviderGoogle)(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("callback for a stranger: status %d, body %s", w.Code, w.Body)
	}
	code, body := f.poll(t, d.DeviceCode)
	if code != "no_account" || !strings.Contains(body["error_description"], "Ask an admin") {
		t.Fatalf("the CLI heard %q %v, want no_account and where to ask", code, body)
	}
}
