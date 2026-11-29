package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// A minimal canvas IR that compiles to a WorkflowTemplate: one run-script node. The
// compiler synthesizes the entrypoint DAG wrapping it, so the published body is a
// well-formed, referenceable WFT.
const publishCanvasIR = `{
  "name": "my-reusable",
  "nodes": [
    {"id": "s1", "typeId": "run-script", "config": {"language": "bash", "source": "echo hi"}}
  ],
  "edges": []
}`

// publishTemplateT posts a canvas IR to POST /api/templates/publish and returns the
// minted name.
func publishTemplateT(t *testing.T, base, name, canvasIR string) (string, int) {
	t.Helper()
	req := map[string]any{"name": name, "ir": json.RawMessage(canvasIR)}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(base+"/api/templates/publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/templates/publish: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/templates/publish: status %d: %s", resp.StatusCode, b)
	}
	var out struct {
		Name    string `json:"name"`
		Base    string `json:"base"`
		Version int    `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	return out.Name, out.Version
}

// TestPublishTemplateMintsReferenceable is the backend success criterion for the
// publish action: publishing the current canvas under a
// chosen name mints a referenceable base-vN, GetTemplate returns its body, it is
// marked vetted (the referenceable flag), /api/templates lists it, GET
// /api/templates/{name} exposes its body + entrypoint, and re-publishing an
// unchanged canvas dedups to the same version.
func TestPublishTemplateMintsReferenceable(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	// The chosen name is sanitized to the base "my-reusable"; first mint is v1.
	name, version := publishTemplateT(t, srv.URL, "My Reusable!", publishCanvasIR)
	const wantName = "my-reusable-v1"
	if name != wantName {
		t.Errorf("minted name = %q, want %q", name, wantName)
	}
	if version != 1 {
		t.Errorf("version = %d, want 1", version)
	}

	// (a) The owner's registry holds the WFT under base-vN and it is vetted.
	body, err := mem.GetTemplate(store.GlobalOwner, wantName)
	if err != nil {
		t.Fatalf("GetTemplate(%q): %v", wantName, err)
	}
	if len(body) == 0 {
		t.Fatalf("GetTemplate(%q) returned empty body", wantName)
	}
	vetted, err := mem.TemplateVetted(store.GlobalOwner, wantName)
	if err != nil {
		t.Fatal(err)
	}
	if !vetted {
		t.Errorf("published WFT %q not marked referenceable (vetted)", wantName)
	}

	// (b) GET /api/templates lists the base with a published latest version
	// (publish sets published, not vetted).
	entries := listTemplatesT(t, srv.URL)
	var found *templateEntry
	for i := range entries {
		if entries[i].Base == "my-reusable" {
			found = &entries[i]
		}
	}
	if found == nil {
		t.Fatalf("/api/templates does not list published base %q: %+v", "my-reusable", entries)
	}
	if len(found.Versions) != 1 || !found.Versions[0].Published {
		t.Errorf("published base versions = %+v, want one published version", found.Versions)
	}

	// (c) GET /api/templates/{name} exposes the body + a non-empty entrypoint.
	tb := getTemplateBodyT(t, srv.URL, wantName)
	if tb.Body == "" {
		t.Errorf("GET /api/templates/%s: empty body", wantName)
	}
	if tb.Entrypoint == "" {
		t.Errorf("GET /api/templates/%s: empty entrypoint", wantName)
	}

	// (d) Re-publishing the same canvas dedups on content hash, so no v2.
	name2, version2 := publishTemplateT(t, srv.URL, "My Reusable!", publishCanvasIR)
	if name2 != wantName || version2 != 1 {
		t.Errorf("re-publish minted %q v%d, want %q v1 (dedup)", name2, version2, wantName)
	}
}

// Unpublishing a template clears its published flag AND its GC protection:
// a published-but-never-vetted template is GC-protected while
// published, drops out of the referenceable listing on unpublish, and loses that
// protection, which shows published (author intent) is distinct from vetted (curation)
// yet still protects from GC while set.
func TestUnpublishClearsReferenceableAndGCProtection(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	name, _ := publishTemplateT(t, srv.URL, "My Reusable!", publishCanvasIR)

	// Published (never vetted) => GC-protected.
	if protected, _ := mem.TemplateVetted(store.GlobalOwner, name); !protected {
		t.Fatal("a published template must be GC-protected")
	}

	// Unpublish via PUT /api/templates/{name}/published {"published": false}.
	req, _ := http.NewRequest(http.MethodPut,
		srv.URL+"/api/templates/"+name+"/published", bytes.NewReader([]byte(`{"published":false}`)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("unpublish = %d, want 200", res.StatusCode)
	}

	// Now unprotected and no longer referenceable in the listing.
	if protected, _ := mem.TemplateVetted(store.GlobalOwner, name); protected {
		t.Error("an unpublished (never-vetted) template must lose GC protection")
	}
	for _, e := range listTemplatesT(t, srv.URL) {
		for _, v := range e.Versions {
			if v.Name == name && v.Published {
				t.Errorf("version %q still published after unpublish", name)
			}
		}
	}
}

// TestReferenceUserTemplateCompilesToTemplateRef is the backend success criterion for
// the reference node: a workflow with a catalog-ref node whose
// wftName points DIRECTLY at a user's published WFT (no itemId) passes the resolve
// seam untouched, compiles to a DAG task templateRef targeting that base-vN, and the
// deploy path (GetTemplate) finds the body to apply, the exact mechanism the catalog
// path uses, now driven by a user WFT.
func TestReferenceUserTemplateCompilesToTemplateRef(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	// Publish a template to reference, and read its entrypoint the way the picker does.
	wftName, _ := publishTemplateT(t, srv.URL, "greeter", publishCanvasIR)
	tb := getTemplateBodyT(t, srv.URL, wftName)

	// A reference node: wftName + entrypoint set, no itemId, already resolved, so the
	// resolve seam leaves it alone.
	refCfg := ir.CatalogRefConfig{
		WFTName:  wftName,
		Template: tb.Entrypoint,
		Params:   map[string]string{},
	}
	cfgRaw, err := json.Marshal(refCfg)
	if err != nil {
		t.Fatal(err)
	}
	wf := ir.Workflow{
		Name:  "uses-greeter",
		Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfgRaw}},
		Edges: []ir.Edge{},
	}
	body, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}

	// Save runs the resolve seam; a node with no itemId must pass through unchanged.
	id := createWorkflowT(t, srv.URL, body)
	persisted := getWorkflowT(t, srv.URL, id)
	cfg := catalogCfgOf(t, persisted)
	if cfg.ItemID != "" {
		t.Errorf("resolve seam minted for a user-WFT ref (itemId=%q), want it left alone", cfg.ItemID)
	}
	if cfg.WFTName != wftName {
		t.Errorf("persisted WFTName = %q, want %q", cfg.WFTName, wftName)
	}

	// Compiling emits a DAG task templateRef -> the user's WFT.
	compiled, err := compiler.Compile(persisted)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	refs := referencedTemplateNames(compiled)
	if len(refs) != 1 || refs[0] != wftName {
		t.Errorf("compiled templateRefs = %v, want [%q]", refs, wftName)
	}

	// The deploy path (ensureTemplatesInstalled) resolves the referenced name to a
	// body via GetTemplate: the user's own published WFT.
	if _, err := mem.GetTemplate(store.GlobalOwner, wftName); err != nil {
		t.Errorf("deploy path GetTemplate(%q): %v", wftName, err)
	}
}

func listTemplatesT(t *testing.T, base string) []templateEntry {
	t.Helper()
	resp, err := http.Get(base + "/api/templates")
	if err != nil {
		t.Fatalf("GET /api/templates: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/templates: status %d", resp.StatusCode)
	}
	var out []templateEntry
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode templates: %v", err)
	}
	return out
}

func getTemplateBodyT(t *testing.T, base, name string) templateBody {
	t.Helper()
	resp, err := http.Get(base + "/api/templates/" + name)
	if err != nil {
		t.Fatalf("GET /api/templates/%s: %v", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET /api/templates/%s: status %d: %s", name, resp.StatusCode, b)
	}
	var out templateBody
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode template body: %v", err)
	}
	return out
}
