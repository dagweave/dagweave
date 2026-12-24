package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// The re-run drawer sends the values it changed. They replace the original's for those names, and a name
// the run never had is refused, so a re-run cannot grow a parameter the workflow does not take.
func TestRerunTakesChangedParameterValues(t *testing.T) {
	s, st, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	body, _ := json.Marshal(runWorkflowRequest{
		ConnectorID: connID, Namespace: "argo", ArgoInstanceID: "inst-1",
		Params: map[string]string{"region": "eu", "tag": "v1"},
	})
	var first struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, &first)
	dispatcher.drain(connID)

	paramsOf := func(id string) map[string]string {
		run, err := st.GetRun(id, store.GlobalOwner)
		if err != nil {
			t.Fatalf("GetRun: %v", err)
		}
		var p map[string]string
		if err := json.Unmarshal(run.Params, &p); err != nil {
			t.Fatalf("params: %v", err)
		}
		return p
	}

	var again struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", []byte(`{"params":{"tag":"v2"}}`), http.StatusOK, &again)
	got := paramsOf(again.RunID)
	if got["tag"] != "v2" || got["region"] != "eu" {
		t.Fatalf("re-run params = %v, want tag changed to v2 and region kept", got)
	}
	if orig := paramsOf(first.RunID); orig["tag"] != "v1" {
		t.Fatalf("the original run changed: %v", orig)
	}

	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", []byte(`{"params":{"nope":"x"}}`), http.StatusBadRequest, nil)
	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", []byte(`{not json`), http.StatusBadRequest, nil)
	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", nil, http.StatusOK, &again)
	if p := paramsOf(again.RunID); p["tag"] != "v1" {
		t.Fatalf("a re-run with no body must reuse the original: %v", p)
	}
}
