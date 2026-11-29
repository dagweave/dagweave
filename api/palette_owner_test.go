// Whose minted versions GET /api/node-types answers, in all three states the
// route is served in. The database half is api/nodetypes_postgres_integration_test.go;
// this is the half that needs no container, so a palette that stopped reading the
// session, or handed GlobalOwner's rows to anyone but the auth-off caller, fails
// `make check` rather than the container suite.
package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// paletteFixture mints under both owners with the bases kept apart,
// so each half of the answer has a base only it can explain: run-container is the
// caller's alone, run-script is GlobalOwner's alone, and http-request is both with
// one version number in common.
func paletteFixture(t *testing.T, reg store.TemplateStore, userID string) {
	t.Helper()
	mints := []struct {
		owner, base, hash string
	}{
		{userID, "run-container", "u-rc-1"},
		{userID, "run-container", "u-rc-2"},
		{store.GlobalOwner, "run-script", "g-rs-1"},
		{store.GlobalOwner, "http-request", "g-hr-1"},
		{userID, "http-request", "u-hr-1"},
		{userID, "http-request", "u-hr-2"},
	}
	for _, m := range mints {
		body, err := json.Marshal(map[string]string{"owner": m.owner, "base": m.base, "hash": m.hash})
		if err != nil {
			t.Fatalf("marshal a body: %v", err)
		}
		if _, _, err := reg.ResolveOrMint(m.owner, m.base, m.hash, body, nil); err != nil {
			t.Fatalf("mint %s for %q: %v", m.base, m.owner, err)
		}
	}
}

// authOffPalette is what the auth-off caller is answered: GlobalOwner's rows, and
// nothing minted under the user. run-container is absent because a base with no
// rows for this owner carries no minted versions at all.
var authOffPalette = map[string][]int{"run-script": {1}, "http-request": {1}}

// builtinVersions is the node type's own version list, read off the registry
// rather than spelled out, since a blueprint may bump its version. The merge below
// never touches it: it is the namespace a pin names, and no mint counts into it.
func builtinVersions(t *testing.T, base string) []string {
	t.Helper()
	for _, ty := range registry.NodeTypes() {
		if ty.TypeID == base {
			return ty.Versions
		}
	}
	t.Fatalf("%s is not a registered node type", base)
	return nil
}

// paletteVersions drives the mounted route with the cookie attached when there is
// one and reduces the answer to the part an owner can move: the minted
// WorkflowTemplate versions. It holds the node type's own version still, since a
// merge that wrote into that field would be a bug.
func paletteVersions(t *testing.T, srv *httptest.Server, session string) map[string][]int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/node-types", nil)
	if err != nil {
		t.Fatalf("build the request: %v", err)
	}
	if session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/node-types: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/node-types = %d, want 200: the route is open and stays open", resp.StatusCode)
	}
	var types []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&types); err != nil {
		t.Fatalf("decode: %v", err)
	}
	out := map[string][]int{}
	for _, ty := range types {
		if !reflect.DeepEqual(ty.Versions, builtinVersions(t, ty.TypeID)) {
			t.Errorf("%s came back at node type versions %v, want the registry's own %v", ty.TypeID, ty.Versions, builtinVersions(t, ty.TypeID))
		}
		out[ty.TypeID] = ty.TemplateVersions
	}
	return out
}

// TestPaletteAnswersTheCallersOwnVersions is the three-state table.
//
// Auth off constrains the other states: store.GlobalOwner is the empty string, so
// with auth off the empty owner is how a quickstart reaches the rows ?mode=registry
// minted for it, and it has to keep answering exactly that.
//
// Auth on with a session: the route is mounted with no session middleware, so the
// handler must resolve the signed-in caller itself, or their own versions come back
// as GlobalOwner's.
//
// Auth on without one is the anonymous surface, which has to keep working because
// paste-a-manifest with no signup is the front door.
func TestPaletteAnswersTheCallersOwnVersions(t *testing.T) {
	as := auth.NewMemoryStore()
	seedUser(t, as, "palette@test", "correct-horse-battery")
	u, err := as.UserByEmail(context.Background(), "palette@test")
	if err != nil {
		t.Fatalf("look the user up: %v", err)
	}
	sessions := auth.NewSessions(as, 0)
	session, err := sessions.Issue(context.Background(), u.ID)
	if err != nil {
		t.Fatalf("issue a session: %v", err)
	}

	reg := store.NewMemory()
	paletteFixture(t, reg, u.ID)

	authOff := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer authOff.Close()
	authOn := httptest.NewServer((&Server{
		Store:     store.NewMemory(),
		Templates: reg,
		Auth:      &Auth{Sessions: sessions, Store: as},
	}).Handler())
	defer authOn.Close()

	states := []struct {
		name    string
		srv     *httptest.Server
		session string
		want    map[string][]int
	}{
		{"auth off, no session", authOff, "", authOffPalette},
		{"auth on, with a session", authOn, session, map[string][]int{
			"run-container": {1, 2},
			"http-request":  {1, 2},
		}},
		// No owner, so nothing minted; GlobalOwner's rows are the auth-off caller's alone.
		{"auth on, no session", authOn, "", map[string][]int{}},
	}

	for _, st := range states {
		got := paletteVersions(t, st.srv, st.session)
		for _, base := range []string{"run-container", "run-script", "http-request"} {
			if !reflect.DeepEqual(got[base], st.want[base]) {
				t.Errorf("%s: %s came back with minted versions %v, want %v", st.name, base, got[base], st.want[base])
			}
		}
	}
}

// TestPaletteReadIsOwnerExact: run-script is GlobalOwner's alone and must not come
// back, and http-request must come back as the caller's two rows only.
func TestPaletteReadIsOwnerExact(t *testing.T) {
	reg := store.NewMemory()
	paletteFixture(t, reg, "alice")

	rows, err := reg.ListVersionsForBases("alice", []string{"run-container", "run-script", "http-request"})
	if err != nil {
		t.Fatalf("ListVersionsForBases: %v", err)
	}
	// Both owners name v1 of a base http-request-v1, so the hash is what tells them apart.
	got := map[string][]string{}
	for _, r := range rows {
		got[r.Base] = append(got[r.Base], r.ContentHash)
	}
	want := map[string][]string{
		"run-container": {"u-rc-1", "u-rc-2"},
		"http-request":  {"u-hr-1", "u-hr-2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the read answered %v, want %v", got, want)
	}
}
