package api

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// artifactWorkflowIR is a workflow that asks for a file: one workflow-level
// artifact argument named input-data, and a passthrough task that mounts it. The
// declared source is an s3 key nobody has written, so the workflow cannot usefully
// run until an upload reaches it.
const artifactWorkflowIR = `{
  "workflowId": "reads-a-file",
  "name": "reads-a-file",
  "artifacts": [
    {"name": "input-data", "source": {"s3": {"key": "seed/nobody-wrote-this.csv"}}}
  ],
  "nodes": [
    {
      "id": "count",
      "typeId": "raw-template",
      "raw": {
        "name": "count",
        "inputs": {"artifacts": [{"name": "input-data", "path": "/tmp/in.csv"}]},
        "container": {"image": "alpine:3", "command": ["wc"], "args": ["-l", "/tmp/in.csv"]}
      },
      "arguments": {
        "artifacts": [{"name": "input-data", "from": "{{workflow.artifacts.input-data}}"}]
      },
      "position": {"x": 0, "y": 0}
    }
  ],
  "edges": []
}`

// artifactRunFixture is a server that can dispatch reads-a-file to an enrolled
// connector, returning the workflow id, the connector id and the dispatcher the
// submitted command lands in. Sharing it keeps the assertions about the upload.
func artifactRunFixture(t *testing.T) (*Server, *store.Memory, *Dispatcher, string, string) {
	t.Helper()
	st := store.NewMemory()
	dispatcher := NewDispatcher()
	s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher}
	wfID, err := st.Create([]byte(artifactWorkflowIR), "reads-a-file", "", store.GlobalOwner)
	if err != nil {
		t.Fatalf("Create workflow: %v", err)
	}
	connID, _ := enrolledOwnedConnector(t, st, store.GlobalOwner)
	return s, st, dispatcher, wfID, connID
}

// attach is one upload on the wire with no name for the file: what a browser that
// could not name it sends.
func attach(content string) runFile {
	return runFile{Content: []byte(content)}
}

// attachAs is the same, named the way the user named it.
func attachAs(filename, content string) runFile {
	return runFile{Filename: filename, Content: []byte(content)}
}

// runRequest builds a POST /api/workflows/{id}/run body carrying inputArtifacts.
func runRequest(t *testing.T, connID string, uploads map[string]runFile) []byte {
	t.Helper()
	b, err := json.Marshal(runWorkflowRequest{
		ConnectorID:    connID,
		Namespace:      "argo",
		ArgoInstanceID: "inst-1",
		InputArtifacts: uploads,
	})
	if err != nil {
		t.Fatalf("marshal run request: %v", err)
	}
	return b
}

// submittedArtifacts decodes spec.arguments.artifacts off the one manifest the
// dispatcher was handed, as a name -> entry map, so a test can check what became of
// the declared source as well as what was added.
func submittedArtifacts(t *testing.T, d *Dispatcher, connID string) map[string]map[string]any {
	t.Helper()
	cmds := d.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	return artifactsIn(t, cmds[0].GetSubmitWorkflow().GetManifestYaml())
}

// artifactsIn is the decode both fixtures share, so the upload path reads a
// submitted manifest the same way the manifest path does.
func artifactsIn(t *testing.T, manifest []byte) map[string]map[string]any {
	t.Helper()
	var doc struct {
		Spec struct {
			Arguments struct {
				Artifacts []map[string]any `json:"artifacts"`
			} `json:"arguments"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("unmarshal submitted manifest: %v\n%s", err, manifest)
	}
	out := make(map[string]map[string]any, len(doc.Spec.Arguments.Artifacts))
	for _, a := range doc.Spec.Arguments.Artifacts {
		name, _ := a["name"].(string)
		out[name] = a
	}
	return out
}

// The whole feature in one assertion: a file attached to a run reaches the cluster
// inside the manifest, as an Argo raw artifact, and the declared s3 source it
// replaces is gone. The last third is about the row: a queued run is released with
// no request behind it and a re-run recompiles from the IR, so a copy that lived
// only in the submitted manifest would be lost on both paths.
func TestAttachedFileReachesTheClusterInTheManifest(t *testing.T) {
	s, st, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const content = "id,rows\n1,alpha\n2,beta\n"
	var resp struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attach(content)}),
		http.StatusOK, &resp)

	got := submittedArtifacts(t, dispatcher, connID)
	entry, ok := got["input-data"]
	if !ok {
		t.Fatalf("the submitted manifest has no artifact argument named input-data: %+v", got)
	}
	raw, ok := entry["raw"].(map[string]any)
	if !ok {
		t.Fatalf("input-data was submitted as %+v, want a raw artifact carrying the file", entry)
	}
	if raw["data"] != content {
		t.Errorf("the cluster was handed %q, want the uploaded file %q", raw["data"], content)
	}
	if _, still := entry["s3"]; still {
		t.Errorf("the declared s3 source survived beside the upload (%+v); Argo wants one location, not two", entry)
	}

	run, err := st.GetRun(resp.RunID, store.GlobalOwner)
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	var stored map[string]string
	if err := json.Unmarshal(run.InputArtifacts, &stored); err != nil {
		t.Fatalf("the run kept no readable copy of what was attached: %v (%q)", err, run.InputArtifacts)
	}
	if stored["input-data"] != content {
		t.Errorf("the run row kept %q, want %q; a release or a re-run would submit a spec Argo refuses", stored["input-data"], content)
	}
}

// A re-run recompiles from the stored IR instead of replaying the manifest, so
// without the row's copy it would submit an artifact argument with no location and
// Argo would refuse it at admission. Nobody has to re-attach the file.
func TestRerunReattachesTheFileByItself(t *testing.T) {
	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const content = "id,rows\n1,alpha\n"
	var first struct {
		RunID string `json:"runId"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attach(content)}),
		http.StatusOK, &first)
	dispatcher.drain(connID)

	postJSON(t, srv.URL+"/api/runs/"+first.RunID+"/rerun", []byte(`{}`), http.StatusOK, nil)

	entry := submittedArtifacts(t, dispatcher, connID)["input-data"]
	raw, ok := entry["raw"].(map[string]any)
	if !ok {
		t.Fatalf("the re-run submitted %+v; the file the original ran with is gone", entry)
	}
	if raw["data"] != content {
		t.Errorf("the re-run was handed %q, want the original run's file %q", raw["data"], content)
	}
}

// A run with nothing attached must submit exactly the same bytes, declared
// artifact argument and all.
func TestARunWithNothingAttachedIsUnchanged(t *testing.T) {
	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", runRequest(t, connID, nil), http.StatusOK, nil)

	entry := submittedArtifacts(t, dispatcher, connID)["input-data"]
	if _, ok := entry["raw"]; ok {
		t.Errorf("a run that attached nothing was given a raw artifact anyway: %+v", entry)
	}
	if _, ok := entry["s3"]; !ok {
		t.Errorf("the workflow's own s3 source was rewritten by a run that attached nothing: %+v", entry)
	}
}

// The count cap is separate because the byte cap does not reach it: a thousand
// empty files weigh nothing and are still a thousand entries in
// spec.arguments.artifacts. At the limit the count must not be what stops the
// request. Those names are undeclared, so the refusal has to be about the workflow,
// which tells the two limits apart.
func TestAttachedFilesAreCappedByCount(t *testing.T) {
	uploads := func(n int) map[string]runFile {
		m := make(map[string]runFile, n)
		for i := 0; i < n; i++ {
			m["extra-"+strconv.Itoa(i)] = attach("")
		}
		return m
	}

	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	msg := postForError(t, strconv.Itoa(maxInputArtifacts)+" files", srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, uploads(maxInputArtifacts)))
	if strings.Contains(msg, "takes up to") {
		t.Errorf("exactly maxInputArtifacts (%d) files was refused on count: %q", maxInputArtifacts, msg)
	}

	msg = postForError(t, strconv.Itoa(maxInputArtifacts+1)+" files", srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, uploads(maxInputArtifacts+1)))
	if !strings.Contains(msg, strconv.Itoa(maxInputArtifacts)) || !strings.Contains(msg, strconv.Itoa(maxInputArtifacts+1)) {
		t.Errorf("%d files was answered %q, which names neither the limit nor the count", maxInputArtifacts+1, msg)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("a refused upload still dispatched %d commands", len(cmds))
	}
}

// A file can only be attached to an artifact the workflow already asks for, which
// is Argo's rule for a submit-time artifact override. Inventing the argument would
// let an upload nothing consumes look like it worked.
func TestAttachedFileMustNameADeclaredArgument(t *testing.T) {
	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	msg := postForError(t, "a file attached to the undeclared artifact not-a-thing", srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"not-a-thing": attach("hello")}))
	if !strings.Contains(msg, "not-a-thing") {
		t.Errorf("an upload naming an undeclared artifact was answered %q, which does not name it", msg)
	}
	if cmds := dispatcher.drain(connID); len(cmds) != 0 {
		t.Fatalf("an undeclared artifact name still dispatched %d commands", len(cmds))
	}
}

// The filename reaches the user's own object store as the last segment of a key,
// so it is refused instead of repaired, on the same terms the connector uses:
// path.Base would store "../../etc/passwd" as "passwd" and leave `..\..\secret`
// alone. Refused here, before the run row exists, the caller reads a 400 naming
// their file instead of a 502 about the cluster, and no earlier file in the same
// run is already in the bucket when it is caught.
//
// The last case is asked of the check directly: JSON cannot carry an invalid
// UTF-8 byte this far, because encoding/json puts U+FFFD in its place.
func TestAHostileFilenameIsRefusedBeforeAnythingIsSent(t *testing.T) {
	for _, tc := range []struct {
		name     string
		filename string
	}{
		{"traversal", "../../etc/passwd"},
		{"absolute", "/etc/passwd"},
		{"nested", "a/b.csv"},
		{"windows separator", `..\..\secret`},
		{"dot", "."},
		{"dotdot", ".."},
		{"trailing dot slash", "seed.csv/."},
		{"newline", "seed\n.csv"},
		{"nul", "seed\x00.csv"},
		{"too long", strings.Repeat("a", maxFilenameBytes+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, dispatcher, wfID, connID := artifactRunFixture(t)
			srv := httptest.NewServer(s.Handler())
			defer srv.Close()

			msg := postForError(t, "a file called "+strconv.Quote(tc.filename), srv.URL+"/api/workflows/"+wfID+"/run",
				runRequest(t, connID, map[string]runFile{"input-data": attachAs(tc.filename, "id,rows\n1,alpha\n")}))
			if !strings.Contains(msg, "input-data") {
				t.Errorf("the caller reads %q, which does not say which attachment to fix", msg)
			}
			if cmds := dispatcher.drain(connID); len(cmds) != 0 {
				t.Fatalf("a refused filename still dispatched %d commands", len(cmds))
			}
		})
	}

	if err := checkFilename("input-data", "seed\xff.csv"); err == nil {
		t.Error("a filename that is not valid UTF-8 was accepted; the connector refuses it and the run would 502")
	}
}

// TestTheControlLineIsC0PlusDEL pins the edge of isControlByte. The table above
// carries only 0x00 and 0x0a, both below 0x20, so it reads the same whether the
// check is C0 plus DEL, unicode.IsControl, or C0 alone.
//
// Acceptance matters too. The connector runs the same test when the command
// reaches it, so widening either side to unicode.IsControl would refuse a name
// both ends accept today, after the run had already been accepted here.
func TestTheControlLineIsC0PlusDEL(t *testing.T) {
	if err := checkFilename("input-data", "seed\x7f.csv"); err == nil {
		t.Error("DEL was accepted, and the name is the last segment of a key the user's store writes down")
	}

	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attachAs("seed\u0085.csv", "id,rows\n1,alpha\n")}),
		http.StatusOK, nil)
	if cmds := dispatcher.drain(connID); len(cmds) != 1 {
		t.Fatalf("a filename carrying U+0085 dispatched %d commands, want 1; the connector takes this name", len(cmds))
	}
}

// The older shape, the whole attachment as one base64 string, is still a request
// that runs, and reads as a file nobody named. Sent as raw JSON because no Go
// caller can build it.
func TestTheWireShapeWithoutAFilenameStillRuns(t *testing.T) {
	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	const content = "id,rows\n1,alpha\n"
	body := `{"connectorId":"` + connID + `","namespace":"argo","argoInstanceId":"inst-1",` +
		`"inputArtifacts":{"input-data":"` + base64.StdEncoding.EncodeToString([]byte(content)) + `"}}`
	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run", []byte(body), http.StatusOK, nil)

	raw, ok := submittedArtifacts(t, dispatcher, connID)["input-data"]["raw"].(map[string]any)
	if !ok || raw["data"] != content {
		t.Errorf("a request in the shipped shape submitted %+v, want the file it attached", raw)
	}
}

// Attaching a file is not a second way into a workflow. A viewer is refused, and
// the request is the one an editor dispatches with, so the refusal comes from the
// gate and not from an incomplete request.
func TestAttachingAFileDoesNotBuyARunWithoutPermission(t *testing.T) {
	body := func(connID string) []byte {
		return runRequest(t, connID, map[string]runFile{"input-data": attach("id,rows\n1,alpha\n")})
	}

	// Refused, and nothing reached the cluster.
	{
		st := store.NewMemory()
		dispatcher := NewDispatcher()
		s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher,
			Authz: checkerFor("u1", authz.RoleViewer)}
		wfID, _ := st.Create([]byte(artifactWorkflowIR), "reads-a-file", "", "u1")
		connID, _ := enrolledOwnedConnector(t, st, "u1")

		w := httptest.NewRecorder()
		r := reqAs(http.MethodPost, string(body(connID)), "u1")
		r.SetPathValue("id", wfID)
		s.runWorkflow(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("a viewer attaching a file got %d, want 403: %s", w.Code, w.Body.String())
		}
		if cmds := dispatcher.drain(connID); len(cmds) != 0 {
			t.Fatalf("a refused caller still put %d commands on the cluster's queue", len(cmds))
		}
	}

	// The same request from an editor goes out, so the refusal above is real.
	{
		st := store.NewMemory()
		dispatcher := NewDispatcher()
		s := &Server{Store: st, Connectors: st, Runs: st, Dispatcher: dispatcher,
			Authz: checkerFor("u1", authz.RoleEditor)}
		wfID, _ := st.Create([]byte(artifactWorkflowIR), "reads-a-file", "", "u1")
		connID, _ := enrolledOwnedConnector(t, st, "u1")

		w := httptest.NewRecorder()
		r := reqAs(http.MethodPost, string(body(connID)), "u1")
		r.SetPathValue("id", wfID)
		s.runWorkflow(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("an editor sending the identical request got %d, want 200: %s", w.Code, w.Body.String())
		}
		if cmds := dispatcher.drain(connID); len(cmds) != 1 {
			t.Fatalf("the permitted run dispatched %d commands, want 1; the refusal above proves nothing unless this one goes out", len(cmds))
		}
	}
}

// postForError posts and returns the 400's message. what names what was sent, so
// an accepted upload reads as the thing that should have been refused, not as a
// status code.
func postForError(t *testing.T, what, url string, body []byte) string {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("%s was answered %d, want 400: %s", what, resp.StatusCode, readErrBody(t, resp))
	}
	return readErrBody(t, resp)
}

// readErrBody pulls the message out of the JSON error envelope, falling back to the
// body verbatim: an upload that was accepted has no envelope, and the run id it
// came back with is what the failure should show.
func readErrBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
	}
	var env struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &env) == nil && env.Error != "" {
		return env.Error
	}
	return string(raw)
}

// Argo resolves no {{workflow.artifacts.X}} tag: a workflow that reads one is
// accepted at creation, then fails in the controller before any step runs with
// "failed to resolve {{workflow.artifacts.X}}". Argo binds spec.arguments.artifacts
// to the entrypoint template's inputs by name, so a task reads
// {{inputs.artifacts.X}} and the entrypoint declares X. The canvas authors the
// first form, so the manifest that is sent has to be the second.
func TestAttachedFileIsReadFromTheEntrypointInputs(t *testing.T) {
	s, _, dispatcher, wfID, connID := artifactRunFixture(t)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()

	postJSON(t, srv.URL+"/api/workflows/"+wfID+"/run",
		runRequest(t, connID, map[string]runFile{"input-data": attach("a,b\n")}),
		http.StatusOK, nil)

	cmds := dispatcher.drain(connID)
	if len(cmds) != 1 || cmds[0].GetSubmitWorkflow() == nil {
		t.Fatalf("dispatch = %d commands, want 1 SubmitWorkflow", len(cmds))
	}
	manifest := cmds[0].GetSubmitWorkflow().GetManifestYaml()
	if strings.Contains(string(manifest), "workflow.artifacts") {
		t.Errorf("the manifest reads {{workflow.artifacts.*}}, which Argo cannot resolve:\n%s", manifest)
	}
	var doc struct {
		Spec struct {
			Entrypoint string `json:"entrypoint"`
			Templates  []struct {
				Name   string `json:"name"`
				Inputs struct {
					Artifacts []struct {
						Name string `json:"name"`
					} `json:"artifacts"`
				} `json:"inputs"`
				DAG struct {
					Tasks []struct {
						Arguments struct {
							Artifacts []struct {
								From string `json:"from"`
							} `json:"artifacts"`
						} `json:"arguments"`
					} `json:"tasks"`
				} `json:"dag"`
			} `json:"templates"`
		} `json:"spec"`
	}
	if err := yaml.Unmarshal(manifest, &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, tmpl := range doc.Spec.Templates {
		if tmpl.Name != doc.Spec.Entrypoint {
			continue
		}
		if len(tmpl.Inputs.Artifacts) != 1 || tmpl.Inputs.Artifacts[0].Name != "input-data" {
			t.Errorf("the entrypoint declares inputs %+v, want input-data", tmpl.Inputs.Artifacts)
		}
		if len(tmpl.DAG.Tasks) != 1 || len(tmpl.DAG.Tasks[0].Arguments.Artifacts) != 1 ||
			tmpl.DAG.Tasks[0].Arguments.Artifacts[0].From != "{{inputs.artifacts.input-data}}" {
			t.Errorf("the task reads %+v, want {{inputs.artifacts.input-data}}", tmpl.DAG.Tasks)
		}
		return
	}
	t.Fatalf("no entrypoint template in:\n%s", manifest)
}
