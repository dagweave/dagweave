// The half of an attached file that does not fit on the manifest: it goes into the
// user's own object store as its own command, acked before the run is submitted,
// and the workflow's artifact argument gets the key. Ordering matters in most of
// these: a Workflow whose artifact argument has no location is refused at
// admission, which hangs a run instead of failing it.
package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	connectorv1 "github.com/dagweave/connector/gen/dagweave/connector/v1"
	"github.com/dagweave/dagweave/store"
)

// A PNG header and a byte no UTF-8 decoder will take: a realistic attachment, and
// the reason it cannot ride the manifest.
var pngBytes = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0xff, 0xfe}

// uploadServer is artifactRunFixture with a connector on the other end of the
// stream: it records every command in delivery order and answers each
// UploadRunArtifact with reply. The live subscriber makes the ack wait real;
// without one the dispatch refuses before sending anything.
func uploadServer(t *testing.T, reply func(string, *connectorv1.UploadRunArtifact) *connectorv1.UploadRunArtifactResult) (*store.Memory, *httptest.Server, string, string, func() []*connectorv1.Command) {
	t.Helper()
	s, st, dispatcher, wfID, connID := artifactRunFixture(t)
	s.Audit = st
	// Set so its own route is mounted too; nothing below reaches it unless it asks.
	s.RunUploadSecret = "test-run-upload-secret"
	srv := httptest.NewServer(s.Handler())

	sub := dispatcher.Subscribe(connID)
	var mu sync.Mutex
	var seen []*connectorv1.Command
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			for _, cmd := range dispatcher.drain(connID) {
				mu.Lock()
				seen = append(seen, cmd)
				mu.Unlock()
				if m := cmd.GetUploadRunArtifact(); m != nil {
					dispatcher.ResolveArtifactUpload(connID, cmd.GetCommandId(), reply(cmd.GetCommandId(), m))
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
	t.Cleanup(func() {
		close(stop)
		<-done
		dispatcher.Unsubscribe(connID, sub)
		srv.Close()
	})
	return st, srv, wfID, connID, func() []*connectorv1.Command {
		mu.Lock()
		defer mu.Unlock()
		return append([]*connectorv1.Command(nil), seen...)
	}
}

// wroteIt is a connector that takes the file and answers with the key it built,
// derived from the command id the way the real one derives its uuid.
func wroteIt(commandID string, m *connectorv1.UploadRunArtifact) *connectorv1.UploadRunArtifactResult {
	return &connectorv1.UploadRunArtifactResult{
		Ok:     true,
		Bucket: "customer-artifacts",
		Key:    "uploads/" + m.GetTarget().GetNamespace() + "/" + commandID + "/" + m.GetFilename(),
	}
}

// delivered waits for the stream to have carried what the POST only enqueued,
// then hands back everything the connector saw, in order.
func delivered(t *testing.T, commands func() []*connectorv1.Command, want int) []*connectorv1.Command {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := commands()
		if len(got) >= want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("the connector saw %d commands, want %d: %s", len(got), want, commandKinds(got))
		}
		time.Sleep(time.Millisecond)
	}
}

// commandKinds names what actually arrived, so a failure above says which command is missing.
func commandKinds(cmds []*connectorv1.Command) string {
	kinds := make([]string, 0, len(cmds))
	for _, c := range cmds {
		switch {
		case c.GetUploadRunArtifact() != nil:
			kinds = append(kinds, "UploadRunArtifact")
		case c.GetSubmitWorkflow() != nil:
			kinds = append(kinds, "SubmitWorkflow")
		default:
			kinds = append(kinds, "other")
		}
	}
	if len(kinds) == 0 {
		return "nothing"
	}
	return strings.Join(kinds, ", ")
}

// The whole upload path in one test: the bytes leave on their own command, the key
// comes back, and the workflow's artifact argument carries that key instead of the
// declared source. The upload is delivered before the submit, because the key is
// the location the submitted Workflow would otherwise lack.
func TestABinaryFileGoesToTheClusterStoreAndTheManifestPointsAtIt(t *testing.T) {
	st, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attach(string(pngBytes))}),
		http.StatusOK, &resp)

	got := delivered(t, commands, 2)
	up := got[0].GetUploadRunArtifact()
	if up == nil {
		t.Fatalf("the connector saw %s, want the upload first: a Workflow submitted before it has an artifact argument with no location", commandKinds(got))
	}
	if string(up.GetContent()) != string(pngBytes) {
		t.Errorf("the upload carried %q, want the attached file %q", up.GetContent(), pngBytes)
	}
	if up.GetFilename() != "input-data" || up.GetTarget().GetNamespace() != "argo" {
		t.Errorf("the upload was sent as %q into %q, want input-data in argo", up.GetFilename(), up.GetTarget().GetNamespace())
	}
	if got[1].GetSubmitWorkflow() == nil {
		t.Fatalf("the connector saw %s, want the submit after the upload", commandKinds(got))
	}

	entry := manifestArtifacts(t, got[1])["input-data"]
	s3, ok := entry["s3"].(map[string]any)
	if !ok {
		t.Fatalf("input-data was submitted as %+v, want the key the cluster wrote the file under", entry)
	}
	key, _ := s3["key"].(string)
	if !strings.HasPrefix(key, "uploads/argo/") || !strings.HasSuffix(key, "/input-data") {
		t.Errorf("the manifest carries key %q, want the one the connector answered with", key)
	}
	if _, still := entry["raw"]; still {
		t.Errorf("a raw block rode along with the key (%+v); Argo wants one location, not two", entry)
	}

	run, err := st.GetRun(resp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if len(run.InputArtifacts) > 0 {
		t.Errorf("the run row kept %q on the manifest column, and those bytes cannot ride a manifest", run.InputArtifacts)
	}
	var stored map[string]runFile
	if err := json.Unmarshal(run.UploadArtifacts, &stored); err != nil {
		t.Fatalf("the run kept no readable copy of what was attached: %v (%q)", err, run.UploadArtifacts)
	}
	if string(stored["input-data"].Content) != string(pngBytes) {
		t.Errorf("the run row kept %q, want the file; a release or a re-run has nothing else to upload", stored["input-data"].Content)
	}

	events := uploadEvents(t, st)
	if len(events) != 1 {
		t.Fatalf("recorded %d runartifact.upload events, want 1", len(events))
	}
	var details map[string]any
	if err := json.Unmarshal(events[0].Details, &details); err != nil {
		t.Fatalf("decode audit details: %v", err)
	}
	if details["bucket"] != "customer-artifacts" || details["key"] != key {
		t.Errorf("the audit records %v, want the bucket and key the object is in; nothing ever reaps it", details)
	}
}

// The object is named after the attached file, not the argument it feeds: the
// filename is the only human-readable segment of the key. The row keeps the name
// beside the bytes, because a re-run has no request behind it and would otherwise
// write its second object under a different name.
func TestTheObjectIsNamedAfterTheFileNotTheArgument(t *testing.T) {
	st, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attachAs("quarterly.csv", string(pngBytes))}),
		http.StatusOK, &resp)

	got := delivered(t, commands, 2)
	if name := got[0].GetUploadRunArtifact().GetFilename(); name != "quarterly.csv" {
		t.Errorf("the file was uploaded as %q, want quarterly.csv: the key's only readable segment is the filename", name)
	}
	key, _ := manifestArtifacts(t, got[1])["input-data"]["s3"].(map[string]any)["key"].(string)
	if !strings.HasSuffix(key, "/quarterly.csv") {
		t.Errorf("the manifest points at %q, want an object named after the attached file", key)
	}

	run, err := st.GetRun(resp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	var stored map[string]runFile
	if err := json.Unmarshal(run.UploadArtifacts, &stored); err != nil {
		t.Fatalf("the run kept no readable copy of what was attached: %v (%q)", err, run.UploadArtifacts)
	}
	if stored["input-data"].Filename != "quarterly.csv" {
		t.Errorf("the run row kept the name %q; a re-run reads the row and would rename the file", stored["input-data"].Filename)
	}
}

// A browser does not always have a name for the file. That falls back to naming
// the object after the argument, without refusing.
func TestAFileWithNoNameKeepsTheArgumentsName(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attach(string(pngBytes))}),
		http.StatusOK, nil)

	if name := delivered(t, commands, 2)[0].GetUploadRunArtifact().GetFilename(); name != "input-data" {
		t.Errorf("a file attached with no name was uploaded as %q, want input-data; the connector refuses an empty one", name)
	}
}

// A cluster that will not take the file stops the run with a reason the operator
// can act on. Nothing is submitted: a Workflow whose artifact argument has no
// location hangs instead of failing.
func TestAnUploadTheClusterRefusesStopsTheRun(t *testing.T) {
	const refusal = "artifact uploads: the artifactUploads feature is off for argo instance \"inst-1\"; " +
		"a file cannot be written to your object store until an operator turns it on"
	_, srv, wfID, connID, commands := uploadServer(t,
		func(string, *connectorv1.UploadRunArtifact) *connectorv1.UploadRunArtifactResult {
			return &connectorv1.UploadRunArtifactResult{Ok: false, Error: refusal}
		})

	resp, err := http.Post(srv.URL+"/api/workflows/"+wfID+"/run", "application/json",
		strings.NewReader(string(runRequest(t, connID, map[string]runFile{"input-data": attach(string(pngBytes))}))))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("a refused upload was answered %d, want 502: %s", resp.StatusCode, readErrBody(t, resp))
	}
	if msg := readErrBody(t, resp); !strings.Contains(msg, "artifactUploads") {
		t.Errorf("the caller reads %q, which does not name the toggle an operator has to turn on", msg)
	}
	for _, cmd := range delivered(t, commands, 1) {
		if cmd.GetSubmitWorkflow() != nil {
			t.Fatal("the run was submitted with an artifact argument the cluster never wrote: Argo refuses that at admission")
		}
	}
}

// Where the two paths part. At the manifest's limit the file still rides it and the
// cluster's store is never touched; one byte past, the same text file goes to the
// store instead. Both halves are in one test because the boundary is the feature.
func TestTheManifestCarriesWhatItCanAndTheStoreTakesTheRest(t *testing.T) {
	for _, tc := range []struct {
		name   string
		size   int
		wantUp bool
	}{
		{"at the manifest's limit", maxInputArtifactBytes, false},
		{"one byte over it", maxInputArtifactBytes + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, srv, wfID, connID, commands := uploadServer(t, wroteIt)
			postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
				runRequest(t, connID, map[string]runFile{"input-data": attach(strings.Repeat("x", tc.size))}),
				http.StatusOK, nil)

			want := 1
			if tc.wantUp {
				want = 2
			}
			got := delivered(t, commands, want)
			submit := got[len(got)-1]
			entry := manifestArtifacts(t, submit)["input-data"]
			if tc.wantUp {
				if _, ok := entry["s3"].(map[string]any); !ok {
					t.Fatalf("a %d-byte file was submitted as %+v, want the key it was uploaded under", tc.size, entry)
				}
				return
			}
			if _, ok := entry["raw"].(map[string]any); !ok {
				t.Fatalf("a %d-byte file was submitted as %+v, want the raw artifact that costs the cluster nothing", tc.size, entry)
			}
			if kinds := commandKinds(got); strings.Contains(kinds, "UploadRunArtifact") {
				t.Errorf("a file that fits on the manifest was written to the user's store anyway: %s", kinds)
			}
		})
	}
}

// The outer cap, sized to the byte. It is not the connector's 3 MiB: the upload
// rides the run request as base64, so maxBody bounds it. In the last case 700 KiB
// is over the cap but its base64 still fits inside maxBody, so the refusal has to
// be ours, naming the file's size, not readBody's, naming the whole request.
func TestUploadedFilesAreCappedToTheByte(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"at the limit", maxUploadArtifactBytes},
		{"one byte over", maxUploadArtifactBytes + 1},
		{"over, and still inside maxBody", 700 << 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, srv, wfID, connID, commands := uploadServer(t, wroteIt)
			body := runRequest(t, connID, map[string]runFile{"input-data": attach(strings.Repeat("x", tc.size))})
			if tc.size <= maxUploadArtifactBytes {
				postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", body, http.StatusOK, nil)
				if got := manifestArtifacts(t, delivered(t, commands, 2)[1])["input-data"]; got["s3"] == nil {
					t.Fatalf("a file of exactly maxUploadArtifactBytes (%d) was not uploaded: %+v", tc.size, got)
				}
				return
			}
			if len(body) > maxBody {
				t.Fatalf("a %d-byte file makes a %d-byte request, over maxBody (%d): the cap it proves is readBody's, not this one",
					tc.size, len(body), maxBody)
			}
			msg := postForError(t, strconv.Itoa(tc.size)+" bytes", srv.URL+"/api/workflows/"+wfID+"/run", body)
			for _, want := range []string{strconv.Itoa(tc.size), strconv.Itoa(maxUploadArtifactBytes)} {
				if !strings.Contains(msg, want) {
					t.Errorf("the caller reads %q, which does not name %s", msg, want)
				}
			}
			if kinds := commandKinds(commands()); kinds != "nothing" {
				t.Fatalf("a refused upload still reached the cluster: %s", kinds)
			}
		})
	}
}

// A file attached to an artifact the workflow never declared is refused before it
// is sent anywhere. Beyond the 400 (the merge would answer that anyway), nothing
// may be written into the user's bucket first, because no refusal can take an
// object back out.
func TestAnUndeclaredNameIsRefusedBeforeTheFileIsWritten(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	msg := postForError(t, "a binary file attached to the undeclared artifact not-a-thing",
		srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"not-a-thing": attach(string(pngBytes))}))
	if !strings.Contains(msg, "not-a-thing") {
		t.Errorf("an upload naming an undeclared artifact was answered %q, which does not name it", msg)
	}
	if kinds := commandKinds(commands()); kinds != "nothing" {
		t.Fatalf("the file went to the user's store before the name was checked: %s", kinds)
	}
}

// A re-run has no request behind it, so the file comes off the row and is uploaded
// again: a second object under its own key, because the command id the key derives
// from is this run's. Without the row the re-run would submit an artifact argument
// with no location. The name is the same, so only the uuid above it moves.
func TestARerunUploadsTheFileAgain(t *testing.T) {
	_, srv, wfID, connID, commands := uploadServer(t, wroteIt)

	var first struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attachAs("quarterly.csv", string(pngBytes))}),
		http.StatusOK, &first)
	firstKey := manifestArtifacts(t, delivered(t, commands, 2)[1])["input-data"]["s3"].(map[string]any)["key"]

	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", []byte(`{}`), http.StatusOK, nil)
	got := delivered(t, commands, 4)

	up := got[2].GetUploadRunArtifact()
	if up == nil {
		t.Fatalf("the re-run sent %s, want the file uploaded again: nobody is asked to re-attach it", commandKinds(got))
	}
	if string(up.GetContent()) != string(pngBytes) {
		t.Errorf("the re-run uploaded %q, want the original run's file", up.GetContent())
	}
	if up.GetFilename() != "quarterly.csv" {
		t.Errorf("the re-run uploaded the file as %q, want the name the original ran under", up.GetFilename())
	}
	entry := manifestArtifacts(t, got[3])["input-data"]
	s3, ok := entry["s3"].(map[string]any)
	if !ok {
		t.Fatalf("the re-run submitted %+v; the file the original ran with is gone", entry)
	}
	if s3["key"] == firstKey {
		t.Errorf("the re-run pointed at the first run's object (%v); the key is derived from the command id, so a fresh upload cannot share it", firstKey)
	}
}

// manifestArtifacts decodes spec.arguments.artifacts off a SubmitWorkflow, as a
// name -> entry map, so a test can check what became of the declared source as well
// as what was added.
func manifestArtifacts(t *testing.T, cmd *connectorv1.Command) map[string]map[string]any {
	t.Helper()
	submit := cmd.GetSubmitWorkflow()
	if submit == nil {
		t.Fatalf("asked for the submitted manifest, got %s", commandKinds([]*connectorv1.Command{cmd}))
	}
	return artifactsIn(t, submit.GetManifestYaml())
}

// uploadEvents is the audit trail this feature writes, newest first.
func uploadEvents(t *testing.T, mem *store.Memory) []store.AuditEvent {
	t.Helper()
	events, err := mem.ListAudit(store.AuditFilter{OwnerID: store.GlobalOwner, Limit: 200})
	if err != nil {
		t.Fatalf("ListAudit: %v", err)
	}
	out := []store.AuditEvent{}
	for _, e := range events {
		if e.Action == auditActionRunArtifactUpload {
			out = append(out, e)
		}
	}
	return out
}
