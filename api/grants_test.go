package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// grantsServer wires an authed, teams-on server with the RBAC (embedded) seam
// live. Team "acme" has alice + bob as
// editors and dave as a viewer; team "other" has carol. The embedded checker reads
// this auth store.
func grantsServer(t *testing.T) (*Server, *store.Memory) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme"}); err != nil {
		t.Fatalf("CreateTeam acme: %v", err)
	}
	if err := as.CreateTeam(ctx, auth.Team{ID: "other"}); err != nil {
		t.Fatalf("CreateTeam other: %v", err)
	}
	mk := func(team, user string, role authz.Role) {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s/%s: %v", team, user, err)
		}
	}
	mk("acme", "alice", auth.RoleEditor)
	mk("acme", "bob", auth.RoleEditor)
	mk("acme", "dave", auth.RoleViewer)
	mk("other", "carol", auth.RoleEditor)

	mem := store.NewMemory()
	s := &Server{
		Store:        mem,
		Templates:    mem,
		Connectors:   mem,
		Auth:         &Auth{Store: as},
		TeamsEnabled: true,
		Authz:        BuildEmbeddedChecker(as, true, nil),
	}
	return s, mem
}

// grantReq builds a request for a grant endpoint: user uid active on team, with
// the objType/id (and optional userId) path values and relation query set.
func grantReq(method, body, uid, team, objType, id, userID, relation string) *http.Request {
	r := reqAsTeam(method, body, uid, team)
	r.SetPathValue("objType", objType)
	r.SetPathValue("id", id)
	if userID != "" {
		r.SetPathValue("userId", userID)
	}
	if relation != "" {
		q := r.URL.Query()
		q.Set("relation", relation)
		r.URL.RawQuery = q.Encode()
	}
	return r
}

// acmeWorkflow is a workflow acme holds, for the legs whose subject sits past the
// resolve grantTarget does before it will discuss an object at all.
func acmeWorkflow(t *testing.T, mem *store.Memory) string {
	t.Helper()
	id, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}
	return id
}

func listGrantsAs(t *testing.T, s *Server, uid, team, objType, id string) []grantView {
	t.Helper()
	w := httptest.NewRecorder()
	s.listGrants(w, grantReq(http.MethodGet, "", uid, team, objType, id, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("listGrants: status %d: %s", w.Code, w.Body.String())
	}
	var out []grantView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode grants: %v", err)
	}
	return out
}

// TestGrantRoundTrip is the headline proof: an acme editor shares a workflow with
// a teammate as editor, it shows up in the grant list, and revoking removes it.
func TestGrantRoundTrip(t *testing.T) {
	s, mem := grantsServer(t)
	id, err := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	if err != nil {
		t.Fatalf("create workflow: %v", err)
	}

	if got := listGrantsAs(t, s, "alice", "acme", "workflow", id); len(got) != 0 {
		t.Fatalf("initial grants = %v, want empty", got)
	}

	// alice grants bob editor.
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", "workflow", id, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant: status %d: %s", w.Code, w.Body.String())
	}

	got := listGrantsAs(t, s, "alice", "acme", "workflow", id)
	if len(got) != 1 || got[0].UserID != "bob" || got[0].Relation != "editor" {
		t.Fatalf("grants after grant = %v, want [{bob editor}]", got)
	}

	// revoke.
	w = httptest.NewRecorder()
	s.revokeGrant(w, grantReq(http.MethodDelete, "", "alice", "acme", "workflow", id, "bob", "editor"))
	if w.Code != http.StatusNoContent {
		t.Fatalf("revokeGrant: status %d: %s", w.Code, w.Body.String())
	}
	if got := listGrantsAs(t, s, "alice", "acme", "workflow", id); len(got) != 0 {
		t.Fatalf("grants after revoke = %v, want empty", got)
	}
}

// TestGrantForbiddenWhenCannotWrite: a viewer (no write capability) is denied 403.
func TestGrantForbiddenWhenCannotWrite(t *testing.T) {
	s, mem := grantsServer(t)
	id, _ := mem.Create([]byte(`{"name":"w"}`), "w", "", "acme")
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "dave", "acme", "workflow", id, "", ""))
	if w.Code != http.StatusForbidden {
		t.Fatalf("createGrant as viewer: status %d, want 403: %s", w.Code, w.Body.String())
	}
}

// TestGrantNonMemberRejected: sharing with a user who is not on the owning team is
// rejected (404) rather than silently written.
func TestGrantNonMemberRejected(t *testing.T) {
	s, mem := grantsServer(t)
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"carol","relation":"editor"}`, "alice", "acme", "workflow", acmeWorkflow(t, mem), "", ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("createGrant to non-member: status %d, want 404: %s", w.Code, w.Body.String())
	}
}

// TestGrantValidation rejects an unsharable object type and a relation outside
// the viewer|editor whitelist.
func TestGrantValidation(t *testing.T) {
	s, mem := grantsServer(t)

	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", "folder", "f1", "", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("createGrant on folder: status %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"admin"}`, "alice", "acme", "workflow", acmeWorkflow(t, mem), "", ""))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("createGrant with admin relation: status %d, want 400", w.Code)
	}
}

// TestGrantRoutesMount proves Handler() registers the grant routes without a
// ServeMux pattern conflict when the RBAC seam is on.
func TestGrantRoutesMount(t *testing.T) {
	s, _ := grantsServer(t)
	if s.Handler() == nil {
		t.Fatal("Handler() returned nil")
	}
}

// TestGrantTargetIsResolvedNotJustAuthorized: authorize is handed obj.ID, but
// ownerResolver.OwnerTeam answers with the caller's own team for all three grantable
// types, so it decides alice's role in acme and never reads the row. alice is an acme
// editor, so every leg below passes authorize; only the store read can tell her the
// object is not hers.
func TestGrantTargetIsResolvedNotJustAuthorized(t *testing.T) {
	s, mem := grantsServer(t)

	mine := map[string]string{"workflow": acmeWorkflow(t, mem)}
	theirs := map[string]string{"workflow": mustCreateWorkflow(t, mem, "other")}

	for _, owner := range []string{"acme", "other"} {
		connID, _, err := mem.CreateConnector(owner, "c")
		if err != nil {
			t.Fatalf("CreateConnector for %s: %v", owner, err)
		}
		name, _, err := mem.ResolveOrMint(owner, "base-"+owner, "hash-"+owner, json.RawMessage(`{"kind":"WorkflowTemplate"}`), nil)
		if err != nil {
			t.Fatalf("ResolveOrMint for %s: %v", owner, err)
		}
		if owner == "acme" {
			mine["connector"], mine["template"] = connID, name
			continue
		}
		theirs["connector"], theirs["template"] = connID, name
	}

	for objType, id := range mine {
		w := httptest.NewRecorder()
		s.listGrants(w, grantReq(http.MethodGet, "", "alice", "acme", objType, id, "", ""))
		// A cluster is shared by whoever may remove it, which an editor may not.
		want := http.StatusOK
		if objType == "connector" {
			want = http.StatusForbidden
		}
		if w.Code != want {
			t.Fatalf("alice listing grants on acme's own %s = %d %s, want %d; the refusal below would prove nothing", objType, w.Code, w.Body.String(), want)
		}
	}

	for objType, id := range theirs {
		w := httptest.NewRecorder()
		s.listGrants(w, grantReq(http.MethodGet, "", "alice", "acme", objType, id, "", ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("alice listing grants on another team's %s = %d %s, want 404; she passed authorize on it because it asked about her own team", objType, w.Code, w.Body.String())
		}

		w = httptest.NewRecorder()
		s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", objType, id, "", ""))
		if w.Code != http.StatusNotFound {
			t.Fatalf("alice sharing another team's %s = %d %s, want 404", objType, w.Code, w.Body.String())
		}
		held, err := s.Authz.GrantsFor(context.Background(), authz.Object{Type: objType, ID: id})
		if err != nil {
			t.Fatalf("GrantsFor: %v", err)
		}
		if len(held) != 0 {
			t.Fatalf("a refused share still wrote %d grants onto another team's %s %s", len(held), objType, id)
		}
	}
}

// mustCreateWorkflow is one owner's workflow, for the legs that need a row that is not acme's.
func mustCreateWorkflow(t *testing.T, mem *store.Memory, owner string) string {
	t.Helper()
	id, err := mem.Create([]byte(`{"name":"w"}`), "w", "", owner)
	if err != nil {
		t.Fatalf("create workflow for %s: %v", owner, err)
	}
	return id
}
