package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// manifest is a minimal container-leaf WorkflowTemplate that decompiles to a
// one-node workflow named name.
func manifest(name string) string {
	return `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: ` + name + `
spec:
  entrypoint: main
  templates:
    - name: main
      container:
        image: alpine:3.20
        command: [echo]
        args: ["hi"]
`
}

func decodeBulk(t *testing.T, w *httptest.ResponseRecorder) importBulkResponse {
	t.Helper()
	var resp importBulkResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode bulk response: %v (body: %s)", err, w.Body.String())
	}
	return resp
}

// TestBulkImportMultiDoc: a multi-document paste creates one workflow per
// manifest, and each lands in the owner's workspace.
func TestBulkImportMultiDoc(t *testing.T) {
	s := &Server{Store: store.NewMemory()} // auth off -> no gate, GlobalOwner
	body := strings.Join([]string{manifest("bulk-a"), manifest("bulk-b")}, "\n---\n")

	w := httptest.NewRecorder()
	s.importBulk(w, httptest.NewRequest(http.MethodPost, "/api/import/bulk", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	resp := decodeBulk(t, w)
	if resp.Imported != 2 || len(resp.Results) != 2 {
		t.Fatalf("imported=%d results=%d, want 2/2: %+v", resp.Imported, len(resp.Results), resp.Results)
	}
	for _, r := range resp.Results {
		if r.Status != importImported || r.ID == "" {
			t.Fatalf("result %+v, want imported with an id", r)
		}
	}
	if got := len(mustList(t, s.Store, "")); got != 2 {
		t.Fatalf("store has %d workflows, want 2", got)
	}
}

// TestBulkImportBadManifestContinues: a single unparseable manifest is reported
// as failed but does not abort the batch; the surrounding valid manifests still
// import.
func TestBulkImportBadManifestContinues(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	body := strings.Join([]string{
		manifest("ok-1"),
		"this: is: not: a: valid: manifest: {{{",
		manifest("ok-2"),
	}, "\n---\n")

	w := httptest.NewRecorder()
	s.importBulk(w, httptest.NewRequest(http.MethodPost, "/api/import/bulk", strings.NewReader(body)))
	resp := decodeBulk(t, w)
	if resp.Imported != 2 {
		t.Fatalf("imported=%d, want 2 (bad manifest must not abort): %+v", resp.Imported, resp.Results)
	}
	var failed int
	for _, r := range resp.Results {
		if r.Status == importFailed {
			failed++
			if r.Error == "" {
				t.Fatalf("failed item has no error message: %+v", r)
			}
		}
	}
	if failed != 1 {
		t.Fatalf("failed=%d, want exactly 1", failed)
	}
}

// TestBulkImportGateStopsBatch: the onboarding verification gate applies to every
// item. An unverified user may create one workflow, so a 3-manifest import lands
// the first, blocks the second (with the gate code), and skips the third.
func TestBulkImportGateStopsBatch(t *testing.T) {
	s, _, _ := verifyServer()
	unverified := auth.User{ID: "u1", Email: "u@test", EmailVerified: false}
	body := strings.Join([]string{manifest("g-1"), manifest("g-2"), manifest("g-3")}, "\n---\n")

	w := httptest.NewRecorder()
	s.importBulk(w, reqAsUser(http.MethodPost, body, unverified))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (per-item results, not a top-level error)", w.Code)
	}
	resp := decodeBulk(t, w)
	if resp.Imported != 1 {
		t.Fatalf("imported=%d, want 1 (gate caps unverified at one): %+v", resp.Imported, resp.Results)
	}
	want := []string{importImported, importBlocked, importSkipped}
	for i, r := range resp.Results {
		if r.Status != want[i] {
			t.Fatalf("result[%d] status=%q, want %q: %+v", i, r.Status, want[i], resp.Results)
		}
	}
	if resp.Results[1].Code != verifiedGateCode {
		t.Fatalf("blocked item code=%q, want %q", resp.Results[1].Code, verifiedGateCode)
	}
	// Only the first item actually persisted.
	if got, err := s.ownedWorkflowCount("u1"); err != nil || got != 1 {
		t.Fatalf("owner has %d workflows, %v; want 1", got, err)
	}
}

// TestBulkImportRefusedDocumentContinues: a document the create path refuses is a
// fact about that document and about nothing else in the paste, so the batch reports
// it and imports the rest.
func TestBulkImportRefusedDocumentContinues(t *testing.T) {
	s := &Server{Store: store.NewMemory()}
	// Neither metadata.name nor generateName: it decompiles, and ir.Validate refuses it.
	nameless := "apiVersion: argoproj.io/v1alpha1\nkind: WorkflowTemplate\nmetadata: {}\nspec:\n  entrypoint: main\n  templates: []\n"
	body := strings.Join([]string{manifest("keep-1"), nameless, manifest("keep-2")}, "\n---\n")

	w := httptest.NewRecorder()
	s.importBulk(w, httptest.NewRequest(http.MethodPost, "/api/import/bulk", strings.NewReader(body)))
	resp := decodeBulk(t, w)

	if resp.Imported != 2 {
		t.Fatalf("imported=%d, want 2 (a refused document must not cost the batch): %+v", resp.Imported, resp.Results)
	}
	want := []string{importImported, importFailed, importImported}
	for i, r := range resp.Results {
		if r.Status != want[i] {
			t.Fatalf("result[%d] status=%q, want %q: %+v", i, r.Status, want[i], resp.Results)
		}
	}
	// Reclassifying the row must not cost the tag, or the caller cannot tell why it went.
	if resp.Results[1].Code != invalidIRCode {
		t.Fatalf("refused item code=%q, want %q: %+v", resp.Results[1].Code, invalidIRCode, resp.Results[1])
	}
	if resp.Results[1].Error == "" {
		t.Fatalf("refused item says nothing about what is wrong with it: %+v", resp.Results[1])
	}
	if got := len(mustList(t, s.Store, "")); got != 2 {
		t.Fatalf("store has %d workflows, want 2", got)
	}
}

// TestUnknownCatalogItemIsAboutOneDocument: the importers halt on perItem, so a code
// filed on the wrong side of it restores the bug above without failing anything. A
// decompiled Argo manifest never carries a catalog ref, so this is the one of the two
// document-level codes that a batch cannot reach and has to be asserted here.
func TestUnknownCatalogItemIsAboutOneDocument(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem, Templates: mem}
	cfgRaw, err := json.Marshal(ir.CatalogRefConfig{ItemID: "no-such-catalog-item", Semver: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(ir.Workflow{
		Name:  "catalog-ref",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfgRaw}},
		Edges: []ir.Edge{},
	})
	if err != nil {
		t.Fatal(err)
	}

	_, err = s.createOwnedWorkflow(httptest.NewRequest(http.MethodPost, "/api/workflows", nil), "u1", body, "catalog-ref")
	var blocked *createBlockedError
	if !errors.As(err, &blocked) {
		t.Fatalf("createOwnedWorkflow returned %v, want a *createBlockedError", err)
	}
	if blocked.code != "unknown_catalog_item" {
		t.Fatalf("code=%q, want unknown_catalog_item", blocked.code)
	}
	if !blocked.perItem {
		t.Fatal("an unresolvable catalog ref is true of one document, so it must not halt a batch")
	}
}

// TestBulkImportSkipsNonWorkflowKinds: the git-repo path guards on kind before
// decompiling, and the paste path must too, or a ConfigMap or a Deployment becomes a
// workflow row. Decompile reads the fields it recognises and ignores the rest, so
// nothing upstream of the guard rejects them.
func TestBulkImportSkipsNonWorkflowKinds(t *testing.T) {
	s := &Server{Store: store.NewMemory()} // auth off -> no gate, GlobalOwner
	configMap := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\ndata:\n  key: value\n"
	deployment := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\nspec:\n  replicas: 2\n"
	body := strings.Join([]string{configMap, manifest("real-one"), deployment}, "\n---\n")

	w := httptest.NewRecorder()
	s.importBulk(w, httptest.NewRequest(http.MethodPost, "/api/import/bulk", strings.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", w.Code)
	}
	resp := decodeBulk(t, w)
	if resp.Imported != 1 {
		t.Fatalf("imported=%d, want 1 (only the Workflow): %+v", resp.Imported, resp.Results)
	}
	want := []string{importSkipped, importImported, importSkipped}
	for i, r := range resp.Results {
		if r.Status != want[i] {
			t.Fatalf("result[%d] status=%q, want %q: %+v", i, r.Status, want[i], resp.Results)
		}
	}
	if resp.Results[1].Name != "real-one" {
		t.Fatalf("imported item is %q, want real-one", resp.Results[1].Name)
	}
}
