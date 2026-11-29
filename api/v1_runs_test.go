package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestV1RunArtifactsListAndRead(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	src := &fakeArtifactSource{body: []byte("rows: 3\n")}
	f.srv.ArtifactTokens = f.store
	f.srv.ArtifactOrigin = artifactOrigin
	f.srv.ArtifactBytes = src
	runID := twoArtifactRun(t, f.store, uid)

	if w := f.get("/api/v1/runs/"+runID+"/artifacts", f.mint(t, sess, scopeRunsRead).Token); w.Code != http.StatusForbidden {
		t.Fatalf("artifacts with runs:read = %d, want 403", w.Code)
	}
	tok := f.mint(t, sess, scopeRunsArtifacts)
	w := f.get("/api/v1/runs/"+runID+"/artifacts", tok.Token)
	var arts []v1RunArtifact
	if err := json.Unmarshal(w.Body.Bytes(), &arts); err != nil || w.Code != http.StatusOK || len(arts) != 2 {
		t.Fatalf("artifacts = %d %s", w.Code, w.Body.String())
	}
	if !strings.HasPrefix(arts[0].DownloadURL, artifactOrigin+artifactCapabilityPath) || arts[0].DownloadExpiresAt == nil {
		t.Fatalf("artifact %+v has no link on the artifact origin", arts[0])
	}

	path := "/api/v1/runs/" + runID + "/artifacts/content?bucket=artifacts&key=" + logsKey
	w = f.get(path, tok.Token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"encoding":"utf-8","content":"rows: 3\n"`) {
		t.Fatalf("read = %d %s", w.Code, w.Body.String())
	}
	if w := f.get("/api/v1/runs/"+runID+"/artifacts/content?bucket=artifacts&key=other", tok.Token); w.Code != http.StatusNotFound {
		t.Fatalf("read of an object the run never made = %d, want 404", w.Code)
	}

	src.body = []byte{0x89, 'P', 'N', 'G', 0}
	_, resp := f.callTool(t, tok.Token, "dagweave_read_run_artifact", map[string]any{"runId": runID, "bucket": "artifacts", "key": reportKey})
	want := base64.StdEncoding.EncodeToString(src.body)
	if text, isErr := toolText(t, resp); isErr || !strings.Contains(text, `"encoding":"base64","content":"`+want+`"`) {
		t.Fatalf("read tool = %s (isError %v)", text, isErr)
	}

	src.body = make([]byte, artifactRenderCap+1)
	if w := f.get(path, tok.Token); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("read over the cap = %d, want 413", w.Code)
	}
}

func TestV1RunReadsMatchTheUI(t *testing.T) {
	f := newV1Fixture(t)
	uid, sess := f.user(t, "owner@test")
	wfID, _ := f.runnable(t, uid)
	runID := f.seedRun(t, uid, "Failed")
	tok := f.mint(t, sess, allScopes()...)
	assertReadsMatchTheUI(t, f, tok.Token, sess, []v1ReadCase{
		{"/api/v1/runs/adopted", "/api/runs/adopted", "dagweave_list_adopted_runs", nil, false},
		{"/api/v1/runs/" + runID + "/diff", "/api/runs/" + runID + "/diff", "dagweave_get_run_diff", map[string]any{"runId": runID}, false},
		{"/api/v1/workflows/" + wfID + "/metrics?days=7", "/api/workflows/" + wfID + "/metrics?days=7", "dagweave_get_workflow_metrics", map[string]any{"workflowId": wfID, "days": 7}, true},
		{"/api/v1/metrics", "/api/metrics", "dagweave_get_metrics", nil, true},
		{"/api/v1/metrics/workflows", "/api/metrics/workflows", "dagweave_get_workflows_health", nil, true},
		{"/api/v1/analysis", "/api/analysis", "dagweave_get_analysis", nil, true},
	})
}

// A JSON upload is the same request as the form the Run dialog sends.
func TestV1UploadRunInputMatchesTheForm(t *testing.T) {
	f := newV1Fixture(t)
	f.srv.RunUploadSecret = "upload-secret"
	uid, sess := f.user(t, "owner@test")
	wfID, connID := f.runnable(t, uid)
	tok := f.mint(t, sess, scopeRunsWrite)

	body, _ := json.Marshal(map[string]any{"connectorId": connID, "namespace": "argo", "artifact": "data",
		"filename": "data.csv", "content": []byte("a,b\n")})
	api := f.post("/api/v1/workflows/"+wfID+"/inputs", tok.Token, "u-1", string(body))

	var form bytes.Buffer
	mw := multipart.NewWriter(&form)
	_ = mw.WriteField("connectorId", connID)
	_ = mw.WriteField("namespace", "argo")
	_ = mw.WriteField("argoInstanceId", "")
	_ = mw.WriteField("artifact", "data")
	part, _ := mw.CreateFormFile("file", "data.csv")
	_, _ = part.Write([]byte("a,b\n"))
	_ = mw.Close()
	r := httptest.NewRequest(http.MethodPost, "/api/workflows/"+wfID+"/inputs", &form)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set(csrfHeader, "1")
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess})
	ui := httptest.NewRecorder()
	f.srv.Handler().ServeHTTP(ui, r)

	if api.Code != ui.Code || api.Body.String() != ui.Body.String() {
		t.Fatalf("upload = %d %s, the Run dialog's = %d %s", api.Code, api.Body.String(), ui.Code, ui.Body.String())
	}
	if w := f.post("/api/v1/workflows/"+wfID+"/inputs", tok.Token, "u-2", `{"artifact":"data","size":1}`); w.Code != http.StatusBadRequest {
		t.Fatalf("upload with an undeclared field = %d, want 400", w.Code)
	}
}
