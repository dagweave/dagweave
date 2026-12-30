package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/git"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

type fakePublisher struct {
	got      git.Request
	gotFiles []git.File
	content  []byte
}

func (f *fakePublisher) Publish(_ context.Context, req git.Request, content []byte) (git.Result, error) {
	f.got = req
	f.content = content
	if len(content) == 0 {
		return git.Result{}, io.ErrUnexpectedEOF
	}
	return git.Result{URL: "https://github.com/acme/repo/pull/1"}, nil
}

func (f *fakePublisher) PublishFiles(_ context.Context, req git.Request, files []git.File) (git.Result, error) {
	f.got = req
	f.gotFiles = files
	if len(files) == 0 {
		return git.Result{}, io.ErrUnexpectedEOF
	}
	return git.Result{URL: "https://github.com/acme/repo/pull/1"}, nil
}

func TestAPI(t *testing.T) {
	pub := &fakePublisher{}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Publisher: pub}).Handler())
	defer srv.Close()

	// node-types
	var types []map[string]any
	getJSON(t, srv.URL+"/api/node-types", &types)
	if want := len(registry.NodeTypes()); len(types) != want {
		t.Fatalf("node-types = %d, want %d (every registered blueprint)", len(types), want)
	}
	// Ports must be arrays, never null: the frontend indexes them directly.
	for _, ty := range types {
		ports, _ := ty["ports"].(map[string]any)
		if ports["inputs"] == nil || ports["outputs"] == nil {
			t.Fatalf("node type %v has null ports: %v", ty["typeId"], ports)
		}
	}

	ir, err := os.ReadFile("../compiler/testdata/hello-world.ir.json")
	if err != nil {
		t.Fatal(err)
	}

	// compile
	var compiled struct {
		Yaml  string `json:"yaml"`
		Error string `json:"error"`
	}
	postJSON(t, srv.URL+"/api/compile", ir, http.StatusOK, &compiled)
	if !strings.Contains(compiled.Yaml, "kind: WorkflowTemplate") {
		t.Fatalf("compile output missing kind: %q", compiled.Yaml)
	}

	// bad compile -> 400
	postStatus(t, srv.URL+"/api/compile", []byte(`{"nonsense":true}`), http.StatusBadRequest)

	// decompile: feed the compiled YAML back and get IR with 3 nodes.
	var imported struct {
		Nodes []map[string]any `json:"nodes"`
		Edges []map[string]any `json:"edges"`
	}
	postJSON(t, srv.URL+"/api/decompile", []byte(compiled.Yaml), http.StatusOK, &imported)
	if len(imported.Nodes) != 3 {
		t.Fatalf("decompiled nodes = %d, want 3", len(imported.Nodes))
	}

	// bad decompile -> 400
	postStatus(t, srv.URL+"/api/decompile", []byte("not: [valid"), http.StatusBadRequest)

	// create + get
	var created struct {
		ID string `json:"id"`
	}
	postJSON(t, srv.URL+"/api/workflows", ir, http.StatusOK, &created)
	if created.ID == "" {
		t.Fatal("empty id")
	}
	var roundtrip map[string]any
	getJSON(t, srv.URL+"/api/workflows/"+created.ID, &roundtrip)
	if roundtrip["name"] != "hello-world" {
		t.Fatalf("roundtrip name = %v", roundtrip["name"])
	}

	// list
	var list []store.Summary
	getJSON(t, srv.URL+"/api/workflows", &list)
	if len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("list = %+v", list)
	}

	// publish
	var pubRes struct {
		URL string `json:"url"`
	}
	body := []byte(`{"repo":"acme/repo","path":"workflows/hello.yaml","branch":"main","mode":"pr","token":"ghp_x"}`)
	postJSON(t, srv.URL+"/api/workflows/"+created.ID+"/publish", body, http.StatusOK, &pubRes)
	if pubRes.URL == "" {
		t.Fatal("no publish url")
	}
	if pub.got.Repo != "acme/repo" || pub.got.Mode != git.ModePR {
		t.Fatalf("publisher got %+v", pub.got)
	}

	// decomposed publish -> the bundle lands as multiple files: the root at the
	// chosen path, each child WorkflowTemplate in the sibling "hello" folder.
	dbody := []byte(`{"repo":"acme/repo","path":"workflows/hello.yaml","branch":"main","mode":"commit","token":"ghp_x","decompose":true}`)
	postJSON(t, srv.URL+"/api/workflows/"+created.ID+"/publish", dbody, http.StatusOK, &pubRes)
	if len(pub.gotFiles) < 2 {
		t.Fatalf("decomposed publish wrote %d files, want root + >=1 child: %+v", len(pub.gotFiles), pub.gotFiles)
	}
	if pub.gotFiles[0].Path != "workflows/hello.yaml" {
		t.Fatalf("root file path = %q, want workflows/hello.yaml", pub.gotFiles[0].Path)
	}
	for _, f := range pub.gotFiles[1:] {
		if !strings.HasPrefix(f.Path, "workflows/hello/") || !strings.HasSuffix(f.Path, ".yaml") {
			t.Fatalf("child file path = %q, want workflows/hello/<name>.yaml", f.Path)
		}
	}

	// duplicate -> new id, IR copied, name suffixed " copy" in the record and the document.
	var dup struct {
		ID string `json:"id"`
	}
	postJSON(t, srv.URL+"/api/workflows/"+created.ID+"/duplicate", nil, http.StatusOK, &dup)
	if dup.ID == "" || dup.ID == created.ID {
		t.Fatalf("duplicate id = %q (source %q)", dup.ID, created.ID)
	}
	var copied map[string]any
	getJSON(t, srv.URL+"/api/workflows/"+dup.ID, &copied)
	if copied["name"] != "hello-world copy" {
		t.Fatalf("duplicate IR name = %v, want %q", copied["name"], "hello-world copy")
	}
	getJSON(t, srv.URL+"/api/workflows", &list)
	var dupName string
	for _, s := range list {
		if s.ID == dup.ID {
			dupName = s.Name
		}
	}
	if dupName != "hello-world copy" {
		t.Fatalf("duplicate record name = %q, want %q", dupName, "hello-world copy")
	}

	// duplicate of a missing source -> 404.
	postStatus(t, srv.URL+"/api/workflows/does-not-exist/duplicate", nil, http.StatusNotFound)

	// delete -> 204, then get is 404, and a repeat delete is 404.
	if code := deleteStatus(t, srv.URL+"/api/workflows/"+created.ID); code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", code)
	}
	if code := getStatus(t, srv.URL+"/api/workflows/"+created.ID); code != http.StatusNotFound {
		t.Fatalf("get after delete = %d, want 404", code)
	}
	if code := deleteStatus(t, srv.URL+"/api/workflows/"+created.ID); code != http.StatusNotFound {
		t.Fatalf("repeat delete = %d, want 404", code)
	}
}

// TestCORSAllowlistAuthOff proves the credentialed-CORS allowlist is honoured
// even when auth is off (Server.Auth is nil). An allowed Origin must be echoed
// back with credentials (never the "*" wildcard, which browsers reject on credentialed requests),
// while unlisted origins get no credentialed ACAO.
func TestCORSAllowlistAuthOff(t *testing.T) {
	h := (&Server{
		Store:          store.NewMemory(),
		Publisher:      &fakePublisher{},
		AllowedOrigins: []string{"http://localhost:5173"},
	}).Handler()

	// (a) allowed origin -> exact echo + credentials + Vary: Origin.
	req := httptest.NewRequest(http.MethodGet, "/api/node-types", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("ACAO = %q, want the exact origin echoed (not *)", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("ACAC = %q, want true", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Origin") {
		t.Fatalf("Vary = %q, want it to contain Origin", got)
	}

	// (b) non-allowed origin -> no ACAO at all (certainly not the credentialed one).
	req = httptest.NewRequest(http.MethodGet, "/api/node-types", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("ACAO = %q for unlisted origin, want empty", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("ACAC = %q for unlisted origin, want empty", got)
	}
}

// TestCORSNoAllowlistWildcard proves that with no allowlist configured the
// historical wide-open policy is preserved: "*" and no credentials, so existing
// same-origin prod deploys are unaffected.
func TestCORSNoAllowlistWildcard(t *testing.T) {
	h := (&Server{Store: store.NewMemory(), Publisher: &fakePublisher{}}).Handler()
	req := httptest.NewRequest(http.MethodGet, "/api/node-types", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
		t.Fatalf("ACAO = %q, want *", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "" {
		t.Fatalf("ACAC = %q, want empty with wildcard", got)
	}
}

func getJSON(t *testing.T, url string, v any) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s = %d", url, resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatal(err)
	}
}

func postJSON(t *testing.T, url string, body []byte, wantStatus int, v any) {
	t.Helper()
	resp, err := http.Post(url, "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != wantStatus {
		out, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST %s = %d, want %d: %s", url, resp.StatusCode, wantStatus, out)
	}
	if v != nil {
		if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
			t.Fatal(err)
		}
	}
}

func postStatus(t *testing.T, url string, body []byte, wantStatus int) {
	t.Helper()
	postJSON(t, url, body, wantStatus, nil)
}

func getStatus(t *testing.T, url string) int {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

func deleteStatus(t *testing.T, url string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}
