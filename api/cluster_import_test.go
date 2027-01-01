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

func TestDispatcherAwaitResolveRoundTrip(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitList("conn", "cmd-1")
	defer release()

	want := &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{{Kind: "WorkflowTemplate", Name: "a"}},
	}
	d.ResolveList("conn", "cmd-1", want)

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("resolved with wrong result: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("AwaitList channel never received the resolved result")
	}
}

func TestDispatcherResolveWithoutWaiterIsDropped(t *testing.T) {
	d := NewDispatcher()
	// No AwaitList for this id: resolving must not panic or block.
	d.ResolveList("conn", "unknown", &connectorv1.ListResourcesResult{})
}

func TestDispatcherResolveAfterReleaseIsDropped(t *testing.T) {
	d := NewDispatcher()
	_, release := d.AwaitList("conn", "cmd-2")
	release()
	// A reply that lands after the caller timed out and released is a no-op.
	d.ResolveList("conn", "cmd-2", &connectorv1.ListResourcesResult{})
}

// The apply/delete ack correlator mirrors AwaitList/ResolveList:
// a registered waiter receives exactly the ack ResolveApply delivers for its id.
func TestDispatcherAwaitApplyResolveRoundTrip(t *testing.T) {
	d := NewDispatcher()
	ch, release := d.AwaitApply("conn", "cmd-a")
	defer release()

	want := &connectorv1.ApplyResourceResult{Ok: true, Kind: "WorkflowTemplate", Name: "backing-v1", Action: "created"}
	d.ResolveApply("conn", "cmd-a", want)

	select {
	case got := <-ch:
		if got != want {
			t.Fatalf("resolved with wrong ack: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("AwaitApply channel never received the resolved ack")
	}
}

func TestDispatcherResolveApplyWithoutWaiterIsDropped(t *testing.T) {
	d := NewDispatcher()
	// No AwaitApply for this id (e.g. a fire-and-forget apply nobody waits on):
	// resolving must not panic or block.
	d.ResolveApply("conn", "unknown", &connectorv1.ApplyResourceResult{})
}

func TestDispatcherResolveApplyAfterReleaseIsDropped(t *testing.T) {
	d := NewDispatcher()
	_, release := d.AwaitApply("conn", "cmd-b")
	release()
	// An ack that lands after the caller timed out and released is a no-op.
	d.ResolveApply("conn", "cmd-b", &connectorv1.ApplyResourceResult{})
}

// HasSubscriber reports whether a live Commands stream is attached, the gate the deploy paths
// use to decide whether waiting for an ack is worthwhile.
func TestDispatcherHasSubscriber(t *testing.T) {
	d := NewDispatcher()
	if d.HasSubscriber("c1") {
		t.Fatal("HasSubscriber true before any Subscribe")
	}
	sub := d.Subscribe("c1")
	if !d.HasSubscriber("c1") {
		t.Fatal("HasSubscriber false after Subscribe")
	}
	d.Unsubscribe("c1", sub)
	if d.HasSubscriber("c1") {
		t.Fatal("HasSubscriber true after Unsubscribe")
	}
}

const importableTemplateYAML = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: imported-tmpl
spec:
  entrypoint: main
  templates:
  - name: main
    container:
      image: busybox
      command: [echo, hi]
`

// servesArgoNamespace puts one (instance, namespace) pair on the connector's
// heartbeated topology. Every cluster list/import fixture wants it: a request naming
// a pair the connector never reported is refused before the dispatcher is asked.
func servesArgoNamespace(t *testing.T, mem *store.Memory, connID, argoInstanceID, namespace string) {
	t.Helper()
	served := []store.ServedInstance{{ArgoInstanceID: argoInstanceID, Namespace: namespace, Healthy: true}}
	// Empty version and status leave both columns as the fixture set them.
	if err := mem.TouchHeartbeat(connID, "", served, nil, ""); err != nil {
		t.Fatalf("TouchHeartbeat: %v", err)
	}
}

// playConnector stands in for a live connector: it polls the dispatcher for the
// enqueued ListResources command and answers it with result, correlated by the
// command_id dagweave generated. It stops once it has answered one command or the
// deadline passes.
func playConnector(d *Dispatcher, connectorID string, result *connectorv1.ListResourcesResult) {
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			for _, cmd := range d.drain(connectorID) {
				if cmd.GetListResources() != nil {
					d.ResolveList(connectorID, cmd.GetCommandId(), result)
					return
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
}

func TestClusterListReturnsDefinitionViews(t *testing.T) {
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "test-conn")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	servesArgoNamespace(t, mem, connID, "argo-a", "argo")
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	defer srv.Close()

	playConnector(d, connID, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{
			{Kind: "WorkflowTemplate", Name: "tmpl", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
			{Kind: "CronWorkflow", Name: "cron", Namespace: "argo"},
		},
	})

	body, _ := json.Marshal(clusterListRequest{ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	resp, err := http.Post(srv.URL+"/api/cluster/list", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var got clusterListResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got.Items) != 2 || got.Items[0].Name != "tmpl" || got.Items[1].Kind != "CronWorkflow" {
		t.Fatalf("unexpected views: %+v", got.Items)
	}
	if got.Truncated {
		t.Errorf("two small definitions were reported clipped against a %d-byte budget", clusterListMaxBytes)
	}
}

func TestClusterImportCreatesSelectedWorkflows(t *testing.T) {
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "test-conn")
	if err != nil {
		t.Fatalf("create connector: %v", err)
	}
	servesArgoNamespace(t, mem, connID, "argo-a", "argo")
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	defer srv.Close()

	playConnector(d, connID, &connectorv1.ListResourcesResult{
		Items: []*connectorv1.ListResourcesResult_Item{
			{Kind: "WorkflowTemplate", Name: "imported-tmpl", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
			{Kind: "WorkflowTemplate", Name: "skip-me", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
		},
	})

	body, _ := json.Marshal(clusterImportRequest{
		ConnectorID: connID, ArgoInstanceID: "argo-a", Namespace: "argo",
		Names: []string{"imported-tmpl"}, // select only one of the two listed
	})
	resp, err := http.Post(srv.URL+"/api/cluster/import", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out importBulkResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Imported != 1 || len(out.Results) != 1 {
		t.Fatalf("expected 1 imported (only the selected name), got %+v", out)
	}
	if out.Results[0].Status != importImported {
		t.Fatalf("item not imported: %+v", out.Results[0])
	}

	// The imported definition is a workflow in the store; only the selected one.
	if got := len(mustList(t, mem, "")); got != 1 {
		t.Fatalf("expected exactly the one selected workflow created, got %d", got)
	}
}

func TestClusterListUnknownConnectorIs404(t *testing.T) {
	mem := store.NewMemory()
	d := NewDispatcher()
	srv := httptest.NewServer((&Server{Store: mem, Connectors: mem, Runs: mem, Dispatcher: d}).Handler())
	defer srv.Close()

	body, _ := json.Marshal(clusterListRequest{ConnectorID: "nope", Namespace: "argo"})
	resp, err := http.Post(srv.URL+"/api/cluster/list", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for unknown connector", resp.StatusCode)
	}
}
