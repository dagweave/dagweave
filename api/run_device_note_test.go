// A device claim that went to a cluster which cannot honour it. Placement keeps a
// ranked run off such a cluster, but a run sent straight to one starts with no
// device, so the run detail has to say so. Each case is read back through the run
// detail the viewer gets.
package api

import (
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/store"
)

const claimManifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
spec:
  templates:
    - name: train
      resourceClaims:
        - name: gpu
          resourceClaimTemplateName: one-gpu
      container:
        image: busybox
`

const plainManifest = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
spec:
  templates:
    - name: hello
      container:
        image: busybox
`

func TestRunDetailSaysWhenItsDeviceClaimWentToAClusterWithoutDRA(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, err := st.CreateConnector(store.GlobalOwner, "prod")
	if err != nil {
		t.Fatal(err)
	}
	err = st.TouchHeartbeat(connID, "v1", []store.ServedInstance{
		{ArgoInstanceID: "no-dra", Namespace: "a", Healthy: true, ArgoVersion: "4.1.0", DRAAPIState: store.DRAAbsent},
		{ArgoInstanceID: "old-argo", Namespace: "b", Healthy: true, ArgoVersion: "4.0.2", DRAAPIState: store.DRAServed, DRAAPIVersion: "v1"},
		{ArgoInstanceID: "fine", Namespace: "c", Healthy: true, ArgoVersion: "4.1.0", DRAAPIState: store.DRAServed, DRAAPIVersion: "v1"},
		{ArgoInstanceID: "quiet", Namespace: "d", Healthy: true},
	}, nil, store.ConnectorStatusOnline)
	if err != nil {
		t.Fatal(err)
	}
	noteFor := func(instance, namespace, manifest string) string {
		t.Helper()
		id, err := st.CreateRun(store.Run{
			OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: "wf-1", Manifest: manifest,
			ArgoInstanceID: instance, ArgoNamespace: namespace, ArgoName: "train-abc12", Phase: "SUCCEEDED",
		})
		if err != nil {
			t.Fatal(err)
		}
		var detail runDetail
		getJSON(t, srv.URL+"/api/runs/"+id, &detail)
		return detail.DeviceNote
	}

	if got := noteFor("no-dra", "a", claimManifest); got == "" {
		t.Error("a claim on a cluster serving no resource.k8s.io said nothing")
	}
	if got := noteFor("old-argo", "b", claimManifest); got == "" {
		t.Error("a claim on an Argo older than 4.1 said nothing")
	}
	// The other way: nothing is wrong, so nothing is said.
	if got := noteFor("fine", "c", claimManifest); got != "" {
		t.Errorf("a claim on a capable cluster said %q", got)
	}
	if got := noteFor("quiet", "d", claimManifest); got != "" {
		t.Errorf("a cluster that reported nothing was called incapable: %q", got)
	}
	if got := noteFor("no-dra", "a", plainManifest); got != "" {
		t.Errorf("a run with no claim said %q", got)
	}
	if got := noteFor("no-dra", "a", ""); got != "" {
		t.Errorf("a run with no recorded manifest said %q", got)
	}
}
