package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// An editor may not delete a trigger, so turning it off has to work for them even on a
// target they hold no dispatch grant on. Turning it back on still needs the grant.
func TestEditorCanTurnOffATriggerTheyCannotDispatchTo(t *testing.T) {
	s, mem, as, connID, wfID := scopeServer(t)
	s.Auth.Sessions = auth.NewSessions(as, 0)
	s.Triggers = mem
	id, err := mem.CreateTrigger(store.Trigger{
		OwnerID: "acme", WorkflowID: wfID, ConnectorID: connID, Namespace: "prod",
		Type: "cron", CronSpec: "0 3 * * *", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	enforce(t, as)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	bob := browserFor(t, as, srv, "bob", "acme")
	send := func(method, body string) int {
		req := writeRequest(method, srv.URL+"/api/triggers/"+id, body)
		req.RequestURI = ""
		resp, err := bob.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	for _, rotate := range []string{"rotateSecret", "rotateSigningKey"} {
		if code := send(http.MethodPut, `{"namespace":"prod","cronSpec":"0 3 * * *","enabled":false,"`+rotate+`":true}`); code != http.StatusForbidden {
			t.Fatalf("turning it off with %s: %d, want 403", rotate, code)
		}
	}
	if code := send(http.MethodPut, `{"namespace":"prod","cronSpec":"0 3 * * *","enabled":false}`); code != http.StatusOK {
		t.Fatalf("turning it off: %d, want 200", code)
	}
	if got, err := mem.GetTrigger(id, "acme"); err != nil || got.Enabled {
		t.Fatalf("still enabled: %+v %v", got, err)
	}
	if code := send(http.MethodPut, `{"namespace":"prod","cronSpec":"0 3 * * *","enabled":true}`); code != http.StatusForbidden {
		t.Fatalf("turning it on: %d, want 403", code)
	}
	if code := send(http.MethodDelete, ""); code != http.StatusForbidden {
		t.Fatalf("deleting it: %d, want 403", code)
	}
}
