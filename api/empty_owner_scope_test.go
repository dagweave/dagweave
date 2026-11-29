// These routes list or read a team's workflows by id. Team A must see only team A's:
// never team B's, and never a row with an empty owner, such as the bundled examples.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

func TestTeamSeesOnlyItsOwnWorkflows(t *testing.T) {
	st := store.NewMemory()
	st.Seed("ci-build-test-deploy", "Test a repo and deploy it if it passes", json.RawMessage(`{"name":"example"}`))
	mine, _ := st.Create(json.RawMessage(`{"name":"a"}`), "team-a-flow", "", "team-a")
	theirs, _ := st.Create(json.RawMessage(`{"name":"b"}`), "team-b-flow", "", "team-b")
	for _, id := range []string{"ci-build-test-deploy", theirs} {
		owner := "team-b"
		if id == "ci-build-test-deploy" {
			owner = store.GlobalOwner
		}
		if _, err := st.CreateRun(store.Run{OwnerID: owner, WorkflowID: id, Phase: "FAILED", CreatedAt: time.Now()}); err != nil {
			t.Fatalf("CreateRun: %v", err)
		}
	}
	s := &Server{Store: st, Runs: st, Dispatcher: NewDispatcher()}

	lists := map[string]http.HandlerFunc{
		"GET /api/metrics/workflows": s.workflowsHealth,
		"GET /api/workflows":         s.listWorkflows,
		"GET /api/runs":              s.listRuns,
	}
	for name, h := range lists {
		w := httptest.NewRecorder()
		h(w, reqAs(http.MethodGet, "", "team-a"))
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d: %s", name, w.Code, w.Body)
		}
		body := w.Body.String()
		for _, leak := range []string{"ci-build-test-deploy", "Test a repo", theirs, "team-b-flow"} {
			if strings.Contains(body, leak) {
				t.Errorf("%s shows team-a %q: %s", name, leak, body)
			}
		}
		if name != "GET /api/runs" && !strings.Contains(body, mine) {
			t.Errorf("%s is missing team-a's own workflow %s: %s", name, mine, body)
		}
	}

	byID := map[string]http.HandlerFunc{
		"GET /api/workflows/{id}":         s.getWorkflow,
		"GET /api/workflows/{id}/runs":    s.listWorkflowRuns,
		"GET /api/workflows/{id}/metrics": s.workflowMetrics,
	}
	for name, h := range byID {
		w := httptest.NewRecorder()
		h(w, wfReqAs(http.MethodGet, "team-a", mine, ""))
		if w.Code != http.StatusOK {
			t.Fatalf("%s on team-a's own workflow: status %d: %s", name, w.Code, w.Body)
		}
		for _, id := range []string{"ci-build-test-deploy", theirs} {
			w := httptest.NewRecorder()
			h(w, wfReqAs(http.MethodGet, "team-a", id, ""))
			if w.Code != http.StatusNotFound {
				t.Errorf("%s on %s as team-a: status %d, want 404: %s", name, id, w.Code, w.Body)
			}
		}
	}
}
