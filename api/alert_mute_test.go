package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// membersDown is a team store that cannot list a team's members.
type membersDown struct{ *auth.MemoryStore }

func (membersDown) ListMembers(context.Context, string) ([]auth.TeamMember, error) {
	return nil, errors.New("members unavailable")
}

// Every alert email resolves its owners in one place, and each of the three is
// driven here so that one growing its own list shows up.
func TestAlertMuteSkipsOnlyThatOwner(t *testing.T) {
	ctx := t.Context()
	s, as := teamServer()
	alice := mkTeamUser(t, as, "alice@test")
	bob := mkTeamUser(t, as, "bob@test")
	tid := createTeamAs(t, s, alice, "Acme")
	addMemberDirect(t, as, tid, bob, auth.RoleOwner)

	solo := mkTeamUser(t, as, "solo@test")
	if _, err := as.BackfillPersonalTeams(ctx); err != nil {
		t.Fatalf("BackfillPersonalTeams: %v", err)
	}

	mute := func(teamID string, u auth.User, on bool) {
		t.Helper()
		if err := as.SetAlertMute(ctx, teamID, u.ID, on); err != nil {
			t.Fatalf("SetAlertMute %s: %v", u.Email, err)
		}
	}
	settings := func(teamID, override string) {
		t.Helper()
		if err := as.SetNotificationSettings(ctx, teamID, auth.NotificationSettings{NotifyOnFailure: true, NotifyEmail: override}); err != nil {
			t.Fatalf("SetNotificationSettings: %v", err)
		}
	}
	emailed := func(when string, teams auth.TeamStore, teamID string, want ...string) {
		t.Helper()
		run := store.Run{ID: "run-1", OwnerID: teamID, WorkflowID: "wf-1", Phase: "FAILED"}
		for name, fire := range map[string]func(*runNotifier){
			"failed run":    func(n *runNotifier) { n.NotifyRunFailed(ctx, run) },
			"corrected run": func(n *runNotifier) { n.NotifyRunCorrected(ctx, run) },
			"offline cluster": func(n *runNotifier) {
				n.NotifyConnectorOffline(ctx, store.Connector{ID: "c1", OwnerID: teamID, Name: "prod"}, time.Now())
			},
		} {
			mm := &recordingMailer{}
			fire(NewRunNotifier(teams, as, nil, mm, nil, ""))
			got := []string{}
			for _, c := range mm.calls {
				got = append(got, c.to)
			}
			sort.Strings(got)
			if !slices.Equal(got, want) {
				t.Errorf("%s, %s: emailed %v, want %v", when, name, got, want)
			}
		}
	}

	settings(tid, "")
	emailed("nobody muted", as, tid, "alice@test", "bob@test")
	mute(tid, alice, true)
	emailed("alice muted", as, tid, "bob@test")
	settings(tid, "ops@test")
	emailed("alice muted, with an override", as, tid, "ops@test")
	mute(tid, bob, true)
	emailed("everyone muted, with an override", as, tid, "ops@test")
	settings(tid, "")
	emailed("everyone muted", as, tid)
	mute(tid, alice, false)
	emailed("alice back", as, tid, "alice@test")

	// The id of a personal team is its person's, which is what the fallback reads.
	settings(solo.ID, "")
	emailed("personal team", as, solo.ID, "solo@test")
	mute(solo.ID, solo, true)
	emailed("personal team, muted", as, solo.ID)
	emailed("personal team, muted, members unreadable", membersDown{as}, solo.ID)
	settings(solo.ID, "ops@test")
	emailed("personal team, muted, with an override", as, solo.ID, "ops@test")

	// No owner row at all is the one case the fallback is for.
	settings(solo.ID, "")
	if err := as.RemoveMember(ctx, solo.ID, solo.ID); err != nil {
		t.Fatalf("RemoveMember: %v", err)
	}
	emailed("personal team with no rows", as, solo.ID, "solo@test")
}

func TestAlertMuteIsOwnMembershipOnly(t *testing.T) {
	f := newMemberRouteTeam(t)
	as := f.s.Auth.Store.(*auth.MemoryStore)
	aud := store.NewMemory()
	f.s.Audit = aud
	path := "/api/teams/" + f.tid + "/notifications/mute"
	do := func(method, session, body string) *httptest.ResponseRecorder {
		return throughTheMount(f.s, httptest.NewRequest(method, path, strings.NewReader(body)), session)
	}
	muted := func() map[string]bool {
		t.Helper()
		members, err := as.ListMembers(t.Context(), f.tid)
		if err != nil {
			t.Fatalf("ListMembers: %v", err)
		}
		out := map[string]bool{}
		for _, m := range members {
			out[m.Role.String()] = m.MuteAlerts
		}
		return out
	}
	read := func(session string) bool {
		t.Helper()
		w := do(http.MethodGet, session, "")
		var v alertMuteView
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil || w.Code != http.StatusOK || v.Muted == nil {
			t.Fatalf("read own mute: %d %s (%v)", w.Code, w.Body, err)
		}
		return *v.Muted
	}

	for _, role := range managedRoles {
		session := f.sessions[role]
		if read(session) {
			t.Errorf("%s starts muted", role)
		}
		if w := do(http.MethodPut, session, `{"muted":true}`); w.Code != http.StatusOK {
			t.Fatalf("%s muting themselves: %d %s", role, w.Code, w.Body)
		}
		if !read(session) {
			t.Errorf("%s muted and reads back not muted", role)
		}
		for who, on := range muted() {
			if on != (who == role.String()) {
				t.Errorf("after %s muted, %s muted = %v", role, who, on)
			}
		}
		// A body that names somebody else still only reaches the caller.
		if w := do(http.MethodPut, session, `{"muted":false,"userId":"owner@test"}`); w.Code != http.StatusOK {
			t.Fatalf("%s unmuting themselves: %d %s", role, w.Code, w.Body)
		}
		if read(session) {
			t.Errorf("%s unmuted and reads back muted", role)
		}
	}
	events, err := aud.ListAudit(store.AuditFilter{OwnerID: f.tid, Action: auditActionTeamAlertMute})
	if err != nil || len(events) != 2*len(managedRoles) {
		t.Errorf("audit rows for the mute = %d (%v), want %d", len(events), err, 2*len(managedRoles))
	}

	// Neither of these says which way, so neither may change the setting.
	viewer := f.sessions[auth.RoleViewer]
	if w := do(http.MethodPut, viewer, `{"muted":true}`); w.Code != http.StatusOK {
		t.Fatalf("mute: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{``, `{}`, `{"muted":null}`, `{"muted":"no"}`} {
		if w := do(http.MethodPut, viewer, body); w.Code != http.StatusBadRequest {
			t.Errorf("PUT %q = %d, want 400", body, w.Code)
		}
	}
	if !read(viewer) {
		t.Error("a refused body unmuted the viewer")
	}

	before := muted()
	stranger := mkTeamUser(t, as, "stranger@test")
	outside := teamSession(t, f.s, as, stranger, "")
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		if w := do(method, outside, `{"muted":true}`); w.Code != http.StatusNotFound {
			t.Errorf("%s by a non-member = %d, want 404", method, w.Code)
		}
		if w := do(method, "", `{"muted":true}`); w.Code != http.StatusUnauthorized {
			t.Errorf("%s with no session = %d, want 401", method, w.Code)
		}
	}
	if after := muted(); len(after) != len(before) || after[authz.RoleViewer.String()] != true || after[authz.RoleOwner.String()] {
		t.Errorf("a refused caller changed the team: %v, was %v", after, before)
	}

	// The Slack webhook lives on the team's settings, which stay the managers'.
	r := httptest.NewRequest(http.MethodGet, "/api/teams/"+f.tid+"/notifications", nil)
	if w := throughTheMount(f.s, r, viewer); w.Code != http.StatusForbidden {
		t.Errorf("a viewer reading the team's settings = %d, want 403", w.Code)
	}
}

// An admin acting as somebody may not change who that person hears from.
func TestAlertMuteIsReadOnlyWhileImpersonating(t *testing.T) {
	s, as, _, secret := impServer(t)
	imp := startImp(t, s, as, secret)
	target, err := as.UserByEmail(t.Context(), "target@test")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if err := as.CreateTeam(t.Context(), auth.Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	addMemberDirect(t, as, "acme", target, auth.RoleOwner)
	path := "/api/teams/acme/notifications/mute"
	if w := do(t, s, http.MethodGet, path, "", imp); w.Code != http.StatusOK {
		t.Fatalf("impersonated GET = %d, want 200 (%s)", w.Code, w.Body)
	}
	if w := do(t, s, http.MethodPut, path, `{"muted":true}`, imp); w.Code != http.StatusForbidden {
		t.Fatalf("impersonated PUT = %d, want 403 (%s)", w.Code, w.Body)
	}
}

// Every member may learn which alerts are on and by which way, and nothing about where they go.
func TestNotificationSummaryIsRedactedAndForMembersOnly(t *testing.T) {
	f := newMemberRouteTeam(t)
	as := f.s.Auth.Store.(*auth.MemoryStore)
	f.s.Auth.Mailer = &recordingMailer{}
	const hook, address = "https://hooks.slack.test/T0/secret", "ops@elsewhere.test"
	set := func(email, slack string) {
		t.Helper()
		if err := as.SetNotificationSettings(t.Context(), f.tid, auth.NotificationSettings{
			NotifyOnFailure: true, NotifyEmail: email, SlackWebhookURL: slack, MuteConnectorOffline: true,
		}); err != nil {
			t.Fatalf("SetNotificationSettings: %v", err)
		}
	}
	get := func(session string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/api/teams/"+f.tid+"/notifications/summary", nil)
		return throughTheMount(f.s, r, session)
	}
	want := func(session, body string) {
		t.Helper()
		w := get(session)
		if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != body {
			t.Errorf("summary = %d %s, want %s", w.Code, w.Body, body)
		}
	}

	set(address, hook)
	for _, role := range managedRoles {
		want(f.sessions[role], `{"notifyOnFailure":true,"notifyOnApproval":false,"notifyOnConnectorOffline":false,"email":true,"slack":true}`)
	}
	// The owner is the only one a blank address reaches, so their mute leaves nobody.
	set("", "")
	viewer := f.sessions[auth.RoleViewer]
	want(viewer, `{"notifyOnFailure":true,"notifyOnApproval":false,"notifyOnConnectorOffline":false,"email":true,"slack":false}`)
	owner, err := as.UserByEmail(t.Context(), "owner@test")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	if err := as.SetAlertMute(t.Context(), f.tid, owner.ID, true); err != nil {
		t.Fatalf("SetAlertMute: %v", err)
	}
	want(viewer, `{"notifyOnFailure":true,"notifyOnApproval":false,"notifyOnConnectorOffline":false,"email":false,"slack":false}`)
	set(address, "")
	f.s.Auth.Mailer = nil
	want(viewer, `{"notifyOnFailure":true,"notifyOnApproval":false,"notifyOnConnectorOffline":false,"email":false,"slack":false}`)

	outside := teamSession(t, f.s, as, mkTeamUser(t, as, "stranger@test"), "")
	if w := get(outside); w.Code != http.StatusNotFound {
		t.Errorf("a non-member = %d, want 404", w.Code)
	}
	if w := get(""); w.Code != http.StatusUnauthorized {
		t.Errorf("no session = %d, want 401", w.Code)
	}
}
