package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A rejection says why, on the run and in the audit trail, and an approval does not.
func TestARejectionKeepsItsReason(t *testing.T) {
	const waiting = `[{"id":"s1","name":"approve-prod","phase":"RUNNING","type":"Suspend"}]`
	long := strings.Repeat("é", 500)
	body := func(reason string) []byte {
		b, _ := json.Marshal(map[string]string{"steps": "approve-prod", "reason": reason})
		return b
	}
	for name, c := range map[string]struct {
		route, sent, nodes, kept string
		status                   int
	}{
		"rejection":              {"terminate", "  wrong image  ", waiting, "wrong image", http.StatusNoContent},
		"500 characters":         {"terminate", " " + long + " ", waiting, long, http.StatusNoContent},
		"501 characters":         {"terminate", long + "é", waiting, "", http.StatusBadRequest},
		"approval":               {"resume", "looks fine", waiting, "", http.StatusNoContent},
		"nothing waiting, plain": {"terminate", "just stop", "", "", http.StatusNoContent},
	} {
		t.Run(name, func(t *testing.T) {
			h := newQueueHarness(t, 5)
			id := startRunning(t, h)
			h.srv.Audit = h.store
			seen := answerControls(t, h, true)
			run, _ := h.store.GetRun(id, store.GlobalOwner)
			if _, err := h.store.UpdateRunStatus(store.RunStatusUpdate{OwnerID: run.OwnerID, ConnectorID: run.ConnectorID,
				CommandID: run.CommandID, Phase: "RUNNING", Nodes: json.RawMessage(c.nodes)}); err != nil {
				t.Fatal(err)
			}
			sent := body(c.sent)
			if c.nodes == "" {
				sent, _ = json.Marshal(map[string]string{"reason": c.sent})
			}
			postStatus(t, h.http.URL+"/api/runs/"+id+"/"+c.route, sent, c.status)

			run, _ = h.store.GetRun(id, store.GlobalOwner)
			events, err := h.store.ListAudit(store.AuditFilter{OwnerID: run.OwnerID, Limit: 50})
			if err != nil {
				t.Fatal(err)
			}
			var audited []string
			for _, e := range events {
				var d map[string]any
				_ = json.Unmarshal(e.Details, &d)
				if r, ok := d["reason"].(string); ok {
					audited = append(audited, r)
				}
			}
			ds := run.DecisionList()
			if c.status == http.StatusBadRequest && (len(*seen) != 0 || len(ds) != 0 || len(events) != 0) {
				t.Fatalf("refused, yet commands %d decisions %+v events %d", len(*seen), ds, len(events))
			}
			var stored string
			if len(ds) > 0 {
				stored = ds[0].Reason
			}
			if stored != c.kept || strings.Join(audited, "|") != c.kept {
				t.Fatalf("stored %q audited %q, want %q", stored, audited, c.kept)
			}
		})
	}
}
