package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestListWorkflowsReplyCarriesSummaryKeys(t *testing.T) {
	st := store.NewMemory()
	if _, err := st.Create(json.RawMessage(`{"kind":"Workflow","nodes":[{"id":"a"}]}`), "wf", "", store.GlobalOwner); err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st}
	w := httptest.NewRecorder()
	s.listWorkflows(w, httptest.NewRequest(http.MethodGet, "/api/workflows", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	var rows []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || len(rows) != 1 {
		t.Fatalf("decode: %v rows=%d", err, len(rows))
	}
	for _, k := range []string{"updatedAt", "nodeCount", "kind"} {
		if _, ok := rows[0][k]; !ok {
			t.Errorf("list row lacks %s", k)
		}
	}
}
