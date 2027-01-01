package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// A workflow, trigger, run and so on that a team holds, by the kind of id a route takes.
type seededIDs map[string]string

const secretName = "payroll-secret"

func seedTeam(t *testing.T, mem *store.Memory, team string) seededIDs {
	t.Helper()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	wf, err := mem.Create([]byte(`{"name":"`+secretName+`"}`), secretName, "", team)
	must(err)
	run, err := mem.CreateRun(store.Run{OwnerID: team, WorkflowID: wf, Phase: "FAILED"})
	must(err)
	conn, _, err := mem.CreateConnector(team, secretName)
	must(err)
	trig, err := mem.CreateTrigger(store.Trigger{OwnerID: team, WorkflowID: wf, Type: store.TriggerTypeManual})
	must(err)
	src, err := mem.CreateSource(store.Source{OwnerID: team, ConnectorID: conn, Name: secretName})
	must(err)
	sp, err := mem.CreateSASpec(store.SASpec{OwnerID: team})
	must(err)
	tmpl, _, err := mem.ResolveOrMint(team, secretName+"-"+team, "hash-"+team, json.RawMessage(`{}`), nil)
	must(err)
	return seededIDs{"workflow": wf, "run": run, "connector": conn, "trigger": trig, "source": src, "sa": sp.ID, "template": tmpl}
}

type notFoundCase struct {
	name    string
	kind    string // which seeded id the route takes
	handler func(*Server) http.HandlerFunc
	path    string // path value the id goes in; "" when the body carries it
	body    string // %ID% is replaced by the id
	action  authz.Action
	objType string
}

func notFoundCases() []notFoundCase {
	doc, _ := json.Marshal(registryCompileIR)
	draft := `{"workflow":` + string(doc) + `,"baseVersion":"v"}`
	live := `{"connectorId":"%ID%","argoInstanceId":"a","namespace":"n","kind":"CronWorkflow","name":"x"}`
	wf := func(name string, h func(*Server) http.HandlerFunc, body string, act authz.Action) notFoundCase {
		return notFoundCase{name, "workflow", h, "id", body, act, "workflow"}
	}
	run := func(name string, h func(*Server) http.HandlerFunc, act authz.Action) notFoundCase {
		return notFoundCase{name, "run", h, "id", "", act, "run"}
	}
	return []notFoundCase{
		wf("updateWorkflow", func(s *Server) http.HandlerFunc { return s.updateWorkflow }, `{}`, authz.ActionWorkflowWrite),
		wf("deleteWorkflow", func(s *Server) http.HandlerFunc { return s.deleteWorkflow }, "", authz.ActionWorkflowDelete),
		wf("setWorkflowLabels", func(s *Server) http.HandlerFunc { return s.setWorkflowLabels }, `{}`, authz.ActionWorkflowWrite),
		wf("upgradeWorkflow", func(s *Server) http.HandlerFunc { return s.upgradeWorkflow }, "", authz.ActionWorkflowWrite),
		wf("duplicateWorkflow", func(s *Server) http.HandlerFunc { return s.duplicateWorkflow }, "", authz.ActionWorkflowCreate),
		wf("runWorkflow", func(s *Server) http.HandlerFunc { return s.runWorkflow }, `{}`, authz.ActionWorkflowRun),
		wf("deploySchedule", func(s *Server) http.HandlerFunc { return s.deploySchedule }, `{}`, authz.ActionWorkflowRun),
		wf("removeSchedule", func(s *Server) http.HandlerFunc { return s.removeSchedule }, "", authz.ActionWorkflowRun),
		wf("uploadRunInput", func(s *Server) http.HandlerFunc { return s.uploadRunInput }, "", authz.ActionWorkflowRun),
		wf("rightsizeWorkflow", func(s *Server) http.HandlerFunc { return s.rightsizeWorkflow }, `{"template":"t","baseVersion":"v","requests":{"cpu":"1"}}`, authz.ActionWorkflowWrite),
		wf("v1UpdateWorkflow", func(s *Server) http.HandlerFunc { return s.v1UpdateWorkflow }, draft, authz.ActionWorkflowWrite),
		wf("linkWorkflow", func(s *Server) http.HandlerFunc { return s.linkWorkflow }, `{"repo":"acme/flows","ref":"main","path":"a.yaml"}`, authz.ActionWorkflowWrite),
		wf("unlinkWorkflow", func(s *Server) http.HandlerFunc { return s.unlinkWorkflow }, "", authz.ActionWorkflowWrite),
		wf("publish", func(s *Server) http.HandlerFunc { return s.publish }, `{}`, authz.ActionRepoWrite),
		{"createTrigger", "workflow", func(s *Server) http.HandlerFunc { return s.createTrigger }, "",
			`{"type":"manual","workflowId":"%ID%","connectorId":"c","namespace":"n"}`, authz.ActionTriggerCreate, "workflow"},
		{"vetTemplate", "template", func(s *Server) http.HandlerFunc { return s.vetTemplate }, "name", `{}`, authz.ActionTemplateWrite, "template"},
		{"setPublished", "template", func(s *Server) http.HandlerFunc { return s.setPublished }, "name", `{}`, authz.ActionTemplateWrite, "template"},
		{"updateTrigger", "trigger", func(s *Server) http.HandlerFunc { return s.updateTrigger }, "id", `{}`, authz.ActionTriggerWrite, "trigger"},
		{"deleteTrigger", "trigger", func(s *Server) http.HandlerFunc { return s.deleteTrigger }, "id", "", authz.ActionTriggerDelete, "trigger"},
		{"fireTrigger", "trigger", func(s *Server) http.HandlerFunc { return s.fireTrigger }, "id", "", authz.ActionTriggerRun, "trigger"},
		{"deleteConnector", "connector", func(s *Server) http.HandlerFunc { return s.deleteConnector }, "id", "", authz.ActionConnectorDelete, "connector"},
		{"deleteSource", "source", func(s *Server) http.HandlerFunc { return s.deleteSource }, "id", "", authz.ActionSourceDelete, "source"},
		{"updateLiveResource", "connector", func(s *Server) http.HandlerFunc { return s.updateLiveResource }, "",
			`{"connectorId":"%ID%","argoInstanceId":"a","namespace":"n","kind":"CronWorkflow","name":"x","yaml":"apiVersion: argoproj.io/v1alpha1\nkind: CronWorkflow\nmetadata:\n  name: x\n"}`, authz.ActionConnectorWrite, "connector"},
		{"deleteLiveResource", "connector", func(s *Server) http.HandlerFunc { return s.deleteLiveResource }, "", live, authz.ActionConnectorDelete, "connector"},
		{"updateSASpec", "sa", func(s *Server) http.HandlerFunc { return s.updateSASpec }, "specId", `{}`, authz.ActionSASpecWrite, saSpecObjectType},
		{"deleteSASpec", "sa", func(s *Server) http.HandlerFunc { return s.deleteSASpec }, "specId", "", authz.ActionSASpecDelete, saSpecObjectType},
		{"approveSASpec", "sa", func(s *Server) http.HandlerFunc { return s.approveSASpec }, "specId", "", authz.ActionSASpecApprove, saSpecObjectType},
		run("cancelRun", func(s *Server) http.HandlerFunc { return s.cancelRun }, authz.ActionWorkflowRun),
		run("rerunRun", func(s *Server) http.HandlerFunc { return s.rerunRun }, authz.ActionWorkflowRun),
		run("v1RerunRun", func(s *Server) http.HandlerFunc { return s.v1RerunRun }, authz.ActionWorkflowRun),
		run("stopRun", func(s *Server) http.HandlerFunc { return s.stopRun }, authz.ActionWorkflowRun),
		run("terminateRun", func(s *Server) http.HandlerFunc { return s.terminateRun }, authz.ActionWorkflowRun),
		run("suspendRun", func(s *Server) http.HandlerFunc { return s.suspendRun }, authz.ActionWorkflowRun),
		run("retryRun", func(s *Server) http.HandlerFunc { return s.retryRun }, authz.ActionWorkflowRun),
		run("retryRunNode", func(s *Server) http.HandlerFunc { return s.retryRunNode }, authz.ActionWorkflowRun),
		run("resumeRun", func(s *Server) http.HandlerFunc { return s.resumeRun }, authz.ActionWorkflowRun),
		run("shareRun", func(s *Server) http.HandlerFunc { return s.shareRun }, "run:share"),
		run("unshareRun", func(s *Server) http.HandlerFunc { return s.unshareRun }, "run:unshare"),
		wf("syncWorkflowGitLink", func(s *Server) http.HandlerFunc { return s.syncWorkflowGitLink }, "", "git:sync"),
		{"deleteMachine", "connector", func(s *Server) http.HandlerFunc { return s.deleteMachine }, "id", "", authz.ActionConnectorDelete, "connector"},
		run("endOwnRun", func(s *Server) http.HandlerFunc { return s.endOwnRun }, authz.ActionConnectorDelete),
	}
}

// Granting and revoking take the object type from the path.
func grantNotFoundCases() []notFoundCase {
	var out []notFoundCase
	for _, typ := range []string{"workflow", "template", "connector"} {
		act := authz.Action(typ + ":write")
		if typ == "connector" {
			act = authz.ActionConnectorDelete
		}
		for name, h := range map[string]func(*Server) http.HandlerFunc{
			"createGrant": func(s *Server) http.HandlerFunc { return s.createGrant },
			"revokeGrant": func(s *Server) http.HandlerFunc { return s.revokeGrant },
		} {
			out = append(out, notFoundCase{name + " " + typ, typ, h, "id", `{"userId":"u1","relation":"viewer"}`, act, typ})
		}
	}
	return out
}

func notFoundServer(mem *store.Memory) *Server {
	as := auth.NewMemoryStore()
	_ = as.AddMember(context.Background(), auth.TeamMember{TeamID: "acme", UserID: "u1", Role: authz.RoleOwner})
	return &Server{
		Store: mem, Runs: mem, Connectors: mem, Templates: mem, Triggers: mem, Sources: mem, SASpecs: mem, Audit: mem,
		Auth:         &Auth{Store: as, Sessions: auth.NewSessions(as, 0)},
		TeamsEnabled: true,
		Authz:        BuildEmbeddedChecker(as, true, nil),
		Dispatcher:   NewDispatcher(),
	}
}

func (c notFoundCase) call(s *Server, id string) *httptest.ResponseRecorder {
	r := reqAsTeam(http.MethodPost, strings.ReplaceAll(c.body, "%ID%", id), "u1", "acme")
	if c.path != "" {
		r.SetPathValue(c.path, id)
	}
	r.SetPathValue("nodeId", "n1")
	if strings.Contains(c.name, "Grant") {
		r.SetPathValue("objType", c.objType)
		r.SetPathValue("userId", "u1")
	}
	w := httptest.NewRecorder()
	c.handler(s)(w, r)
	return w
}

func auditRows(t *testing.T, mem *store.Memory, owner string) []store.AuditEvent {
	t.Helper()
	ev, err := mem.ListAudit(store.AuditFilter{OwnerID: owner})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestAuditAWriteOnAnIDTheTeamDoesNotHaveIsRecorded(t *testing.T) {
	for _, c := range append(notFoundCases(), grantNotFoundCases()...) {
		t.Run(c.name, func(t *testing.T) {
			var bodies []string
			mem := store.NewMemory()
			foreign := seedTeam(t, mem, "other")[c.kind]
			for _, id := range []string{foreign, "11111111-no-such-id"} {
				s := notFoundServer(mem)
				before := len(auditRows(t, mem, "acme"))
				w := c.call(s, id)
				if w.Code != http.StatusNotFound {
					t.Fatalf("%s: status %d %s, want 404", id, w.Code, w.Body)
				}
				bodies = append(bodies, w.Body.String())
				rows := auditRows(t, mem, "acme")
				if len(rows) != before+1 {
					t.Fatalf("%s: %d new rows, want 1", id, len(rows)-before)
				}
				var e store.AuditEvent
				for _, row := range rows {
					if row.ObjectID == id {
						e = row
					}
				}
				if e.Outcome != store.AuditOutcomeDenied || e.Action != auditActionForRefusal(c.action) || e.ObjectType != c.objType || e.ObjectID != id {
					t.Fatalf("row = %s %s on %q/%q", e.Outcome, e.Action, e.ObjectType, e.ObjectID)
				}
				d := detailsOf(t, e)
				if len(d) != 2 || d["authzAction"] != string(c.action) || d["reason"] != "not_found" {
					t.Fatalf("details = %v", d)
				}
				named := s.auditNames(reqAsTeam(http.MethodGet, "", "u1", "acme"), []store.AuditEvent{e})[0]
				if named.name != "" || named.gone {
					t.Fatalf("name = %+v, want none", named)
				}
			}
			if bodies[0] != bodies[1] {
				t.Errorf("bodies differ: %q / %q", bodies[0], bodies[1])
			}
			if n := len(auditRows(t, mem, "other")); n != 0 {
				t.Errorf("%d rows in the other team's log", n)
			}
		})
	}
}

func TestAuditARefusedIDIsCutToALength(t *testing.T) {
	mem := store.NewMemory()
	s := notFoundServer(mem)
	r := reqAsTeam(http.MethodPost, `{"type":"manual","workflowId":"`+strings.Repeat("a", 5000)+`","connectorId":"c","namespace":"n"}`, "u1", "acme")
	s.createTrigger(httptest.NewRecorder(), r)
	if n := len(onlyEvent(t, mem, "acme").ObjectID); n != maxRefusedID {
		t.Fatalf("id of %d bytes on the row, want %d", n, maxRefusedID)
	}
}

// A machine is answered as absent by the cluster route, and records as any absent id does.
func TestAuditDeletingAMachineAsAClusterIsRecorded(t *testing.T) {
	mem := store.NewMemory()
	id, _, err := mem.CreateMachine("acme", "u1", secretName)
	if err != nil {
		t.Fatal(err)
	}
	s := notFoundServer(mem)
	r := reqAsTeam(http.MethodDelete, "", "u1", "acme")
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.deleteConnector(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
	d := detailsOf(t, onlyEvent(t, mem, "acme"))
	if len(d) != 2 || d["reason"] != "not_found" {
		t.Fatalf("details = %v", d)
	}
}

func TestAuditRevokingSomebodyElsesMachineIsRecorded(t *testing.T) {
	mem := store.NewMemory()
	id, _, err := mem.CreateMachine("acme", "u1", secretName)
	if err != nil {
		t.Fatal(err)
	}
	s := notFoundServer(mem)
	r := reqAsTeam(http.MethodDelete, "", "u2", "acme")
	r.SetPathValue("id", id)
	w := httptest.NewRecorder()
	s.deleteMachine(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status %d", w.Code)
	}
	d := detailsOf(t, onlyEvent(t, mem, "acme"))
	if len(d) != 2 || d["reason"] != "not_found" {
		t.Fatalf("details = %v", d)
	}
}

func TestAuditAReadOfAForeignIDRecordsNothing(t *testing.T) {
	mem := store.NewMemory()
	ids := seedTeam(t, mem, "other")
	s := notFoundServer(mem)
	for name, c := range map[string]struct {
		h         http.HandlerFunc
		path, id  string
		grantType string
	}{
		"getWorkflow": {h: s.getWorkflow, path: "id", id: ids["workflow"]},
		"getRun":      {h: s.getRun, path: "id", id: ids["run"]},
		"getSASpec":   {h: s.getSASpec, path: "specId", id: ids["sa"]},
		"listGrants":  {h: s.listGrants, path: "id", id: ids["workflow"], grantType: "workflow"},
		"getGitLink":  {h: s.getWorkflowGitLink, path: "id", id: ids["workflow"]},
	} {
		r := reqAsTeam(http.MethodGet, "", "u1", "acme")
		r.SetPathValue(c.path, c.id)
		r.SetPathValue("objType", c.grantType)
		w := httptest.NewRecorder()
		c.h(w, r)
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", name, w.Code)
		}
	}
	if rows := auditRows(t, mem, "acme"); len(rows) != 0 {
		t.Errorf("rows = %+v, want none", rows)
	}
}

// faultyReads fails every owner-scoped read with something other than not found.
type faultyReads struct{ *store.Memory }

var errStoreDown = errors.New("store down")

func (faultyReads) Get(string, string) (json.RawMessage, error) { return nil, errStoreDown }
func (faultyReads) GetRun(string, string) (store.Run, error)    { return store.Run{}, errStoreDown }
func (faultyReads) GetConnector(string, string) (store.Connector, error) {
	return store.Connector{}, errStoreDown
}
func (faultyReads) GetTrigger(string, string) (store.Trigger, error) {
	return store.Trigger{}, errStoreDown
}
func (faultyReads) GetSource(string, string) (store.Source, error) {
	return store.Source{}, errStoreDown
}
func (faultyReads) GetSASpec(string, string) (store.SASpec, error) {
	return store.SASpec{}, errStoreDown
}
func (faultyReads) GetTemplateRef(string, string) (string, json.RawMessage, error) {
	return "", nil, errStoreDown
}

func TestAuditAStoreFaultRecordsNoRefusal(t *testing.T) {
	for _, c := range append(notFoundCases(), grantNotFoundCases()...) {
		mem := store.NewMemory()
		s := notFoundServer(mem)
		f := faultyReads{mem}
		s.Store, s.Runs, s.Connectors, s.Templates, s.Triggers, s.Sources, s.SASpecs = f, f, f, f, f, f, f
		c.call(s, "11111111-no-such-id")
		if rows := auditRows(t, mem, "acme"); len(rows) != 0 {
			t.Errorf("%s: rows = %+v, want none", c.name, rows)
		}
	}
}

// A run hidden from the caller is answered as absent, and a write on it records the same row.
func TestAuditAWriteOnAHiddenRunIsRecorded(t *testing.T) {
	for _, c := range notFoundCases() {
		if c.kind != "run" {
			continue
		}
		mem := store.NewMemory()
		id, err := mem.CreateRun(store.Run{OwnerID: "acme", Phase: "FAILED", LocalOwnerUserID: "u2"})
		if err != nil {
			t.Fatal(err)
		}
		if w := c.call(notFoundServer(mem), id); w.Code != http.StatusNotFound {
			t.Fatalf("%s: status %d %s, want 404", c.name, w.Code, w.Body)
		}
		d := detailsOf(t, onlyEvent(t, mem, "acme"))
		if len(d) != 2 || d["authzAction"] != string(c.action) || d["reason"] != "not_found" {
			t.Errorf("%s: details = %v", c.name, d)
		}
	}
}
