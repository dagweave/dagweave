package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
