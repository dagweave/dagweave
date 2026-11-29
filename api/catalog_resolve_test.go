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

// TestResolveCatalogRefOnSave is the backend success criterion for the resolve seam:
// a workflow authored with a catalog-ref node that names a
// catalog ITEM (ItemID + Semver) is, at save time, resolved to the owner's minted
// base-vN templateRef. It asserts the persisted node carries the base-vN name + the
// WFT entrypoint, the owner's registry holds that vetted WFT, the resolved workflow
// compiles to a DAG task templateRef pointing at the base-vN, and re-saving dedups
// (no v2).
func TestResolveCatalogRefOnSave(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	// A catalog-ref node authored from the "slack-post-message" catalog item: only
	// the authored identity is set (ItemID + Semver + Params); WFTName is empty until
	// the server resolves it.
	authoredSemver := catalogVersionT(t, "slack-post-message")
	authoredCfg := ir.CatalogRefConfig{
		ItemID:  "slack-post-message",
		Semver:  authoredSemver,
		Params:  map[string]string{"channel": "#general", "message": "hi"},
		Outputs: json.RawMessage(`{"parameters":[{"name":"ts"}]}`),
	}
	cfgRaw, err := json.Marshal(authoredCfg)
	if err != nil {
		t.Fatal(err)
	}
	wf := ir.Workflow{
		Name: "catalog-resolve-test",
		Nodes: []ir.Node{
			{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfgRaw},
		},
		Edges: []ir.Edge{},
	}
	body, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}

	// Save (POST /api/workflows) runs the resolve seam before persisting.
	id := createWorkflowT(t, srv.URL, body)

	// (a) The persisted node now carries the resolved base-vN name + entrypoint, with
	// the authored identity and params preserved.
	persisted := getWorkflowT(t, srv.URL, id)
	cfg := catalogCfgOf(t, persisted)
	const wantName = "slack-post-message-v1"
	if cfg.WFTName != wantName {
		t.Errorf("resolved WFTName = %q, want %q", cfg.WFTName, wantName)
	}
	if cfg.Template != "post" {
		t.Errorf("resolved Template = %q, want %q", cfg.Template, "post")
	}
	if cfg.ItemID != "slack-post-message" || cfg.Semver != authoredSemver {
		t.Errorf("authored identity not preserved: itemId=%q semver=%q", cfg.ItemID, cfg.Semver)
	}
	if cfg.Params["channel"] != "#general" || cfg.Params["message"] != "hi" {
		t.Errorf("params not preserved: %+v", cfg.Params)
	}
	if string(cfg.Outputs) != `{"parameters":[{"name":"ts"}]}` {
		t.Errorf("outputs not preserved: %s", cfg.Outputs)
	}

	// (b) The owner's registry holds the WFT under base-vN and it is vetted.
	if _, err := mem.GetTemplate(store.GlobalOwner, wantName); err != nil {
		t.Errorf("GetTemplate(%q): %v", wantName, err)
	}
	vetted, err := mem.TemplateVetted(store.GlobalOwner, wantName)
	if err != nil {
		t.Fatal(err)
	}
	if !vetted {
		t.Errorf("minted catalog WFT %q not vetted", wantName)
	}

	// (c) Compiling the resolved workflow emits a DAG task templateRef -> base-vN.
	compiled, err := compiler.Compile(persisted)
	if err != nil {
		t.Fatalf("compile resolved workflow: %v", err)
	}
	refs := referencedTemplateNames(compiled)
	if len(refs) != 1 || refs[0] != wantName {
		t.Errorf("compiled templateRefs = %v, want [%q]", refs, wantName)
	}

	// (d) Re-saving the resolved workflow is idempotent: ResolveOrMint dedups on the
	// content hash, so no v2 is minted.
	updateWorkflowT(t, srv.URL, id, persisted)
	versions, err := mem.ListVersions(store.GlobalOwner, "slack-post-message")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 1 {
		t.Fatalf("re-save minted %d versions, want 1 (dedup): %+v", len(versions), versions)
	}
	if versions[0].Name != wantName {
		t.Errorf("version name = %q, want %q", versions[0].Name, wantName)
	}
}

func createWorkflowT(t *testing.T, base string, body []byte) string {
	t.Helper()
	resp, err := http.Post(base+"/api/workflows", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("POST /api/workflows: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("POST /api/workflows: status %d: %s", resp.StatusCode, b)
	}
	var out struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode create: %v", err)
	}
	return out.ID
}

func getWorkflowT(t *testing.T, base, id string) []byte {
	t.Helper()
	resp, err := http.Get(base + "/api/workflows/" + id)
	if err != nil {
		t.Fatalf("GET /api/workflows/%s: %v", id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workflows/%s: status %d", id, resp.StatusCode)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func updateWorkflowT(t *testing.T, base, id string, body []byte) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPut, base+"/api/workflows/"+id, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("PUT /api/workflows/%s: %v", id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("PUT /api/workflows/%s: status %d: %s", id, resp.StatusCode, b)
	}
}

func catalogCfgOf(t *testing.T, wfBody []byte) ir.CatalogRefConfig {
	t.Helper()
	var wf ir.Workflow
	if err := json.Unmarshal(wfBody, &wf); err != nil {
		t.Fatalf("unmarshal workflow: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	var cfg ir.CatalogRefConfig
	if err := json.Unmarshal(wf.Nodes[0].Config, &cfg); err != nil {
		t.Fatalf("unmarshal catalog-ref config: %v", err)
	}
	return cfg
}
