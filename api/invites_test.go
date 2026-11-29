package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/mailer"
)

// tokenFromLink pulls ?token= out of an invite link.
func tokenFromLink(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatalf("parse link %q: %v", link, err)
	}
	tok := u.Query().Get("token")
	if tok == "" {
		t.Fatalf("no token in link %q", link)
	}
	return tok
}

func TestInviteCreateAndAccept(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	tid := createTeamAs(t, s, owner, "Acme")

	// Owner creates an invite; the response carries the accept link.
	cr := reqAsUser(http.MethodPost, `{"email":"invitee@test","role":"editor"}`, owner)
	cr.SetPathValue("id", tid)
	cw := httptest.NewRecorder()
	s.createInvite(cw, cr)
	if cw.Code != http.StatusOK {
		t.Fatalf("createInvite status %d, body %s", cw.Code, cw.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(cw.Body.Bytes(), &res)
	token := tokenFromLink(t, res["link"])

	// The invited user accepts and becomes an editor.
	ar := reqAsUser(http.MethodPost, `{"token":"`+token+`"}`, invitee)
	aw := httptest.NewRecorder()
	s.acceptInvite(aw, ar)
	if aw.Code != http.StatusOK {
		t.Fatalf("acceptInvite status %d, body %s", aw.Code, aw.Body)
	}
	mem, err := as.GetMembership(context.Background(), tid, invitee.ID)
	if err != nil || mem.Role != auth.RoleEditor {
		t.Fatalf("membership after accept = %+v (err %v), want editor", mem, err)
	}

	// The invite is single-use: replaying the same token fails.
	ar2 := reqAsUser(http.MethodPost, `{"token":"`+token+`"}`, invitee)
	aw2 := httptest.NewRecorder()
	s.acceptInvite(aw2, ar2)
	if aw2.Code != http.StatusBadRequest {
		t.Fatalf("replayed invite status %d, want 400", aw2.Code)
	}
}

func TestInviteAcceptWrongEmailRejected(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	_ = mkTeamUser(t, as, "invitee@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	tid := createTeamAs(t, s, owner, "Acme")

	cr := reqAsUser(http.MethodPost, `{"email":"invitee@test","role":"editor"}`, owner)
	cr.SetPathValue("id", tid)
	cw := httptest.NewRecorder()
	s.createInvite(cw, cr)
	var res map[string]string
	_ = json.Unmarshal(cw.Body.Bytes(), &res)
	token := tokenFromLink(t, res["link"])

	// A different signed-in user cannot redeem an invite addressed to someone else.
	ar := reqAsUser(http.MethodPost, `{"token":"`+token+`"}`, outsider)
	aw := httptest.NewRecorder()
	s.acceptInvite(aw, ar)
	if aw.Code != http.StatusForbidden {
		t.Fatalf("wrong-email accept status %d, want 403", aw.Code)
	}
}

func TestInviteCreateRequiresManager(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	outsider := mkTeamUser(t, as, "outsider@test")
	tid := createTeamAs(t, s, owner, "Acme")

	// A non-member cannot invite -> 404 (team not probeable).
	r := reqAsUser(http.MethodPost, `{"email":"x@test","role":"viewer"}`, outsider)
	r.SetPathValue("id", tid)
	w := httptest.NewRecorder()
	s.createInvite(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("outsider createInvite status %d, want 404", w.Code)
	}
}

// The same escalation on a delay. acceptInvite writes inv.Role as issued and
// never looks at who issued it, so an admin's owner invite is an owner whenever
// the mailbox gets round to it.
func TestAdminCannotInviteAsOwner(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	r := reqAsUser(http.MethodPost, `{"email":"outsider@test","role":"owner"}`, admin)
	r.SetPathValue("id", tid)
	w := httptest.NewRecorder()
	s.createInvite(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("admin invites an owner: status %d, want 403", w.Code)
	}
	// Nothing may be left on the table for someone to redeem later.
	invites, err := as.ListInvites(context.Background(), tid)
	if err != nil {
		t.Fatalf("ListInvites: %v", err)
	}
	if len(invites) != 0 {
		t.Fatalf("pending invites = %+v, want none", invites)
	}
}

// An owner may still invite a co-owner, and an admin may still invite below the
// top rung.
func TestLegitimateInvitesStillWork(t *testing.T) {
	s, as := teamServer()
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	cr := reqAsUser(http.MethodPost, `{"email":"invitee@test","role":"owner"}`, owner)
	cr.SetPathValue("id", tid)
	cw := httptest.NewRecorder()
	s.createInvite(cw, cr)
	if cw.Code != http.StatusOK {
		t.Fatalf("owner invites an owner: status %d, body %s", cw.Code, cw.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(cw.Body.Bytes(), &res)

	ar := reqAsUser(http.MethodPost, `{"token":"`+tokenFromLink(t, res["link"])+`"}`, invitee)
	aw := httptest.NewRecorder()
	s.acceptInvite(aw, ar)
	if aw.Code != http.StatusOK {
		t.Fatalf("acceptInvite status %d, body %s", aw.Code, aw.Body)
	}
	if got := roleOf(t, as, tid, invitee.ID); got != auth.RoleOwner {
		t.Fatalf("invitee role = %q, want owner", got)
	}

	ir := reqAsUser(http.MethodPost, `{"email":"editor@test","role":"editor"}`, admin)
	ir.SetPathValue("id", tid)
	iw := httptest.NewRecorder()
	s.createInvite(iw, ir)
	if iw.Code != http.StatusOK {
		t.Fatalf("admin invites an editor: status %d, body %s", iw.Code, iw.Body)
	}
}

func TestInviteBadTokenRejected(t *testing.T) {
	s, as := teamServer()
	u := mkTeamUser(t, as, "u@test")
	r := reqAsUser(http.MethodPost, `{"token":"not-a-real-token"}`, u)
	w := httptest.NewRecorder()
	s.acceptInvite(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("bad token status %d, want 400", w.Code)
	}
}

// inviteMailer records the invite it was asked to send, or refuses it.
type inviteMailer struct {
	capturingMailer
	refuse                     error
	to, inviter, team, mailURL string
}

func (m *inviteMailer) SendInvite(_ context.Context, to, inviter, team, link string) error {
	m.to, m.inviter, m.team, m.mailURL = to, inviter, team, link
	return m.refuse
}

// sendInviteAs runs createInvite and returns its decoded response.
func sendInviteAs(t *testing.T, s *Server, u auth.User, teamID, email string) map[string]string {
	t.Helper()
	r := reqAsUser(http.MethodPost, `{"email":"`+email+`","role":"editor"}`, u)
	r.SetPathValue("id", teamID)
	w := httptest.NewRecorder()
	s.createInvite(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("createInvite status %d, body %s", w.Code, w.Body)
	}
	var res map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	return res
}

// The screen says emailed only off this field, so it has to be the truth: a mailer
// that took the mail, one that refused it, and a box with nothing that sends mail
// are three different sentences for the owner.
func TestAnInviteSaysWhetherItWasEmailed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mailer mailer.Mailer
		want   string
	}{
		{"no mailer at all", nil, inviteMailOff},
		{"the console, which only logs", &mailer.ConsoleMailer{}, inviteMailOff},
		{"a provider that took it", &inviteMailer{}, inviteMailSent},
		{"a provider that refused it", &inviteMailer{refuse: errors.New("resend answered 422 validation_error: nope")}, inviteMailFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, as := teamServer()
			s.Auth.Mailer = tc.mailer
			owner := mkTeamUser(t, as, "owner@test")
			tid := createTeamAs(t, s, owner, "Acme")

			res := sendInviteAs(t, s, owner, tid, "invitee@test")
			if res["mail"] != tc.want {
				t.Fatalf("mail = %q, want %q", res["mail"], tc.want)
			}
			if res["link"] == "" {
				t.Fatal("the response carried no link, so an owner whose mail did not go has nothing to pass on")
			}
		})
	}
}

// Who sent it and which team, off the session and the team row, and the email's
// link is its own: the owner's link is not proof of the mailbox, so the mail must
// not carry it.
func TestTheInviteMailNamesTheInviterAndCarriesItsOwnLink(t *testing.T) {
	s, as := teamServer()
	m := &inviteMailer{}
	s.Auth.Mailer = m
	owner := mkTeamUser(t, as, "owner@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	tid := createTeamAs(t, s, owner, "Acme")

	res := sendInviteAs(t, s, owner, tid, "invitee@test")
	if m.to != "invitee@test" || m.inviter != "owner@test" || m.team != "Acme" {
		t.Fatalf("mailed to=%q inviter=%q team=%q, want invitee@test, owner@test, Acme", m.to, m.inviter, m.team)
	}
	mailed := tokenFromLink(t, m.mailURL)
	if mailed == tokenFromLink(t, res["link"]) {
		t.Fatal("the email carries the owner's own token, so nothing can tell a mailbox from the owner who holds the same link")
	}
	ar := reqAsUser(http.MethodPost, `{"token":"`+mailed+`"}`, invitee)
	aw := httptest.NewRecorder()
	s.acceptInvite(aw, ar)
	if aw.Code != http.StatusOK {
		t.Fatalf("the emailed link does not accept: status %d, body %s", aw.Code, aw.Body)
	}
	if got := roleOf(t, as, tid, invitee.ID); got != auth.RoleEditor {
		t.Fatalf("invitee role = %q after accepting the emailed link, want editor", got)
	}
}

// A refused send is logged, not dropped. The mailer logs Resend's reason; this
// line says which invite it was, and never who it was for.
func TestARefusedInviteMailIsLoggedWithoutTheAddress(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s, as := teamServer()
	s.Auth.Mailer = &inviteMailer{refuse: errors.New("resend answered 403 validation_error: the domain is not verified")}
	owner := mkTeamUser(t, as, "owner@test")
	tid := createTeamAs(t, s, owner, "Acme")

	res := sendInviteAs(t, s, owner, tid, "private-invitee@test")
	for _, want := range []string{res["id"], tid, "the domain is not verified"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log %q never says %q", logged.String(), want)
		}
	}
	if strings.Contains(logged.String(), "private-invitee@test") {
		t.Errorf("the log names the recipient: %q", logged.String())
	}
}

// A second invite to the same address is refused rather than taking a second seat
// and leaving two live links. It points at Resend, which renews the invite in place:
// new links, a new mail, and the old links dead.
func TestResendRenewsTheInviteAndADuplicateIsRefused(t *testing.T) {
	s, as := teamServer()
	m := &inviteMailer{}
	s.Auth.Mailer = m
	owner := mkTeamUser(t, as, "owner@test")
	admin := mkTeamUser(t, as, "admin@test")
	invitee := mkTeamUser(t, as, "invitee@test")
	tid := createTeamAs(t, s, owner, "Acme")
	addMemberDirect(t, as, tid, admin, auth.RoleAdmin)

	first := sendInviteAs(t, s, owner, tid, "invitee@test")
	r := reqAsUser(http.MethodPost, `{"email":"Invitee@Test","role":"viewer"}`, owner)
	r.SetPathValue("id", tid)
	w := httptest.NewRecorder()
	s.createInvite(w, r)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "Resend") {
		t.Fatalf("duplicate invite: status %d %s, want 409 pointing at Resend", w.Code, w.Body)
	}
	if pending, _ := as.ListInvites(context.Background(), tid); len(pending) != 1 {
		t.Fatalf("pending = %d, want the one invite", len(pending))
	}

	resend := func(u auth.User, id string) *httptest.ResponseRecorder {
		t.Helper()
		r := reqAsUser(http.MethodPost, "", u)
		r.SetPathValue("id", tid)
		r.SetPathValue("inviteId", id)
		w := httptest.NewRecorder()
		s.resendInvite(w, r)
		return w
	}
	if w := resend(invitee, first["id"]); w.Code != http.StatusNotFound {
		t.Fatalf("a non-member resending: %d, want 404", w.Code)
	}
	if w := resend(owner, "no-such-invite"); w.Code != http.StatusNotFound {
		t.Fatalf("resending nothing: %d, want 404", w.Code)
	}
	m.to = ""
	w = resend(owner, first["id"])
	if w.Code != http.StatusOK {
		t.Fatalf("resend: %d %s", w.Code, w.Body)
	}
	var again map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &again)
	if again["mail"] != inviteMailSent || m.to != "invitee@test" {
		t.Fatalf("resend mail = %q to %q, want it sent to the invitee", again["mail"], m.to)
	}
	if again["link"] == first["link"] {
		t.Fatal("resend handed back the same link")
	}

	// The link from before the resend is dead; the new one works.
	old := reqAsUser(http.MethodPost, `{"token":"`+tokenFromLink(t, first["link"])+`"}`, invitee)
	ow := httptest.NewRecorder()
	s.acceptInvite(ow, old)
	if ow.Code == http.StatusOK {
		t.Fatal("the link from before the resend still joined the team")
	}
	fresh := reqAsUser(http.MethodPost, `{"token":"`+tokenFromLink(t, again["link"])+`"}`, invitee)
	fw := httptest.NewRecorder()
	s.acceptInvite(fw, fresh)
	if fw.Code != http.StatusOK {
		t.Fatalf("the resent link does not accept: %d %s", fw.Code, fw.Body)
	}

	// An admin cannot hand out a fresh owner link, as they cannot make one.
	r = reqAsUser(http.MethodPost, `{"email":"boss@test","role":"owner"}`, owner)
	r.SetPathValue("id", tid)
	w = httptest.NewRecorder()
	s.createInvite(w, r)
	var boss map[string]string
	_ = json.Unmarshal(w.Body.Bytes(), &boss)
	if w := resend(admin, boss["id"]); w.Code != http.StatusForbidden {
		t.Fatalf("an admin resending an owner invite: %d, want 403", w.Code)
	}
}
