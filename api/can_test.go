package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

var allRoles = []authz.Role{authz.RoleViewer, authz.RoleEditor, authz.RoleAdmin, authz.RoleOwner}

// The capability flags the web gates on come from the same table authorize reads,
// so a button can never offer what the server refuses. Driven from RoleAllows.
func TestTeamsCanIsTheRoleTable(t *testing.T) {
	s, as := teamServer()
	for _, role := range allRoles {
		u := mkTeamUser(t, as, string(role)+"@test")
		_ = as.CreateTeam(context.Background(), auth.Team{ID: "t-" + string(role), Name: "T"})
		addMemberDirect(t, as, "t-"+string(role), u, role)
		w := httptest.NewRecorder()
		s.listTeams(w, reqAsUser(http.MethodGet, "", u))
		var out struct {
			Teams []teamView `json:"teams"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode: %v", err)
		}
		var got *teamView
		for i := range out.Teams {
			if out.Teams[i].ID == "t-"+string(role) {
				got = &out.Teams[i]
			}
		}
		if got == nil {
			t.Fatalf("role %q: team not listed: %s", role, w.Body)
		}
		want := canView{
			Create: authz.RoleAllows(role, authz.ActionWorkflowCreate),
			Write:  authz.RoleAllows(role, authz.ActionWorkflowWrite),
			Run:    authz.RoleAllows(role, authz.ActionWorkflowRun),
			Delete: authz.RoleAllows(role, authz.ActionWorkflowDelete),
			Manage: authz.RoleAllows(role, authz.ActionMemberManage),
		}
		if got.Can != want {
			t.Fatalf("role %q: can = %+v, want %+v", role, got.Can, want)
		}
	}
}

// Two denials the user can hit read identically, so the page never leaks which one it was.
func TestDeniedAndUnverifiedShareOneSentence(t *testing.T) {
	if errAuthzDenied.Error() != errUnverifiedObject.Error() {
		t.Fatalf("errAuthzDenied %q differs from errUnverifiedObject %q", errAuthzDenied, errUnverifiedObject)
	}
	if errAuthzDenied.Error() != permissionDeniedText {
		t.Fatalf("errAuthzDenied = %q, want permissionDeniedText", errAuthzDenied)
	}
}

func canRunServer(t *testing.T, role authz.Role) (*Server, *store.Memory, authz.Checker) {
	t.Helper()
	as := auth.NewMemoryStore()
	_ = as.AddMember(context.Background(), auth.TeamMember{TeamID: "acme", UserID: "u1", Role: role})
	mem := store.NewMemory()
	chk := BuildEmbeddedChecker(as, true, nil)
	return &Server{
		Store: mem, Runs: mem, Connectors: mem, Templates: mem, Audit: mem,
		Auth:         &Auth{Store: as, Sessions: auth.NewSessions(as, 0)},
		TeamsEnabled: true,
		Authz:        chk,
	}, mem, chk
}

// A viewer holding Can run on workflow W gets canRun true for W's rows only.
func TestRunsListCanRunFollowsRoleAndPerWorkflowGrant(t *testing.T) {
	for _, role := range allRoles {
		s, mem, chk := canRunServer(t, role)
		wfA := mustCreateWorkflow(t, mem, "acme")
		wfB := mustCreateWorkflow(t, mem, "acme")
		for _, wf := range []string{wfA, wfB} {
			if _, err := mem.CreateRun(store.Run{OwnerID: "acme", WorkflowID: wf, Phase: "FAILED"}); err != nil {
				t.Fatalf("CreateRun: %v", err)
			}
		}
		if role == authz.RoleViewer {
			if err := chk.Grant(context.Background(), authz.Object{Type: "workflow", ID: wfA}, authz.RelationRunner, authz.Subject{UserID: "u1"}); err != nil {
				t.Fatalf("Grant: %v", err)
			}
		}
		w := httptest.NewRecorder()
		s.listRuns(w, reqAsTeam(http.MethodGet, "", "u1", "acme"))
		if w.Code != http.StatusOK {
			t.Fatalf("role %q: listRuns = %d %s", role, w.Code, w.Body)
		}
		var rows []struct {
			WorkflowID string `json:"workflowId"`
			CanRun     bool   `json:"canRun"`
		}
		var env struct {
			Runs []json.RawMessage `json:"runs"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil || env.Runs == nil {
			if err2 := json.Unmarshal(w.Body.Bytes(), &rows); err2 != nil {
				t.Fatalf("decode: %v / %v: %s", err, err2, w.Body)
			}
		} else {
			for _, raw := range env.Runs {
				var row struct {
					WorkflowID string `json:"workflowId"`
					CanRun     bool   `json:"canRun"`
				}
				_ = json.Unmarshal(raw, &row)
				rows = append(rows, row)
			}
		}
		if len(rows) != 2 {
			t.Fatalf("role %q: %d rows, want 2: %s", role, len(rows), w.Body)
		}
		for _, row := range rows {
			want := authz.RoleAllows(role, authz.ActionWorkflowRun) || (role == authz.RoleViewer && row.WorkflowID == wfA)
			if row.CanRun != want {
				t.Fatalf("role %q workflow %s: canRun = %v, want %v", role, row.WorkflowID, row.CanRun, want)
			}
		}
	}
}

// Adding a cluster is admin and owner work. With RBAC off authorize allows everyone,
// so the refusal is asserted on the RBAC-on server only.
func TestCreateConnectorIsAdminOnly(t *testing.T) {
	post := func(s *Server, uid, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.createConnector(w, reqAs(http.MethodPost, body, uid))
		return w
	}
	for role, want := range map[authz.Role]int{
		authz.RoleViewer: http.StatusForbidden,
		authz.RoleEditor: http.StatusForbidden,
		authz.RoleAdmin:  http.StatusOK,
		authz.RoleOwner:  http.StatusOK,
	} {
		s, _ := connectorLogsServer(checkerFor("u1", role))
		if w := post(s, "u1", `{"name":"staging"}`); w.Code != want {
			t.Fatalf("role %q: POST /api/connectors = %d, want %d: %s", role, w.Code, want, w.Body)
		}
	}
}

func TestCreateConnectorRefusesADuplicateNameUnlessReplacing(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleAdmin))
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.createConnector(w, reqAs(http.MethodPost, body, "u1"))
		return w
	}
	first := post(`{"name":"staging"}`)
	if first.Code != http.StatusOK {
		t.Fatalf("first = %d %s", first.Code, first.Body)
	}
	var made struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(first.Body.Bytes(), &made)
	if made.ID == "" {
		cs, _ := mem.ListConnectors("u1")
		if len(cs) != 1 {
			t.Fatalf("no id in %s", first.Body)
		}
		made.ID = cs[0].ID
	}
	if w := post(`{"name":"Staging "}`); w.Code != http.StatusConflict {
		t.Fatalf("a case and space variant = %d, want 409: %s", w.Code, w.Body)
	}
	if w := post(`{"name":"staging","replaces":"` + made.ID + `"}`); w.Code != http.StatusOK {
		t.Fatalf("replacing its own name = %d, want 200: %s", w.Code, w.Body)
	}
	if w := post(`{"name":"other","replaces":"nope"}`); w.Code != http.StatusNotFound {
		t.Fatalf("replacing an unknown cluster = %d, want 404: %s", w.Code, w.Body)
	}
}

// Sharing a cluster asks for connector:delete, so an editor is refused on both the
// list and the write, and an admin passes.
func TestConnectorGrantsAreAdminOnly(t *testing.T) {
	for role, want := range map[authz.Role]int{authz.RoleEditor: http.StatusForbidden, authz.RoleAdmin: http.StatusOK} {
		s, mem := connectorLogsServer(checkerFor("u1", role))
		id := seedConnector(t, mem, "u1")
		w := httptest.NewRecorder()
		s.listGrants(w, grantReq(http.MethodGet, "", "u1", "u1", "connector", id, "", ""))
		if w.Code != want {
			t.Fatalf("role %q: list grants = %d, want %d: %s", role, w.Code, want, w.Body)
		}
		w = httptest.NewRecorder()
		s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"viewer"}`, "u1", "u1", "connector", id, "", ""))
		if (w.Code == http.StatusForbidden) != (want == http.StatusForbidden) {
			t.Fatalf("role %q: create grant = %d, want refusal=%v: %s", role, w.Code, want == http.StatusForbidden, w.Body)
		}
	}
}

// The audit log is owners and admins only, with RBAC off too: the gate is the role
// table and not the seam.
func TestAuditListIsTeamManagersOnly(t *testing.T) {
	for _, rbac := range []bool{false, true} {
		for _, role := range allRoles {
			s, as := teamServer()
			mem := store.NewMemory()
			s.Audit, s.TeamsEnabled = mem, true
			if rbac {
				s.Authz = BuildEmbeddedChecker(as, true, nil)
			}
			u := mkTeamUser(t, as, "x@test")
			addMemberDirect(t, as, "acme", u, role)
			want := http.StatusForbidden
			if authz.RoleAllows(role, authz.ActionMemberManage) {
				want = http.StatusOK
			}
			for name, h := range map[string]http.HandlerFunc{"list": s.listAudit, "actions": s.listAuditActions} {
				w := httptest.NewRecorder()
				h(w, reqAsTeamMember(http.MethodGet, "", u, "acme"))
				if w.Code != want {
					t.Fatalf("rbac=%v role %q %s: %d, want %d: %s", rbac, role, name, w.Code, want, w.Body)
				}
			}
		}
	}
}

// A name written into the details survives the deletion of the thing it names.
func TestAuditDetailsCarryNames(t *testing.T) {
	s, mem := connectorLogsServer(checkerFor("u1", authz.RoleAdmin))
	id := seedConnector(t, mem, "u1")
	r := reqAs(http.MethodDelete, "", "u1")
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.deleteConnector(w, r)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body)
	}
	for _, e := range auditActions(t, mem, "u1") {
		if e.Action == auditActionConnectorDelete {
			if !strings.Contains(string(mustJSON(t, e.Details)), "prod") {
				t.Fatalf("connector.delete details %v do not name the cluster", e.Details)
			}
			return
		}
	}
	t.Fatal("no connector.delete row")
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An API token is offered only what its scopes and the person's role both allow.
func TestCanFollowsTheTokensScopes(t *testing.T) {
	all := []string{scopeWorkflowsWrite, scopeWorkflowsDelete, scopeRunsWrite}
	for _, c := range []struct {
		name               string
		role               authz.Role
		scopes             []string // nil is a browser session
		write, run, delete bool
	}{
		{"session", authz.RoleOwner, nil, true, true, true},
		{"every scope", authz.RoleOwner, all, true, true, true},
		{"read and run", authz.RoleOwner, []string{scopeWorkflowsRead, scopeRunsWrite}, false, true, false},
		{"read runs", authz.RoleOwner, []string{scopeWorkflowsRead, scopeRunsRead}, false, false, false},
		{"viewer with every scope", authz.RoleViewer, all, false, false, false},
	} {
		for _, gated := range []bool{true, false} {
			if !gated && c.role != authz.RoleOwner {
				continue
			}
			s, mem, _ := canRunServer(t, c.role)
			wf := mustCreateWorkflow(t, mem, "acme")
			runID, err := mem.CreateRun(store.Run{OwnerID: "acme", WorkflowID: wf, Phase: "FAILED"})
			if err != nil {
				t.Fatal(err)
			}
			if !gated {
				s.TeamsEnabled, s.Authz, s.Auth = false, nil, nil
			}
			owner := "acme"
			if !gated {
				// With teams off nobody has a role, and the caller's own id owns the rows.
				owner = "u1"
				wf = mustCreateWorkflow(t, mem, owner)
				if runID, err = mem.CreateRun(store.Run{OwnerID: owner, WorkflowID: wf, Phase: "FAILED"}); err != nil {
					t.Fatal(err)
				}
			}
			get := func(h http.HandlerFunc, id string) []byte {
				r := reqAsTeam(http.MethodGet, "", "u1", owner)
				if c.scopes != nil {
					r = r.WithContext(contextWithAPIToken(r.Context(), auth.APIToken{Scopes: c.scopes}))
				}
				r.SetPathValue("id", id)
				w := httptest.NewRecorder()
				h(w, r)
				if w.Code != http.StatusOK {
					t.Fatalf("%s gated=%v: %d %s", c.name, gated, w.Code, w.Body)
				}
				return w.Body.Bytes()
			}
			var list []store.Summary
			if err := json.Unmarshal(get(s.listWorkflows, ""), &list); err != nil || len(list) != 1 || list[0].Can == nil {
				t.Fatalf("%s: list = %+v %v", c.name, list, err)
			}
			if got, want := *list[0].Can, (store.SummaryCan{Write: c.write, Run: c.run, Delete: c.delete}); got != want {
				t.Errorf("%s gated=%v: can = %+v, want %+v", c.name, gated, got, want)
			}
			for what, body := range map[string][]byte{"runs list": get(s.listRuns, ""), "run detail": get(s.getRun, runID)} {
				if got := strings.Contains(string(body), `"canRun":true`); got != c.run {
					t.Errorf("%s gated=%v: %s canRun = %v, want %v: %s", c.name, gated, what, got, c.run, body)
				}
			}
		}
	}
}
