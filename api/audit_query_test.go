package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

func auditGet(target string, u auth.User) *http.Request {
	r := httptest.NewRequest(http.MethodGet, target, nil)
	return r.WithContext(contextWithUser(r.Context(), u))
}

func seedAudit(t *testing.T, aud store.AuditStore, events ...store.AuditEvent) {
	t.Helper()
	for _, e := range events {
		if _, err := aud.AppendAudit(e); err != nil {
			t.Fatalf("AppendAudit: %v", err)
		}
	}
}

func TestListAuditTeamScoped(t *testing.T) {
	s, _, aud := auditAuthServer()
	seedAudit(t, aud,
		store.AuditEvent{OwnerID: "u1", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
		store.AuditEvent{OwnerID: "u1", Action: "auth.logout", Outcome: store.AuditOutcomeSuccess},
		store.AuditEvent{OwnerID: "other", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
	)

	w := httptest.NewRecorder()
	s.listAudit(w, auditGet("/api/audit", auth.User{ID: "u1", Email: "u1@test"}))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	var views []auditEventView
	if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(views) != 2 {
		t.Fatalf("events = %d, want 2 (other team leaked?)", len(views))
	}
}

func TestListAuditActionFilter(t *testing.T) {
	s, _, aud := auditAuthServer()
	seedAudit(t, aud,
		store.AuditEvent{OwnerID: "u1", Action: "auth.login", Outcome: store.AuditOutcomeSuccess},
		store.AuditEvent{OwnerID: "u1", Action: "auth.logout", Outcome: store.AuditOutcomeSuccess},
	)

	w := httptest.NewRecorder()
	s.listAudit(w, auditGet("/api/audit?action=auth.login", auth.User{ID: "u1"}))
	var views []auditEventView
	_ = json.Unmarshal(w.Body.Bytes(), &views)
	if len(views) != 1 || views[0].Action != "auth.login" {
		t.Fatalf("action filter = %+v, want one auth.login", views)
	}
}

func TestListAuditCSVExport(t *testing.T) {
	s, _, aud := auditAuthServer()
	seedAudit(t, aud,
		store.AuditEvent{OwnerID: "u1", ActorEmail: "u1@test", Action: "auth.login", Outcome: store.AuditOutcomeSuccess,
			Details: []byte(`{"reason":"rbac_denied"}`)},
	)

	w := httptest.NewRecorder()
	s.listAudit(w, auditGet("/api/audit?format=csv", auth.User{ID: "u1"}))
	if ct := w.Header().Get("Content-Type"); ct != "text/csv" {
		t.Fatalf("content-type = %q, want text/csv", ct)
	}
	lines := strings.Split(strings.TrimSpace(w.Body.String()), "\n")
	if len(lines) != 2 { // header + one row
		t.Fatalf("csv lines = %d, want 2:\n%s", len(lines), w.Body.String())
	}
	if !strings.HasPrefix(lines[0], "occurred_at,") || !strings.HasSuffix(strings.TrimSpace(lines[0]), ",details,read") {
		t.Errorf("header row = %q, want it to end with the details and read columns", lines[0])
	}
	if !strings.Contains(lines[1], "auth.login") {
		t.Errorf("row missing event: %q", lines[1])
	}
	if !strings.Contains(lines[1], "rbac_denied") {
		t.Errorf("row = %q, want the details carried into the export", lines[1])
	}
}

// Options come off the trail, not the auditAction* constants: a refusal is named
// after the authz capability it wanted, so "workflow.write" is a real action name
// no constant declares. Rebuild the list from constants and it vanishes.
func TestListAuditActionsComeFromTheTrail(t *testing.T) {
	s, _, aud := auditAuthServer()
	refused := auditActionForRefusal(authz.ActionWorkflowWrite)
	seedAudit(t, aud,
		store.AuditEvent{OwnerID: "u1", Action: auditActionLogin, Outcome: store.AuditOutcomeSuccess},
		store.AuditEvent{OwnerID: "u1", Action: refused, Outcome: store.AuditOutcomeDenied},
		store.AuditEvent{OwnerID: "other", Action: auditActionWorkflowPublish, Outcome: store.AuditOutcomeSuccess},
	)

	w := httptest.NewRecorder()
	s.listAuditActions(w, auditGet("/api/audit/actions", auth.User{ID: "u1"}))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	var got []string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	want := []string{auditActionLogin, refused}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Fatalf("actions = %v, want %v", got, want)
	}
}

// The export is the whole trail the filters match, not the page on screen. The
// page is shrunk so seven rows take three reads, and two rows share the instant a
// page ends on, which a strictly-earlier cursor alone would drop.
func TestListAuditCSVExportIsEveryRow(t *testing.T) {
	defer func(n int) { auditExportPage = n }(auditExportPage)
	auditExportPage = 3
	s, _, aud := auditAuthServer()
	base := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	at := []time.Duration{7, 6, 5, 5, 3, 2, 1}
	for i, d := range at {
		seedAudit(t, aud, store.AuditEvent{OwnerID: "u1", Action: "workflow.update", Outcome: store.AuditOutcomeSuccess,
			ObjectType: "workflow", ObjectID: "w" + strconv.Itoa(i), OccurredAt: base.Add(d * time.Second)})
	}
	seedAudit(t, aud, store.AuditEvent{OwnerID: "u1", Action: "auth.login", Outcome: store.AuditOutcomeSuccess,
		OccurredAt: base.Add(4 * time.Second)})

	w := httptest.NewRecorder()
	s.listAudit(w, auditGet("/api/audit?format=csv&action=workflow.update&limit=2", auth.User{ID: "u1"}))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", w.Code, w.Body)
	}
	rows, err := csv.NewReader(strings.NewReader(w.Body.String())).ReadAll()
	if err != nil {
		t.Fatalf("parse csv: %v", err)
	}
	var ids []string
	for _, row := range rows[1:] {
		ids = append(ids, row[8])
	}
	sort.Strings(ids)
	if want := []string{"w0", "w1", "w2", "w3", "w4", "w5", "w6"}; !slices.Equal(ids, want) {
		t.Fatalf("exported %v, want every matching row once: %v", ids, want)
	}
}

// ?objectType= and ?objectId= narrow the trail to one object, which is how a
// deleted workflow's history is found once nothing else names it.
func TestListAuditObjectFilter(t *testing.T) {
	s, _, aud := auditAuthServer()
	seedAudit(t, aud,
		store.AuditEvent{OwnerID: "u1", Action: "workflow.update", Outcome: store.AuditOutcomeSuccess, ObjectType: "workflow", ObjectID: "w1"},
		store.AuditEvent{OwnerID: "u1", Action: "workflow.delete", Outcome: store.AuditOutcomeSuccess, ObjectType: "workflow", ObjectID: "w1"},
		store.AuditEvent{OwnerID: "u1", Action: "workflow.update", Outcome: store.AuditOutcomeSuccess, ObjectType: "workflow", ObjectID: "w2"},
		store.AuditEvent{OwnerID: "u1", Action: "run.cancel", Outcome: store.AuditOutcomeSuccess, ObjectType: "run", ObjectID: "w1"},
	)
	get := func(q string) []auditEventView {
		t.Helper()
		w := httptest.NewRecorder()
		s.listAudit(w, auditGet("/api/audit?"+q, auth.User{ID: "u1"}))
		var views []auditEventView
		if err := json.Unmarshal(w.Body.Bytes(), &views); err != nil {
			t.Fatalf("%s: %d %s", q, w.Code, w.Body)
		}
		return views
	}
	if got := get("objectType=workflow&objectId=w1"); len(got) != 2 {
		t.Fatalf("workflow w1: %d rows, want 2: %+v", len(got), got)
	}
	if got := get("objectType=workflow"); len(got) != 3 {
		t.Fatalf("every workflow: %d rows, want 3", len(got))
	}
}
