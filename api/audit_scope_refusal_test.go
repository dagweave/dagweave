package api

import (
	"net/http"
	"testing"

	"github.com/dagweave/dagweave/store"
)

func TestARefusedWriteIsAuditedAsWhatWasTried(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	tok := f.mintNamed(t, sess, "reader", scopeWorkflowsRead)

	if w := f.send(http.MethodPost, "/api/v1/workflows", tok.Token, "k1", `{}`); w.Code != http.StatusForbidden {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	events := f.auditFor(t, uid, auditActionWorkflowCreate)
	if len(events) != 1 {
		t.Fatalf("workflow.create rows = %d, want 1", len(events))
	}
	e := events[0]
	if e.Outcome != store.AuditOutcomeDenied || e.ObjectType != "workflow" || e.ActorTokenID == "" {
		t.Fatalf("row = %+v", e)
	}
	if got := detailsOf(t, e)["reason"]; got != "token lacks the scope "+scopeWorkflowsWrite {
		t.Fatalf("reason = %q", got)
	}
}

// Every public route names what a refusal on it tried, so none falls back to the token's own verb.
func TestEveryPublicWriteHasItsOwnRefusalAction(t *testing.T) {
	for _, rt := range productionConfigServer(t).v1Routes() {
		if _, ok := v1Writes[rt.method+" "+rt.pattern]; !rt.readOnly && !ok {
			t.Errorf("%s %s has no action in v1Writes", rt.method, rt.pattern)
		}
	}
}
