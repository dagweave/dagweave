package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// A row about a person says who in words: an id alone is not on any screen.
func TestRunIdentityRowsRecordTheSubjectsEmail(t *testing.T) {
	s, mem, _, _ := specServer(t)
	rec := call(t, s, s.createSASpec, "POST", "/api/sa-specs", map[string]any{"name": "nightly", "userId": "bob"}, "alice")
	if rec.Code != http.StatusOK {
		t.Fatalf("createSASpec = %d, body %s", rec.Code, rec.Body.String())
	}
	events := specEvents(t, mem, auditActionSASpecCreate)
	if len(events) != 1 {
		t.Fatalf("%d rows, want 1", len(events))
	}
	var d map[string]string
	if err := json.Unmarshal(events[0].Details, &d); err != nil || d["subjectEmail"] != "bob@test" || d["subjectId"] != "bob" {
		t.Fatalf("details = %s, %v; want bob's email beside his id", events[0].Details, err)
	}
}
