package api

import (
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// TestRecordAuditCapturesActor: recordAudit writes an event deriving the actor
// (id + email) from the request context and the source IP from the request.
func TestRecordAuditCapturesActor(t *testing.T) {
	m := store.NewMemory()
	s := &Server{Store: m, Audit: m}

	r := reqAsUser(http.MethodPost, "", auth.User{ID: "u1", Email: "dev@test"})
	s.recordAudit(r, "team-A", "workflow.publish", store.AuditOutcomeSuccess, "workflow", "wf-9", map[string]string{"repo": "x"})

	got, err := m.ListAudit(store.AuditFilter{OwnerID: "team-A"})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("events = %d, want 1", len(got))
	}
	e := got[0]
	if e.ActorUserID != "u1" || e.ActorEmail != "dev@test" {
		t.Errorf("actor = %q/%q, want u1/dev@test", e.ActorUserID, e.ActorEmail)
	}
	if e.Action != "workflow.publish" || e.Outcome != store.AuditOutcomeSuccess || e.ObjectID != "wf-9" {
		t.Errorf("event fields wrong: %+v", e)
	}
	if e.ActorIP == "" {
		t.Error("source IP not captured")
	}
	if len(e.Details) == 0 {
		t.Error("details not recorded")
	}
}

// TestRecordAuditNoopWhenDisabled: with no audit store configured, recordAudit is
// a safe no-op (the byte-identical default).
func TestRecordAuditNoopWhenDisabled(t *testing.T) {
	s := &Server{Store: store.NewMemory()} // Audit nil
	r := reqAsUser(http.MethodPost, "", auth.User{ID: "u1", Email: "dev@test"})
	// Must not panic.
	s.recordAudit(r, "team-A", "auth.login", store.AuditOutcomeFailure, "", "", nil)
}
