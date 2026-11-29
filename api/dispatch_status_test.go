// The status a dispatch answers when the cluster is the thing that failed. A connector
// that went quiet and a connector that said no want opposite advice, so the two waits
// map to different codes. Every case arranges the connector it describes and reads the
// reply the browser reads: the code, and the sentence in the body.
package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// refuses plays a connector that took the command and answered no, carrying the
// reason the cluster gave. Each case arranges exactly one of the three waits, so
// one reason covers whichever command arrives.
func refuses(reason string) func(*Server, string, *connectorv1.Command) {
	return func(s *Server, connID string, cmd *connectorv1.Command) {
		if cmd.GetEnsureNamespace() != nil {
			s.Dispatcher.ResolveNamespace(connID, cmd.GetCommandId(), &connectorv1.NamespaceResult{Error: reason})
		}
		if cmd.GetEnsureRunIdentity() != nil {
			s.Dispatcher.ResolveRunIdentity(connID, cmd.GetCommandId(), &connectorv1.RunIdentityResult{Error: reason})
		}
		if cmd.GetApplyWorkflowTemplate() != nil {
			s.Dispatcher.ResolveApply(connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Error: reason})
		}
	}
}

// makesItThenRefusesToTakeItAway plays a connector that creates the group's
// namespace and will not delete it. It has to make the namespace first, because
// the delete door is only reached through a scope that already has one.
func makesItThenRefusesToTakeItAway(reason string) func(*Server, string, *connectorv1.Command) {
	return func(s *Server, connID string, cmd *connectorv1.Command) {
		if m := cmd.GetEnsureNamespace(); m != nil {
			s.Dispatcher.ResolveNamespace(connID, cmd.GetCommandId(),
				&connectorv1.NamespaceResult{Ok: true, Name: m.GetTarget().GetNamespace()})
		}
		if cmd.GetReleaseNamespace() != nil {
			s.Dispatcher.ResolveNamespace(connID, cmd.GetCommandId(), &connectorv1.NamespaceResult{Error: reason})
		}
	}
}

// staysQuiet plays a connector that took the command and never came back. It is
// attached, so the dispatch reaches the wait instead of being refused before it
// enqueues anything.
func staysQuiet(*Server, string, *connectorv1.Command) {}

// statusServer is the scope server with both provisioning stores wired and one
// connector attached, doing whatever answer does with the command it is sent.
func statusServer(t *testing.T, answer func(*Server, string, *connectorv1.Command)) (*Server, *store.Memory, string, string, func()) {
	t.Helper()
	s, mem, _, connID, wfID := scopeServer(t)
	s.EphemeralNamespaces = mem
	s.SASpecs = mem

	sub := s.Dispatcher.Subscribe(connID)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range s.Dispatcher.drain(connID) {
				answer(s, connID, cmd)
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	return s, mem, connID, wfID, func() {
		close(stop)
		<-done
		s.Dispatcher.Unsubscribe(connID, sub)
	}
}

// clickRun is the Run button: POST /api/workflows/{id}/run through the handler,
// so the status under test is the one that reaches the caller rather than one
// read off the mapping in isolation.
func clickRun(t *testing.T, s *Server, connID, wfID string) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(runWorkflowRequest{ConnectorID: connID, Namespace: "prod", ArgoInstanceID: "inst-1"})
	if err != nil {
		t.Fatalf("marshal run request: %v", err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/workflows/"+wfID+"/run", bytes.NewReader(body))
	r = r.WithContext(contextWithActiveTeam(contextWithUser(r.Context(), auth.User{ID: "alice", Email: "alice@test"}), "acme"))
	r.SetPathValue("id", wfID)
	w := httptest.NewRecorder()
	s.runWorkflow(w, r)
	return w
}

// replyError is the one field the browser renders off a failed run.
func replyError(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode reply body %q: %v", w.Body.String(), err)
	}
	return body.Error
}

// Thirty seconds of nothing is the connector's problem, as errConnectorOffline already
// says one line away in the same switch. It must not fall into the 500 that says
// dagweave broke.
func TestADispatchNobodyAnsweredIsRetryable(t *testing.T) {
	for _, path := range ackPaths() {
		t.Run(path.name, func(t *testing.T) {
			shortenAckTimeouts(t, 200*time.Millisecond)
			s, mem, connID, wfID, stop := statusServer(t, staysQuiet)
			defer stop()
			path.arrange(t, s, mem, connID)

			w := clickRun(t, s, connID, wfID)
			if w.Code != http.StatusServiceUnavailable {
				t.Errorf("the caller is told %d for a connector that was asked and stayed quiet, which is the one case here worth trying again; 503 is what the offline connector three lines away already gets", w.Code)
			}
			if msg := replyError(t, w); !strings.Contains(msg, "didn't answer") {
				t.Errorf("the body reads %q, which never says the connector was asked and nothing came back", msg)
			}
			if _, err := dispatch(t, s, connID, wfID, "prod"); !errors.Is(err, path.sentinel) {
				t.Errorf("the caller gets %v, which no longer wraps %q", err, path.sentinel)
			}
		})
	}
}

// The connector answered and the cluster refused. The next attempt is refused for the
// same reason, so 503 would promise a retry that cannot work.
func TestADispatchTheClusterRefusedIsNotRetryable(t *testing.T) {
	for _, path := range ackPaths() {
		t.Run(path.name, func(t *testing.T) {
			s, mem, connID, wfID, stop := statusServer(t, refuses(path.refusal))
			defer stop()
			path.arrange(t, s, mem, connID)

			w := clickRun(t, s, connID, wfID)
			if w.Code == http.StatusServiceUnavailable {
				t.Errorf("the caller is told 503 for a cluster that answered and said no, which sends them back to retry something refused identically every time")
			}
			if w.Code != http.StatusBadGateway {
				t.Errorf("the caller is told %d for a refusal the connector reported; every other handler that reads a connector's ok=false answers 502", w.Code)
			}
			if msg := replyError(t, w); !strings.Contains(msg, path.refusal) {
				t.Errorf("the body reads %q, and drops the reason the cluster gave: %q", msg, path.refusal)
			}
			if _, err := dispatch(t, s, connID, wfID, "prod"); !errors.Is(err, path.sentinel) {
				t.Errorf("the caller gets %v, which no longer wraps %q", err, path.sentinel)
			}
		})
	}
}

// The third refusal on this path wears no sentinel to hang the classification on. The
// connector answered, the cluster would not take the template, and a run that tries
// again gets the same answer.
func TestADispatchTheClusterRefusedTheTemplateIsNotRetryable(t *testing.T) {
	const refusal = "admission webhook denied the request"
	s, mem, connID, _, stop := statusServer(t, refuses(refusal))
	defer stop()
	wfID := workflowNeedingABackingTemplate(t, mem)

	w := clickRun(t, s, connID, wfID)
	if w.Code == http.StatusServiceUnavailable {
		t.Errorf("the caller is told 503 for an apply the cluster answered and refused, which sends them back to retry an admission the webhook denies every time")
	}
	if w.Code != http.StatusBadGateway {
		t.Errorf("the caller is told %d for an apply refusal the connector reported; the namespace and the identity next to it answer 502 for the same fact", w.Code)
	}
	msg := replyError(t, w)
	if !strings.Contains(msg, refusal) {
		t.Errorf("the body reads %q, and drops the reason the cluster gave: %q", msg, refusal)
	}
	if !strings.Contains(msg, "backing-v1") {
		t.Errorf("the body reads %q, and never names the template that would not go on", msg)
	}
}

// workflowNeedingABackingTemplate registers a WorkflowTemplate body and returns a
// workflow that references it, which is what puts an ApplyWorkflowTemplate in
// front of the submit.
func workflowNeedingABackingTemplate(t *testing.T, mem *store.Memory) string {
	t.Helper()
	body := []byte("apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: backing-v1\n" +
		"spec:\n  entrypoint: main\n  templates:\n    - name: main\n      container:\n        image: alpine:3\n        command: [echo, hi]\n")
	name, _, err := mem.ResolveOrMint("acme", "backing", "hash1", body, nil)
	if err != nil {
		t.Fatalf("ResolveOrMint: %v", err)
	}
	wfID, err := mem.Create([]byte(`{"workflowId":"reffer","name":"reffer","kind":"Workflow",`+
		`"settings":{"workflowTemplateRef":{"name":"`+name+`"}},"nodes":[],"edges":[]}`), "reffer", "", "acme")
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	return wfID
}

// Not every refusal on this path is a cluster's. dagweave reads this one off its own
// configuration before it asks anybody, and the other door answers 409 to it.
func TestBothDoorsRefusePerRunOnAnArgoThatCannotHostIt(t *testing.T) {
	for _, scope := range []string{store.ArgoScopeNamespaced, store.ArgoScopeUnknown} {
		t.Run("argoInstallScope="+scope, func(t *testing.T) {
			s, mem, connID, wfID, stop := statusServer(t, staysQuiet)
			defer stop()
			ephemeralScope(t, mem, connID, "prod", store.EphemeralNSPerRun)
			reportArgoScope(t, mem, connID, scope)

			w := clickRun(t, s, connID, wfID)
			if w.Code == http.StatusBadGateway {
				t.Errorf("the dispatch door is told 502 for a refusal no cluster was asked about; dagweave read its own configuration and said no, and 502 hands the reader somebody else's cluster to go and look at")
			}
			if w.Code != http.StatusConflict {
				t.Errorf("the dispatch door is told %d for a per-run scope on an Argo install that cannot host one, which the caller's team fixes themselves", w.Code)
			}
			if msg := replyError(t, w); !strings.Contains(msg, "spec.argoInstallScope") {
				t.Errorf("the body reads %q, and never names the field that ends this", msg)
			}

			create := httptest.NewRecorder()
			body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-runs","mode":"run"}`
			s.createEphemeralScope(create, reqAsTeam(http.MethodPost, body, "alice", "acme"))
			if create.Code != w.Code {
				t.Errorf("the scope door answers %d and the dispatch door %d for the identical refusal", create.Code, w.Code)
			}

			if _, err := dispatch(t, s, connID, wfID, "prod"); !errors.Is(err, errPerRunNeedsClusterArgo) {
				t.Errorf("the caller gets %v, which no longer wraps %q", err, errPerRunNeedsClusterArgo)
			}
		})
	}
}

// The door on the other side of the same namespace. It reads the verb as well as the
// code: an admin who asked for a delete must not be told a create failed, and routing
// this door through the create door's mapping gives yet another answer.
func TestTheDeleteDoorNamesTheDeleteAndDoesNotInviteARetry(t *testing.T) {
	const refusal = `namespace "dw-team-data" is not yours to delete`
	s, _, connID, _, stop := statusServer(t, makesItThenRefusesToTakeItAway(refusal))
	defer stop()

	create := httptest.NewRecorder()
	body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-team-data","mode":"group"}`
	s.createEphemeralScope(create, reqAsTeam(http.MethodPost, body, "alice", "acme"))
	if create.Code != http.StatusOK {
		t.Fatalf("the namespace this test deletes was never made: status %d: %s", create.Code, create.Body.String())
	}
	var sc dispatchScopeView
	if err := json.Unmarshal(create.Body.Bytes(), &sc); err != nil {
		t.Fatalf("decode the created scope: %v", err)
	}

	r := reqAsTeam(http.MethodDelete, "", "alice", "acme")
	r.SetPathValue("scopeId", sc.ID)
	w := httptest.NewRecorder()
	s.deleteEphemeralScope(w, r)

	if w.Code == http.StatusServiceUnavailable {
		t.Errorf("the admin is told 503 for a delete the cluster answered and refused, which invites them back to a delete refused identically every time")
	}
	if w.Code != http.StatusBadGateway {
		t.Errorf("the admin is told %d for a release the connector reported refused; every door that reads a connector's ok=false answers 502", w.Code)
	}
	msg := replyError(t, w)
	if strings.Contains(msg, "would not create") {
		t.Errorf("the admin asked for a delete and reads %q, which reports a create nobody attempted and sends them looking for a namespace that is still there", msg)
	}
	if !strings.Contains(msg, "would not delete") {
		t.Errorf("the body reads %q, which never says which way the namespace would not go", msg)
	}
	if !strings.Contains(msg, refusal) {
		t.Errorf("the body reads %q, and drops the reason the cluster gave: %q", msg, refusal)
	}
}

// The same provisionNamespace failure taken through the admin door, which maps through
// writeDispatchErr so the two doors cannot drift apart.
func TestTheScopeDoorSplitsARefusalFromASilence(t *testing.T) {
	const refusal = `namespace "dw-team-data" is outside the prefix "other-" this ArgoConnection authorises`
	for _, c := range []struct {
		name  string
		setUp func(t *testing.T) (*Server, string, func())
		want  int
		reads string
		why   string
	}{{
		name: "the cluster answered and would not have the namespace",
		setUp: func(t *testing.T) (*Server, string, func()) {
			s, _, connID, _, stop := statusServer(t, refuses(refusal))
			return s, connID, stop
		},
		want:  http.StatusBadGateway,
		reads: refusal,
		why:   "a cluster that said no is not a cluster that said nothing, and the prefix will not authorise this namespace on the retry either",
	}, {
		name: "the connector took the command and stayed quiet",
		setUp: func(t *testing.T) (*Server, string, func()) {
			shortenAckTimeouts(t, 200*time.Millisecond)
			s, _, connID, _, stop := statusServer(t, staysQuiet)
			return s, connID, stop
		},
		want:  http.StatusServiceUnavailable,
		reads: "didn't answer",
		why:   "thirty seconds of nothing is the one case here worth coming back to, and 502 says the cluster answered when it did not",
	}, {
		name: "the connector is not connected",
		setUp: func(t *testing.T) (*Server, string, func()) {
			s, mem, _, connID, _ := scopeServer(t)
			s.EphemeralNamespaces = mem
			return s, connID, func() {}
		},
		want:  http.StatusServiceUnavailable,
		reads: "the cluster isn't connected",
		why:   "nothing was asked, so nothing refused it; this is the connector-offline 503 the dispatch door already writes",
	}} {
		t.Run(c.name, func(t *testing.T) {
			s, connID, stop := c.setUp(t)
			defer stop()

			w := httptest.NewRecorder()
			body := `{"connectorId":"` + connID + `","argoInstanceId":"inst-1","namespace":"dw-team-data","mode":"group"}`
			s.createEphemeralScope(w, reqAsTeam(http.MethodPost, body, "alice", "acme"))
			if w.Code != c.want {
				t.Errorf("the admin is told %d and wants %d: %s", w.Code, c.want, c.why)
			}
			if msg := replyError(t, w); !strings.Contains(msg, c.reads) {
				t.Errorf("the body reads %q, which never says %q", msg, c.reads)
			}
		})
	}
}
