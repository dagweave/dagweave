// The cluster target a list or an import names, checked against the topology the connector
// reported. The (instance, namespace) pair must be one the connector serves; owning the
// connector is not enough.
package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// twoServedNamespaces stands up a connector serving (argo-a, argo) healthy and
// (argo-a, staging) unhealthy, whose every ListResources answers with one template.
// The unhealthy one is here because a gate that also demanded health would take
// a namespace the picker still offers away from the person importing out of it.
func twoServedNamespaces(t *testing.T) (*httptest.Server, string, *store.Memory) {
	t.Helper()
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "test-conn")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	served := []store.ServedInstance{
		{ArgoInstanceID: "argo-a", Namespace: "argo", Healthy: true},
		{ArgoInstanceID: "argo-a", Namespace: "staging", Healthy: false},
	}
	if err := mem.TouchHeartbeat(connID, "", served, nil, ""); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	t.Cleanup(srv.Close)
	playAnyList(d, connID, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{
			{Kind: "WorkflowTemplate", Name: "imported-tmpl", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
		},
	})
	return srv, connID, mem
}

// playAnyList answers every ListResources the connector is sent, where playConnector
// answers one and stops, so a case can make several calls against one fixture.
func playAnyList(d *Dispatcher, connectorID string, result *connectorv1.ListResourcesResult) {
	go func() {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetListResources() != nil {
					d.ResolveList(connectorID, cmd.GetCommandId(), result)
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

// postCluster runs one list or import and reports the status.
func postCluster(t *testing.T, srv *httptest.Server, path string, body any) (int, string) {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("post %s: %v", path, err)
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	if _, err := out.ReadFrom(resp.Body); err != nil {
		t.Fatalf("read %s body: %v", path, err)
	}
	return resp.StatusCode, out.String()
}

// A namespace the connector never said it serves is refused, and so is the served
// namespace name asked for on an instance that does not hold it. Both refusals go
// out before the connector is asked anything: the ArgoConnection allowlist is the
// only other check, and it fails open on an empty list.
func TestClusterListRefusesATargetTheConnectorDoesNotServe(t *testing.T) {
	srv, connID, _ := twoServedNamespaces(t)

	// Fatally and first, or every refusal below would pass against a connector that lists nothing.
	if code, body := postCluster(t, srv, "/api/cluster/list",
		clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo"}); code != http.StatusOK {
		t.Fatalf("list the served namespace: status %d, want 200: %s", code, body)
	}

	// The instance reported it and called it unhealthy, which is a cluster problem rather than an authorization one.
	if code, body := postCluster(t, srv, "/api/cluster/list",
		clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "staging"}); code != http.StatusOK {
		t.Fatalf("list an unhealthy served namespace: status %d, want 200: %s", code, body)
	}

	for name, req := range map[string]clusterListRequest{
		"a namespace nobody serves":         {ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "kube-system"},
		"a served name on another instance": {ConnectorID: connID, ArgoInstanceID: "argo-b", Namespace: "argo"},
		"no instance at all":                {ConnectorID: connID, Namespace: "argo"},
	} {
		if code, body := postCluster(t, srv, "/api/cluster/list", req); code != http.StatusNotFound {
			t.Errorf("list %s: status %d, want 404: %s", name, code, body)
		}
	}
}

// Import is the half that writes, so its refusal has to leave the store alone as
// well as the cluster. The connector would have answered: the fixture replies to
// every ListResources it is sent, and the served call below proves it.
func TestClusterImportRefusesATargetTheConnectorDoesNotServe(t *testing.T) {
	srv, connID, mem := twoServedNamespaces(t)

	code, body := postCluster(t, srv, "/api/cluster/import", clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "kube-system", Names: []string{"imported-tmpl"},
	})
	if code != http.StatusNotFound {
		t.Fatalf("import from a namespace nobody serves: status %d, want 404: %s", code, body)
	}
	if got := len(mustList(t, mem, "")); got != 0 {
		t.Fatalf("a refused import created %d workflows, want 0", got)
	}

	// And the same name on an instance the connector does not serve.
	code, body = postCluster(t, srv, "/api/cluster/import", clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-b", Namespace: "argo", Names: []string{"imported-tmpl"},
	})
	if code != http.StatusNotFound {
		t.Fatalf("import from a served name on another instance: status %d, want 404: %s", code, body)
	}
	if got := len(mustList(t, mem, "")); got != 0 {
		t.Fatalf("a refused import created %d workflows, want 0", got)
	}

	// Fatally last: the served target still imports, so the two refusals above are the check and not a broken fixture.
	if code, body := postCluster(t, srv, "/api/cluster/import", clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo", Names: []string{"imported-tmpl"},
	}); code != http.StatusOK {
		t.Fatalf("import from the served namespace: status %d, want 200: %s", code, body)
	}
	if got := len(mustList(t, mem, "")); got != 1 {
		t.Fatalf("the served import created %d workflows, want 1", got)
	}
}
