package compiler

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"
)

// crdFiles are the four kinds dagweave writes. Their spec schemas overlap, and a
// pair that meant two different things across them would break the keying
// accepts.go relies on, so collectSchemaEnums panics instead of merging one.
var crdFiles = []string{
	"argoproj.io_workflows.yaml",
	"argoproj.io_workflowtemplates.yaml",
	"argoproj.io_clusterworkflowtemplates.yaml",
	"argoproj.io_cronworkflows.yaml",
}

// TestCRDEnumsMatchTheCRD rebuilds crdEnums from the CRDs in the Argo module
// go.mod pins, so the list in accepts.go cannot drift from the schema the API
// server checks. An enum Argo adds fails here instead of at a submission.
func TestCRDEnumsMatchTheCRD(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/argoproj/argo-workflows/v4").Output()
	if err != nil {
		t.Fatalf("locate the pinned argo module: %v", err)
	}
	dir := filepath.Join(strings.TrimSpace(string(out)), "manifests", "base", "crds", "full")

	found := map[string][]string{}
	opaque := map[string]bool{}
	for _, name := range crdFiles {
		crd := filepath.Join(dir, name)
		data, err := os.ReadFile(crd)
		if err != nil {
			t.Fatalf("read %s: %v", crd, err)
		}
		j, err := yaml.YAMLToJSON(data)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		var doc struct {
			Spec struct {
				Versions []struct {
					Schema struct {
						OpenAPIV3Schema struct {
							Properties struct {
								Spec any `json:"spec"`
							} `json:"properties"`
						} `json:"openAPIV3Schema"`
					} `json:"schema"`
				} `json:"versions"`
			} `json:"spec"`
		}
		if err := json.Unmarshal(j, &doc); err != nil {
			t.Fatalf("read %s schema: %v", name, err)
		}
		if len(doc.Spec.Versions) == 0 {
			t.Fatalf("%s declares no versions", name)
		}
		collectSchemaEnums(doc.Spec.Versions[0].Schema.OpenAPIV3Schema.Properties.Spec, "spec", found, opaque)
	}
	if len(found) == 0 {
		t.Fatal("no enumerated fields found, so this test is checking nothing")
	}
	if got := slices.Sorted(maps.Keys(opaque)); !slices.Equal(got, crdOpaqueFields) {
		t.Errorf("the CRD leaves %v unchecked and crdOpaqueFields lists %v", got, crdOpaqueFields)
	}
	want := map[string][]string{}
	for _, e := range crdEnums {
		want[e.parent+"."+e.field] = e.allowed
	}
	for key, allowed := range found {
		got, ok := want[key]
		if !ok {
			t.Errorf("the CRD enumerates %s (%v) and crdEnums does not list it", key, allowed)
			continue
		}
		if !slices.Equal(got, allowed) {
			t.Errorf("%s: crdEnums allows %v, the CRD allows %v", key, got, allowed)
		}
	}
	for key := range want {
		if _, ok := found[key]; !ok {
			t.Errorf("crdEnums lists %s and the CRD does not enumerate it", key)
		}
	}
}

// collectSchemaEnums keys each enumerated string field by the field its object
// hangs off, the pair accepts.go matches on. Two different sets under one pair
// would break that keying, so it panics rather than overwrite. A field marked
// x-kubernetes-preserve-unknown-fields goes into opaque under the same key.
func collectSchemaEnums(node any, field string, out map[string][]string, opaque map[string]bool) {
	obj, ok := node.(map[string]any)
	if !ok {
		return
	}
	for key, child := range obj {
		switch key {
		case "properties":
			props, ok := child.(map[string]any)
			if !ok {
				continue
			}
			for name, sub := range props {
				subObj, isObj := sub.(map[string]any)
				if isObj && subObj["x-kubernetes-preserve-unknown-fields"] == true {
					opaque[field+"."+name] = true
				}
				if isObj && subObj["type"] == "string" {
					if values, isEnum := stringEnum(subObj["enum"]); isEnum {
						pair := field + "." + name
						if prev, seen := out[pair]; seen && !slices.Equal(prev, values) {
							panic(fmt.Sprintf("%s enumerates two different sets: %v and %v", pair, prev, values))
						}
						out[pair] = values
					}
				}
				collectSchemaEnums(sub, name, out, opaque)
			}
		case "items", "additionalProperties":
			collectSchemaEnums(child, field, out, opaque)
		}
	}
}

func stringEnum(node any) ([]string, bool) {
	list, ok := node.([]any)
	if !ok || len(list) == 0 {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}
