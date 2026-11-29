// The route an attached file takes when it will not fit inside the run request.
// The bytes and the run travel separately: the file is in the user's bucket before
// the run exists, the run request carries only a signature over where, and dagweave
// never holds the bytes. The last two tests cover the costs: a re-run that has to
// refuse, and a ranking that cannot be honoured.
package api

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dagweave/dagweave/store"
)

// bigCSV is over maxUploadArtifactBytes, so it is a file the inline path refuses
// outright and the only way it reaches a cluster is the route below.
func bigCSV() []byte {
	return bytes.Repeat([]byte("a,b,c,d,e,f,g,h\n"), (1<<20)/16)
}

// uploadInput is one POST to the route, as multipart, the way the browser sends it.
func uploadInput(t *testing.T, srvURL, wfID, connID, artifact, filename string, content []byte, wantStatus int) runInputUploadResponse {
	t.Helper()
	var body bytes.Buffer
	mp := multipart.NewWriter(&body)
	for k, v := range map[string]string{
		"connectorId": connID, "namespace": "argo", "argoInstanceId": "inst-1", "artifact": artifact,
	} {
		if err := mp.WriteField(k, v); err != nil {
			t.Fatalf("WriteField %s: %v", k, err)
		}
	}
	part, err := mp.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write(content); err != nil {
		t.Fatalf("write file part: %v", err)
	}
	if err := mp.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	res, err := http.Post(srvURL+"/api/workflows/"+wfID+"/inputs", mp.FormDataContentType(), &body)
	if err != nil {
		t.Fatalf("POST inputs: %v", err)
	}
	defer res.Body.Close()
	var out runInputUploadResponse
	if res.StatusCode != wantStatus {
		t.Fatalf("POST inputs = %d, want %d: %s", res.StatusCode, wantStatus, saidBy(t, res))
	}
	if wantStatus == http.StatusOK {
		if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
			t.Fatalf("decode handle: %v", err)
		}
	}
	return out
}

// saidBy reads whatever a refusal said, whole: these assert on the sentence a user
// is meant to act on, which is longer than firstLine keeps.
func saidBy(t *testing.T, res *http.Response) string {
	t.Helper()
	var b bytes.Buffer
	_, _ = b.ReadFrom(res.Body)
	return b.String()
}

// handleRun builds a run request that carries handles rather than bytes.
func handleRun(t *testing.T, connID string, handles map[string]string, ranked []store.RunTarget) []byte {
	t.Helper()
	b, err := json.Marshal(runWorkflowRequest{
		ConnectorID:    connID,
		Namespace:      "argo",
		ArgoInstanceID: "inst-1",
		InputHandles:   handles,
		Clusters:       ranked,
	})
	if err != nil {
		t.Fatalf("marshal run request: %v", err)
	}
	return b
}

// A megabyte of CSV: past what the run request will carry, inside what the
// connector will take, and the manifest ends up pointing at where it landed. The
// run sends no upload itself, because the bytes went before it.
func TestAFileTooBigForTheRunRequestGoesUpOnItsOwnRoute(t *testing.T) {
	st, srv, wfID, connID, commands := uploadServer(t, wroteIt)
	content := bigCSV()

	if len(content) <= maxUploadArtifactBytes {
		t.Fatalf("the fixture stopped being too big for the inline path: %d bytes against %d", len(content), maxUploadArtifactBytes)
	}
	inline := runRequest(t, connID, map[string]runFile{"input-data": attachAs("quarterly.csv", string(content))})
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", inline, http.StatusBadRequest, nil)

	got := uploadInput(t, srv.URL, wfID, connID, "input-data", "quarterly.csv", content, http.StatusOK)
	if got.Handle == "" || got.Filename != "quarterly.csv" {
		t.Fatalf("the route answered %+v, want a handle naming the file", got)
	}
	sent := delivered(t, commands, 1)
	if up := sent[0].GetUploadRunArtifact(); up == nil || len(up.GetContent()) != len(content) {
		t.Fatalf("the route sent %s, want the whole file on an UploadRunArtifact", commandKinds(sent))
	}

	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		handleRun(t, connID, map[string]string{"input-data": got.Handle}, nil), http.StatusOK, &resp)

	after := delivered(t, commands, 2)
	if n := len(after); n != 2 {
		t.Fatalf("the run sent %s; the bytes were already in the bucket, so it owes the cluster nothing but the submit", commandKinds(after))
	}
	entry := manifestArtifacts(t, after[1])["input-data"]
	s3, ok := entry["s3"].(map[string]any)
	if !ok {
		t.Fatalf("input-data was submitted as %+v, want the key the route's upload landed under", entry)
	}
	if key, _ := s3["key"].(string); !strings.HasSuffix(key, "/quarterly.csv") {
		t.Errorf("the manifest carries key %q, want the object the route wrote", key)
	}

	run, err := st.GetRun(resp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	var stored map[string]runFile
	if err := json.Unmarshal(run.UploadArtifacts, &stored); err != nil {
		t.Fatalf("the run kept nothing readable about its file: %v (%q)", err, run.UploadArtifacts)
	}
	if len(stored["input-data"].Content) != 0 {
		t.Errorf("the run row kept %d bytes of the file; the whole point is that this side never held them", len(stored["input-data"].Content))
	}
	if stored["input-data"].Key == "" || stored["input-data"].Bucket == "" {
		t.Errorf("the run row kept %+v, and a release an hour later has only this to go on", stored["input-data"])
	}
}

// The refusal names the artifact, because the user has to go and find that file
// again.
func TestARerunOfAHandleBackedRunIsRefused(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	got := uploadInput(t, srv.URL, wfID, connID, "input-data", "quarterly.csv", bigCSV(), http.StatusOK)
	var first struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		handleRun(t, connID, map[string]string{"input-data": got.Handle}, nil), http.StatusOK, &first)
	delivered(t, commands, 2)

	res, err := http.Post(srv.URL+"/api/runs/"+first.RunID+"/rerun", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("POST rerun: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusConflict {
		t.Fatalf("the re-run answered %d, want 409: dagweave has no copy of the file and the key it kept may name an object the bucket has since aged out", res.StatusCode)
	}
	said := saidBy(t, res)
	if !strings.Contains(said, "input-data") || !strings.Contains(said, "attach") {
		t.Errorf("the re-run was refused with %q, want it to name the artifact and say to attach the file again", said)
	}
	if extra := commands(); len(extra) != 2 {
		t.Errorf("the refused re-run still sent %s; nothing should have reached the cluster", commandKinds(extra))
	}
}

// The bytes are in one cluster's bucket and dagweave cannot move them, so the run
// cannot also ask to land anywhere else. Refused at the button, not at release.
func TestAHandleCannotRideARankedRun(t *testing.T) {
	_, srv, wfID, connID, _ := uploadServer(t, wroteIt)

	got := uploadInput(t, srv.URL, wfID, connID, "input-data", "quarterly.csv", bigCSV(), http.StatusOK)
	ranked := []store.RunTarget{
		{ConnectorID: connID, ArgoInstanceID: "inst-1", Namespace: "argo"},
		{ConnectorID: connID, ArgoInstanceID: "inst-2", Namespace: "argo"},
	}
	res, err := http.Post(srv.URL+"/api/workflows/"+wfID+"/run", "application/json",
		bytes.NewReader(handleRun(t, connID, map[string]string{"input-data": got.Handle}, ranked)))
	if err != nil {
		t.Fatalf("POST run: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("a ranked run carrying a handle answered %d, want 400", res.StatusCode)
	}
	if said := saidBy(t, res); !strings.Contains(said, "rank") {
		t.Errorf("it was refused with %q, want the ranking named as what cannot be honoured", said)
	}
}

// Every field the signature covers is a way of using an object another run put
// there, so each one is its own refusal.
func TestAHandleIsOnlyGoodForWhatItWasSignedFor(t *testing.T) {
	s, st, dispatcher, wfID, connID := artifactRunFixture(t)
	s.RunUploadSecret = "test-run-upload-secret"
	_ = dispatcher
	otherWf, err := st.Create([]byte(artifactWorkflowIR), "reads-a-file-too", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	live := time.Now().Add(inputHandleTTL)
	good := inputHandle{
		Bucket: "customer-artifacts", Key: "uploads/argo/abc/quarterly.csv", Filename: "quarterly.csv",
		OwnerID: store.GlobalOwner, WorkflowID: wfID, ConnectorID: connID, ArgoInstanceID: "inst-1",
		ExpiresAt: live.Unix(),
	}
	for _, tc := range []struct {
		why    string
		handle inputHandle
		secret string
	}{
		{"another workflow's", func() inputHandle { h := good; h.WorkflowID = otherWf; return h }(), s.RunUploadSecret},
		{"another tenant's", func() inputHandle { h := good; h.OwnerID = "someone-else"; return h }(), s.RunUploadSecret},
		{"another cluster's", func() inputHandle { h := good; h.ConnectorID = "conn-elsewhere"; return h }(), s.RunUploadSecret},
		{"another argo instance's", func() inputHandle { h := good; h.ArgoInstanceID = "inst-9"; return h }(), s.RunUploadSecret},
		{"one that has run out", func() inputHandle { h := good; h.ExpiresAt = time.Now().Add(-time.Second).Unix(); return h }(), s.RunUploadSecret},
		{"one signed with a key we do not hold", good, "not-the-secret"},
	} {
		t.Run(tc.why, func(t *testing.T) {
			token, err := mintInputHandle(tc.secret, tc.handle)
			if err != nil {
				t.Fatalf("mintInputHandle: %v", err)
			}
			res, err := http.Post(srv.URL+"/api/workflows/"+wfID+"/run", "application/json",
				bytes.NewReader(handleRun(t, connID, map[string]string{"input-data": token}, nil)))
			if err != nil {
				t.Fatalf("POST run: %v", err)
			}
			defer res.Body.Close()
			if res.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s handle started a run (%d); it names an object this run has no claim on", tc.why, res.StatusCode)
			}
		})
	}
}

// The connector throws an over-large message away whole and says nothing useful
// about it, so the size has to be answered here, naming the file.
func TestTheRouteRefusesAFileOverTheConnectorsOwnLimit(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	over := bytes.Repeat([]byte("x"), maxHandleUploadBytes+1)
	uploadInput(t, srv.URL, wfID, connID, "input-data", "enormous.bin", over, http.StatusBadRequest)
	if sent := commands(); len(sent) != 0 {
		t.Errorf("a refused upload still sent %s to the cluster", commandKinds(sent))
	}
}

// An undeclared name is caught before the bytes move, because a file already in the
// bucket cannot be taken back by a 400 afterwards.
func TestTheRouteRefusesAnArtifactTheWorkflowDoesNotDeclare(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	uploadInput(t, srv.URL, wfID, connID, "not-declared", "quarterly.csv", bigCSV(), http.StatusBadRequest)
	if sent := commands(); len(sent) != 0 {
		t.Errorf("the file went to the cluster (%s) before the name was checked; it cannot be taken back", commandKinds(sent))
	}
}

// The upload is filed against the workflow, because there is no run yet, and the
// bucket appears nowhere else once the manifest has only the key.
func TestTheRouteAuditsWhereTheBytesWent(t *testing.T) {
	st, srv, wfID, connID, _ := uploadServer(t, wroteIt)

	uploadInput(t, srv.URL, wfID, connID, "input-data", "quarterly.csv", bigCSV(), http.StatusOK)

	events := uploadEvents(t, st)
	if len(events) != 1 {
		t.Fatalf("the upload filed %d audit events, want 1", len(events))
	}
	if events[0].ObjectType != "workflow" || events[0].ObjectID != wfID {
		t.Errorf("the upload was filed against %s %q, want the workflow: no run exists yet",
			events[0].ObjectType, events[0].ObjectID)
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("audit details: %v (%q)", err, events[0].Details)
	}
	if details["bucket"] != "customer-artifacts" || details["workflowId"] != wfID {
		t.Errorf("the trail recorded %+v; the bucket is on the ack and nowhere else once the manifest has only the key", details)
	}
}

// The fork decides only the files that still have bytes. A file already in the
// store is neither arm of it: it costs no send, so the neediest-file rule has
// nothing to charge its neighbour for.
func TestAStoredFileSitsOutOfTheFork(t *testing.T) {
	inBucket := runFile{Filename: "quarterly.csv", Bucket: "customer-artifacts", Key: "uploads/argo/abc/quarterly.csv"}
	small := runFile{Filename: "notes.txt", Content: []byte("id,rows\n1,alpha\n")}

	for _, tc := range []struct {
		why        string
		files      map[string]runFile
		wantRaw    []string
		wantUpload []string
	}{
		{"a stored file alone", map[string]runFile{"a": inBucket}, nil, []string{"a"}},
		{"its small text neighbour still rides the manifest",
			map[string]runFile{"a": inBucket, "b": small}, []string{"b"}, []string{"a"}},
		{"a binary neighbour still takes everything with bytes to the store",
			map[string]runFile{"a": inBucket, "b": small, "c": {Content: pngBytes}},
			nil, []string{"a", "b", "c"}},
	} {
		t.Run(tc.why, func(t *testing.T) {
			raw, uploads := splitRunFiles(tc.files)
			if got := sortedKeys(raw); !equalNames(got, tc.wantRaw) {
				t.Errorf("the manifest got %v, want %v", got, tc.wantRaw)
			}
			if got := sortedKeys(uploads); !equalNames(got, tc.wantUpload) {
				t.Errorf("the store got %v, want %v", got, tc.wantUpload)
			}
			if len(uploads["a"].Content) != 0 || uploads["a"].Key == "" {
				t.Errorf("the stored file came out as %+v, and its bytes were never on this side", uploads["a"])
			}
		})
	}
}

// equalNames compares two name lists, treating nil and empty as the same answer.
func equalNames(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// The route is the operator's to turn on, and without a secret to sign with there
// is nothing to mount: an install that never set one has no such route.
func TestWithoutASecretTheRouteIsNotThere(t *testing.T) {
	s, _, _, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)

	uploadInput(t, srv.URL, wfID, connID, "input-data", "quarterly.csv", []byte("small"), http.StatusNotFound)
}
