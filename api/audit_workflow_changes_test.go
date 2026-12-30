package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestASaveRecordsWhatChangedByNameOnly(t *testing.T) {
	s, _, aud := auditAuthServer()
	step := func(id, name, image string, x int) string {
		return `{"id":"` + id + `","typeId":"run-container","name":"` + name + `","config":{"image":"` + image + `"},"position":{"x":` + strconv.Itoa(x) + `,"y":0}}`
	}
	doc := func(id, extra string, steps ...string) string {
		return `{"workflowId":"` + id + `","name":"nightly",` + extra + `"nodes":[` + strings.Join(steps, ",") + `],"edges":[]}`
	}
	id, err := s.Store.Create([]byte(doc("", "", step("a", "fetch", "alpine", 0), step("b", "old", "alpine", 1))), "nightly", "", "u1")
	if err != nil {
		t.Fatal(err)
	}
	save := func(body string) map[string]any {
		t.Helper()
		r := reqAs(http.MethodPut, body, "u1")
		r.SetPathValue("id", id)
		w := httptest.NewRecorder()
		s.updateWorkflow(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("save: %d %s", w.Code, w.Body.String())
		}
		events, err := aud.ListAudit(store.AuditFilter{OwnerID: "u1", Limit: 1})
		if err != nil || len(events) != 1 {
			t.Fatalf("trail: %v %v", events, err)
		}
		if strings.Contains(string(events[0].Details), "s3cr3t") {
			t.Fatalf("a value reached the trail: %s", events[0].Details)
		}
		details := map[string]any{}
		if err := json.Unmarshal(events[0].Details, &details); err != nil {
			t.Fatal(err)
		}
		return details
	}
	want := func(got map[string]any, w map[string]any) {
		t.Helper()
		w["name"] = "nightly"
		if !reflect.DeepEqual(got, w) {
			t.Errorf("details = %v, want %v", got, w)
		}
	}

	want(save(doc(id, `"params":[{"name":"token","value":"s3cr3t"}],`, step("a", "fetch", "s3cr3t", 0), step("c", "report", "alpine", 1))), map[string]any{
		"stepsAdded": []any{"report"}, "stepsRemoved": []any{"old"}, "stepsChanged": []any{"fetch"}, "changed": []any{"parameters"},
	})
	// Moving a step on the canvas is not a change.
	want(save(doc(id, `"params":[{"name":"token","value":"s3cr3t"}],`, step("a", "fetch", "s3cr3t", 400), step("c", "report", "alpine", 9))), map[string]any{})

	many := []string{step("a", "fetch", "s3cr3t", 0), step("c", "report", "alpine", 1)}
	for i := range 23 {
		many = append(many, step("m"+strconv.Itoa(i), "extra-"+strconv.Itoa(i), "alpine", i))
	}
	got := save(doc(id, `"params":[{"name":"token","value":"s3cr3t"}],`, many...))
	added, _ := got["stepsAdded"].([]any)
	if len(added) != 21 || added[20] != "and 3 more" {
		t.Errorf("a long list = %v", added)
	}
}

func TestARebuiltStepIsNotBothAddedAndRemoved(t *testing.T) {
	doc := func(edge string, nodes ...string) []byte {
		return []byte(`{"name":"nightly","nodes":[` + strings.Join(nodes, ",") + `],"edges":[` + edge + `]}`)
	}
	node := func(id, name, image string) string {
		return `{"id":"` + id + `","typeId":"run-container","name":"` + name + `","config":{"image":"` + image + `"},"position":{"x":0,"y":0}}`
	}
	wire := func(id, from, to string) string {
		return `{"id":"` + id + `","kind":"control","from":{"nodeId":"` + from + `","port":"out"},"to":{"nodeId":"` + to + `","port":"in"}}`
	}
	before := doc(wire("e1", "a", "b"), node("a", "fetch", "alpine"), node("b", "join", "alpine"))
	for _, tc := range []struct {
		name  string
		after []byte
		want  map[string]any
	}{
		{"same content", doc(wire("e2", "c", "d"), node("c", "fetch", "alpine"), node("d", "join", "alpine")), map[string]any{}},
		{"one differs", doc(wire("e2", "c", "d"), node("c", "fetch", "busybox"), node("d", "join", "alpine")),
			map[string]any{"stepsChanged": []string{"fetch"}}},
		{"rewired", doc(wire("e2", "d", "c"), node("c", "fetch", "alpine"), node("d", "join", "alpine")),
			map[string]any{"changed": []string{"connections"}}},
		{"a second of the same name", doc(wire("e2", "c", "d"), node("c", "fetch", "alpine"), node("d", "join", "alpine"), node("f", "fetch", "alpine")),
			map[string]any{"stepsAdded": []string{"fetch"}}},
	} {
		tc.want["name"] = "nightly"
		if got := workflowChangeDetails(before, tc.after, "nightly"); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: details = %v, want %v", tc.name, got, tc.want)
		}
	}
}
