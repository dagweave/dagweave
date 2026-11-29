package api

import (
	"net/http"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
)

// answerDeletes answers every DeleteResource with ack and keeps a copy of each.
func answerDeletes(t *testing.T, h *queueHarness, ack *connectorv1.ApplyResourceResult) *[]*connectorv1.DeleteResource {
	t.Helper()
	sub := h.dispatcher.Subscribe(h.connID)
	seen := &[]*connectorv1.DeleteResource{}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range h.dispatcher.drain(h.connID) {
				if d := cmd.GetDeleteResource(); d != nil {
					*seen = append(*seen, d)
					h.dispatcher.ResolveApply(h.connID, cmd.GetCommandId(), ack)
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	t.Cleanup(func() {
		close(stop)
		<-done
		h.dispatcher.Unsubscribe(h.connID, sub)
	})
	return seen
}

func postEnd(t *testing.T, h *queueHarness, id string) int {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, h.http.URL+"/api/runs/"+id+"/end", nil)
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// The owner's route deletes the Workflow, and only then ends the row.
func TestOwnerEndDeletesTheWorkflowThenEndsTheRun(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	h.srv.Authz = allowing(authz.ActionConnectorDelete)
	seen := answerDeletes(t, h, &connectorv1.ApplyResourceResult{Ok: true, Kind: "Workflow", Action: "deleted"})

	if got := postEnd(t, h, id); got != http.StatusOK {
		t.Fatalf("status = %d, want 200", got)
	}
	if len(*seen) != 1 {
		t.Fatalf("sent %d deletes, want 1", len(*seen))
	}
	d := (*seen)[0]
	if d.GetTarget().GetNamespace() != "argo" || d.GetTarget().GetArgoInstanceId() != "inst-1" ||
		!strings.Contains(string(d.GetManifestYaml()), "kind: Workflow") || !strings.Contains(string(d.GetManifestYaml()), `"hello-abc"`) {
		t.Fatalf("delete = %v %s, want the run's own Workflow", d.GetTarget(), d.GetManifestYaml())
	}
	if got := h.phase(t, id); got != "FAILED" {
		t.Fatalf("phase = %q, want FAILED once the connector reported the delete", got)
	}
}

// Anyone below the connector:delete bar is refused and nothing reaches the cluster.
func TestOwnerEndRefusesWhoCannotAdministerClusters(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	h.srv.Authz = allowing(authz.ActionRunRead, authz.ActionWorkflowRun)
	seen := answerDeletes(t, h, &connectorv1.ApplyResourceResult{Ok: true})

	if got := postEnd(t, h, id); got != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", got)
	}
	if len(*seen) != 0 {
		t.Fatalf("a refused caller still sent %d deletes", len(*seen))
	}
	if got := h.phase(t, id); got != "RUNNING" {
		t.Fatalf("phase = %q, want RUNNING", got)
	}
}

// The row is not ended when the connector refuses or says nothing.
func TestOwnerEndLeavesTheRowAloneUntilTheConnectorReportsDeleted(t *testing.T) {
	for _, c := range []struct {
		name string
		ack  *connectorv1.ApplyResourceResult
		want int
	}{
		{"the cluster refuses", &connectorv1.ApplyResourceResult{Ok: false, Error: "forbidden"}, http.StatusBadGateway},
		{"the connector never answers", nil, http.StatusGatewayTimeout},
	} {
		t.Run(c.name, func(t *testing.T) {
			shortenApplyAckTimeout(t)
			h := newQueueHarness(t, 5)
			id := startRunning(t, h)
			h.srv.Authz = allowing(authz.ActionConnectorDelete)
			if c.ack != nil {
				answerDeletes(t, h, c.ack)
			} else {
				h.dispatcher.Subscribe(h.connID)
			}

			if got := postEnd(t, h, id); got != c.want {
				t.Fatalf("status = %d, want %d", got, c.want)
			}
			if got := h.phase(t, id); got != "RUNNING" {
				t.Fatalf("phase = %q, want RUNNING: the Workflow was not confirmed gone", got)
			}
		})
	}
}

// With no connector to ask, the row stays: queueing the delete would end it before the Workflow does.
func TestOwnerEndRefusesAnOfflineConnector(t *testing.T) {
	h := newQueueHarness(t, 5)
	id := startRunning(t, h)
	h.srv.Authz = allowing(authz.ActionConnectorDelete)

	if got := postEnd(t, h, id); got != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", got)
	}
	if got := h.phase(t, id); got != "RUNNING" {
		t.Fatalf("phase = %q, want RUNNING", got)
	}
}
