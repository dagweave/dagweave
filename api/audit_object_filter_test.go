package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestTheTrailFiltersByWhatWasActedOn(t *testing.T) {
	s, _, aud := auditAuthServer()
	id, err := s.Store.Create([]byte(`{"name":"Weekly-Report","nodes":[],"edges":[]}`), "Weekly-Report", "", "u1")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []store.AuditEvent{
		{Action: "workflow.update", ObjectType: "workflow", ObjectID: id},
		{Action: "workflow.delete", ObjectType: "workflow", ObjectID: "gone-1111", Details: json.RawMessage(`{"name":"weekly-old"}`)},
		{Action: "workflow.update", ObjectType: "workflow", ObjectID: "other-2222", Details: json.RawMessage(`{"name":"nightly"}`)},
		{Action: "auth.login"},
	} {
		e.OwnerID, e.Outcome = "u1", store.AuditOutcomeSuccess
		if _, err := aud.AppendAudit(e); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query string) string {
		t.Helper()
		r := reqAs(http.MethodGet, "", "u1")
		r.URL.RawQuery = query
		w := httptest.NewRecorder()
		s.listAudit(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("list: %d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	objects := func(query string) []string {
		t.Helper()
		var views []auditEventView
		if err := json.Unmarshal([]byte(get(query)), &views); err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, v := range views {
			out = append(out, v.ObjectID)
		}
		slices.Sort(out)
		return out
	}
	both := []string{id, "gone-1111"}
	slices.Sort(both)
	for query, want := range map[string][]string{
		"object=weekly":        both,
		"object=weekly-report": {id},
		"object=OTHER-22":      {"other-2222"},
		"object=nothing":       {},
	} {
		if got := objects(query); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	csv := get("format=csv&object=weekly-report")
	if !strings.Contains(csv, id) || strings.Contains(csv, "other-2222") || strings.Contains(csv, "gone-1111") {
		t.Errorf("export = %s", csv)
	}
}
