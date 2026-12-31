package api

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestTriggerNamespaceMustBeServed(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	serve := func(status string, namespaces ...string) {
		t.Helper()
		served := []store.ServedInstance{}
		for _, ns := range namespaces {
			served = append(served, store.ServedInstance{ArgoInstanceID: "default", Namespace: ns, Healthy: true})
		}
		if err := st.TouchHeartbeat(connID, "v1", served, nil, status); err != nil {
			t.Fatal(err)
		}
	}
	send := func(method, path, body string, want int) string {
		t.Helper()
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		out, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Errorf("%s %s %s = %d, want %d: %s", method, path, body, res.StatusCode, want, out)
		}
		return string(out)
	}
	create := func(ns string, want int) string {
		t.Helper()
		return send(http.MethodPost, "/api/triggers", `{"workflowId":"`+wfID+`","connectorId":"`+connID+
			`","namespace":"`+ns+`","type":"manual","enabled":true}`, want)
	}

	serve(store.ConnectorStatusOnline, "argo")
	if got := create("r3-hook", http.StatusBadRequest); !strings.Contains(got, "does not serve the namespace r3-hook. It serves argo.") {
		t.Errorf("create refusal = %s", got)
	}
	create("argo", http.StatusOK)

	// A trigger saved before the check can still be switched off, but not moved to another unserved namespace.
	id, err := st.CreateTrigger(store.Trigger{OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "old", Type: store.TriggerTypeManual, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	send(http.MethodPut, "/api/triggers/"+id, `{"namespace":"old","enabled":false}`, http.StatusOK)
	send(http.MethodPut, "/api/triggers/"+id, `{"namespace":"r3-hook","enabled":false}`, http.StatusBadRequest)

	serve(store.ConnectorStatusOnline, "") // serves every namespace
	create("anything", http.StatusOK)
	serve(store.ConnectorStatusOnline) // nothing reported
	create("anything", http.StatusOK)
	serve(store.ConnectorStatusDisconnected, "argo")
	create("anything", http.StatusOK)
}
