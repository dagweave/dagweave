package decompiler

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
)

// catalogRefIR is a workflow with a single catalog-ref node targeting an external
// WorkflowTemplate "slack-notify" (entrypoint "main") with two literal params.
const catalogRefIR = `{"workflowId":"w","name":"catalog-wf","nodes":[
	{"id":"notify","typeId":"catalog-ref","config":{"wftName":"slack-notify","template":"main","params":{"channel":"#ops","message":"deploy done"}},"position":{"x":0,"y":0}}
],"edges":[]}`

// TestCatalogRefCompilesToTemplateRef: a catalog-ref node compiles to an Argo DAG
// task carrying a templateRef{Name,Template} to the foreign WFT (not a local
// Template) plus its params as arguments, and emits NO leaf template of its own,
// only the synthesized DAG wrapper.
func TestCatalogRefCompilesToTemplateRef(t *testing.T) {
	out, err := compiler.Compile([]byte(catalogRefIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	var wft wfv1.WorkflowTemplate
	if err := yaml.Unmarshal(out, &wft); err != nil {
		t.Fatalf("parse: %v", err)
	}
	// Only the synthesized DAG, no spurious child template for the catalog-ref node.
	if got, want := len(wft.Spec.Templates), 1; got != want {
		t.Fatalf("templates = %d, want %d (no child for catalog-ref):\n%s", got, want, out)
	}
	dag := wft.Spec.Templates[0].DAG
	if dag == nil || len(dag.Tasks) != 1 {
		t.Fatalf("want one DAG task, got template %+v", wft.Spec.Templates[0])
	}
	task := dag.Tasks[0]
	if task.Template != "" {
		t.Errorf("task.Template = %q, want empty (references a templateRef)", task.Template)
	}
	if task.TemplateRef == nil || task.TemplateRef.Name != "slack-notify" || task.TemplateRef.Template != "main" {
		t.Fatalf("task.TemplateRef = %+v, want {Name:slack-notify, Template:main}", task.TemplateRef)
	}
	args := map[string]string{}
	for _, p := range task.Arguments.Parameters {
		if p.Value != nil {
			args[p.Name] = p.Value.String()
		}
	}
	if args["channel"] != "#ops" || args["message"] != "deploy done" {
		t.Errorf("arguments = %v, want channel=#ops message=deploy done", args)
	}
}

// TestDecompileForeignTemplateRefBecomesCatalogRef: an Argo DAG task that
// references a foreign WorkflowTemplate via templateRef decompiles to a catalog-ref
// node whose Config carries the WFT name, entrypoint template and params, rather
// than a raw-template passthrough that would drop the templateRef.
func TestDecompileForeignTemplateRefBecomesCatalogRef(t *testing.T) {
	y := `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: catalog-wf
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: notify
        templateRef:
          name: slack-notify
          template: main
        arguments:
          parameters:
          - name: channel
            value: "#ops"
          - name: message
            value: deploy done
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 {
		t.Fatalf("nodes = %d, want 1", len(wf.Nodes))
	}
	n := wf.Nodes[0]
	if n.TypeID != registry.CatalogRefTypeID {
		t.Fatalf("node typeId = %q, want %q", n.TypeID, registry.CatalogRefTypeID)
	}
	var cfg ir.CatalogRefConfig
	if err := json.Unmarshal(n.Config, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if cfg.WFTName != "slack-notify" || cfg.Template != "main" {
		t.Errorf("config = %+v, want wftName=slack-notify template=main", cfg)
	}
	if cfg.Params["channel"] != "#ops" || cfg.Params["message"] != "deploy done" {
		t.Errorf("params = %v, want channel=#ops message=deploy done", cfg.Params)
	}
}

// TestCatalogRefRoundTrip: IR -> Argo -> IR preserves the catalog-ref node and its
// params, and recompiling the decompiled IR reproduces the same Argo YAML.
func TestCatalogRefRoundTrip(t *testing.T) {
	argo, err := compiler.Compile([]byte(catalogRefIR))
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	wf, err := Decompile(argo)
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].TypeID != registry.CatalogRefTypeID {
		t.Fatalf("nodes = %+v, want one catalog-ref node", wf.Nodes)
	}
	var cfg ir.CatalogRefConfig
	if err := json.Unmarshal(wf.Nodes[0].Config, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if cfg.WFTName != "slack-notify" || cfg.Template != "main" {
		t.Errorf("config = %+v, want wftName=slack-notify template=main", cfg)
	}
	if cfg.Params["channel"] != "#ops" || cfg.Params["message"] != "deploy done" {
		t.Errorf("params = %v, want channel=#ops message=deploy done", cfg.Params)
	}

	raw2, err := json.Marshal(wf)
	if err != nil {
		t.Fatal(err)
	}
	argo2, err := compiler.Compile(raw2)
	if err != nil {
		t.Fatalf("recompile: %v", err)
	}
	if string(argo2) != string(argo) {
		t.Errorf("round-trip not stable:\n--- first ---\n%s\n--- second ---\n%s", argo, argo2)
	}
}

// decompileTemplateRefConfig decompiles a single-task DAG whose task references the
// given WFT name via templateRef, and returns the resulting catalog-ref config.
func decompileTemplateRefConfig(t *testing.T, wftName string) ir.CatalogRefConfig {
	t.Helper()
	y := `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: catalog-wf
spec:
  entrypoint: main
  templates:
  - name: main
    dag:
      tasks:
      - name: notify
        templateRef:
          name: ` + wftName + `
          template: main
`
	wf, err := Decompile([]byte(y))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].TypeID != registry.CatalogRefTypeID {
		t.Fatalf("nodes = %+v, want one catalog-ref node", wf.Nodes)
	}
	var cfg ir.CatalogRefConfig
	if err := json.Unmarshal(wf.Nodes[0].Config, &cfg); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	return cfg
}

// TestDecompileRecoversCatalogItemID: a templateRef whose name is a minted base-vN
// for an embedded catalog item (slack-post-message-v1) recovers ItemID and the
// catalog item's current Semver, so the imported node shows the catalog label and
// can re-resolve.
func TestDecompileRecoversCatalogItemID(t *testing.T) {
	cfg := decompileTemplateRefConfig(t, "slack-post-message-v1")
	if cfg.WFTName != "slack-post-message-v1" {
		t.Errorf("wftName = %q, want slack-post-message-v1", cfg.WFTName)
	}
	if cfg.ItemID != "slack-post-message" {
		t.Errorf("itemId = %q, want slack-post-message", cfg.ItemID)
	}
	// Semver is best-effort: the matched catalog item's current version, not the vN.
	// Read it from the bundle rather than pinning a literal that a catalog bump moves.
	var want string
	for _, item := range catalog.List() {
		if item.ID == "slack-post-message" {
			want = item.Version
		}
	}
	if want == "" {
		t.Fatal("slack-post-message not in the embedded catalog")
	}
	if cfg.Semver != want {
		t.Errorf("semver = %q, want %q (catalog item version)", cfg.Semver, want)
	}
}

// TestDecompileNonCatalogTemplateRefKeepsItemIDEmpty: a templateRef whose base does
// not match any catalog item id decompiles as a plain wftName reference, ItemID
// and Semver stay empty (current behavior for user WFTs / foreign refs).
func TestDecompileNonCatalogTemplateRefKeepsItemIDEmpty(t *testing.T) {
	cfg := decompileTemplateRefConfig(t, "some-user-wft-v2")
	if cfg.WFTName != "some-user-wft-v2" {
		t.Errorf("wftName = %q, want some-user-wft-v2", cfg.WFTName)
	}
	if cfg.ItemID != "" || cfg.Semver != "" {
		t.Errorf("itemId/semver = %q/%q, want both empty", cfg.ItemID, cfg.Semver)
	}
}
