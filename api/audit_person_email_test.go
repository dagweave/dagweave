package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// A row about a person says who in words: an id alone is not on any screen.
func TestGroupMemberRowsRecordTheEmail(t *testing.T) {
	s, mem, _ := groupsServer(t)
	gid := createGroupAs(t, s, "alice", "acme", "data")
	w := httptest.NewRecorder()
	s.addGroupMember(w, groupReq(http.MethodPost, `{"userId":"bob"}`, "alice", "acme", gid, ""))
	if w.Code != http.StatusOK {
		t.Fatalf("addGroupMember: status %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	s.removeGroupMember(w, groupReq(http.MethodDelete, "", "alice", "acme", gid, "bob"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("removeGroupMember: status %d: %s", w.Code, w.Body.String())
	}
	for _, action := range []string{auditActionGroupMemberAdd, auditActionGroupMemberRemove} {
		events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: action})
		if err != nil || len(events) != 1 {
			t.Fatalf("%s rows = %d, %v; want 1", action, len(events), err)
		}
		var d map[string]string
		if err := json.Unmarshal(events[0].Details, &d); err != nil || d["email"] != "bob@test" || d["userId"] != "bob" {
			t.Fatalf("%s details = %s, %v; want bob's email beside his id", action, events[0].Details, err)
		}
	}
}

// Removing somebody who is not in the group succeeds too, and an id can belong to another team,
// whose people this team's log must not name.
func TestGroupRemovalNamesOnlyWhoWasInTheGroup(t *testing.T) {
	s, mem, as := groupsServer(t)
	gid := createGroupAs(t, s, "alice", "acme", "data")
	invite, err := as.CreateInvite(t.Context(), auth.TeamInvite{TeamID: "acme", Email: "new@test", Role: auth.RoleViewer, TokenHash: "h", ExpiresAt: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	removeInvite := func() *httptest.ResponseRecorder {
		r := groupReq(http.MethodDelete, "", "alice", "acme", gid, "")
		r.SetPathValue("inviteId", invite)
		w := httptest.NewRecorder()
		s.removeGroupInvite(w, r)
		return w
	}
	emails := func() []string {
		events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme", Action: auditActionGroupMemberRemove})
		if err != nil {
			t.Fatalf("ListAudit: %v", err)
		}
		var out []string
		for _, e := range events {
			var d map[string]string
			if err := json.Unmarshal(e.Details, &d); err != nil {
				t.Fatalf("details %s: %v", e.Details, err)
			}
			out = append(out, d["email"])
		}
		return out
	}

	w := httptest.NewRecorder()
	s.removeGroupMember(w, groupReq(http.MethodDelete, "", "alice", "acme", gid, "carol"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("removeGroupMember: status %d: %s", w.Code, w.Body.String())
	}
	if w := removeInvite(); w.Code != http.StatusNoContent {
		t.Fatalf("removeGroupInvite: status %d: %s", w.Code, w.Body.String())
	}
	if got := emails(); !slices.Equal(got, []string{"", ""}) {
		t.Fatalf("emails = %q, want none for people who were not in the group", got)
	}

	if err := as.AddInviteToGroup(t.Context(), invite, gid, time.Now()); err != nil {
		t.Fatalf("AddInviteToGroup: %v", err)
	}
	if w := removeInvite(); w.Code != http.StatusNoContent {
		t.Fatalf("removeGroupInvite: status %d: %s", w.Code, w.Body.String())
	}
	if got := emails(); len(got) != 3 || !slices.Contains(got, "new@test") {
		t.Fatalf("emails = %q, want the invited address once the invite was in the group", got)
	}
}
