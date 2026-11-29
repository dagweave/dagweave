package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// TestNodeTypesMergesRegistryVersions covers it: any node type the caller has
// minted WorkflowTemplate versions of carries them in /api/node-types, including a
// core node like run-container (which decompose versions). They ride in
// templateVersions and leave the node type's own version alone, since the two are
// different namespaces and only the node type's compiles as a pin.
func TestNodeTypesMergesRegistryVersions(t *testing.T) {
	reg := store.NewMemory()
	reg.ResolveOrMint("", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	reg.ResolveOrMint("", "run-container", "h2", json.RawMessage(`{"a":2}`), nil)

	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/node-types")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	var types []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&types); err != nil {
		t.Fatalf("decode: %v", err)
	}
	var rc *registry.NodeTypeInfo
	for i := range types {
		if types[i].TypeID == "run-container" {
			rc = &types[i]
		}
	}
	if rc == nil {
		t.Fatal("run-container not in node-types")
	}
	if !reflect.DeepEqual(rc.TemplateVersions, []int{1, 2}) {
		t.Fatalf("templateVersions: got %v, want [1 2]", rc.TemplateVersions)
	}
	builtin := builtinVersions(t, "run-container")
	if !reflect.DeepEqual(rc.Versions, builtin) || rc.Version != builtin[len(builtin)-1] {
		t.Fatalf("the node type came back at v%s %v, want the registry's own %v: a mint is not a version of the node type", rc.Version, rc.Versions, builtin)
	}
}

// TestNodeTypesAsksOnceForEveryBase is the cheap half of the measurement in
// api/nodetypes_postgres_integration_test.go, which needs a database to count
// index probes. One GET resolves every registered node type's minted versions in
// a single store call, so a caller who has minted nothing is answered nothing
// once rather than once per node type. It counts calls and checks the answer,
// because a handler that stopped asking at all would also count one.
func TestNodeTypesAsksOnceForEveryBase(t *testing.T) {
	reg := &countingTemplates{Memory: store.NewMemory()}
	reg.ResolveOrMint("", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	reg.ResolveOrMint("", "run-container", "h2", json.RawMessage(`{"a":2}`), nil)

	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/node-types")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	var types []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&types); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if reg.listVersion != 0 {
		t.Errorf("per-node-type fan-out: %d ListVersions calls, want 0", reg.listVersion)
	}
	if reg.forBases != 1 {
		t.Errorf("%d ListVersionsForBases calls, want 1 for the whole registry", reg.forBases)
	}
	if len(types) != len(registry.NodeTypes()) {
		t.Fatalf("answered %d node types, want every registered one (%d)", len(types), len(registry.NodeTypes()))
	}
	for _, ty := range types {
		if ty.TypeID != "run-container" {
			continue
		}
		if !reflect.DeepEqual(ty.TemplateVersions, []int{1, 2}) {
			t.Fatalf("run-container came back with templateVersions %v, want [1 2]: the minted versions are what the one call has to still carry", ty.TemplateVersions)
		}
	}
}

// TestListTemplates covers the workspace endpoint: GET /api/templates
// returns each base with all its versions and the ids of workflows using it.
func TestListTemplates(t *testing.T) {
	reg := store.NewMemory()
	// Two versions of run-container, one of gitcheckout, all owner "" (auth off).
	reg.ResolveOrMint("", "run-container", "h1", json.RawMessage(`{"a":1}`), nil)
	v2, _, _ := reg.ResolveOrMint("", "run-container", "h2", json.RawMessage(`{"a":2}`), nil)
	reg.ResolveOrMint("", "gitcheckout", "h3", json.RawMessage(`{"g":1}`), nil)
	// One workflow references run-container-v2.
	if err := reg.RecordRefs("wf-1", "", []string{v2}); err != nil {
		t.Fatalf("RecordRefs: %v", err)
	}

	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/templates")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out []templateEntry
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(out) != 2 {
		t.Fatalf("got %d entries, want 2 (gitcheckout, run-container)", len(out))
	}
	// Sorted by base.
	if out[0].Base != "gitcheckout" || out[1].Base != "run-container" {
		t.Fatalf("bases: got %s, %s", out[0].Base, out[1].Base)
	}
	if len(out[1].Versions) != 2 {
		t.Fatalf("run-container versions: got %d, want 2", len(out[1].Versions))
	}
	if len(out[1].UsedBy) != 1 || out[1].UsedBy[0] != "wf-1" {
		t.Fatalf("run-container usedBy: got %v, want [wf-1]", out[1].UsedBy)
	}
	if len(out[0].UsedBy) != 0 {
		t.Fatalf("gitcheckout usedBy: got %v, want empty", out[0].UsedBy)
	}
}

// countingTemplates wraps a Memory registry and counts the usage-resolution calls
// the templates handler makes, so a test can prove the listing resolves usage once
// per base (UsedByBase) rather than fanning out a UsedBy per version. All other
// TemplateStore methods are promoted from the embedded *store.Memory.
type countingTemplates struct {
	*store.Memory
	usedBy      int
	usedByBase  int
	listVersion int
	forBases    int
}

func (c *countingTemplates) ListVersions(ownerID, base string) ([]store.TemplateSummary, error) {
	c.listVersion++
	return c.Memory.ListVersions(ownerID, base)
}

func (c *countingTemplates) ListVersionsForBases(ownerID string, bases []string) ([]store.TemplateSummary, error) {
	c.forBases++
	return c.Memory.ListVersionsForBases(ownerID, bases)
}

func (c *countingTemplates) UsedBy(ownerID, wftName string) ([]string, error) {
	c.usedBy++
	return c.Memory.UsedBy(ownerID, wftName)
}

func (c *countingTemplates) UsedByBase(ownerID, base string) ([]string, error) {
	c.usedByBase++
	return c.Memory.UsedByBase(ownerID, base)
}

// TestListTemplatesNoPerVersionFanout guards against a per-version fan-out: GET /api/templates
// resolves usage once per base (not once per version), and still reports the union
// of workflows across every version of a base, so a naive "latest version only"
// shortcut that dropped older-version references would fail this test.
func TestListTemplatesNoPerVersionFanout(t *testing.T) {
	reg := &countingTemplates{Memory: store.NewMemory()}
	// base "a" has 3 versions, base "b" has 2: 5 versions across 2 bases.
	a1, _, _ := reg.ResolveOrMint("", "a", "a1", json.RawMessage(`{"x":1}`), nil)
	reg.ResolveOrMint("", "a", "a2", json.RawMessage(`{"x":2}`), nil)
	a3, _, _ := reg.ResolveOrMint("", "a", "a3", json.RawMessage(`{"x":3}`), nil)
	reg.ResolveOrMint("", "b", "b1", json.RawMessage(`{"y":1}`), nil)
	b2, _, _ := reg.ResolveOrMint("", "b", "b2", json.RawMessage(`{"y":2}`), nil)
	// wf-latest uses a's newest version; wf-old uses an older version of a.
	reg.RecordRefs("wf-latest", "", []string{a3})
	reg.RecordRefs("wf-old", "", []string{a1})
	reg.RecordRefs("wf-b", "", []string{b2})

	srv := httptest.NewServer((&Server{Store: store.NewMemory(), Templates: reg}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/templates")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	var out []templateEntry
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	// Usage resolved once per base, never per version.
	if reg.usedBy != 0 {
		t.Fatalf("per-version UsedBy fan-out: got %d UsedBy calls, want 0", reg.usedBy)
	}
	if reg.usedByBase != 2 {
		t.Fatalf("UsedByBase calls: got %d, want 2 (one per base)", reg.usedByBase)
	}

	// Cross-version union is preserved: base "a" is used by both the latest- and
	// older-version referrers.
	if len(out) != 2 || out[0].Base != "a" {
		t.Fatalf("entries: got %+v, want base a first", out)
	}
	if !reflect.DeepEqual(out[0].UsedBy, []string{"wf-latest", "wf-old"}) {
		t.Fatalf("base a usedBy: got %v, want [wf-latest wf-old]", out[0].UsedBy)
	}
}

// usesTemplate is a workflow calling wftName twice, once inside a subflow.
func usesTemplate(wftName, entry string) []byte {
	ref := `{"id":"%s","typeId":"catalog-ref","nodeVersion":"1.0.0","label":"keep","config":{"wftName":"` + wftName + `","template":"` + entry + `","params":{"who":"x"}}}`
	return []byte(`{"name":"uses-greeter","nodes":[` + fmt.Sprintf(ref, "n1") +
		`,{"id":"sf","typeId":"subflow","config":{"shell":{"name":"inner"},"kind":"dag","nodes":[` + fmt.Sprintf(ref, "n2") + `],"edges":[]}}` +
		`],"edges":[]}`)
}

// A step saved on v1 counts as a user, and Update moves it to the latest published
// version. Update must leave nodeVersion, the step type's pin, alone and move
// wftName.
func TestUpgradeWorkflow(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	v1, _ := publishTemplateT(t, srv.URL, "greeter", publishCanvasIR)
	tb := getTemplateBodyT(t, srv.URL, v1)
	id := createWorkflowT(t, srv.URL, usesTemplate(v1, tb.Entrypoint))

	var entry *templateEntry
	for _, e := range listTemplatesT(t, srv.URL) {
		if e.Base == "greeter" {
			entry = &e
		}
	}
	if entry == nil || !reflect.DeepEqual(entry.UsedBy, []string{id}) {
		t.Fatalf("after save, greeter = %+v, want it used by %s", entry, id)
	}

	// An unpublished v3 is skipped.
	changed := `{"name":"my-reusable","nodes":[{"id":"s1","typeId":"run-script","config":{"language":"bash","source":"echo bye"}}],"edges":[]}`
	v2, _ := publishTemplateT(t, srv.URL, "greeter", changed)
	v3, _ := publishTemplateT(t, srv.URL, "greeter", strings.Replace(changed, "bye", "later", 1))
	if err := mem.SetPublished(store.GlobalOwner, v3, false); err != nil {
		t.Fatal(err)
	}

	for _, e := range listTemplatesT(t, srv.URL) {
		if e.Base == "greeter" && !reflect.DeepEqual(e.Behind, []string{id}) {
			t.Fatalf("with v2 published greeter has %v behind, want %s", e.Behind, id)
		}
	}

	resp, err := http.Post(srv.URL+"/api/workflows/"+id+"/upgrade", "application/json", strings.NewReader(`{"base":"greeter"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	var res map[string]int
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("upgrade = %d %v", resp.StatusCode, err)
	}
	if res["upgraded"] != 2 {
		t.Fatalf("upgraded: got %d, want both steps", res["upgraded"])
	}

	got := getWorkflowT(t, srv.URL, id)
	var doc struct {
		Nodes []struct {
			NodeVersion string          `json:"nodeVersion"`
			Label       string          `json:"label"`
			Config      json.RawMessage `json:"config"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(got, &doc); err != nil {
		t.Fatalf("unmarshal stored: %v", err)
	}
	if doc.Nodes[0].Label != "keep" || doc.Nodes[0].NodeVersion != "1.0.0" {
		t.Fatalf("fields the upgrade does not own changed: %s", got)
	}
	var cfg ir.CatalogRefConfig
	if err := json.Unmarshal(doc.Nodes[0].Config, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.WFTName != v2 || cfg.Template != getTemplateBodyT(t, srv.URL, v2).Entrypoint || cfg.Params["who"] != "x" {
		t.Fatalf("top-level step = %+v, want %s with its params kept", cfg, v2)
	}
	if !strings.Contains(string(doc.Nodes[1].Config), `"wftName":"`+v2+`"`) {
		t.Fatalf("subflow step not moved: %s", doc.Nodes[1].Config)
	}
	if used, _ := mem.UsedBy(store.GlobalOwner, v2); !reflect.DeepEqual(used, []string{id}) {
		t.Fatalf("after upgrade %s is used by %v, want %s", v2, used, id)
	}
	for _, e := range listTemplatesT(t, srv.URL) {
		if e.Base == "greeter" && len(e.Behind) != 0 {
			t.Fatalf("after upgrade greeter still has %v behind", e.Behind)
		}
	}

	// Already on the latest, so nothing moves and the row isn't rewritten.
	before := getWorkflowT(t, srv.URL, id)
	resp2, err := http.Post(srv.URL+"/api/workflows/"+id+"/upgrade", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.NewDecoder(resp2.Body).Decode(&res)
	resp2.Body.Close()
	if res["upgraded"] != 0 || string(getWorkflowT(t, srv.URL, id)) != string(before) {
		t.Fatalf("second upgrade moved %d and changed the row", res["upgraded"])
	}
}

// Each save records which templates the workflow calls, so the count follows the canvas.
func TestSaveRecordsTemplateRefs(t *testing.T) {
	mem := store.NewMemory()
	srv := httptest.NewServer((&Server{Store: mem, Templates: mem}).Handler())
	defer srv.Close()

	v1, _ := publishTemplateT(t, srv.URL, "greeter", publishCanvasIR)
	id := createWorkflowT(t, srv.URL, usesTemplate(v1, "main"))
	if used, _ := mem.UsedByBase(store.GlobalOwner, "greeter"); !reflect.DeepEqual(used, []string{id}) {
		t.Fatalf("after create, used by %v, want %s", used, id)
	}
	updateWorkflowT(t, srv.URL, id, []byte(`{"name":"uses-greeter","nodes":[],"edges":[]}`))
	if used, _ := mem.UsedByBase(store.GlobalOwner, "greeter"); len(used) != 0 {
		t.Fatalf("after removing the step, used by %v, want nobody", used)
	}

	// A workflow that runs a template through settings.workflowTemplateRef uses it too.
	updateWorkflowT(t, srv.URL, id, []byte(`{"name":"uses-greeter","nodes":[],"edges":[],"settings":{"workflowTemplateRef":{"name":"`+v1+`"}}}`))
	if used, _ := mem.UsedByBase(store.GlobalOwner, "greeter"); !reflect.DeepEqual(used, []string{id}) {
		t.Fatalf("with a workflowTemplateRef, used by %v, want %s", used, id)
	}
}

// TestListTemplatesNoRegistry: with no TemplateStore configured the endpoint
// returns an empty list rather than erroring.
func TestListTemplatesNoRegistry(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/templates")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	var out []templateEntry
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("got %d entries, want 0", len(out))
	}
}
