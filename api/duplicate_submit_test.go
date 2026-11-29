// The command queue is at-least-once: Delivered is best-effort, so a lease that lapses
// after a successful send hands the same SubmitWorkflow to the connector twice. Nothing
// downstream dedupes it: the connector does not key on command_id, and dagweave's own
// record of having sent it can be wrong. What is left is the API server, which can only
// refuse a name it already holds.
//
// Every test arranges the redelivery on the real queue first, since a test asserting
// that no second workflow started has to arrange the delivery that would have started one.
package api

import (
	"fmt"
	"testing"
	"time"

	"sigs.k8s.io/yaml"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// argoAPIServer is the one Kubernetes rule this turns on. Create with
// metadata.name conflicts with an object already under that name in the
// namespace; Create with metadata.generateName conflicts with nothing, since the
// suffix is minted per call. Executor.Submit on the connector is a bare
// client.Create, so this is all of what it does.
type argoAPIServer struct {
	created map[string]bool
	names   []string
}

func newArgoAPIServer() *argoAPIServer {
	return &argoAPIServer{created: map[string]bool{}}
}

// create names the Workflow that now exists, or refuses the way the API server
// refuses a name it is already holding.
func (a *argoAPIServer) create(namespace string, manifest []byte) (string, error) {
	var doc struct {
		Metadata struct {
			Name         string `json:"name"`
			GenerateName string `json:"generateName"`
		} `json:"metadata"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		return "", err
	}
	name := doc.Metadata.Name
	if name == "" {
		// Minted server-side, so every call lands on a fresh object.
		name = fmt.Sprintf("%s%05d", doc.Metadata.GenerateName, len(a.names))
	} else if a.created[namespace+"/"+name] {
		return "", fmt.Errorf(`workflows.argoproj.io %q already exists`, name)
	}
	a.created[namespace+"/"+name] = true
	a.names = append(a.names, name)
	return name, nil
}

// redelivered dispatches one run and returns the same SubmitWorkflow twice, as
// the connector sees it when the replica holding the command dies between
// writing it to the stream and deleting it. Nothing here is faked: the command
// goes on the real queue, is claimed under a lease that lapses, and is claimed
// again.
func redelivered(t *testing.T, s *Server, d *Dispatcher, connID, wfID string) []*connectorv1.Command {
	t.Helper()
	// A zero TTL is what a replica that died mid-delivery leaves behind.
	d.LeaseTTL = 0

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("dispatchRun: %v", err)
	}

	first := d.drain(connID)
	if len(first) != 1 || first[0].GetSubmitWorkflow() == nil {
		t.Fatalf("the first drain took %d commands, want the run's SubmitWorkflow", len(first))
	}
	// Sent down the stream, and then the process is gone before Delivered runs.
	time.Sleep(time.Millisecond)

	second := d.drain(connID)
	if len(second) != 1 || second[0].GetCommandId() != first[0].GetCommandId() {
		t.Fatalf("the queue redelivered %v, want the same command back: with no redelivery there is nothing here to catch", commandIDs(second))
	}
	return []*connectorv1.Command{first[0], second[0]}
}

// Two deliveries of one command have to leave one Workflow on the cluster: every
// Workflow that runs costs the user, and dagweave only tracks the uid that reports first.
func TestARedeliveredSubmitDoesNotStartASecondWorkflow(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)

	argo := newArgoAPIServer()
	deliveries := redelivered(t, s, d, connID, wfID)

	submit := deliveries[0].GetSubmitWorkflow()
	name, err := argo.create(submit.GetTarget().GetNamespace(), submit.GetManifestYaml())
	if err != nil {
		t.Fatalf("the first submit was refused, so the redelivery below proves nothing: %v", err)
	}

	submit = deliveries[1].GetSubmitWorkflow()
	dup, err := argo.create(submit.GetTarget().GetNamespace(), submit.GetManifestYaml())
	if err == nil {
		t.Fatalf("the redelivered submit started a second Argo Workflow, %q beside %q: both run, both cost, and dagweave tracks whichever reports first", dup, name)
	}
	t.Logf("the redelivery was refused: %v", err)

	if len(argo.names) != 1 {
		t.Fatalf("one run left %d Workflows on the cluster: %v", len(argo.names), argo.names)
	}
}

// Two runs of one workflow are two runs, so naming the Workflow after the run must not
// make the second collide with the first.
func TestTwoRunsOfOneWorkflowStartTwoWorkflows(t *testing.T) {
	st := store.NewMemory()
	s, d, connID, wfID := dispatchServer(t, st)

	argo := newArgoAPIServer()
	for i := 0; i < 2; i++ {
		if _, err := s.dispatchRun(store.GlobalOwner, wfID, connID, "argo", "inst-1", "", "manual", "", nil, nil, nil, false, nil); err != nil {
			t.Fatalf("dispatchRun %d: %v", i+1, err)
		}
	}
	for _, cmd := range d.drain(connID) {
		submit := cmd.GetSubmitWorkflow()
		if _, err := argo.create(submit.GetTarget().GetNamespace(), submit.GetManifestYaml()); err != nil {
			t.Fatalf("re-running the workflow was refused, so the second run never starts: %v", err)
		}
	}

	if len(argo.names) != 2 {
		t.Fatalf("two runs left %d Workflows on the cluster: %v", len(argo.names), argo.names)
	}
}
