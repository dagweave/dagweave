package ghapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// installationToken is what the fake GitHub below mints. A check run posted with
// anything else, the App JWT most of all, is the bug these tests catch: the
// check-runs endpoint is installation-scoped and the JWT would 403 against the
// real GitHub while a fake that only counts calls would notice nothing.
const installationToken = "ghs_installation_only"

// recordedRequest is one call the fake GitHub took: enough to say what would have
// gone over the wire, and no interpretation of it.
type recordedRequest struct {
	Method      string
	Path        string
	Authz       string
	ContentType string
	Body        []byte
}

// fakeGitHub serves the three endpoints a check run costs (resolve the repo's
// installation, mint that installation's token, post the check) and records every
// request. installed false makes the repo lookup a 404, which is how GitHub says
// the App is not installed. checkStatus is what the check-run POST answers with.
func fakeGitHub(t *testing.T, installed bool, checkStatus int) (*httptest.Server, *[]recordedRequest) {
	t.Helper()
	var got []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, recordedRequest{
			Method: r.Method, Path: r.URL.Path,
			Authz: r.Header.Get("Authorization"), ContentType: r.Header.Get("Content-Type"),
			Body: body,
		})
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			if !installed {
				http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte(`{"id":4711}`))
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			_, _ = w.Write([]byte(`{"token":"` + installationToken +
				`","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case strings.HasSuffix(r.URL.Path, "/check-runs") && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"total_count":0,"check_runs":[]}`))
		case strings.HasSuffix(r.URL.Path, "/check-runs"):
			w.WriteHeader(checkStatus)
			_, _ = w.Write([]byte(`{"id":99}`))
		default:
			t.Errorf("fake github: unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

// checkRunPOST returns the one recorded request that wrote a check run, and fails
// when there is not exactly one. The lookup CompleteCheckRun makes first is a GET
// and does not count.
func checkRunPOST(t *testing.T, got []recordedRequest) recordedRequest {
	t.Helper()
	var posts []recordedRequest
	for _, r := range got {
		if strings.Contains(r.Path, "/check-runs") && r.Method != http.MethodGet {
			posts = append(posts, r)
		}
	}
	if len(posts) != 1 {
		t.Fatalf("check-run posts = %d, want exactly 1 (recorded %+v)", len(posts), got)
	}
	return posts[0]
}

// TestCompleteCheckRunRequest asserts the request that would reach GitHub rather than
// that the call was made: the verb, the path under the repo, the installation token
// in the Authorization header, and the JSON body field for field. The body compare
// is whole-map, so a field added or dropped fails it either way.
func TestCompleteCheckRunRequest(t *testing.T) {
	srv, got := fakeGitHub(t, true, http.StatusCreated)
	c := newTestClient(t, newTestKey(t), srv.URL)

	started := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	completed := started.Add(90 * time.Second)
	ok, err := c.CompleteCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name:        "dagweave / build",
		HeadSHA:     "d3adb33fd3adb33fd3adb33fd3adb33fd3adb33f",
		Conclusion:  "failure",
		DetailsURL:  "https://app.test/runs/run-x",
		ExternalID:  "run-x",
		StartedAt:   &started,
		CompletedAt: &completed,
		Output:      &CheckOutput{Title: "Run failed", Summary: "exit 1"},
	})
	if err != nil || !ok {
		t.Fatalf("CompleteCheckRun = (%v, %v), want (true, nil)", ok, err)
	}

	post := checkRunPOST(t, *got)
	if post.Method != http.MethodPost {
		t.Errorf("method = %s, want POST", post.Method)
	}
	if post.Path != "/repos/acme/widget/check-runs" {
		t.Errorf("path = %s, want /repos/acme/widget/check-runs", post.Path)
	}
	if post.Authz != "Bearer "+installationToken {
		t.Errorf("authorization = %q, want the installation token %q", post.Authz, "Bearer "+installationToken)
	}
	if post.ContentType != "application/json" {
		t.Errorf("content-type = %q, want application/json", post.ContentType)
	}

	var body map[string]any
	if err := json.Unmarshal(post.Body, &body); err != nil {
		t.Fatalf("decode body %q: %v", post.Body, err)
	}
	want := map[string]any{
		"name":         "dagweave / build",
		"head_sha":     "d3adb33fd3adb33fd3adb33fd3adb33fd3adb33f",
		"status":       "completed",
		"conclusion":   "failure",
		"details_url":  "https://app.test/runs/run-x",
		"external_id":  "run-x",
		"started_at":   "2026-08-11T09:00:00Z",
		"completed_at": "2026-08-11T09:01:30Z",
		"output":       map[string]any{"title": "Run failed", "summary": "exit 1"},
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body =\n%#v\nwant\n%#v", body, want)
	}
}

// TestCompleteCheckRunOmitsWhatItWasNotGiven proves the optional fields are optional:
// a check run with no link, no external id and no timestamps posts a body without
// those keys instead of a body full of empty strings, which GitHub 422s on
// details_url.
func TestCompleteCheckRunOmitsWhatItWasNotGiven(t *testing.T) {
	srv, got := fakeGitHub(t, true, http.StatusCreated)
	c := newTestClient(t, newTestKey(t), srv.URL)

	if _, err := c.CompleteCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name: "dagweave / build", HeadSHA: "abc123", Conclusion: "success",
	}); err != nil {
		t.Fatalf("CompleteCheckRun: %v", err)
	}
	var body map[string]any
	if err := json.Unmarshal(checkRunPOST(t, *got).Body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	want := map[string]any{"name": "dagweave / build", "head_sha": "abc123", "status": "completed", "conclusion": "success"}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body =\n%#v\nwant\n%#v", body, want)
	}
}

// TestCompleteCheckRunUninstalledPostsNothing covers the repo that removed dagweave,
// or was deleted: the installation lookup 404s and the call reports "not installed"
// without an error and, more to the point, without reaching the check-runs endpoint.
func TestCompleteCheckRunUninstalledPostsNothing(t *testing.T) {
	srv, got := fakeGitHub(t, false, http.StatusCreated)
	c := newTestClient(t, newTestKey(t), srv.URL)

	ok, err := c.CompleteCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name: "dagweave / build", HeadSHA: "abc123", Conclusion: "success",
	})
	if err != nil {
		t.Fatalf("CompleteCheckRun err = %v, want nil (an uninstalled App is not a fault)", err)
	}
	if ok {
		t.Error("ok = true, want false for a repo the App cannot reach")
	}
	for _, r := range *got {
		if strings.HasSuffix(r.Path, "/check-runs") {
			t.Fatalf("posted a check run to a repo the App is not installed on: %+v", r)
		}
	}
}

// TestCompleteCheckRunRefusedIsAnError is GitHub saying no to the write itself. An
// installation that has not accepted checks:write answers 403, and that has to
// come back as an error so the caller logs it rather than believing it reported.
func TestCompleteCheckRunRefusedIsAnError(t *testing.T) {
	srv, _ := fakeGitHub(t, true, http.StatusForbidden)
	c := newTestClient(t, newTestKey(t), srv.URL)

	ok, err := c.CompleteCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name: "dagweave / build", HeadSHA: "abc123", Conclusion: "success",
	})
	if err == nil {
		t.Fatal("err = nil, want the 403 surfaced")
	}
	if ok {
		t.Error("ok = true after a refused post")
	}
	if statusOf(err) != http.StatusForbidden {
		t.Errorf("statusOf(err) = %d, want 403", statusOf(err))
	}
}

// TestStartCheckRunPostsInProgress is the half a branch push needs: a check on the
// commit from the moment the run is dispatched, pending and with no conclusion,
// which GitHub would 422 alongside in_progress.
func TestStartCheckRunPostsInProgress(t *testing.T) {
	srv, got := fakeGitHub(t, true, http.StatusCreated)
	c := newTestClient(t, newTestKey(t), srv.URL)

	started := time.Date(2026, 9, 23, 9, 0, 0, 0, time.UTC)
	ok, err := c.StartCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name: "dagweave / build", HeadSHA: "abc123", ExternalID: "run-x", StartedAt: &started,
	})
	if err != nil || !ok {
		t.Fatalf("StartCheckRun = (%v, %v), want (true, nil)", ok, err)
	}
	post := checkRunPOST(t, *got)
	if post.Method != http.MethodPost || post.Path != "/repos/acme/widget/check-runs" {
		t.Errorf("request = %s %s, want POST /repos/acme/widget/check-runs", post.Method, post.Path)
	}
	if post.Authz != "Bearer "+installationToken {
		t.Errorf("authorization = %q, want the installation token", post.Authz)
	}
	var body map[string]any
	if err := json.Unmarshal(post.Body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	want := map[string]any{"name": "dagweave / build", "head_sha": "abc123", "status": "in_progress",
		"external_id": "run-x", "started_at": "2026-09-23T09:00:00Z"}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("body =\n%#v\nwant\n%#v", body, want)
	}
}

// TestCompleteCheckRunPatchesTheOneItStarted is why completion looks before it
// posts. A second, completed run beside the in_progress one would leave the commit
// pending for anything that reads every run, Renovate included. Only the open run
// with this run's external id is touched: a finished one, or another run's, is not.
func TestCompleteCheckRunPatchesTheOneItStarted(t *testing.T) {
	var got []recordedRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, recordedRequest{Method: r.Method, Path: r.URL.Path + "?" + r.URL.RawQuery, Body: body})
		switch {
		case strings.HasSuffix(r.URL.Path, "/installation"):
			_, _ = w.Write([]byte(`{"id":4711}`))
		case strings.HasSuffix(r.URL.Path, "/access_tokens"):
			_, _ = w.Write([]byte(`{"token":"` + installationToken +
				`","expires_at":"` + time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/commits/abc123/check-runs"):
			_, _ = w.Write([]byte(`{"total_count":3,"check_runs":[
				{"id":7,"external_id":"run-x","status":"completed"},
				{"id":8,"external_id":"run-other","status":"in_progress"},
				{"id":9,"external_id":"run-x","status":"in_progress"}]}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/repos/acme/widget/check-runs/9":
			_, _ = w.Write([]byte(`{"id":9}`))
		default:
			t.Errorf("fake github: unexpected %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	c := newTestClient(t, newTestKey(t), srv.URL)

	ok, err := c.CompleteCheckRun(context.Background(), "acme", "widget", CheckRun{
		Name: "dagweave / build", HeadSHA: "abc123", Conclusion: "success", ExternalID: "run-x",
	})
	if err != nil || !ok {
		t.Fatalf("CompleteCheckRun = (%v, %v), want (true, nil)", ok, err)
	}
	var lookup string
	for _, r := range got {
		if r.Method == http.MethodGet && strings.Contains(r.Path, "/check-runs") {
			lookup = r.Path
		}
	}
	if !strings.Contains(lookup, "check_name=dagweave+%2F+build") {
		t.Errorf("lookup = %q, want it narrowed to this check's name", lookup)
	}
	patch := checkRunPOST(t, got)
	if patch.Method != http.MethodPatch {
		t.Fatalf("write = %s %s, want PATCH of check run 9", patch.Method, patch.Path)
	}
	var body map[string]any
	if err := json.Unmarshal(patch.Body, &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["status"] != "completed" || body["conclusion"] != "success" {
		t.Errorf("status/conclusion = %v/%v, want completed/success", body["status"], body["conclusion"])
	}
}
