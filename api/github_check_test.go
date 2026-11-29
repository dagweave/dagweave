package api

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/connector/gen/dagweave/connector/v1/connectorv1connect"
	"github.com/dagweave/dagweave/ghapp"
	"github.com/dagweave/dagweave/store"
)

// checkInstallationToken is the credential the fake GitHub below hands out. The
// assertions compare against it rather than counting calls, so a check run posted
// with the App JWT, which the real endpoint refuses, fails here too.
const checkInstallationToken = "ghs_installation_only"

// fakeGitHubChecks is a GitHub that answers the calls one check run costs and
// records every request it took. These tests assert on it: a run that must report nothing
// has to leave it empty.
type fakeGitHubChecks struct {
	mu   sync.Mutex
	reqs []checkRequest
	srv  *httptest.Server
	// tags is the repo's annotated tag objects, tag object sha to commit sha. A sha
	// missing from it is a 404, which is what GitHub answers for a lightweight tag.
	tags map[string]string
	// open is the external id of the one in_progress run posted so far, which the
	// completion lookup hands back as check run 99.
	open string
}

type checkRequest struct {
	Method, Path, Authz string
	Body                []byte
}

func newFakeGitHubChecks(t *testing.T) *fakeGitHubChecks {
	t.Helper()
	f := &fakeGitHubChecks{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, checkRequest{Method: r.Method, Path: r.URL.Path,
			Authz: r.Header.Get("Authorization"), Body: body})
		f.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			_, _ = w.Write([]byte(`{"id":4711}`))
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			_, _ = w.Write([]byte(`{"token":"` + checkInstallationToken +
				`","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case strings.Contains(r.URL.Path, "/git/tags/"):
			commit, ok := f.tags[path.Base(r.URL.Path)]
			if !ok {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"object":{"sha":"` + commit + `","type":"commit"}}`))
		case strings.HasSuffix(r.URL.Path, "/check-runs") && r.Method == http.MethodGet:
			f.mu.Lock()
			open := f.open
			f.mu.Unlock()
			if open == "" {
				_, _ = w.Write([]byte(`{"total_count":0,"check_runs":[]}`))
				return
			}
			_, _ = w.Write([]byte(`{"total_count":1,"check_runs":[{"id":99,"external_id":"` + open + `","status":"in_progress"}]}`))
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			var cr struct {
				Status     string `json:"status"`
				ExternalID string `json:"external_id"`
			}
			_ = json.Unmarshal(body, &cr)
			if cr.Status == "in_progress" {
				f.mu.Lock()
				f.open = cr.ExternalID
				f.mu.Unlock()
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":99}`))
		case strings.HasSuffix(r.URL.Path, "/check-runs/99") && r.Method == http.MethodPatch:
			_, _ = w.Write([]byte(`{"id":99}`))
		default:
			t.Errorf("fake github: unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// all returns every request the fake took, check runs included.
func (f *fakeGitHubChecks) all() []checkRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]checkRequest(nil), f.reqs...)
}

// checkRuns returns just the check-run writes, posts and patches, and not the
// lookup a completion makes first.
func (f *fakeGitHubChecks) checkRuns() []checkRequest {
	var out []checkRequest
	for _, r := range f.all() {
		if strings.Contains(r.Path, "/check-runs") && r.Method != http.MethodGet {
			out = append(out, r)
		}
	}
	return out
}

// only returns the decoded body of the single check run posted, failing when the
// count is anything but one.
func (f *fakeGitHubChecks) only(t *testing.T) (checkRequest, map[string]any) {
	t.Helper()
	posts := f.checkRuns()
	if len(posts) != 1 {
		t.Fatalf("check runs posted = %d, want exactly 1 (all requests: %+v)", len(posts), f.all())
	}
	var body map[string]any
	if err := json.Unmarshal(posts[0].Body, &body); err != nil {
		t.Fatalf("decode check-run body %q: %v", posts[0].Body, err)
	}
	return posts[0], body
}

// reporterAgainst builds the production reporter over a real ghapp client pointed
// at the fake, so every test here runs the same code a deploy would and asserts on
// HTTP rather than on a seam.
func reporterAgainst(t *testing.T, f *fakeGitHubChecks, workflows notifierWorkflowNamer) RunCheckReporter {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	app, err := ghapp.New(ghapp.Config{
		AppID:      "4288517",
		PrivateKey: pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		BaseURL:    f.srv.URL,
	})
	if err != nil {
		t.Fatalf("ghapp.New: %v", err)
	}
	return NewGitHubChecks(app, workflows, "https://app.test")
}

// githubRunParams is the parameter blob the webhook writes onto a run it
// dispatched, built through the same helper the receiver uses so a renamed key
// fails here rather than silently stopping every report.
func githubRunParams(t *testing.T, repo, sha string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(githubParams(map[string]string{
		paramGitHubRepo: repo,
		paramGitHubSha:  sha,
		"githubEvent":   store.GitEventPush,
		"githubBranch":  "main",
	}))
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return b
}

// githubTagRunParams is the same blob for a tag delivery, whose sha is the tag
// object's rather than a commit's.
func githubTagRunParams(t *testing.T, repo, sha, tag string) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(githubParams(map[string]string{
		paramGitHubRepo:  repo,
		paramGitHubSha:   sha,
		paramGitHubEvent: store.GitEventTag,
		"githubRef":      "refs/tags/" + tag,
		"githubTag":      tag,
	}))
	if err != nil {
		t.Fatalf("marshal params: %v", err)
	}
	return b
}

// TestReportPeelsATagObjectToTheCommitItNames is the tag half of the reporter. The run
// carries the tag object's sha, and GitHub answers a check run on one with 422 No commit
// found for SHA, so the reporter must peel it to the commit. The shas are v0.7.0 of
// dagweave/connector.
func TestReportPeelsATagObjectToTheCommitItNames(t *testing.T) {
	const tagObject = "6d4178472bf0229d21be6f2cc7fa978c3f4b3941"
	const commit = "12ad7cb2ecec35792637f2067c9c642779483c65"

	st := store.NewMemory()
	f := newFakeGitHubChecks(t)
	f.tags = map[string]string{tagObject: commit}

	reporterAgainst(t, f, st).ReportRunCheck(context.Background(), store.Run{
		ID: "run-tag", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "SUCCEEDED",
		Source: runSourceGitHub, Params: githubTagRunParams(t, "acme/widget", tagObject, "v0.7.0"),
	})

	post, body := f.only(t)
	if post.Path != "/repos/acme/widget/check-runs" {
		t.Errorf("path = %s, want /repos/acme/widget/check-runs", post.Path)
	}
	if body["head_sha"] != commit {
		t.Errorf("head_sha = %v, want the commit %s and not the tag object %s", body["head_sha"], commit, tagObject)
	}
	var peel checkRequest
	for _, r := range f.all() {
		if r.Path == "/repos/acme/widget/git/tags/"+tagObject {
			peel = r
		}
	}
	if peel.Path == "" {
		t.Fatalf("nothing asked what %s stands for: %+v", tagObject, f.all())
	}
	if peel.Authz != "Bearer "+checkInstallationToken {
		t.Errorf("peel authorization = %q, want the repo's installation token", peel.Authz)
	}
}

// TestReportLeavesALightweightTagsShaAlone is the other kind of tag. Its ref points
// at the commit, so GitHub has no tag object to hand back and answers the peel 404.
// The sha the delivery carried is the commit already, and the check still lands.
func TestReportLeavesALightweightTagsShaAlone(t *testing.T) {
	const commit = "12ad7cb2ecec35792637f2067c9c642779483c65"

	st := store.NewMemory()
	f := newFakeGitHubChecks(t)

	reporterAgainst(t, f, st).ReportRunCheck(context.Background(), store.Run{
		ID: "run-tag", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "SUCCEEDED",
		Source: runSourceGitHub, Params: githubTagRunParams(t, "acme/widget", commit, "nightly"),
	})

	_, body := f.only(t)
	if body["head_sha"] != commit {
		t.Errorf("head_sha = %v, want the commit the tag pointed at, %s", body["head_sha"], commit)
	}
}

// TestReportStatusChecksTheCommitThatTriggeredTheRun is the end-to-end path: a run the
// GitHub webhook dispatched reaches a terminal phase over the connector's status stream,
// and one check run lands on the commit from that delivery. It asserts the verb, path,
// installation token and body of the request, because a call having happened says nothing
// about what it said.
func TestReportStatusChecksTheCommitThatTriggeredTheRun(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	f := newFakeGitHubChecks(t)

	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	wfID, _ := st.Create([]byte(`{}`), "payments-sync", "", store.GlobalOwner)

	cs := NewConnectorService(st, st, dispatcher, nil)
	cs.Checks = reporterAgainst(t, f, st)
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()

	const sha = "d3adb33fd3adb33fd3adb33fd3adb33fd3adb33f"
	if _, err := st.CreateRun(store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, ConnectorID: connID, WorkflowID: wfID,
		CommandID: "cmd-x", Phase: "RUNNING", Source: runSourceGitHub, TriggerID: "trg-1",
		Params: githubRunParams(t, "acme/widget", sha),
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	failed := &connectorv1.StatusUpdate{
		CommandId: "cmd-x",
		Phase:     connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED,
		Message:   "boom",
		Nodes: []*connectorv1.NodeStatus{
			{Id: "n1", Name: "migrate", Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_FAILED, Message: "exit 1"},
		},
	}
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	if err := rs.Send(failed); err != nil {
		t.Fatalf("Send FAILED: %v", err)
	}
	// A redelivery of the same terminal status must not post a second check run.
	if err := rs.Send(failed); err != nil {
		t.Fatalf("Send FAILED (redelivered): %v", err)
	}
	if _, err := rs.CloseAndReceive(); err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}

	post, body := f.only(t)
	if post.Method != http.MethodPost || post.Path != "/repos/acme/widget/check-runs" {
		t.Errorf("request = %s %s, want POST /repos/acme/widget/check-runs", post.Method, post.Path)
	}
	if post.Authz != "Bearer "+checkInstallationToken {
		t.Errorf("authorization = %q, want the repo's installation token", post.Authz)
	}
	if body["head_sha"] != sha {
		t.Errorf("head_sha = %v, want the commit the push carried, %s", body["head_sha"], sha)
	}
	if body["conclusion"] != "failure" {
		t.Errorf("conclusion = %v, want failure", body["conclusion"])
	}
	if body["status"] != "completed" {
		t.Errorf("status = %v, want completed", body["status"])
	}
	if body["name"] != "dagweave / payments-sync" {
		t.Errorf("name = %v, want the check named after the workflow", body["name"])
	}
	if body["external_id"] != "run-x" {
		t.Errorf("external_id = %v, want the run id", body["external_id"])
	}
	if body["details_url"] != "https://app.test/runs/run-x" {
		t.Errorf("details_url = %v, want the run's page", body["details_url"])
	}
	out, _ := body["output"].(map[string]any)
	if out["title"] != "Run failed" {
		t.Errorf("output.title = %v, want Run failed", out["title"])
	}
	if summary, _ := out["summary"].(string); !strings.Contains(summary, "migrate") || !strings.Contains(summary, "exit 1") {
		t.Errorf("output.summary = %q, want the failing step and its message", summary)
	}
}

// TestReportStatusReportsNothingForARunNoPushStarted is the negative, run against a real
// HTTP server: a run nobody pushed for must leave GitHub untouched. The manual run carries
// the exact parameters a github run does, because a rerun copies them verbatim and any
// caller can post them. The source says whether a push happened.
func TestReportStatusReportsNothingForARunNoPushStarted(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	f := newFakeGitHubChecks(t)

	connID, priv := enrolledOwnedConnector(t, st, store.GlobalOwner)
	wfID, _ := st.Create([]byte(`{}`), "payments-sync", "", store.GlobalOwner)

	cs := NewConnectorService(st, st, dispatcher, nil)
	cs.Checks = reporterAgainst(t, f, st)
	srv := httptest.NewServer(s.OuterHandler(cs))
	defer srv.Close()

	params := githubRunParams(t, "acme/widget", "d3adb33f")
	runs := []store.Run{
		// A rerun of a github run: same params, same workflow, dispatched by a person.
		{ID: "run-rerun", CommandID: "cmd-rerun", Source: "manual", Params: params},
		// A workflow somebody launched from the builder, naming a repo it does not own.
		{ID: "run-manual", CommandID: "cmd-manual", Source: "manual", Params: params},
		// A cron fire, which has a trigger but no commit behind it.
		{ID: "run-cron", CommandID: "cmd-cron", Source: "cron", TriggerID: "trg-2"},
		// A run the connector reported that dagweave never dispatched.
		{ID: "run-adopted", CommandID: "cmd-adopted", Source: "", Adopted: true},
	}
	for _, r := range runs {
		r.OwnerID, r.ConnectorID, r.WorkflowID, r.Phase = store.GlobalOwner, connID, wfID, "RUNNING"
		if _, err := st.CreateRun(r); err != nil {
			t.Fatalf("CreateRun %s: %v", r.ID, err)
		}
	}

	client := connectorv1connect.NewConnectorServiceClient(http.DefaultClient, srv.URL)
	rs := client.ReportStatus(ctx)
	rs.RequestHeader().Set("Authorization", bearerFor(t, priv, connID))
	for _, r := range runs {
		if err := rs.Send(&connectorv1.StatusUpdate{
			CommandId: r.CommandID, Phase: connectorv1.WorkflowPhase_WORKFLOW_PHASE_SUCCEEDED,
		}); err != nil {
			t.Fatalf("Send SUCCEEDED for %s: %v", r.ID, err)
		}
	}
	ack, err := rs.CloseAndReceive()
	if err != nil {
		t.Fatalf("CloseAndReceive: %v", err)
	}
	if ack.Msg.GetAccepted() != uint32(len(runs)) {
		t.Fatalf("accepted = %d, want %d", ack.Msg.GetAccepted(), len(runs))
	}
	// Every run reached a terminal phase, so JustTerminal fired for each of them.
	for _, r := range runs {
		if got, err := st.GetRun(r.ID, store.GlobalOwner); err != nil || !strings.EqualFold(got.Phase, "SUCCEEDED") {
			t.Fatalf("run %s phase = %q (err %v), want SUCCEEDED", r.ID, got.Phase, err)
		}
	}
	if reqs := f.all(); len(reqs) != 0 {
		t.Fatalf("talked to GitHub about a run no push started: %+v", reqs)
	}
}

// TestReaperChecksARunNobodyEverAnswered covers the second of the three places a
// run goes terminal: nothing acked it, so the connector stream never reports and
// only the reaper's sweep can tell GitHub the push got no answer.
func TestReaperChecksARunNobodyEverAnswered(t *testing.T) {
	st := store.NewMemory()
	f := newFakeGitHubChecks(t)
	if _, err := st.CreateRun(store.Run{
		ID: "run-stuck", OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf-1",
		CommandID: "cmd-stuck", Phase: "PENDING", CreatedAt: time.Now().Add(-30 * time.Minute),
		Source: runSourceGitHub, Params: githubRunParams(t, "acme/widget", "abc123"),
	}); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	r := &RunReaper{Runs: st, Checks: reporterAgainst(t, f, st), Now: time.Now, Timeout: 15 * time.Minute}
	r.tick(context.Background())
	// A second sweep finds nothing still stuck, so it cannot post a second check.
	r.tick(context.Background())

	_, body := f.only(t)
	if body["head_sha"] != "abc123" || body["conclusion"] != "failure" {
		t.Errorf("body head_sha/conclusion = %v/%v, want abc123/failure", body["head_sha"], body["conclusion"])
	}
	out, _ := body["output"].(map[string]any)
	if summary, _ := out["summary"].(string); !strings.Contains(summary, stuckRunMessage) {
		t.Errorf("output.summary = %q, want it to carry %q", summary, stuckRunMessage)
	}
}

// TestQueueChecksARunThatDiedOnItsWayOut covers the third: a run held for a free
// slot and then refused when it was released never reaches a cluster at all, and
// the push is owed that answer as much as any other.
func TestQueueChecksARunThatDiedOnItsWayOut(t *testing.T) {
	st := store.NewMemory()
	f := newFakeGitHubChecks(t)
	run := store.Run{
		ID: "run-released", OwnerID: store.GlobalOwner, ConnectorID: "conn-1", WorkflowID: "wf-1",
		CommandID: "cmd-released", Phase: "PENDING",
		Source: runSourceGitHub, Params: githubRunParams(t, "acme/widget", "abc123"),
	}
	if _, err := st.CreateRun(run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	s := &Server{Store: st, Runs: st, RunChecks: reporterAgainst(t, f, st)}
	s.failReleasedRun(run, errConnectorOffline)

	_, body := f.only(t)
	if body["head_sha"] != "abc123" || body["conclusion"] != "failure" {
		t.Errorf("body head_sha/conclusion = %v/%v, want abc123/failure", body["head_sha"], body["conclusion"])
	}
}

// TestCheckVerdictPerTerminalPhase pins what the check says for each phase the store
// treats as terminal, including ERROR, which is neither a pass nor a verdict on the
// commit. The conclusions are asserted off the posted body.
func TestCheckVerdictPerTerminalPhase(t *testing.T) {
	for _, tc := range []struct {
		phase, conclusion, title string
	}{
		{"SUCCEEDED", "success", "Run succeeded"},
		{"FAILED", "failure", "Run failed"},
		{"ERROR", "action_required", "Run errored before it could finish"},
	} {
		t.Run(tc.phase, func(t *testing.T) {
			st := store.NewMemory()
			f := newFakeGitHubChecks(t)
			reporterAgainst(t, f, st).ReportRunCheck(context.Background(), store.Run{
				ID: "run-x", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: tc.phase,
				Source: runSourceGitHub, Params: githubRunParams(t, "acme/widget", "abc123"),
			})
			_, body := f.only(t)
			if body["conclusion"] != tc.conclusion {
				t.Errorf("conclusion = %v, want %s", body["conclusion"], tc.conclusion)
			}
			out, _ := body["output"].(map[string]any)
			if out["title"] != tc.title {
				t.Errorf("output.title = %v, want %q", out["title"], tc.title)
			}
		})
	}
}

// TestReportRunCheckSurvivesGitHub is the "never fail the run" half: GitHub
// refusing, being down, or having lost the installation all return without
// panicking and without a retry, so the caller's terminal transition is unaffected.
func TestReportRunCheckSurvivesGitHub(t *testing.T) {
	run := store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "SUCCEEDED",
		Source: runSourceGitHub, Params: githubRunParams(t, "acme/widget", "abc123"),
	}
	for _, tc := range []struct {
		name   string
		status int
	}{
		{"checks write never accepted", http.StatusForbidden},
		{"token rejected", http.StatusUnauthorized},
		{"github down", http.StatusBadGateway},
		{"repo deleted", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits++
				if strings.HasSuffix(r.URL.Path, "/access_tokens") {
					_, _ = w.Write([]byte(`{"token":"t","expires_at":"` +
						time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
					return
				}
				if strings.HasSuffix(r.URL.Path, "/installation") && tc.status != http.StatusNotFound {
					_, _ = w.Write([]byte(`{"id":4711}`))
					return
				}
				http.Error(w, `{"message":"no"}`, tc.status)
			}))
			defer srv.Close()

			f := &fakeGitHubChecks{srv: srv}
			reporterAgainst(t, f, store.NewMemory()).ReportRunCheck(context.Background(), run)
			// Four calls is the whole budget: resolve, mint, look up, post. Anything more is a retry.
			if hits > 4 {
				t.Fatalf("requests = %d, want at most one attempt at each of the four calls", hits)
			}
		})
	}
}

// TestStartedCheckIsCompletedNotDuplicated covers a branch push: an in_progress check when
// the run is dispatched, patched to its verdict at the end. A second completed run beside
// a stale in_progress one would leave the branch pending, and Renovate would never merge
// it.
func TestStartedCheckIsCompletedNotDuplicated(t *testing.T) {
	st := store.NewMemory()
	f := newFakeGitHubChecks(t)
	rep := reporterAgainst(t, f, st)
	run := store.Run{
		ID: "run-x", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "PENDING",
		Source: runSourceGitHub, Params: githubRunParams(t, "acme/widget", "abc123"),
	}

	rep.ReportRunStarted(context.Background(), run)
	start, body := f.only(t)
	if start.Method != http.MethodPost || body["status"] != "in_progress" {
		t.Fatalf("start = %s status %v, want a POST of an in_progress run", start.Method, body["status"])
	}
	if _, has := body["conclusion"]; has {
		t.Errorf("in_progress run carries conclusion %v, which GitHub refuses", body["conclusion"])
	}
	if body["name"] != "dagweave / wf-1" || body["external_id"] != "run-x" {
		t.Errorf("name/external_id = %v/%v, want the names the completion looks for", body["name"], body["external_id"])
	}

	run.Phase = "FAILED"
	rep.ReportRunCheck(context.Background(), run)
	writes := f.checkRuns()
	if len(writes) != 2 {
		t.Fatalf("check-run writes = %d, want the start and one completion", len(writes))
	}
	done := writes[1]
	if done.Method != http.MethodPatch || done.Path != "/repos/acme/widget/check-runs/99" {
		t.Errorf("completion = %s %s, want PATCH /repos/acme/widget/check-runs/99", done.Method, done.Path)
	}
	var patched map[string]any
	if err := json.Unmarshal(done.Body, &patched); err != nil {
		t.Fatalf("decode patch: %v", err)
	}
	if patched["status"] != "completed" || patched["conclusion"] != "failure" {
		t.Errorf("status/conclusion = %v/%v, want completed/failure", patched["status"], patched["conclusion"])
	}
}

// TestNoStartedCheckForATagOrANonGitHubRun keeps the start to what can merge: a tag
// run reports only its verdict, and a run no delivery started reports nothing.
func TestNoStartedCheckForATagOrANonGitHubRun(t *testing.T) {
	st := store.NewMemory()
	f := newFakeGitHubChecks(t)
	rep := reporterAgainst(t, f, st)
	rep.ReportRunStarted(context.Background(), store.Run{
		ID: "run-tag", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "PENDING",
		Source: runSourceGitHub, Params: githubTagRunParams(t, "acme/widget", "abc123", "v1.0.0"),
	})
	rep.ReportRunStarted(context.Background(), store.Run{
		ID: "run-manual", OwnerID: store.GlobalOwner, WorkflowID: "wf-1", Phase: "PENDING",
		Source: "manual", Params: githubRunParams(t, "acme/widget", "abc123"),
	})
	if reqs := f.all(); len(reqs) != 0 {
		t.Fatalf("talked to GitHub about a run that gets no start check: %+v", reqs)
	}
}

// TestRenovateBranchPushPostsAPendingCheck is the Renovate path through the
// webhook: a push to a renovate/ branch fires a trigger on renovate/** and the
// commit gets an in_progress check before the run has done anything.
func TestRenovateBranchPushPostsAPendingCheck(t *testing.T) {
	st := store.NewMemory()
	d := NewDispatcher()
	f := newFakeGitHubChecks(t)
	s := &Server{Store: st, Connectors: st, Runs: st, Triggers: st, Dispatcher: d,
		GitHubWebhookSecret: githubTestSecret, RunChecks: reporterAgainst(t, f, st)}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}
	wfID, _ := st.Create(ir, "pr-gate", "", store.GlobalOwner)
	if _, err := st.CreateTrigger(store.Trigger{
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID,
		Namespace: "argo", Type: store.TriggerTypeGithub, Enabled: true,
		GitRepo: "acme/widget", GitBranch: "renovate/**",
	}); err != nil {
		t.Fatalf("CreateTrigger: %v", err)
	}
	srv := httptest.NewServer(s.OuterHandler(NewConnectorService(st, st, d, nil)))
	defer srv.Close()

	body := []byte(`{"ref":"refs/heads/renovate/golang-1.x","after":"abc123","repository":{"full_name":"acme/widget"}}`)
	if code := postGithub(t, srv.URL+"/api/webhooks/github", githubTestSecret, "push", "d1", body); code != http.StatusAccepted {
		t.Fatalf("push = %d, want 202", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(f.checkRuns()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	_, got := f.only(t)
	if got["status"] != "in_progress" || got["head_sha"] != "abc123" || got["name"] != "dagweave / pr-gate" {
		t.Errorf("check = %v/%v/%v, want in_progress on abc123 named dagweave / pr-gate", got["status"], got["head_sha"], got["name"])
	}
}
