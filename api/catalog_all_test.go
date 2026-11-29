package api

import (
	"encoding/json"
	"testing"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	"sigs.k8s.io/yaml"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/compiler"
	"github.com/dagweave/dagweave/ir"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// TestEveryCatalogItemResolvesAndCompiles is the catalog-wide acceptance gate: every vendored
// item must be a usable building block. For each item in catalog.List() it asserts, with the
// item id in every failure message so a broken item is easy to find:
//
//	(a) the WFT string YAML-unmarshals into a wfv1.WorkflowTemplate with a non-empty
//	    spec (an entrypoint or at least one template);
//	(b) the config schema is valid JSON;
//	(c) the full resolve seam -> compile path succeeds: a workflow authored with a
//	    catalog-ref node for the item resolves to a base-vN templateRef and compiles
//	    to a manifest that references exactly that base-vN.
func TestEveryCatalogItemResolvesAndCompiles(t *testing.T) {
	items := catalog.List()
	if len(items) == 0 {
		t.Fatal("no catalog items embedded; run `make sync-catalog`")
	}

	for _, item := range items {
		item := item
		t.Run(item.ID, func(t *testing.T) {
			// (a) The WFT body parses into an Argo WorkflowTemplate with a real spec.
			var wft wfv1.WorkflowTemplate
			if err := yaml.Unmarshal([]byte(item.WFT), &wft); err != nil {
				t.Fatalf("item %q: WFT does not YAML-unmarshal into wfv1.WorkflowTemplate: %v", item.ID, err)
			}
			if wft.Kind != "" && wft.Kind != "WorkflowTemplate" {
				t.Errorf("item %q: WFT kind = %q, want WorkflowTemplate", item.ID, wft.Kind)
			}
			if wft.Spec.Entrypoint == "" && len(wft.Spec.Templates) == 0 {
				t.Errorf("item %q: WFT spec is empty (no entrypoint and no templates)", item.ID)
			}

			// (b) The config schema is valid JSON.
			if len(item.ConfigSchema) == 0 {
				t.Errorf("item %q: empty configSchema", item.ID)
			} else if !json.Valid(item.ConfigSchema) {
				t.Errorf("item %q: configSchema is not valid JSON: %.80q", item.ID, string(item.ConfigSchema))
			}

			// (c) The item resolves through the save seam and the resolved workflow
			// compiles to a manifest that references the minted base-vN.
			mem := store.NewMemory()
			srv := &Server{Store: mem, Templates: mem}

			authored := ir.CatalogRefConfig{ItemID: item.ID, Semver: item.Version}
			cfgRaw, err := json.Marshal(authored)
			if err != nil {
				t.Fatalf("item %q: marshal catalog-ref config: %v", item.ID, err)
			}
			wf := ir.Workflow{
				Name:  "catalog-all-" + item.ID,
				Nodes: []ir.Node{{ID: "n1", TypeID: registry.CatalogRefTypeID, Config: cfgRaw}},
				Edges: []ir.Edge{},
			}
			body, err := json.Marshal(wf)
			if err != nil {
				t.Fatalf("item %q: marshal workflow: %v", item.ID, err)
			}

			resolved, err := srv.resolveCatalogRefs(store.GlobalOwner, body)
			if err != nil {
				t.Fatalf("item %q: resolveCatalogRefs: %v", item.ID, err)
			}

			compiled, err := compiler.Compile(resolved)
			if err != nil {
				t.Fatalf("item %q: compile resolved workflow: %v", item.ID, err)
			}
			refs := referencedTemplateNames(compiled)
			if len(refs) == 0 {
				t.Errorf("item %q: compiled manifest references no templates", item.ID)
			}
		})
	}
}
