package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// githubAuditServer is githubParamTestServer with a trail attached, so a delivery
// can be read back out of the place a person would look for it.
func githubAuditServer(t *testing.T, tr store.Trigger) (*httptest.Server, *store.Memory, string, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		Audit: st, GitHubWebhookSecret: githubTestSecret}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)
	tr.OwnerID, tr.WorkflowID, tr.ConnectorID = store.GlobalOwner, wfID, connID
	tr.Namespace, tr.Type, tr.Enabled = "argo", store.TriggerTypeGithub, true
	if _, err := st.CreateTrigger(tr); err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st, wfID, connID
}

func auditDetails(t *testing.T, e store.AuditEvent) map[string]string {
	t.Helper()
	var d map[string]string
	if err := json.Unmarshal(e.Details, &d); err != nil {
		t.Fatalf("details %q: %v", string(e.Details), err)
	}
	return d
}

// A push that arrived and started a run appears in the trail.
func TestGithubWebhookDispatchIsAudited(t *testing.T) {
	srv, st, wfID, _ := githubAuditServer(t, store.Trigger{GitRepo: "acme/widget", GitBranch: "main"})
	body := []byte(`{"ref":"refs/heads/main","after":"0c2e2c74","repository":{"full_name":"acme/widget"}}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "del-77", body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}

	e := onlyEvent(t, st, store.GlobalOwner)
	if e.Action != auditActionWorkflowRun || e.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("action/outcome = %q/%q, want %q/success", e.Action, e.Outcome, auditActionWorkflowRun)
	}
	if e.ObjectType != "workflow" || e.ObjectID != wfID {
		t.Fatalf("object = %s %s, want workflow %s", e.ObjectType, e.ObjectID, wfID)
	}
	// Nobody clicked it, so no row may name a person.
	if e.ActorUserID != "" {
		t.Fatalf("actorUserID = %q, want empty: a webhook is not a user", e.ActorUserID)
	}
	if e.ActorEmail != runSourceGitHub {
		t.Fatalf("actorEmail = %q, want %q", e.ActorEmail, runSourceGitHub)
	}
	d := auditDetails(t, e)
	if d["repo"] != "acme/widget" || d["commit"] != "0c2e2c74" || d["delivery"] != "del-77" || d["event"] != store.GitEventPush {
		t.Fatalf("details = %v, want the repo, commit, delivery and event of the push", d)
	}
	if d["runId"] == "" || d["triggerId"] == "" {
		t.Fatalf("details = %v, want the run and trigger it fired", d)
	}
	if _, err := st.GetRun(d["runId"], store.GlobalOwner); err != nil {
		t.Fatalf("the run the trail names does not exist: %v", err)
	}
}

// A push that matched a trigger and never ran is the other half of the question.
func TestGithubWebhookFailedDispatchIsAudited(t *testing.T) {
	srv, st, _, connID := githubAuditServer(t, store.Trigger{GitRepo: "acme/widget", GitBranch: "main"})
	if err := st.DeleteConnector(connID, store.GlobalOwner); err != nil {
		t.Fatalf("DeleteConnector: %v", err)
	}
	body := []byte(`{"ref":"refs/heads/main","after":"0c2e2c74","repository":{"full_name":"acme/widget"}}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "del-78", body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}

	e := onlyEvent(t, st, store.GlobalOwner)
	if e.Outcome != store.AuditOutcomeFailure {
		t.Fatalf("outcome = %q, want failure", e.Outcome)
	}
	d := auditDetails(t, e)
	if d["error"] == "" {
		t.Fatalf("details = %v, want why nothing ran", d)
	}
	if d["runId"] != "" {
		t.Fatalf("details = %v, want no run id: nothing ran", d)
	}
}

// A push a filter excluded is the third answer, and it is the one that must never
// be readable as either of the other two: no run happened, and nothing was wrong.
func TestGithubWebhookPathSkipIsAudited(t *testing.T) {
	srv, st, wfID, _ := githubAuditServer(t, store.Trigger{
		GitRepo: "acme/widget", GitBranch: "main",
		GitPaths: store.GitPathFilter{Exclude: []string{"docs/**"}},
	})
	body := []byte(`{"ref":"refs/heads/main","after":"0c2e2c74","repository":{"full_name":"acme/widget"},` +
		`"commits":[{"modified":["docs/adr/0233.md"]}]}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "del-79", body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}

	e := onlyEvent(t, st, store.GlobalOwner)
	if e.Outcome != store.AuditOutcomeSkipped {
		t.Fatalf("outcome = %q, want skipped: a run that did not happen is not a run that passed", e.Outcome)
	}
	if e.Action != auditActionWorkflowRun || e.ObjectType != "workflow" || e.ObjectID != wfID {
		t.Fatalf("action/object = %q/%s %s, want the same verb and object a dispatch uses on %s",
			e.Action, e.ObjectType, e.ObjectID, wfID)
	}
	d := auditDetails(t, e)
	if d["reason"] == "" || d["changedFiles"] != "1" {
		t.Fatalf("details = %v, want why it was skipped and how many files were weighed", d)
	}
	if d["runId"] != "" {
		t.Fatalf("details = %v, want no run id: nothing ran", d)
	}
	if d["repo"] != "acme/widget" || d["delivery"] != "del-79" {
		t.Fatalf("details = %v, want the delivery this decision was made about", d)
	}
}

// templates-nightly needs nobody to push, so the trail has to answer for it too.
func TestCronFireIsAudited(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	sc, st, fires := recordingScheduler(t, now)
	sc.Audit = (&Server{Audit: st}).auditCronFire
	connID := enrolledConnID(t, st)

	past := now.Add(-time.Minute)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: "wf", ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, Enabled: true,
		CronSpec: "* * * * *", NextFireAt: &past,
	})
	sc.tick()
	if got := fires(); len(got) != 1 {
		t.Fatalf("fires = %v, want one", got)
	}

	e := onlyEvent(t, st, store.GlobalOwner)
	if e.Action != auditActionWorkflowRun || e.ObjectID != "wf" {
		t.Fatalf("event = %s on %s, want %s on wf", e.Action, e.ObjectID, auditActionWorkflowRun)
	}
	if e.ActorEmail != "cron" || e.ActorUserID != "" || e.ActorIP != "" {
		t.Fatalf("actor = %q/%q from %q, want cron, nobody, nowhere", e.ActorEmail, e.ActorUserID, e.ActorIP)
	}
	if d := auditDetails(t, e); d["triggerId"] != tid || d["runId"] != "run-"+tid {
		t.Fatalf("details = %v, want the trigger and run that fired", d)
	}
}
