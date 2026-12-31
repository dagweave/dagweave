package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
)

// The listing says whether the caller may delete, so the page does not offer what is then refused.
func TestLiveResourcesSayWhoMayDelete(t *testing.T) {
	for role, want := range map[authz.Role]bool{auth.RoleEditor: false, auth.RoleAdmin: true} {
		f := newMemberRouteTeam(t)
		mem := f.s.Store.(*store.Memory)
		connID, _, err := mem.CreateConnector(f.tid, "c")
		if err != nil {
			t.Fatal(err)
		}
		servesArgoNamespace(t, mem, connID, "argo-a", "argo")
		f.s.Connectors, f.s.Runs, f.s.Dispatcher = mem, mem, NewDispatcher()
		sub := f.s.Dispatcher.Subscribe(connID)
		stop := make(chan struct{})
		go func() {
			for {
				for _, cmd := range f.s.Dispatcher.drain(connID) {
					f.s.Dispatcher.ResolveList(connID, cmd.GetCommandId(), &connectorv1.ListResourcesResult{})
				}
				select {
				case <-stop:
					return
				case <-sub.notify:
				}
			}
		}()
		r := httptest.NewRequest(http.MethodPost, "/api/cluster/resources",
			strings.NewReader(`{"connectorId":"`+connID+`","argoInstanceId":"argo-a","namespace":"argo"}`))
		w := throughTheMount(f.s, r, f.sessions[role])
		close(stop)
		var got map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		if w.Code != http.StatusOK || got["canDelete"] != want {
			t.Errorf("%s: %d canDelete=%v, want %v: %s", role, w.Code, got["canDelete"], want, w.Body)
		}
	}
}
