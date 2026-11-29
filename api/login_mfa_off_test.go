package api

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// Turning MFA_ENABLED off lets an account with a second factor in on its password.
// That is the operator's call, but the account holder still thinks they have two
// factors, so the login has to leave a trace in the log and in the trail.
func TestLoginWithMFAOffLeavesATraceForAnEnrolledAccount(t *testing.T) {
	s, as := mfaServer()
	aud := store.NewMemory()
	s.Audit = aud
	seedUser(t, as, "enrolled@test", "correct-horse")
	u, err := as.UserByEmail(context.Background(), "enrolled@test")
	if err != nil {
		t.Fatalf("UserByEmail: %v", err)
	}
	enrollAndConfirm(t, s, u)
	s.Auth.MFA = false

	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	w := httptest.NewRecorder()
	s.login(w, credsReq("/api/auth/login", "enrolled@test", "correct-horse"))
	if w.Code != http.StatusOK {
		t.Fatalf("login status %d, want 200: %s", w.Code, w.Body)
	}

	events, err := aud.ListAudit(store.AuditFilter{OwnerID: u.ID, Action: auditActionLogin})
	if err != nil || len(events) != 1 {
		t.Fatalf("login rows = %d, %v; want 1", len(events), err)
	}
	var details map[string]string
	_ = json.Unmarshal(events[0].Details, &details)
	if details["secondFactor"] != "skipped_mfa_disabled" {
		t.Errorf("the login row says nothing about the factor it skipped: %s", events[0].Details)
	}
	if line := logged.String(); !strings.Contains(line, u.ID) || !strings.Contains(line, "MFA_ENABLED is off") {
		t.Errorf("no log line names the account that skipped its factor: %q", line)
	}
}
