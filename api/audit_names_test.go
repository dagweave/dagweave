package api

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestTheTrailNamesWhatItPointsAt(t *testing.T) {
	st := store.NewMemory()
	mine, _ := st.Create([]byte(`{"name":"nightly-etl"}`), "nightly-etl", "", "u1")
	theirs, _ := st.Create([]byte(`{"name":"secret-project"}`), "secret-project", "", "u2")
	runID, err := st.CreateRun(store.Run{OwnerID: "u1", WorkflowID: mine})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, Audit: st, Runs: st}
	record := func(objectType, objectID string, details any) {
		s.recordAudit(reqAs(http.MethodPost, "", "u1"), "u1", "x.y", store.AuditOutcomeSuccess, objectType, objectID, details)
	}
	record("workflow", mine, nil)
	record("workflow", theirs, nil)
	record("run", runID, nil)
	record("workflow", "0123456789abcdef", map[string]string{"name": "old-report"})
	record("workflow", "00000000deadbeef", nil)

	record("workflow", "fedcba9876543210", forwardedDetails(impersonatedDetails(map[string]string{"name": "older-report"}, "u9", "u9@example.com"), "10.0.0.1"))

	get := func(query string) string {
		r := reqAs(http.MethodGet, "", "u1")
		r.URL.RawQuery = query
		w := httptest.NewRecorder()
		s.listAudit(w, r)
		return w.Body.String()
	}
	var views []auditEventView
	if err := json.Unmarshal([]byte(get("")), &views); err != nil {
		t.Fatal(err)
	}
	got := map[string]auditEventView{}
	for _, v := range views {
		got[v.ObjectID] = v
	}
	if v := got[mine]; v.ObjectName != "nightly-etl" || v.ObjectDeleted {
		t.Errorf("workflow row = %+v", v)
	}
	if v := got[theirs]; v.ObjectName != "" {
		t.Errorf("another team's workflow was named %q", v.ObjectName)
	}
	if v := got[runID]; v.ObjectName != "nightly-etl #"+runID[:8] {
		t.Errorf("run row name = %q", v.ObjectName)
	}
	if v := got["0123456789abcdef"]; v.ObjectName != "old-report" || v.ObjectDeleted {
		t.Errorf("deleted workflow with a recorded name = %+v", v)
	}
	if v := got["00000000deadbeef"]; v.ObjectName != "" || !v.ObjectDeleted {
		t.Errorf("deleted workflow with no recorded name = %+v", v)
	}

	if v := got["fedcba9876543210"]; v.ObjectName != "older-report" || v.ObjectDeleted {
		t.Errorf("a name recorded behind a proxy = %+v", v)
	}

	rows, err := csv.NewReader(strings.NewReader(get("format=csv"))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	col := len(rows[0]) - 1
	named := 0
	for _, row := range rows[1:] {
		if row[col] == "nightly-etl" {
			named++
		}
	}
	if rows[0][col] != "object_name" || named != 1 {
		t.Errorf("csv = %v", rows)
	}
}

// A name is what somebody typed, so an exported one must not open as a formula.
func TestTheExportedNameIsNotAFormula(t *testing.T) {
	st := store.NewMemory()
	id, _ := st.Create([]byte(`{"name":"=1+1"}`), "=1+1", "", "u1")
	s := &Server{Store: st, Audit: st, Runs: st}
	s.recordAudit(reqAs(http.MethodPost, "", "u1"), "u1", "x.y", store.AuditOutcomeSuccess, "workflow", id, nil)
	r := reqAs(http.MethodGet, "", "u1")
	r.URL.RawQuery = "format=csv"
	w := httptest.NewRecorder()
	s.listAudit(w, r)
	rows, err := csv.NewReader(w.Body).ReadAll()
	if err != nil || len(rows) != 2 {
		t.Fatalf("csv = %v (%v)", rows, err)
	}
	if got := rows[1][len(rows[1])-1]; got != "'=1+1" {
		t.Fatalf("object_name = %q, want '=1+1", got)
	}
}

// A revoked token is gone from every list, so the row has to keep its name.
func TestARevokedTokenKeepsItsNameInTheTrail(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "CI deploy", scopeRunsRead)

	if w := f.del("/api/tokens/"+tok.ID, sess); w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %s", w.Code, w.Body.String())
	}
	events := f.auditFor(t, uid, auditActionAPITokenRevoke)
	if len(events) != 1 || !strings.Contains(string(events[0].Details), `"name":"CI deploy"`) {
		t.Fatalf("revoke events = %+v, want one that names CI deploy", events)
	}
}
