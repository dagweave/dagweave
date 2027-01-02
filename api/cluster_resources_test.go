package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

const liveCronYAML = "apiVersion: argoproj.io/v1alpha1\nkind: CronWorkflow\nmetadata:\n  name: nightly\nspec:\n  schedule: \"0 2 * * *\"\n  suspend: false\n"

type resourceFixture struct {
	srv    *httptest.Server
	mem    *store.Memory
	d      *Dispatcher
	connID string
	sent   chan *connectorv1.Command
}

// newResourceFixture is a connector that lists three kinds and acks every apply and delete.
func newResourceFixture(t *testing.T, owner string, authzr any) *resourceFixture {
	t.Helper()
	mem := store.NewMemory()
	connID, _, err := mem.CreateConnector("", "c")
	if err != nil {
		t.Fatal(err)
	}
	servesArgoNamespace(t, mem, connID, "argo-a", "argo")
	d := NewDispatcher()
	s := &Server{Store: mem, Connectors: mem, Runs: mem, Schedules: mem, Dispatcher: d, Audit: mem}
	if a, ok := authzr.(allowOnly); ok {
		s.Authz = a
	}
	f := &resourceFixture{srv: httptest.NewServer(s.Handler()), mem: mem, d: d, connID: connID, sent: make(chan *connectorv1.Command, 8)}
	t.Cleanup(f.srv.Close)
	sub := d.Subscribe(connID)
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop); d.Unsubscribe(connID, sub) })
	go func() {
		for {
			for _, cmd := range d.drain(connID) {
				switch {
				case cmd.GetListResources() != nil:
					d.ResolveList(connID, cmd.GetCommandId(), &connectorv1.ListResourcesResult{Items: []*connectorv1.ListResourcesResult_Item{
						{Kind: "WorkflowTemplate", Name: "etl", Namespace: "argo", ManifestYaml: []byte(importableTemplateYAML)},
						{Kind: "ClusterWorkflowTemplate", Name: "shared", ManifestYaml: []byte("kind: ClusterWorkflowTemplate\n")},
						{Kind: "CronWorkflow", Name: "nightly", Namespace: "argo", ManifestYaml: []byte(liveCronYAML)},
					}})
				default:
					f.sent <- cmd
					d.ResolveApply(connID, cmd.GetCommandId(), &connectorv1.ApplyResourceResult{Ok: true})
				}
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(time.Millisecond)
			}
		}
	}()
	return f
}

func (f *resourceFixture) do(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, f.srv.URL+path, bytes.NewReader(b))
	req.Header.Set(csrfHeader, "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func (f *resourceFixture) ref(kind, name string) clusterResourceRef {
	return clusterResourceRef{ConnectorID: f.connID, ArgoInstanceID: "argo-a", Namespace: "argo", Kind: kind, Name: name}
}

func (f *resourceFixture) audit(t *testing.T, action string) int {
	t.Helper()
	ev, err := f.mem.ListAudit(store.AuditFilter{Action: action})
	if err != nil {
		t.Fatal(err)
	}
	return len(ev)
}

func TestLiveResourcesListAllThreeKinds(t *testing.T) {
	f := newResourceFixture(t, "", nil)
	code, body := f.do(t, http.MethodPost, "/api/cluster/resources", clusterListRequest{ConnectorID: f.connID, ArgoInstanceID: "argo-a", Namespace: "argo"})
	if code != http.StatusOK {
		t.Fatalf("status %d: %s", code, body)
	}
	var got clusterResourcesResponse
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	kinds := map[string]clusterResourceRow{}
	for _, it := range got.Items {
		kinds[it.Kind] = it
	}
	if len(kinds) != 3 || kinds["CronWorkflow"].Schedule != "0 2 * * *" || kinds["CronWorkflow"].Suspended || !got.ClusterTemplatesListed {
		t.Fatalf("rows = %+v", got)
	}
}

func TestLiveResourceGetReturnsYAML(t *testing.T) {
	f := newResourceFixture(t, "", nil)
	code, body := f.do(t, http.MethodPost, "/api/cluster/resources/get", f.ref("CronWorkflow", "nightly"))
	if code != http.StatusOK || !strings.Contains(string(body), "nightly") || !strings.Contains(string(body), "schedule") {
		t.Fatalf("status %d: %s", code, body)
	}
	if code, _ := f.do(t, http.MethodPost, "/api/cluster/resources/get", f.ref("CronWorkflow", "gone")); code != http.StatusNotFound {
		t.Fatalf("missing object status %d, want 404", code)
	}
}

func TestLiveResourceEditAppliesAndAudits(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite))
	req := clusterResourceUpdateRequest{clusterResourceRef: f.ref("WorkflowTemplate", "etl"), YAML: "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: etl\nspec:\n  entrypoint: main\n"}
	if code, body := f.do(t, http.MethodPut, "/api/cluster/resources", req); code != http.StatusNoContent {
		t.Fatalf("status %d: %s", code, body)
	}
	cmd := <-f.sent
	if cmd.GetApplyWorkflowTemplate() == nil || !strings.Contains(string(cmd.GetApplyWorkflowTemplate().GetManifestYaml()), "entrypoint: main") {
		t.Fatalf("command = %v", cmd)
	}
	if f.audit(t, auditActionClusterResourceUpdate) != 1 {
		t.Fatal("edit was not audited")
	}
	// A YAML that became another object is refused before anything is sent.
	req.YAML = strings.Replace(req.YAML, "name: etl", "name: other", 1)
	if code, _ := f.do(t, http.MethodPut, "/api/cluster/resources", req); code != http.StatusBadRequest {
		t.Fatalf("renamed YAML status %d, want 400", code)
	}
}

func TestLiveResourceEditSaysBadYAMLInWords(t *testing.T) {
	f := newResourceFixture(t, "u1", nil)
	req := clusterResourceUpdateRequest{clusterResourceRef: f.ref("WorkflowTemplate", "etl"), YAML: "a: b\nc: d: e\n"}
	code, body := f.do(t, http.MethodPut, "/api/cluster/resources", req)
	var got struct{ Error string }
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if code != http.StatusBadRequest || got.Error != "This isn't valid YAML." {
		t.Fatalf("status %d, error %q", code, got.Error)
	}
}

func TestLiveResourceSuspendAndResumeCron(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite))
	for _, c := range []struct {
		suspend bool
		want    string
		audit   string
	}{{true, "suspend: true", auditActionClusterResourceSuspend}, {false, "suspend: false", auditActionClusterResourceResume}} {
		code, body := f.do(t, http.MethodPost, "/api/cluster/resources/suspend", clusterResourceSuspendRequest{clusterResourceRef: f.ref("CronWorkflow", "nightly"), Suspend: c.suspend})
		if code != http.StatusNoContent {
			t.Fatalf("status %d: %s", code, body)
		}
		cmd := <-f.sent
		if cmd.GetApplyCronWorkflow() == nil || !strings.Contains(string(cmd.GetApplyCronWorkflow().GetManifestYaml()), c.want) {
			t.Fatalf("command = %v, want %q", cmd, c.want)
		}
		if f.audit(t, c.audit) != 1 {
			t.Fatalf("%s not audited", c.audit)
		}
	}
	if code, _ := f.do(t, http.MethodPost, "/api/cluster/resources/suspend", clusterResourceSuspendRequest{clusterResourceRef: f.ref("WorkflowTemplate", "etl"), Suspend: true}); code != http.StatusBadRequest {
		t.Fatalf("suspending a template status %d, want 400", code)
	}
}

func TestLiveResourceDeleteSendsDeleteAndAudits(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorDelete))
	if code, body := f.do(t, http.MethodDelete, "/api/cluster/resources", f.ref("ClusterWorkflowTemplate", "shared")); code != http.StatusNoContent {
		t.Fatalf("status %d: %s", code, body)
	}
	cmd := <-f.sent
	if d := cmd.GetDeleteResource(); d == nil || !strings.Contains(string(d.GetManifestYaml()), "kind: ClusterWorkflowTemplate") {
		t.Fatalf("command = %v", cmd)
	}
	if f.audit(t, auditActionClusterResourceDelete) != 1 {
		t.Fatal("delete was not audited")
	}
}

// Suspending, editing or deleting a CronWorkflow dagweave deployed changes the record of the
// deployment with it. A schedule of the same name deployed elsewhere is left alone.
func TestLiveCronChangeReachesTheDeployedSchedule(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite, authz.ActionConnectorDelete))
	off, tz := false, ""
	for _, at := range []struct{ inst, ns, name, conn string }{
		{"argo-a", "argo", "nightly", f.connID}, {"", "argo", "nightly", f.connID},
		{"argo-b", "argo", "nightly", "other"}, {"argo-a", "staging", "nightly", f.connID}, {"argo-a", "argo", "weekly", f.connID},
	} {
		if err := f.mem.RecordSchedule(store.InstalledSchedule{ArgoInstanceID: at.inst, Namespace: at.ns, Name: at.name, ConnectorID: at.conn,
			WorkflowID: "wf-1", Schedules: []string{"0 5 * * *"}, RunsPerMonth: 30, Timezone: &tz, Suspended: &off}); err != nil {
			t.Fatal(err)
		}
	}
	// The two records of the changed object, then the others.
	rows := func() (here, others []string) {
		all, err := f.mem.ListSchedules("")
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range all {
			got := fmt.Sprintf("%s %v %q %v %d", sc.WorkflowID, sc.Schedules, *sc.Timezone, *sc.Suspended, sc.RunsPerMonth)
			if sc.ConnectorID == f.connID && sc.Namespace == "argo" && sc.Name == "nightly" {
				here = append(here, got)
			} else {
				others = append(others, got)
			}
		}
		return here, others
	}
	check := func(what string, code, n int, want string) {
		t.Helper()
		<-f.sent
		here, others := rows()
		if code != http.StatusNoContent || len(here) != n || (n > 0 && (here[0] != want || here[1] != want)) {
			t.Fatalf("after %s (%d) the records are %q, want %d of %q", what, code, here, n, want)
		}
		for _, o := range others {
			if o != `wf-1 [0 5 * * *] "" false 30` {
				t.Fatalf("%s changed another schedule: %q", what, o)
			}
		}
		if len(others) != 3 {
			t.Fatalf("%s left %d other schedules, want 3", what, len(others))
		}
	}
	ref := f.ref("CronWorkflow", "nightly")
	code, _ := f.do(t, http.MethodPost, "/api/cluster/resources/suspend", clusterResourceSuspendRequest{clusterResourceRef: ref, Suspend: true})
	check("a suspend", code, 2, `wf-1 [0 2 * * *] "" true 30`)
	edited := "apiVersion: argoproj.io/v1alpha1\nkind: CronWorkflow\nmetadata:\n  name: nightly\nspec:\n  schedules: [\"0 * * * *\"]\n  timezone: Europe/Paris\n"
	code, _ = f.do(t, http.MethodPut, "/api/cluster/resources", clusterResourceUpdateRequest{clusterResourceRef: ref, YAML: edited})
	check("an edit", code, 2, `wf-1 [0 * * * *] "Europe/Paris" false 720`)
	code, _ = f.do(t, http.MethodDelete, "/api/cluster/resources", ref)
	check("a delete", code, 0, "")

	// With no Argo instance on the record, only the connector tells whose object it is.
	if err := f.mem.RecordSchedule(store.InstalledSchedule{Namespace: "argo", Name: "nightly", ConnectorID: "other",
		WorkflowID: "wf-1", Schedules: []string{"0 5 * * *"}, RunsPerMonth: 30, Timezone: &tz, Suspended: &off}); err != nil {
		t.Fatal(err)
	}
	f.do(t, http.MethodDelete, "/api/cluster/resources", ref)
	if _, others := rows(); len(others) != 4 {
		t.Fatalf("a delete on one connector left %d schedules of the others, want 4", len(others))
	}
}

// A viewer can read the live objects and change none of them, and nothing reaches the cluster.
func TestLiveResourceChangesRefuseAViewer(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead))
	if code, _ := f.do(t, http.MethodPost, "/api/cluster/resources", clusterListRequest{ConnectorID: f.connID, ArgoInstanceID: "argo-a", Namespace: "argo"}); code != http.StatusOK {
		t.Fatalf("a viewer's list status %d, want 200", code)
	}
	edit := clusterResourceUpdateRequest{clusterResourceRef: f.ref("WorkflowTemplate", "etl"), YAML: "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata:\n  name: etl\n"}
	for name, code := range map[string]int{
		"edit": func() int { c, _ := f.do(t, http.MethodPut, "/api/cluster/resources", edit); return c }(),
		"delete": func() int {
			c, _ := f.do(t, http.MethodDelete, "/api/cluster/resources", f.ref("WorkflowTemplate", "etl"))
			return c
		}(),
		"suspend": func() int {
			c, _ := f.do(t, http.MethodPost, "/api/cluster/resources/suspend", clusterResourceSuspendRequest{clusterResourceRef: f.ref("CronWorkflow", "nightly"), Suspend: true})
			return c
		}(),
	} {
		if code != http.StatusForbidden {
			t.Errorf("%s by a viewer = %d, want 403", name, code)
		}
	}
	select {
	case cmd := <-f.sent:
		t.Fatalf("a refused caller still sent %v", cmd)
	case <-time.After(50 * time.Millisecond):
	}
	for _, a := range []string{auditActionClusterResourceUpdate, auditActionClusterResourceDelete, auditActionClusterResourceSuspend} {
		if f.audit(t, a) != 0 {
			t.Errorf("%s recorded for a refused change", a)
		}
	}
}

// Editing is not deleting: connector:write alone cannot remove an object.
func TestLiveResourceDeleteNeedsMoreThanWrite(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite))
	if code, _ := f.do(t, http.MethodDelete, "/api/cluster/resources", f.ref("CronWorkflow", "nightly")); code != http.StatusForbidden {
		t.Fatalf("status %d, want 403", code)
	}
}

// A caller outside the team that owns the connector is told it does not exist.
func TestLiveResourcesRefuseAnotherTeamsConnector(t *testing.T) {
	f := newResourceFixture(t, "", allowing(authz.ActionConnectorRead, authz.ActionConnectorWrite, authz.ActionConnectorDelete))
	other, _, err := f.mem.CreateConnector("team-b", "theirs")
	if err != nil {
		t.Fatal(err)
	}
	ref := f.ref("CronWorkflow", "nightly")
	ref.ConnectorID = other
	for name, code := range map[string]int{
		"list": func() int {
			c, _ := f.do(t, http.MethodPost, "/api/cluster/resources", clusterListRequest{ConnectorID: other, ArgoInstanceID: "argo-a", Namespace: "argo"})
			return c
		}(),
		"get": func() int { c, _ := f.do(t, http.MethodPost, "/api/cluster/resources/get", ref); return c }(),
		"edit": func() int {
			c, _ := f.do(t, http.MethodPut, "/api/cluster/resources", clusterResourceUpdateRequest{clusterResourceRef: ref, YAML: liveCronYAML})
			return c
		}(),
		"delete": func() int { c, _ := f.do(t, http.MethodDelete, "/api/cluster/resources", ref); return c }(),
		"suspend": func() int {
			c, _ := f.do(t, http.MethodPost, "/api/cluster/resources/suspend", clusterResourceSuspendRequest{clusterResourceRef: ref, Suspend: true})
			return c
		}(),
	} {
		if code != http.StatusNotFound {
			t.Errorf("%s on another team's connector = %d, want 404", name, code)
		}
	}
}
