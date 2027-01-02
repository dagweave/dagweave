package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

func TestMCPRunToolsNameStopRunAndApproval(t *testing.T) {
	seen := 0
	for _, tool := range mcpToolset {
		if tool.name == "dagweave_terminate_run" {
			seen++
			if !strings.Contains(tool.desc, "Stop run") || !strings.Contains(tool.desc, "Skip exit handlers") ||
				strings.Contains(tool.desc, "Terminate run in the run view") {
				t.Errorf("terminate description = %q", tool.desc)
			}
		}
		for _, a := range tool.args {
			if a.name == "phase" {
				seen++
				if !strings.Contains(a.desc, "approval lists the runs waiting for approval") {
					t.Errorf("%s phase = %q", tool.name, a.desc)
				}
			}
		}
	}
	if seen < 3 {
		t.Fatalf("checked only %d descriptions", seen)
	}
}

func TestScopeGrantAndRevokeRowsNameTheArgoInstance(t *testing.T) {
	s, mem, _, connID, _ := scopeServer(t)
	for _, instance := range []string{"inst-a", "inst-b", ""} {
		// A grant for a whole cluster takes no instance.
		ns := "team-ns"
		if instance == "" {
			ns = ""
		}
		sc := grantScope(t, s, `{"connectorId":"`+connID+`","argoInstanceId":"`+instance+`","namespace":"`+ns+`","userId":"bob"}`)
		r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
		r.SetPathValue("scopeId", sc)
		r.SetPathValue("userId", "bob")
		w := httptest.NewRecorder()
		s.revokeDispatchScope(w, r)
		if w.Code != http.StatusNoContent {
			t.Fatalf("revoke = %d %s", w.Code, w.Body)
		}
		events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 2})
		if err != nil || len(events) != 2 {
			t.Fatalf("events = %v (%v)", events, err)
		}
		for _, e := range events {
			var d map[string]string
			if err := json.Unmarshal(e.Details, &d); err != nil {
				t.Fatal(err)
			}
			got, has := d["argoInstanceId"]
			if got != instance || has != (instance != "") {
				t.Errorf("%s details = %s, want instance %q", e.Action, e.Details, instance)
			}
		}
		time.Sleep(time.Millisecond)
	}
}

func grantScope(t *testing.T, s *Server, body string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.grantDispatchScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	var v dispatchScopeView
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatalf("grant = %d %s", w.Code, w.Body)
	}
	return v.ID
}

type failedMachineDelete struct{ *machineStore }

func (failedMachineDelete) DeleteConnector(string, string) error { return store.ErrNotFound }

func TestDeletingAnUnknownMachineSaysMachine(t *testing.T) {
	m := newMachinesTeam(t, "")
	ask := func(u auth.User, id string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := reqAsTeamMember(http.MethodDelete, "", u, m.team)
		r.SetPathValue("id", id)
		m.s.deleteMachine(w, r)
		if w.Code != http.StatusNotFound || strings.TrimSpace(w.Body.String()) != `{"error":"machine not found"}` {
			t.Errorf("delete %s = %d %s", id, w.Code, w.Body)
		}
	}
	ask(m.owner, "no-such-machine")
	ask(m.owner, m.cluster)
	ask(m.member, m.ownerMac)
	m.s.Connectors = failedMachineDelete{m.st}
	ask(m.owner, m.ownerMac)
}

func auditViews(t *testing.T, s *Server, query string) []auditEventView {
	t.Helper()
	r := reqAsTeam(http.MethodGet, "", "alice", "acme")
	r.URL.RawQuery = query
	w := httptest.NewRecorder()
	s.listAudit(w, r)
	var views []auditEventView
	if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
		t.Fatalf("audit = %d %s", w.Code, w.Body)
	}
	return views
}

func TestGroupMemberRowsKeepTheGroupName(t *testing.T) {
	s, mem, as := groupsServer(t)
	id := createGroupAs(t, s, "alice", "acme", "Platform")
	if _, err := as.CreateInvite(context.Background(), auth.TeamInvite{ID: "inv1", TeamID: "acme", Email: "new@test", Role: auth.RoleEditor,
		TokenHash: "h", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	add := func(uid, body string) {
		s.addGroupMember(httptest.NewRecorder(), groupReq(http.MethodPost, body, uid, "acme", id, ""))
	}
	add("alice", `{"userId":"bob"}`)
	add("alice", `{"userId":"carol"}`)
	add("alice", `{"inviteId":"inv1"}`)
	add("alice", `{"inviteId":"nope"}`)
	add("bob", `{"userId":"dave"}`)
	r := groupReq(http.MethodDelete, "", "alice", "acme", id, "")
	r.SetPathValue("inviteId", "inv1")
	s.removeGroupInvite(httptest.NewRecorder(), r)
	s.removeGroupMember(httptest.NewRecorder(), groupReq(http.MethodDelete, "", "alice", "acme", id, "bob"))
	s.removeGroupMember(httptest.NewRecorder(), groupReq(http.MethodDelete, "", "bob", "acme", id, "bob"))
	scoped := groupReq(http.MethodPost, "", "alice", "acme", id, "")
	s.auditScopeRefusal(scoped, "acme", "POST /api/v1/teams/{id}/groups/{groupId}/members", "team:write")
	mapped := auth.Group{ID: "m1", TeamID: "acme", Name: "From directory", Source: auth.GroupSourceIDP}
	s.editableGroup(httptest.NewRecorder(), scoped, mapped, auditActionGroupMemberAdd)
	// Another team's group is never named.
	theirs := "g2"
	if err := as.CreateGroup(context.Background(), auth.Group{ID: theirs, TeamID: "other", Name: "Secret", Source: auth.GroupSourceManual}); err != nil {
		t.Fatal(err)
	}
	s.addGroupMember(httptest.NewRecorder(), groupReq(http.MethodPost, `{"userId":"carol"}`, "carol", "acme", theirs, ""))

	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, e := range events {
		if e.Action != auditActionGroupMemberAdd && e.Action != auditActionGroupMemberRemove {
			continue
		}
		want := map[string]string{id: "Platform", "m1": "From directory", theirs: ""}[e.ObjectID]
		if got := recordedName(e); got != want {
			t.Errorf("%s %s %s: name = %q, want %q", e.Action, e.Outcome, e.Details, got, want)
		}
		rows++
	}
	if rows != 11 {
		t.Fatalf("member rows = %d, want 11", rows)
	}
}

func TestOlderAuditRowsFindANameOrSayNone(t *testing.T) {
	s, mem, as := groupsServer(t)
	ctx := context.Background()
	record := func(owner, action, outcome, objectType, objectID string, details map[string]string) {
		if _, err := mem.AppendAudit(store.AuditEvent{OwnerID: owner, Action: action, Outcome: outcome,
			ObjectType: objectType, ObjectID: objectID, Details: mustJSON(t, details)}); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	older := func(objectType, objectID string) {
		record("acme", "x.older", store.AuditOutcomeSuccess, objectType, objectID, map[string]string{"userId": "bob"})
	}
	record("acme", auditActionGroupCreate, store.AuditOutcomeSuccess, "group", "gone", map[string]string{"name": "Old name"})
	older("group", "gone")
	record("acme", auditActionGroupDelete, store.AuditOutcomeSuccess, "group", "gone", map[string]string{"name": "Platform"})
	// Neither a refusal's words nor another team's rows name anything.
	record("acme", auditActionGroupUpdate, store.AuditOutcomeDenied, "group", "gone", map[string]string{"name": "Typed"})
	older("group", "lost")
	record("other", auditActionGroupDelete, store.AuditOutcomeSuccess, "group", "lost", map[string]string{"name": "Secret"})

	mint := func(tok auth.APIToken) string {
		tok.TokenHash, tok.CreatedAt = tok.Name, time.Now()
		id, err := as.CreateAPIToken(ctx, tok)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	personal := mint(auth.APIToken{UserID: "bob", Kind: auth.APITokenKindPersonal, TeamID: "acme", Name: "bob laptop"})
	team := mint(auth.APIToken{Kind: auth.APITokenKindTeam, TeamID: "acme", Name: "ci"})
	foreign := mint(auth.APIToken{UserID: "carol", Kind: auth.APITokenKindPersonal, TeamID: "other", Name: "carol secret"})
	if err := as.RevokeAPIToken(ctx, personal, "bob", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := as.RevokeTeamToken(ctx, team, "acme", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{personal, team, foreign} {
		older("api_token", id)
	}

	want := map[string]string{"gone": "Platform", "lost": "", personal: "bob laptop", team: "ci", foreign: ""}
	for _, v := range auditViews(t, s, "action=x.older") {
		name, ok := want[v.ObjectID]
		if !ok || v.ObjectName != name {
			t.Errorf("%s %s: name = %q, want %q", v.ObjectType, v.ObjectID, v.ObjectName, name)
		}
		if name == "" && !v.ObjectDeleted {
			t.Errorf("%s %s does not say its name is gone", v.ObjectType, v.ObjectID)
		}
		delete(want, v.ObjectID)
	}
	if len(want) != 0 {
		t.Errorf("rows missing: %v", want)
	}

	for part, id := range map[string]string{"platf": "gone", "bob lap": personal} {
		var got []string
		for _, v := range auditViews(t, s, "action=x.older&object="+strings.ReplaceAll(part, " ", "+")) {
			got = append(got, v.ObjectID)
		}
		if !slices.Equal(got, []string{id}) {
			t.Errorf("search %q = %v, want %s", part, got, id)
		}
	}
	for _, secret := range []string{"secret", "typed"} {
		if got := auditViews(t, s, "action=x.older&object="+secret); len(got) != 0 {
			t.Errorf("search %q = %+v", secret, got)
		}
	}

	// A lookup that failed can't say the name is lost.
	s.Audit = unnamedAudit{mem}
	for _, v := range auditViews(t, s, "action=x.older") {
		if v.ObjectID == "gone" && v.ObjectDeleted {
			t.Errorf("a failed lookup reads as a lost name: %+v", v)
		}
	}
}

type unnamedAudit struct{ store.AuditStore }

func (unnamedAudit) ListAuditNames(string, []string) (map[string]map[string]string, error) {
	return nil, errors.New("down")
}

func TestGroupMemberRowsCarryTheEmail(t *testing.T) {
	s, mem, as := groupsServer(t)
	id := createGroupAs(t, s, "alice", "acme", "Platform")
	if _, err := as.CreateInvite(context.Background(), auth.TeamInvite{ID: "inv1", TeamID: "acme", Email: "new@test", Role: auth.RoleEditor,
		TokenHash: "h", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	add := func(body string) {
		s.addGroupMember(httptest.NewRecorder(), groupReq(http.MethodPost, body, "alice", "acme", id, ""))
	}
	add(`{"userId":"bob"}`)
	add(`{"userId":"carol"}`)
	add(`{"inviteId":"inv1"}`)
	r := groupReq(http.MethodDelete, "", "alice", "acme", id, "")
	r.SetPathValue("inviteId", "inv1")
	s.removeGroupInvite(httptest.NewRecorder(), r)
	s.removeGroupMember(httptest.NewRecorder(), groupReq(http.MethodDelete, "", "alice", "acme", id, "bob"))
	// Nor is a pending invite that was never in the group said to have left it.
	if _, err := as.CreateInvite(context.Background(), auth.TeamInvite{ID: "inv2", TeamID: "acme", Email: "elsewhere@test", Role: auth.RoleEditor,
		TokenHash: "h2", CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	r = groupReq(http.MethodDelete, "", "alice", "acme", id, "")
	r.SetPathValue("inviteId", "inv2")
	s.removeGroupInvite(httptest.NewRecorder(), r)
	// Removing somebody who was never in the group succeeds, and must not show this team their address.
	s.removeGroupMember(httptest.NewRecorder(), groupReq(http.MethodDelete, "", "alice", "acme", id, "carol"))

	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, e := range events {
		if e.Action != auditActionGroupMemberAdd && e.Action != auditActionGroupMemberRemove {
			continue
		}
		var d map[string]string
		if err := json.Unmarshal(e.Details, &d); err != nil {
			t.Fatal(err)
		}
		got = append(got, strings.Join([]string{e.Action, string(e.Outcome), d["userId"] + d["inviteId"], d["email"]}, " "))
	}
	slices.Sort(got)
	want := []string{
		"group.member.add denied carol ",
		"group.member.add success bob bob@test",
		"group.member.add success inv1 new@test",
		"group.member.remove success bob bob@test",
		"group.member.remove success carol ",
		"group.member.remove success inv1 new@test",
		"group.member.remove success inv2 ",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
}
