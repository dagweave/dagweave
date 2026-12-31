package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// scheduleServer is an auth-off server with one enrolled connector, "c", owned by u1.
func scheduleServer(t *testing.T) (*Server, *store.Memory, *Dispatcher, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	conn, _ := enrolledOwnedConnector(t, st, "u1")
	return &Server{Store: st, Connectors: st, Runs: st, Schedules: st, Dispatcher: d}, st, d, conn
}

// u1CronWorkflow saves a CronWorkflow owned by u1.
func u1CronWorkflow(t *testing.T, mem *store.Memory, name, spec string) string {
	t.Helper()
	ir := fmt.Appendf(nil,
		`{"workflowId":%q,"name":%q,"kind":"CronWorkflow","cron":{"schedule":%q},"nodes":[],"edges":[]}`,
		name, name, spec)
	id, err := mem.Create(ir, name, "", "u1")
	if err != nil {
		t.Fatalf("save %s: %v", name, err)
	}
	return id
}

func scheduleList(t *testing.T, s *Server, wf string) []scheduleView {
	t.Helper()
	w := httptest.NewRecorder()
	r := reqAs(http.MethodGet, "", "u1")
	r.SetPathValue("id", wf)
	s.listWorkflowSchedules(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("GET deploy-schedule = %d %s", w.Code, w.Body)
	}
	var out struct{ Schedules []scheduleView }
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out.Schedules
}

func removeScheduleAs(s *Server, wf, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := reqAs(http.MethodDelete, body, "u1")
	r.SetPathValue("id", wf)
	s.removeSchedule(w, r)
	return w
}

// A deployment is listed with the timezone and suspend flag it was applied with, whatever the
// canvas says since, and with neither when it was recorded before they were kept.
func TestADeployedScheduleKeepsItsTimezoneAndSuspend(t *testing.T) {
	s, st, _, conn := scheduleServer(t)
	save := func(wf, cron string) []byte {
		return fmt.Appendf(nil, `{"workflowId":%q,"name":"nightly","kind":"CronWorkflow","cron":%s,"nodes":[],"edges":[]}`, wf, cron)
	}
	wf, err := st.Create(save("", `{"schedule":"0 5 * * *","timezone":"Europe/Paris","suspend":true}`), "nightly", "", "u1")
	if err != nil {
		t.Fatal(err)
	}
	deploy := func() {
		t.Helper()
		if err := s.dispatchCronDeploy("u1", wf, conn, "argo", "", "", nil); err != nil {
			t.Fatalf("deploy: %v", err)
		}
	}
	listed := func(want string) {
		t.Helper()
		w := httptest.NewRecorder()
		r := reqAs(http.MethodGet, "", "u1")
		r.SetPathValue("id", wf)
		s.listWorkflowSchedules(w, r)
		if !strings.Contains(w.Body.String(), want) {
			t.Fatalf("listed %s, want %s", w.Body, want)
		}
	}
	deploy()
	listed(`"timezone":"Europe/Paris","suspended":true`)
	if err := st.Update(wf, "u1", save(wf, `{"schedule":"0 5 * * *"}`), "nightly", ""); err != nil {
		t.Fatal(err)
	}
	listed(`"timezone":"Europe/Paris","suspended":true`)
	deploy()
	listed(`"timezone":"","suspended":false`)

	rows, _ := st.ListSchedules("u1")
	rows[0].Timezone, rows[0].Suspended = nil, nil
	if err := st.RecordSchedule(rows[0]); err != nil {
		t.Fatal(err)
	}
	listed(`"timezone":null,"suspended":null`)
}

// The Argo CRD requires at least one schedule, so a CronWorkflow with none is
// refused before anything is recorded or sent.
func TestDeployingACronWorkflowWithNoScheduleIsRefused(t *testing.T) {
	for name, cron := range map[string]string{
		"no cron key":     ``,
		"empty cron":      `,"cron":{}`,
		"blank schedule":  `,"cron":{"schedule":""}`,
		"empty schedules": `,"cron":{"schedules":[]}`,
	} {
		t.Run(name, func(t *testing.T) {
			s, st, d, conn := scheduleServer(t)
			ir := `{"workflowId":"w","name":"w","kind":"CronWorkflow","settings":{"workflowTemplateRef":{"name":"backing"}},"nodes":[],"edges":[]` + cron + `}`
			wf, err := st.Create([]byte(ir), "w", "", "u1")
			if err != nil {
				t.Fatalf("save: %v", err)
			}

			err = s.dispatchCronDeploy("u1", wf, conn, "argo", "", "", nil)
			var bad *badRequest
			if !errors.As(err, &bad) || err.Error() != "This CronWorkflow has no schedule. Add one, then deploy it again." {
				t.Fatalf("deploy = %v, want a bad request saying there is no schedule", err)
			}
			if got, err := st.ListSchedules("u1"); err != nil || len(got) != 0 {
				t.Fatalf("installed schedules = %+v, %v, want none", got, err)
			}
			if cmds := d.drain(conn); len(cmds) != 0 {
				t.Fatalf("commands = %v, want none", cmds)
			}
		})
	}
}

// Removing a deployed schedule sends the cluster a delete for the CronWorkflow
// and forgets the record.
func TestRemovingAScheduleDeletesIt(t *testing.T) {
	s, st, d, conn := scheduleServer(t)
	first := u1CronWorkflow(t, st, "first", "*/20 * * * *")
	if err := s.dispatchCronDeploy("u1", first, conn, "argo", "", "", nil); err != nil {
		t.Fatalf("first deploy: %v", err)
	}
	d.drain(conn)

	deployed := scheduleList(t, s, first)
	if len(deployed) != 1 || deployed[0].ConnectorName != "c" || deployed[0].Namespace != "argo" {
		t.Fatalf("where the schedule is deployed = %+v, want one row naming cluster c", deployed)
	}

	w := removeScheduleAs(s, first, "")
	if w.Code != http.StatusOK {
		t.Fatalf("DELETE deploy-schedule = %d %s", w.Code, w.Body)
	}
	// Nothing is connected in a test, so the delete waits in the connector's queue.
	if !strings.Contains(w.Body.String(), `"outcome":"queued"`) {
		t.Fatalf("removal answered %s, want outcome queued", w.Body)
	}
	cmds := d.drain(conn)
	if len(cmds) != 1 || cmds[0].GetDeleteResource() == nil {
		t.Fatalf("commands after removal = %v, want one DeleteResource", cmds)
	}
	del := cmds[0].GetDeleteResource()
	if del.GetTarget().GetNamespace() != "argo" ||
		!strings.Contains(string(del.GetManifestYaml()), "kind: CronWorkflow") ||
		!strings.Contains(string(del.GetManifestYaml()), deployed[0].Name) {
		t.Fatalf("delete sent %s to %v, want CronWorkflow %s in argo", del.GetManifestYaml(), del.GetTarget(), deployed[0].Name)
	}
	if got := scheduleList(t, s, first); len(got) != 0 {
		t.Fatalf("removed schedule still listed: %+v", got)
	}

	if w := removeScheduleAs(s, first, ""); w.Code != http.StatusNotFound {
		t.Fatalf("removing a schedule that is not deployed = %d, want 404", w.Code)
	}
}

// A schedule deployed through a connector that has since been deleted can never
// be reached, so its record goes, and the answer says the CronWorkflow is still out there.
func TestRemovingAScheduleWhoseClusterIsGoneForgetsIt(t *testing.T) {
	s, st, _, conn := scheduleServer(t)
	wf := u1CronWorkflow(t, st, "orphan", "0 * * * *")
	if err := s.dispatchCronDeploy("u1", wf, conn, "argo", "", "", nil); err != nil {
		t.Fatalf("deploy: %v", err)
	}
	if err := st.DeleteConnector(conn, "u1"); err != nil {
		t.Fatalf("DeleteConnector: %v", err)
	}
	w := removeScheduleAs(s, wf, `{"namespace":"argo"}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"outcome":"unreachable"`) {
		t.Fatalf("removal = %d %s, want 200 unreachable", w.Code, w.Body)
	}
	if rows, _ := st.ListSchedules("u1"); len(rows) != 0 {
		t.Fatalf("schedule still counted: %+v", rows)
	}
}

// A CronWorkflow's children come back adopted. One whose name is a deployed
// schedule's name and a timestamp is that schedule's run, so it is listed under
// the workflow, to whoever may read adopted runs, and never re-run as a one-off.
func TestAScheduledRunIsListedUnderItsWorkflow(t *testing.T) {
	for _, tc := range []struct {
		role  authz.Role
		shown bool
	}{{authz.RoleAdmin, true}, {authz.RoleEditor, false}} {
		st := store.NewMemory()
		as := auth.NewMemoryStore()
		if err := as.AddMember(context.Background(), auth.TeamMember{TeamID: "u1", UserID: "u1", Role: tc.role}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
		conn, _ := enrolledOwnedConnector(t, st, "u1")
		wf := u1CronWorkflow(t, st, "nightly", "0 3 * * *")
		if err := st.RecordSchedule(store.InstalledSchedule{OwnerID: "u1", Namespace: "argo", Name: "nightly",
			ConnectorID: conn, WorkflowID: wf, Schedules: []string{"0 3 * * *"}, RunsPerMonth: 30}); err != nil {
			t.Fatalf("RecordSchedule: %v", err)
		}
		run, err := st.UpdateRunStatus(store.RunStatusUpdate{OwnerID: "u1", ConnectorID: conn,
			ArgoUID: "uid-1", SetArgoUID: "uid-1", SetArgoName: "nightly-1727492400", SetArgoNamespace: "argo",
			SetArgoInstance: "argo-prod", Phase: "SUCCEEDED", Adopt: true})
		if err != nil {
			t.Fatalf("adopt: %v", err)
		}
		if run.WorkflowID != wf {
			t.Fatalf("scheduled run linked to %q, want %q", run.WorkflowID, wf)
		}
		s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher(), Authz: BuildEmbeddedChecker(as, false, nil)}

		w := httptest.NewRecorder()
		r := reqAs(http.MethodGet, "", "u1")
		r.SetPathValue("id", wf)
		s.listWorkflowRuns(w, r)
		if got := strings.Contains(w.Body.String(), run.ID); w.Code != http.StatusOK || got != tc.shown {
			t.Fatalf("%s: workflow runs = %d %s, want the scheduled run listed: %v", tc.role, w.Code, w.Body, tc.shown)
		}
		if !tc.shown {
			continue
		}
		w = httptest.NewRecorder()
		r = reqAs(http.MethodPost, "", "u1")
		r.SetPathValue("id", run.ID)
		s.rerunRun(w, r)
		if w.Code != http.StatusConflict {
			t.Fatalf("re-running a scheduled run = %d %s, want 409", w.Code, w.Body)
		}
	}
}
