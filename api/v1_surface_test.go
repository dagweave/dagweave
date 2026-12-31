package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// fullV1Fixture is the v1 fixture on a server with every seam set, so every route is mounted.
func fullV1Fixture(t *testing.T) *v1Fixture {
	t.Helper()
	s := productionConfigServer(t)
	return &v1Fixture{srv: s, auth: s.Auth.Store.(*auth.MemoryStore), store: s.Store.(*store.Memory)}
}

// fillPath puts a value in every wildcard of a route pattern.
func fillPath(pattern string) string {
	parts := strings.Split(pattern, "/")
	for i, p := range parts {
		if strings.HasPrefix(p, "{") {
			parts[i] = "x"
		}
	}
	return strings.Join(parts, "/")
}

// Every route asks for its one scope and nothing else will do, and every write
// wants an Idempotency-Key.
func TestEveryV1RouteKeepsItsScopeAndItsKey(t *testing.T) {
	f := fullV1Fixture(t)
	for i, rt := range f.srv.v1Routes() {
		// A person per route, so the per-minute budget never answers for the scope check.
		_, sess := f.user(t, "owner"+strconv.Itoa(i)+"@test")
		all := f.mint(t, sess, allScopes()...)
		var others []string
		for _, s := range apiScopeList {
			if s != rt.scope {
				others = append(others, s)
			}
		}
		without := f.mint(t, sess, others...).Token
		path := fillPath(rt.pattern)
		if w := f.send(rt.method, path, without, "k-scope", "{}"); w.Code != http.StatusForbidden {
			t.Errorf("%s %s without %s = %d, want 403", rt.method, rt.pattern, rt.scope, w.Code)
		}
		if rt.readOnly {
			continue
		}
		if w := f.send(rt.method, path, all.Token, "", "{}"); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), idempotencyHeader) {
			t.Errorf("%s %s without a key = %d %s, want 400 asking for one", rt.method, rt.pattern, w.Code, w.Body.String())
		}
	}
}

// The routes that move a path value into the body answer what the UI's routes answer.
func TestV1TeamWrappersMatchTheUI(t *testing.T) {
	f := fullV1Fixture(t)
	_, sess := f.user(t, "owner@test")
	tok := f.mint(t, sess, scopeTeamWrite)
	cases := []struct {
		method, v1, body, ui string
	}{
		{http.MethodDelete, "/api/v1/grants/workflow/wf-x", `{"userId":"u2","relation":"viewer"}`, "/api/workflow/wf-x/grants/u2?relation=viewer"},
		{http.MethodDelete, "/api/v1/grants/workflow/wf-x", `{"groupId":"g2","relation":"viewer"}`, "/api/workflow/wf-x/grants/groups/g2?relation=viewer"},
		{http.MethodDelete, "/api/v1/dispatch-scopes/sc-x/grants", `{"userId":"u2"}`, "/api/dispatch-scopes/sc-x/grants/u2"},
		{http.MethodDelete, "/api/v1/dispatch-scopes/sc-x/grants", `{"role":"editor"}`, "/api/dispatch-scopes/sc-x/grants/roles/editor"},
		{http.MethodPost, "/api/v1/sa-specs/sp-x/approve", `{"note":"ok"}`, "/api/sa-specs/sp-x/approve"},
	}
	for i, c := range cases {
		api := f.send(c.method, c.v1, tok.Token, "w-"+string(rune('a'+i)), c.body)
		ui := f.sessionWrite(c.method, c.ui, sess, c.body)
		if api.Code != ui.Code || api.Body.String() != ui.Body.String() {
			t.Errorf("%s %s = %d %s, the UI's %s = %d %s", c.method, c.v1, api.Code, api.Body.String(), c.ui, ui.Code, ui.Body.String())
		}
	}
	if w := f.post("/api/v1/sa-specs/sp-x/delete", tok.Token, "w-z", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("an unknown run identity action = %d, want 400", w.Code)
	}
}
