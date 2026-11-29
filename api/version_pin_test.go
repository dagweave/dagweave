// The two things called "version" on a node type, held apart by driving both. The palette's `version`/`versions` are the node type's own, which is what a node's nodeVersion pins and the only namespace registry.Resolve accepts. `templateVersions` are the vN a registry export minted for this caller, a record of past exports that the compiler cannot resolve. Whatever the palette offers as a pin has to compile.
package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// pinnedIRFor is one run-container node pinned to version, the shape the canvas
// posts to /api/compile on every edit.
func pinnedIRFor(version string) string {
	pin := ""
	if version != "" {
		pin = fmt.Sprintf(`,"nodeVersion":%q`, version)
	}
	return fmt.Sprintf(`{"name":"pin","nodes":[{"id":"n1","typeId":"run-container","config":{"image":"alpine:3.20"}%s}],"edges":[]}`, pin)
}

// compileWithPin posts that document and returns the status and any refusal.
func compileWithPin(t *testing.T, url, version string) (int, string) {
	t.Helper()
	resp, err := http.Post(url+"/api/compile", "application/json", strings.NewReader(pinnedIRFor(version)))
	if err != nil {
		t.Fatalf("POST /api/compile: %v", err)
	}
	defer resp.Body.Close()
	var body struct {
		Error string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode the compile answer: %v", err)
	}
	return resp.StatusCode, body.Error
}

// paletteEntry drives the mounted route and returns one node type's row.
func paletteEntry(t *testing.T, srv *httptest.Server, typeID string) registry.NodeTypeInfo {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/node-types")
	if err != nil {
		t.Fatalf("GET /api/node-types: %v", err)
	}
	defer resp.Body.Close()
	var types []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&types); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, ty := range types {
		if ty.TypeID == typeID {
			return ty
		}
	}
	t.Fatalf("%s is not in the palette", typeID)
	return registry.NodeTypeInfo{}
}

// pinPalette is a server holding two minted versions of run-container, which is
// what a canvas has after two registry exports of different bodies.
func pinPalette(t *testing.T) *httptest.Server {
	t.Helper()
	reg := store.NewMemory()
	for i, hash := range []string{"pin-h1", "pin-h2"} {
		body, err := json.Marshal(map[string]any{"n": i})
		if err != nil {
			t.Fatalf("marshal a body: %v", err)
		}
		if _, _, err := reg.ResolveOrMint(store.GlobalOwner, "run-container", hash, body, nil); err != nil {
			t.Fatalf("mint run-container: %v", err)
		}
	}
	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	t.Cleanup(srv.Close)
	return srv
}

// TestEveryVersionThePaletteOffersCompiles takes the versions off the endpoint the Inspector reads and pins a node to each of them, so a palette that names a version the compiler refuses fails here instead of in a saved workflow.
func TestEveryVersionThePaletteOffersCompiles(t *testing.T) {
	srv := pinPalette(t)
	rc := paletteEntry(t, srv, "run-container")

	for _, v := range append([]string{rc.Version}, rc.Versions...) {
		code, msg := compileWithPin(t, srv.URL, v)
		if code != http.StatusOK {
			t.Errorf("the palette offers run-container at %q and compiling a node pinned to it answered %d: %s", v, code, msg)
		}
	}
}

// TestMintedTemplateVersionsAreNotOfferedAsPins covers the other half. Two exports leave run-container with templateVersions [1 2], and neither number resolves: a minted vN is a WorkflowTemplate this caller published, not a version of the node type. The palette carries them somewhere a pin cannot reach, and the refusal below shows why that separation matters.
func TestMintedTemplateVersionsAreNotOfferedAsPins(t *testing.T) {
	srv := pinPalette(t)
	rc := paletteEntry(t, srv, "run-container")

	if len(rc.TemplateVersions) != 2 {
		t.Fatalf("run-container came back with templateVersions %v, want the two minted: the merge is what this test is about", rc.TemplateVersions)
	}
	for _, n := range rc.TemplateVersions {
		minted := fmt.Sprint(n)
		if minted == rc.Version {
			t.Errorf("the palette offers minted WorkflowTemplate version %s as the node type version, which is the collision itself", minted)
		}
		code, _ := compileWithPin(t, srv.URL, minted)
		if code != http.StatusBadRequest {
			t.Errorf("a node pinned to minted version %s answered %d, want 400: if the compiler learned this namespace, the picker can offer it again", minted, code)
		}
	}
}
