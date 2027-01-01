package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// oneBadList is a store whose failAt'th workflow list read fails. Every other read works.
type oneBadList struct {
	*store.Memory
	failAt, reads int
}

const badListCause = "dial tcp db.internal:5432: connection refused"

func (b *oneBadList) List(ownerID string) ([]store.Summary, error) {
	b.reads++
	if b.reads == b.failAt {
		return nil, errors.New(badListCause)
	}
	return b.Memory.List(ownerID)
}

// wantUnavailable is the 503 that says to try again and keeps the cause in the log.
func wantUnavailable(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("answer %d %s: %v", w.Code, w.Body, err)
	}
	if w.Code != http.StatusServiceUnavailable || body["error"] != errStoreUnavailable.Error() {
		t.Fatalf("answer = %d %s, want 503 and %q", w.Code, w.Body, errStoreUnavailable)
	}
}

func TestAFailedWorkflowListIsReported(t *testing.T) {
	const runsATemplate = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: nightly-etl
spec:
  workflowTemplateRef: {name: build-image}
`
	for _, tc := range []struct {
		name string
		// failAt is the read that fails, 1 unless the handler reads the list more than once.
		failAt  int
		yaml    string
		handler func(*Server) http.HandlerFunc
		ofRun   bool
	}{
		{name: "workflow list", handler: func(s *Server) http.HandlerFunc { return s.listWorkflows }},
		{name: "duplicate", handler: func(s *Server) http.HandlerFunc { return s.duplicateWorkflow }},
		{name: "runs", handler: func(s *Server) http.HandlerFunc { return s.listRuns }},
		{name: "adopted runs", handler: func(s *Server) http.HandlerFunc { return s.listAdoptedRuns }},
		{name: "runs of a workflow", handler: func(s *Server) http.HandlerFunc { return s.listWorkflowRuns }},
		{name: "workflow health", handler: func(s *Server) http.HandlerFunc { return s.workflowsHealth }},
		{name: "analysis", handler: func(s *Server) http.HandlerFunc { return s.analysis }},
		{name: "triggers", handler: func(s *Server) http.HandlerFunc { return s.listTriggers }},
		{name: "triggers of a workflow", handler: func(s *Server) http.HandlerFunc { return s.listWorkflowTriggers }},
		{name: "run tree", ofRun: true, handler: func(s *Server) http.HandlerFunc { return s.runTree }},
		{name: "run", ofRun: true, handler: func(s *Server) http.HandlerFunc { return s.getRun }},
		{name: "run with a step that calls a template", failAt: 2, ofRun: true, handler: func(s *Server) http.HandlerFunc { return s.getRun }},
		{name: "run of a workflow that runs a template", failAt: 2, yaml: runsATemplate, ofRun: true, handler: func(s *Server) http.HandlerFunc { return s.getRun }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := store.NewMemory()
			yaml := nightlyYAML
			if tc.yaml != "" {
				yaml = tc.yaml
			}
			wfID, err := mem.Create(irFromYAML(t, yaml), "nightly-etl", "", "u1")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := mem.Create(irFromYAML(t, buildImageYAML), "build-image", "", "u1"); err != nil {
				t.Fatal(err)
			}
			id := wfID
			for i := range 3 {
				runID := createPeakRun(t, mem, wfID, "u1", time.Now().Add(time.Duration(i-5)*time.Minute), "200Mi", "")
				if tc.ofRun {
					id = runID
				}
			}
			ask := func(st store.Store) *httptest.ResponseRecorder {
				s := &Server{Store: st, Runs: mem, Triggers: mem}
				r := reqAs(http.MethodGet, "", "u1")
				r.SetPathValue("id", id)
				w := httptest.NewRecorder()
				tc.handler(s)(w, r)
				return w
			}

			logged := captureLog(t)
			held := len(mustList(t, mem, "u1"))
			bad := &oneBadList{Memory: mem, failAt: max(tc.failAt, 1)}
			w := ask(bad)
			if bad.reads < bad.failAt {
				t.Fatalf("the list was read %d times, so read %d never failed: %d %s", bad.reads, bad.failAt, w.Code, w.Body)
			}
			wantUnavailable(t, w)
			if !strings.Contains(logged.String(), badListCause) {
				t.Errorf("log = %q, want the cause in it", logged)
			}
			if got := len(mustList(t, mem, "u1")); got != held {
				t.Errorf("the refused request left %d workflows, want %d", got, held)
			}
			if w := ask(mem); w.Code != http.StatusOK {
				t.Errorf("with the list readable = %d %s, want 200", w.Code, w.Body)
			}
		})
	}
}

func TestAnUnverifiedCreateIsRefusedWhenTheCountFails(t *testing.T) {
	unverified := auth.User{ID: "u1", Email: "u@test"}
	server := func() (*Server, *store.Memory) {
		s, _, _ := verifyServer()
		mem := store.NewMemory()
		s.Store = &oneBadList{Memory: mem, failAt: 1}
		return s, mem
	}

	t.Run("create", func(t *testing.T) {
		s, mem := server()
		w := httptest.NewRecorder()
		s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(3), unverified))
		wantUnavailable(t, w)
		if got := mustList(t, mem, "u1"); len(got) != 0 {
			t.Fatalf("the refused create left %+v", got)
		}
		w = httptest.NewRecorder()
		s.createWorkflow(w, reqAsUser(http.MethodPost, nodesBody(3), unverified))
		if w.Code != http.StatusOK {
			t.Fatalf("create with the count readable = %d %s, want 200", w.Code, w.Body)
		}
	})

	// The item whose count failed is reported, and the next one is counted afresh.
	t.Run("bulk import", func(t *testing.T) {
		s, mem := server()
		w := httptest.NewRecorder()
		s.importBulk(w, reqAsUser(http.MethodPost, nightlyYAML+"---\n"+buildImageYAML, unverified))
		resp := decodeBulk(t, w)
		if len(resp.Results) != 2 || resp.Imported != 1 || resp.Results[1].Status != importImported {
			t.Fatalf("import = %d %s, want the second item imported", w.Code, w.Body)
		}
		if first := resp.Results[0]; first.Status != importFailed || first.Error != errStoreUnavailable.Error() || first.Code != "" {
			t.Fatalf("item whose count failed = %+v, want it failed as unavailable", first)
		}
		if got := mustList(t, mem, "u1"); len(got) != 1 || got[0].Name != "build-image" {
			t.Fatalf("workspace = %+v, want build-image only", got)
		}
	})

	// A file linked before the failure stays linked, and the answer says so.
	t.Run("git link", func(t *testing.T) {
		s, _, _ := verifyServer()
		mem := store.NewMemory()
		s.Store, s.Installations = &oneBadList{Memory: mem, failAt: 2}, mem
		if err := mem.ClaimGitHubInstallation(store.GitHubInstallation{ID: 1, OwnerID: "u1", AccountLogin: "acme", ClaimedBy: "u1"}); err != nil {
			t.Fatal(err)
		}
		s.githubLinks = &fakeLinkRepo{head: "c1", files: map[string]string{
			"wft/build-image.yaml": wftWithImage("build-image", "alpine:3.20"),
			"wft/notify.yaml":      wftWithImage("notify", "alpine:3.20"),
		}}
		w := httptest.NewRecorder()
		s.linkFolder(w, reqAsUser(http.MethodPost, `{"repo":"acme/flows","ref":"main","path":"wft"}`, unverified))
		resp := decodeBulk(t, w)
		if len(resp.Results) != 2 || resp.Imported != 1 || resp.Results[0].Status != importImported {
			t.Fatalf("link = %d %s, want the first file linked", w.Code, w.Body)
		}
		if second := resp.Results[1]; second.Status != importFailed || second.Error != errStoreUnavailable.Error() {
			t.Fatalf("file whose count failed = %+v, want it failed as unavailable", second)
		}
		if got := mustList(t, mem, "u1"); len(got) != 1 {
			t.Fatalf("workspace = %+v, want the one linked workflow", got)
		}
	})
}

// The trail still answers. Nothing it could not look up is called deleted.
func TestTheTrailCallsNothingDeletedWhenTheWorkflowListFails(t *testing.T) {
	mem := store.NewMemory()
	wfID, err := mem.Create([]byte(`{"name":"nightly-etl"}`), "nightly-etl", "", "u1")
	if err != nil {
		t.Fatal(err)
	}
	runID, err := mem.CreateRun(store.Run{OwnerID: "u1", WorkflowID: wfID})
	if err != nil {
		t.Fatal(err)
	}
	trigger, err := mem.CreateTrigger(store.Trigger{OwnerID: "u1", WorkflowID: wfID, Type: "cron"})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: &oneBadList{Memory: mem, failAt: 1}, Audit: mem, Runs: mem, Triggers: mem}
	record := func(objectType, id string, details any) {
		s.recordAudit(reqAs(http.MethodPost, "", "u1"), "u1", "x.y", store.AuditOutcomeSuccess, objectType, id, details)
	}
	record("workflow", wfID, nil)
	record("workflow", "0123456789abcdef", map[string]string{"name": "old-report"})
	record("run", runID, nil)
	record("trigger", trigger, nil)

	logged := captureLog(t)
	w := httptest.NewRecorder()
	s.listAudit(w, reqAs(http.MethodGet, "", "u1"))
	var rows []auditEventView
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil || w.Code != http.StatusOK || len(rows) != 4 {
		t.Fatalf("audit = %d %s, %v; want 200 and 4 rows", w.Code, w.Body, err)
	}
	for _, row := range rows {
		want := ""
		if row.ObjectID == "0123456789abcdef" {
			want = "old-report"
		}
		if row.ObjectDeleted || row.ObjectName != want {
			t.Errorf("%s row = name %q, deleted %v; want name %q and not deleted", row.ObjectType, row.ObjectName, row.ObjectDeleted, want)
		}
	}
	if !strings.Contains(logged.String(), "audit: naming workflows: "+badListCause) {
		t.Errorf("log = %q, want the failed read in it", logged)
	}
}

// The grant is written before its audit row is named, so the request still succeeds.
func TestAGrantIsRecordedWithoutItsNameWhenTheWorkflowListFails(t *testing.T) {
	s, mem := grantsServer(t)
	s.Audit = mem
	s.Store = &oneBadList{Memory: mem, failAt: 1}
	id := acmeWorkflow(t, mem)
	logged := captureLog(t)
	w := httptest.NewRecorder()
	s.createGrant(w, grantReq(http.MethodPost, `{"userId":"bob","relation":"editor"}`, "alice", "acme", "workflow", id, "", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("createGrant = %d %s, want 200", w.Code, w.Body)
	}
	if got := listGrantsAs(t, s, "alice", "acme", "workflow", id); len(got) != 1 {
		t.Fatalf("grants = %v, want bob's", got)
	}
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: "acme"})
	if err != nil || len(events) != 1 || events[0].ObjectID != id || strings.Contains(string(events[0].Details), "objectName") {
		t.Fatalf("audit = %+v, %v; want one row for %s with no name", events, err, id)
	}
	if !strings.Contains(logged.String(), badListCause) {
		t.Errorf("log = %q, want the failed read in it", logged)
	}
}

func TestAnAlertIsSentWithoutTheNameWhenTheWorkflowListFails(t *testing.T) {
	ctx := context.Background()
	as := auth.NewMemoryStore()
	if err := as.CreateTeam(ctx, auth.Team{ID: "acme", Name: "Acme"}); err != nil {
		t.Fatal(err)
	}
	if err := as.SetNotificationSettings(ctx, "acme", auth.NotificationSettings{NotifyOnFailure: true, NotifyEmail: "ops@test"}); err != nil {
		t.Fatal(err)
	}
	mem := store.NewMemory()
	wfID := acmeWorkflow(t, mem)
	logged := captureLog(t)
	mm := &recordingMailer{}
	NewRunNotifier(as, as, &oneBadList{Memory: mem, failAt: 1}, mm, nil, "https://app.test").
		NotifyRunFailed(ctx, store.Run{ID: "run-1", OwnerID: "acme", WorkflowID: wfID, Phase: "FAILED"})
	if mm.count() != 1 || !strings.Contains(mm.calls[0].subject+mm.calls[0].body, wfID) {
		t.Fatalf("mail = %+v, want one that names the workflow by its id", mm.calls)
	}
	if !strings.Contains(logged.String(), "run-1: "+badListCause) {
		t.Errorf("log = %q, want the failed read in it", logged)
	}
}
