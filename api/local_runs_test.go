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

// localRunsTeam is an RBAC-on team "acme" where alice and bob are editors and
// carol is its admin, with alice's laptop enrolled and one run adopted from it.
func localRunsTeam(t *testing.T) (*Server, *store.Memory, auth.Store, string, store.Run) {
	t.Helper()
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	for user, role := range map[string]authz.Role{"alice": auth.RoleEditor, "bob": auth.RoleEditor, "carol": auth.RoleAdmin} {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: "acme", UserID: user, Role: role}); err != nil {
			t.Fatalf("AddMember %s: %v", user, err)
		}
	}
	st := store.NewMemory()
	machine, _, err := st.CreateConnector("acme", "alice-mbp")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	if err := st.MarkConnectorLocal(machine, "alice"); err != nil {
		t.Fatalf("MarkConnectorLocal: %v", err)
	}
	run, err := st.UpdateRunStatus(store.RunStatusUpdate{
		OwnerID: "acme", ConnectorID: machine,
		ArgoUID: "uid-local", SetArgoUID: "uid-local",
		SetArgoName: "hello-x1", SetArgoNamespace: "default",
		Phase: "SUCCEEDED", Adopt: true,
	})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	s := &Server{Store: st, Connectors: st, Runs: st, Audit: st, TeamsEnabled: true,
		Authz: BuildEmbeddedChecker(as, true, nil)}
	return s, st, as, machine, run
}

func adoptedListAs(t *testing.T, s *Server, uid string) []runSummary {
	t.Helper()
	w := httptest.NewRecorder()
	s.listAdoptedRuns(w, reqAsTeam(http.MethodGet, "", uid, "acme"))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/runs/adopted as %s: status %d, body %s", uid, w.Code, w.Body)
	}
	var out []runSummary
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}

func getRunAs(t *testing.T, s *Server, uid, id string) (int, runDetail) {
	t.Helper()
	w := httptest.NewRecorder()
	r := reqAsTeam(http.MethodGet, "", uid, "acme")
	r.SetPathValue("id", id)
	s.getRun(w, r)
	var d runDetail
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return w.Code, d
}

func shareAs(t *testing.T, s *Server, uid, id string, share bool) int {
	t.Helper()
	w := httptest.NewRecorder()
	method := http.MethodPost
	if !share {
		method = http.MethodDelete
	}
	r := reqAsTeam(method, "", uid, "acme")
	r.SetPathValue("id", id)
	if share {
		s.shareRun(w, r)
	} else {
		s.unshareRun(w, r)
	}
	return w.Code
}

// TestLocalRunIsItsOwners walks the rule end to end: alice sees her laptop's
// run, bob does not, carol does not either for all that she administers the
// team, and both of them do once alice shares it.
func TestLocalRunIsItsOwners(t *testing.T) {
	s, _, _, _, run := localRunsTeam(t)

	rows := adoptedListAs(t, s, "alice")
	if len(rows) != 1 || rows[0].ID != run.ID {
		t.Fatalf("alice's list = %+v, want her laptop's run", rows)
	}
	if l := rows[0].Local; l == nil || l.Machine != "alice-mbp" || !l.Mine || l.SharedAt != nil {
		t.Fatalf("alice's row says local=%+v, want her machine, hers, unshared", l)
	}
	if code, d := getRunAs(t, s, "alice", run.ID); code != http.StatusOK || d.Local == nil || d.Local.Machine != "alice-mbp" {
		t.Fatalf("alice's GET = %d local=%+v, want 200 naming the machine", code, d.Local)
	}

	for _, uid := range []string{"bob", "carol"} {
		if rows := adoptedListAs(t, s, uid); len(rows) != 0 {
			t.Fatalf("%s read alice's unshared run: %+v", uid, rows)
		}
		if code, _ := getRunAs(t, s, uid, run.ID); code != http.StatusNotFound {
			t.Fatalf("%s GET alice's unshared run = %d, want 404", uid, code)
		}
		if code := shareAs(t, s, uid, run.ID, true); code != http.StatusNotFound {
			t.Fatalf("%s sharing a run they cannot see = %d, want 404", uid, code)
		}
	}

	if code := shareAs(t, s, "alice", run.ID, true); code != http.StatusOK {
		t.Fatalf("alice sharing = %d, want 200", code)
	}
	for _, uid := range []string{"bob", "carol"} {
		rows := adoptedListAs(t, s, uid)
		if len(rows) != 1 || rows[0].Local == nil || rows[0].Local.Mine || rows[0].Local.SharedAt == nil {
			t.Fatalf("%s's list once shared = %+v, want alice's run marked shared and not theirs", uid, rows)
		}
		if code, _ := getRunAs(t, s, uid, run.ID); code != http.StatusOK {
			t.Fatalf("%s GET once shared = %d, want 200", uid, code)
		}
	}
	if code := shareAs(t, s, "bob", run.ID, false); code != http.StatusForbidden {
		t.Fatalf("bob unsharing alice's run = %d, want 403", code)
	}

	if code := shareAs(t, s, "alice", run.ID, false); code != http.StatusOK {
		t.Fatalf("alice unsharing = %d, want 200", code)
	}
	if code, _ := getRunAs(t, s, "bob", run.ID); code != http.StatusNotFound {
		t.Fatalf("bob GET once unshared = %d, want 404", code)
	}
}

// TestLocalRunShareIsAudited: sharing changes who can read a run, so both
// directions go in the trail under the person who did it.
func TestLocalRunShareIsAudited(t *testing.T) {
	s, st, _, machine, run := localRunsTeam(t)

	shareAs(t, s, "alice", run.ID, true)
	shareAs(t, s, "alice", run.ID, false)

	for _, action := range []string{auditActionRunShare, auditActionRunUnshare} {
		evs, err := st.ListAudit(store.AuditFilter{OwnerID: "acme", Action: action})
		if err != nil {
			t.Fatalf("ListAudit: %v", err)
		}
		if len(evs) != 1 {
			t.Fatalf("%s events = %d, want 1", action, len(evs))
		}
		e := evs[0]
		if e.ActorUserID != "alice" || e.ObjectType != "run" || e.ObjectID != run.ID || e.Outcome != store.AuditOutcomeSuccess {
			t.Fatalf("%s event = %+v", action, e)
		}
		var details map[string]string
		if err := json.Unmarshal(e.Details, &details); err != nil || details["connectorId"] != machine {
			t.Fatalf("%s details = %s, want the machine's connector id", action, e.Details)
		}
	}
}

// TestSharingAClusterRunIsRefused: only a machine's run has anyone to hide it from.
func TestSharingAClusterRunIsRefused(t *testing.T) {
	s, st, _, _, _ := localRunsTeam(t)
	cluster, _, err := st.CreateConnector("acme", "prod")
	if err != nil {
		t.Fatalf("CreateConnector: %v", err)
	}
	id, err := st.CreateRun(store.Run{OwnerID: "acme", ConnectorID: cluster, WorkflowID: "wf", Phase: "SUCCEEDED"})
	if err != nil {
		t.Fatalf("CreateRun: %v", err)
	}
	if code := shareAs(t, s, "alice", id, true); code != http.StatusConflict {
		t.Fatalf("sharing a cluster run = %d, want 409", code)
	}
}
