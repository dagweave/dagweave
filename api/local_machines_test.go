package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// laptopStore reads some connectors back as machines, because nothing in the
// memory store can create one yet: that is `dagweave login`'s to add.
type laptopStore struct {
	*store.Memory
	owners map[string]string // connector id -> the user whose laptop it is
}

func (m laptopStore) mark(c store.Connector, err error) (store.Connector, error) {
	if user, ok := m.owners[c.ID]; ok {
		c.Kind, c.OwnerUserID, c.Name = store.ConnectorKindLocal, user, "alice-mbp"
	}
	return c, err
}

func (m laptopStore) GetConnector(id, owner string) (store.Connector, error) {
	return m.mark(m.Memory.GetConnector(id, owner))
}

func (m laptopStore) GetConnectorByID(id string) (store.Connector, error) {
	return m.mark(m.Memory.GetConnectorByID(id))
}

func (m laptopStore) ListConnectors(owner string) ([]store.Connector, error) {
	cs, err := m.Memory.ListConnectors(owner)
	for i := range cs {
		cs[i], _ = m.mark(cs[i], nil)
	}
	return cs, err
}

// machineServer is a team with one cluster and alice's laptop, both enrolled,
// both serving argo, and a workflow that compiles.
func machineServer(t *testing.T) (s *Server, st *store.Memory, d *Dispatcher, cluster, laptop, wfID string) {
	t.Helper()
	st = store.NewMemory()
	d = NewDispatcher()
	cluster, _ = enrolledOwnedConnector(t, st, store.GlobalOwner)
	laptop, _ = enrolledOwnedConnector(t, st, store.GlobalOwner)
	for id, inst := range map[string]string{cluster: "inst-1", laptop: "local"} {
		served := []store.ServedInstance{{ArgoInstanceID: inst, Namespace: "argo", Healthy: true}}
		if err := st.TouchHeartbeat(id, "v1", served, nil, store.ConnectorStatusOnline); err != nil {
			t.Fatal(err)
		}
	}
	ms := laptopStore{Memory: st, owners: map[string]string{laptop: "alice"}}
	s = &Server{Store: st, Connectors: ms, Runs: st, Dispatcher: d}
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err = st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatal(err)
	}
	return s, st, d, cluster, laptop, wfID
}

func dispatchStatus(err error) int {
	w := httptest.NewRecorder()
	writeDispatchErr(w, err)
	return w.Code
}

func TestOnlyTheOwnerCanSendARunToTheirMachine(t *testing.T) {
	s, _, d, _, laptop, wfID := machineServer(t)

	if _, err := s.dispatchRun(store.GlobalOwner, wfID, laptop, "argo", "local", "", "manual", "alice", nil, nil, nil, false, nil); err != nil {
		t.Fatalf("alice could not run on her own laptop: %v", err)
	}
	cmds := d.drain(laptop)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("alice's run put %d commands on the laptop's queue, want its SubmitWorkflow", len(cmds))
	}

	_, err := s.dispatchRun(store.GlobalOwner, wfID, laptop, "argo", "local", "", "manual", "bob", nil, nil, nil, false, nil)
	if !errors.Is(err, errNotYourMachine) || dispatchStatus(err) != http.StatusForbidden {
		t.Fatalf("bob sending a run to alice's laptop = %v (%d), want errNotYourMachine and 403", err, dispatchStatus(err))
	}
	for _, who := range []struct{ actor, trigger string }{{"", ""}, {"", "trigger-1"}, {"alice", "trigger-1"}} {
		_, err := s.dispatchRun(store.GlobalOwner, wfID, laptop, "argo", "local", who.trigger, "webhook", who.actor, nil, nil, nil, false, nil)
		if !errors.Is(err, errMachineNeedsAPerson) || dispatchStatus(err) != http.StatusBadRequest {
			t.Errorf("actor %q trigger %q = %v, want errMachineNeedsAPerson and 400", who.actor, who.trigger, err)
		}
	}
	if n := len(d.drain(laptop)); n != 0 {
		t.Errorf("the refused runs still left %d commands for the laptop", n)
	}
}

func TestAMachineIsNeverRankedTriggeredScheduledOrCollectedFrom(t *testing.T) {
	s, _, _, cluster, laptop, wfID := machineServer(t)

	ranked := []store.RunTarget{
		{ConnectorID: cluster, ArgoInstanceID: "inst-1", Namespace: "argo"},
		{ConnectorID: laptop, ArgoInstanceID: "local", Namespace: "argo"},
	}
	if _, err := s.dispatchRun(store.GlobalOwner, wfID, cluster, "argo", "inst-1", "", "manual", "alice", nil, nil, nil, false, ranked); !errors.Is(err, errMachineNeedsAPerson) {
		t.Errorf("a ranking with a laptop in it = %v, want errMachineNeedsAPerson", err)
	}

	opts, err := s.clusterOptions(store.GlobalOwner, "alice", wfID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts) != 1 || opts[0].ConnectorID != cluster {
		t.Errorf("the ranking picker offers %+v, want the cluster alone", opts)
	}

	if err := s.requireEnrolledConnector(laptop, store.GlobalOwner); !errors.Is(err, errMachineNeedsAPerson) {
		t.Errorf("a trigger on a laptop = %v, want errMachineNeedsAPerson", err)
	}
	if err := s.requireEnrolledConnector(cluster, store.GlobalOwner); err != nil {
		t.Errorf("a trigger on the cluster = %v, want it allowed", err)
	}

	if err := s.dispatchCronDeploy(store.GlobalOwner, wfID, laptop, "argo", "local", "alice", nil); !errors.Is(err, errMachineNeedsAPerson) {
		t.Errorf("a schedule on a laptop = %v, want errMachineNeedsAPerson", err)
	}

	for target, id := range s.connectorsByTarget(store.GlobalOwner) {
		if id == laptop {
			t.Errorf("garbage collection would send deletes for %v to a laptop", target)
		}
	}
}

// localRun is a run alice sent to her laptop, reported with one step whose id
// is not its name, the way the cluster tier reports Argo's node ids.
func localRun(t *testing.T, st *store.Memory, laptop string) string {
	t.Helper()
	nodes, _ := json.Marshal([]runNode{{ID: "hello-3f2a-1234", Name: "greet", Phase: "RUNNING"}})
	id, err := st.CreateRun(store.Run{
		OwnerID: store.GlobalOwner, WorkflowID: "wf-1", ConnectorID: laptop,
		ArgoNamespace: "argo", ArgoInstanceID: "local", ArgoName: "hello-3f2a",
		Phase: "RUNNING", Nodes: nodes, ActorID: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func nodeLogs(t *testing.T, s *Server, runID string) LogResult {
	t.Helper()
	w := httptest.NewRecorder()
	s.getNodeLogs(w, logReqAs(store.GlobalOwner, runID, "hello-3f2a-1234", "tail=2"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var res LogResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res
}

func TestALocalStepLogSaysWhereItIsWhileTheMachineIsOffline(t *testing.T) {
	s, st, _, _, laptop, _ := machineServer(t)
	runID := localRun(t, st, laptop)

	res := nodeLogs(t, s, runID)
	if res.Kind != LogResultOffline {
		t.Fatalf("kind = %q, want offline", res.Kind)
	}
	if !strings.Contains(res.Message, "dagweave listen") || !strings.Contains(res.Message, "alice-mbp") {
		t.Errorf("message %q does not name the machine and how to bring it back", res.Message)
	}
}

func TestALocalStepLogIsFetchedFromTheMachineWhileItListens(t *testing.T) {
	s, st, d, _, laptop, _ := machineServer(t)
	runID := localRun(t, st, laptop)
	seen := answerFetches(t, d, laptop, true, func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult {
		return &connectorv1.FetchArtifactResult{Ok: true, Content: []byte("one\ntwo\nthree\n")}
	})

	res := nodeLogs(t, s, runID)
	if res.Kind != LogResultContent || res.Content != "two\nthree\n" {
		t.Fatalf("result = %+v, want the last two lines as content", res)
	}
	select {
	case cmd := <-seen:
		if cmd.GetS3Key() != "logs/hello-3f2a/greet" || cmd.GetS3Bucket() != "" {
			t.Errorf("asked the laptop for %q in %q, want logs/RUN/STEP by the step's name", cmd.GetS3Key(), cmd.GetS3Bucket())
		}
		if cmd.GetTarget().GetArgoInstanceId() != "local" || cmd.GetMaxBytes() != machineLogMaxBytes {
			t.Errorf("fetch = %+v", cmd)
		}
	case <-time.After(time.Second):
		t.Fatal("the laptop was never asked")
	}
}

func TestALocalStepLogTheMachineCannotFindSaysWhy(t *testing.T) {
	s, st, d, _, laptop, _ := machineServer(t)
	runID := localRun(t, st, laptop)
	answerFetches(t, d, laptop, true, func(*connectorv1.FetchArtifact) *connectorv1.FetchArtifactResult {
		return &connectorv1.FetchArtifactResult{Error: "this run's logs are no longer on this machine"}
	})

	res := nodeLogs(t, s, runID)
	if res.Kind != LogResultNone || res.Message != "This run's logs are no longer on this machine." {
		t.Fatalf("result = %+v, want the machine's reason as a sentence", res)
	}
}
