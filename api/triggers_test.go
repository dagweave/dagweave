package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// triggerTestServer builds an auth-off server (owner "") with an enrolled
// connector and a stored hello-world workflow, returning the httptest server plus
// the connector id and workflow id.
func triggerTestServer(t *testing.T) (*httptest.Server, *store.Memory, *Dispatcher, string, string) {
	t.Helper()
	st := store.NewMemory()
	d := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d}

	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, err := st.Create(ir, "hello-world", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	t.Cleanup(srv.Close)
	return srv, st, d, connID, wfID
}

func TestCreateTriggerWebhookSecretShownOnceNeverHashed(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)

	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"webhook","enabled":true}`)
	var resp map[string]any
	postJSON(t, srv.URL+"/api/triggers", body, http.StatusOK, &resp)

	if resp["secret"] == nil || resp["secret"].(string) == "" {
		t.Fatal("webhook create must return the plaintext secret once")
	}
	if resp["webhookUrl"] == nil || !strings.Contains(resp["webhookUrl"].(string), "/webhook") {
		t.Fatalf("want a webhookUrl, got %v", resp["webhookUrl"])
	}
	// The response must never leak the secret hash under any key.
	if _, ok := resp["secretHash"]; ok {
		t.Fatal("secretHash must never appear in a response")
	}
	raw, _ := json.Marshal(resp)
	id := resp["id"].(string)
	stored, _ := st.GetTriggerByID(id)
	if strings.Contains(string(raw), stored.SecretHash) {
		t.Fatal("response leaked the stored secret hash")
	}
	// Plaintext secret is not stored; only its hash.
	if stored.SecretHash != store.HashToken(resp["secret"].(string)) {
		t.Fatal("stored hash must equal HashToken(secret)")
	}

	// A list/get view also omits secretHash.
	var list []map[string]any
	getJSON(t, srv.URL+"/api/triggers", &list)
	if len(list) != 1 {
		t.Fatalf("want 1 trigger, got %d", len(list))
	}
	if _, ok := list[0]["secretHash"]; ok {
		t.Fatal("secretHash must never appear in the list view")
	}
}

func TestCreateCronTriggerComputesNextFire(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)
	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"cron","enabled":true,"cronSpec":"*/5 * * * *"}`)
	var resp map[string]any
	postJSON(t, srv.URL+"/api/triggers", body, http.StatusOK, &resp)
	if resp["nextFireAt"] == nil {
		t.Fatal("an enabled cron trigger must have a computed nextFireAt")
	}
	// An invalid cron spec is a 400.
	bad := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"cron","enabled":true,"cronSpec":"not a cron"}`)
	postJSON(t, srv.URL+"/api/triggers", bad, http.StatusBadRequest, nil)
}

// TestCreateCronTriggerRejectsUnsatisfiableSpec: a spec that parses but can never fire (Feb 30) must be rejected at create time. Left unchecked it stores a zero NextFireAt that is always "due", hot-looping the scheduler into dispatching every tick forever.
func TestCreateCronTriggerRejectsUnsatisfiableSpec(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)
	bad := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"cron","enabled":true,"cronSpec":"0 0 30 2 *"}`)
	postJSON(t, srv.URL+"/api/triggers", bad, http.StatusBadRequest, nil)
}

func TestCreateTriggerRejectsUnenrolledConnector(t *testing.T) {
	st := store.NewMemory()
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: NewDispatcher()}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	connID, _, _ := st.CreateConnector(store.GlobalOwner, "pending") // never enrolled
	ir, _ := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	wfID, _ := st.Create(ir, "hello-world", "", store.GlobalOwner)

	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"manual","enabled":true}`)
	postJSON(t, srv.URL+"/api/triggers", body, http.StatusBadRequest, nil)
}

func TestFireTriggerEnqueuesSubmitWorkflowWithProvenance(t *testing.T) {
	srv, st, d, connID, wfID := triggerTestServer(t)

	tid, err := st.CreateTrigger(store.Trigger{
		OwnerID:     store.GlobalOwner,
		WorkflowID:  wfID,
		ConnectorID: connID,
		Namespace:   "argo",
		Type:        store.TriggerTypeManual,
		Enabled:     true,
	})
	if err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}

	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/triggers/"+tid+"/fire", nil, http.StatusOK, &resp)
	if resp.RunID == "" {
		t.Fatal("fire returned empty runId")
	}

	// The run carries the trigger id as provenance.
	run, err := st.GetRun(resp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if run.TriggerID != tid {
		t.Fatalf("run.TriggerID = %q, want %q", run.TriggerID, tid)
	}
	if run.Phase != "PENDING" {
		t.Fatalf("run.Phase = %q, want PENDING", run.Phase)
	}

	// A SubmitWorkflow command was enqueued for the connector.
	d.Subscribe(connID)
	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("want 1 SubmitWorkflow enqueued, got %+v", cmds)
	}
}

func TestUpdateAndDeleteTrigger(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeCron, CronSpec: "0 * * * *", Enabled: false,
	})

	// Enable + change spec -> a fresh nextFireAt is computed.
	upd := []byte(`{"namespace":"prod","enabled":true,"cronSpec":"*/2 * * * *"}`)
	var resp map[string]any
	req, _ := http.NewRequest(http.MethodPut, srv.URL+"/api/triggers/"+tid, bytes.NewReader(upd))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		out, _ := io.ReadAll(res.Body)
		t.Fatalf("PUT trigger = %d: %s", res.StatusCode, out)
	}
	_ = json.NewDecoder(res.Body).Decode(&resp)
	if resp["nextFireAt"] == nil || resp["namespace"] != "prod" || resp["enabled"] != true {
		t.Fatalf("update not reflected: %+v", resp)
	}

	// Delete -> 204, then gone.
	if code := deleteStatus(t, srv.URL+"/api/triggers/"+tid); code != http.StatusNoContent {
		t.Fatalf("DELETE trigger = %d, want 204", code)
	}
	if _, err := st.GetTrigger(tid, store.GlobalOwner); err == nil {
		t.Fatal("trigger not deleted")
	}
}

// Posting paths must not return 200 and drop them: a user who configured path filtering would get a success and nothing would happen.
func TestCreateTriggerRefusesAFieldItWouldDrop(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)
	body := []byte(`{"workflowId":"` + wfID + `","connectorId":"` + connID +
		`","namespace":"argo","type":"webhook","enabled":true,"pathsIgnored":["docs/**"]}`)
	res, err := http.Post(srv.URL+"/api/triggers", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("POST with an unknown field = %d, want 400", res.StatusCode)
	}
	out, _ := io.ReadAll(res.Body)
	if !strings.Contains(string(out), "pathsIgnored") {
		t.Fatalf("the refusal must name the field it refused, got: %s", out)
	}
}

func TestUpdateTriggerRefusesAFieldItWouldDrop(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPush,
	})
	code, _ := putTrigger(t, srv.URL+"/api/triggers/"+tid,
		[]byte(`{"namespace":"argo","enabled":true,"pathsIgnored":["docs/**"]}`))
	if code != http.StatusBadRequest {
		t.Fatalf("PUT with an unknown field = %d, want 400", code)
	}
}

// A filter dagweave cannot honour is refused where it is posted. A cron
// trigger has no files to weigh, and neither has a pull_request delivery.
func TestCreateTriggerRefusesPathsItCannotHonour(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)
	base := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","enabled":true,`
	cases := []struct{ name, body, wantIn string }{
		{"a cron trigger", base + `"type":"cron","cronSpec":"0 * * * *","pathsIgnore":["docs/**"]}`, "gitEvent is push"},
		{"a webhook trigger", base + `"type":"webhook","paths":["services/api/**"]}`, "gitEvent is push"},
		{"a pull_request github trigger", base + `"type":"github","gitRepo":"acme/widget","gitBranch":"main","gitEvent":"pull_request","pathsIgnore":["docs/**"]}`, "gitEvent is push"},
		{"a tag github trigger", base + `"type":"github","gitRepo":"acme/widget","gitEvent":"tag","pathsIgnore":["docs/**"]}`, "gitEvent is push"},
		{"a blank glob", base + `"type":"github","gitRepo":"acme/widget","gitBranch":"main","gitEvent":"push","pathsIgnore":["docs/**","  "]}`, "blank"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out map[string]any
			postJSON(t, srv.URL+"/api/triggers", []byte(c.body), http.StatusBadRequest, &out)
			if !strings.Contains(fmt.Sprint(out["error"]), c.wantIn) {
				t.Fatalf("the refusal must say what is wrong, want %q in: %v", c.wantIn, out)
			}
		})
	}
}

// A branch glob that could never match is refused rather than stored as a trigger
// that never fires.
func TestCreateTriggerRefusesABrokenBranchGlob(t *testing.T) {
	srv, _, _, connID, wfID := triggerTestServer(t)
	body := `{"workflowId":"` + wfID + `","connectorId":"` + connID + `","namespace":"argo","enabled":true,` +
		`"type":"github","gitRepo":"acme/widget","gitBranch":"renovate/[","gitEvent":"push"}`
	var out map[string]any
	postJSON(t, srv.URL+"/api/triggers", []byte(body), http.StatusBadRequest, &out)
	if !strings.Contains(fmt.Sprint(out["error"]), "branch glob") {
		t.Fatalf("the refusal must say the glob is the problem: %v", out)
	}
}

// A push trigger is the one place a filter means something, and an edit has to be
// able to set it, read it back, and take it away again.
func TestUpdateTriggerRoundTripsThePathFilter(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPush,
	})
	url := srv.URL + "/api/triggers/" + tid

	code, out := putTrigger(t, url, []byte(`{"namespace":"argo","enabled":true,`+
		`"paths":["services/api/**"],"pathsIgnore":["docs/**","**.md"]}`))
	if code != http.StatusOK {
		t.Fatalf("PUT with a filter = %d, want 200: %v", code, out)
	}
	if fmt.Sprint(out["paths"]) != "[services/api/**]" || fmt.Sprint(out["pathsIgnore"]) != "[docs/** **.md]" {
		t.Fatalf("the reply must read back what was posted, got %v / %v", out["paths"], out["pathsIgnore"])
	}
	stored, _ := st.GetTrigger(tid, store.GlobalOwner)
	if len(stored.GitPaths.Include) != 1 || len(stored.GitPaths.Exclude) != 2 {
		t.Fatalf("stored filter = %+v", stored.GitPaths)
	}

	// An edit that says nothing about paths leaves them alone: the triggers UI
	// sends the enabled flag and nothing else, and must not delete a filter with it.
	if code, out = putTrigger(t, url, []byte(`{"namespace":"argo","enabled":false}`)); code != http.StatusOK {
		t.Fatalf("PUT without paths = %d, want 200: %v", code, out)
	}
	stored, _ = st.GetTrigger(tid, store.GlobalOwner)
	if len(stored.GitPaths.Include) != 1 || len(stored.GitPaths.Exclude) != 2 {
		t.Fatalf("an unrelated edit dropped the filter: %+v", stored.GitPaths)
	}

	// An empty list is how a caller says "take it off".
	if code, out = putTrigger(t, url, []byte(`{"namespace":"argo","enabled":true,"paths":[],"pathsIgnore":[]}`)); code != http.StatusOK {
		t.Fatalf("PUT clearing the filter = %d, want 200: %v", code, out)
	}
	stored, _ = st.GetTrigger(tid, store.GlobalOwner)
	if !stored.GitPaths.Empty() {
		t.Fatalf("the filter was not cleared: %+v", stored.GitPaths)
	}
}

func TestUpdateTriggerRefusesPathsOnATriggerThatCannotUseThem(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	tid, _ := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "main", GitEvent: store.GitEventPullRequest,
	})
	code, _ := putTrigger(t, srv.URL+"/api/triggers/"+tid,
		[]byte(`{"namespace":"argo","enabled":true,"pathsIgnore":["docs/**"]}`))
	if code != http.StatusBadRequest {
		t.Fatalf("PUT a filter onto a pull_request trigger = %d, want 400", code)
	}
}

// A webhook's URL, and the run a trigger last started, appear in the triggers list with the workflow's name, so every row can be copied, opened and grouped.
func TestTriggerListCarriesURLsWorkflowAndLastRun(t *testing.T) {
	srv, st, _, connID, wfID := triggerTestServer(t)
	mk := func(tr store.Trigger) string {
		t.Helper()
		tr.OwnerID, tr.WorkflowID, tr.ConnectorID, tr.Namespace, tr.Enabled = store.GlobalOwner, wfID, connID, "argo", true
		id, err := st.CreateTrigger(tr)
		if err != nil {
			t.Fatalf("CreateTrigger: %v", err)
		}
		return id
	}
	hook := mk(store.Trigger{Type: store.TriggerTypeWebhook, SecretHash: store.HashToken("s")})
	sns := mk(store.Trigger{Type: store.TriggerTypeSNS, Config: map[string]string{"topicArn": "arn:aws:sns:eu-west-1:1:t"}})
	manual := mk(store.Trigger{Type: store.TriggerTypeManual})

	var fired struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/triggers/"+manual+"/fire", nil, http.StatusOK, &fired)

	var list []triggerView
	getJSON(t, srv.URL+"/api/triggers", &list)
	byID := map[string]triggerView{}
	for _, v := range list {
		byID[v.ID] = v
		if v.WorkflowName != "hello-world" {
			t.Errorf("trigger %s names workflow %q, want hello-world", v.ID, v.WorkflowName)
		}
	}
	if u := byID[hook].WebhookURL; !strings.HasSuffix(u, "/api/triggers/"+hook+"/webhook") {
		t.Errorf("webhook row URL = %q", u)
	}
	if u := byID[sns].SNSURL; !strings.HasSuffix(u, "/api/triggers/"+sns+"/sns") {
		t.Errorf("sns row URL = %q", u)
	}
	if byID[manual].WebhookURL != "" || byID[manual].SNSURL != "" {
		t.Errorf("a manual trigger got a receiver URL: %+v", byID[manual])
	}
	if byID[manual].LastRunID != fired.RunID || byID[hook].LastRunID != "" {
		t.Errorf("last runs = manual %q, webhook %q; want %q and none", byID[manual].LastRunID, byID[hook].LastRunID, fired.RunID)
	}
}

func TestUnknownClusterIsNamedOutsideRunStart(t *testing.T) {
	// refused posts and checks for a 404 whose error names the cluster.
	refused := func(t *testing.T, url, contentType string, body []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set(csrfHeader, "XMLHttpRequest")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out struct {
			Error string `json:"error"`
		}
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		if want := `cluster "nope" not found`; res.StatusCode != http.StatusNotFound || out.Error != want {
			t.Fatalf("POST %s = %d %q, want 404 %q", url, res.StatusCode, out.Error, want)
		}
	}

	t.Run("deploy-schedule", func(t *testing.T) {
		st := store.NewMemory()
		s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: NewDispatcher()}
		srv := httptest.NewServer(s.Handler())
		defer srv.Close()
		ir := []byte(`{"workflowId":"cronwf","name":"cronwf","kind":"CronWorkflow","cron":{"schedule":"0 * * * *"},"nodes":[],"edges":[]}`)
		wfID, err := st.Create(ir, "cronwf", "", store.GlobalOwner)
		if err != nil {
			t.Fatalf("Create workflow: %v", err)
		}
		refused(t, srv.URL+"/api/workflows/"+wfID+"/deploy-schedule", "application/json",
			[]byte(`{"connectorId":"nope","namespace":"argo"}`))
	})

	t.Run("trigger", func(t *testing.T) {
		srv, _, _, _, wfID := triggerTestServer(t)
		refused(t, srv.URL+"/api/triggers", "application/json",
			[]byte(`{"workflowId":"`+wfID+`","connectorId":"nope","namespace":"argo","type":"manual","enabled":true}`))
	})

	t.Run("upload", func(t *testing.T) {
		_, srv, wfID, _, _ := uploadServer(t, nil)
		var body bytes.Buffer
		mp := multipart.NewWriter(&body)
		for k, v := range map[string]string{"connectorId": "nope", "namespace": "argo", "artifact": "data"} {
			if err := mp.WriteField(k, v); err != nil {
				t.Fatalf("WriteField %s: %v", k, err)
			}
		}
		part, err := mp.CreateFormFile("file", "data.txt")
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}
		if _, err := part.Write([]byte("x")); err != nil {
			t.Fatalf("write file part: %v", err)
		}
		if err := mp.Close(); err != nil {
			t.Fatalf("close multipart: %v", err)
		}
		refused(t, srv.URL+"/api/workflows/"+wfID+"/inputs", mp.FormDataContentType(), body.Bytes())
	})
}
