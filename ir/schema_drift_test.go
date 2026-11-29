package ir

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// TestSchemaMatchesGoTypes guards the one real drift surface: the Go IR structs
// and their hand-authored counterparts in schema.json are two representations of
// the same shape (settings, nodeAdvanced, ...). The Inspector forms are driven
// by the served schema, so a field added to a Go struct but not the schema (or
// vice versa) would silently be un-editable / un-validated. This asserts the two
// stay in lockstep: for each pair, the struct's json field names must equal the
// schema $def's property names exactly.
func TestSchemaMatchesGoTypes(t *testing.T) {
	var doc struct {
		Defs map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schemaJSON, &doc); err != nil {
		t.Fatalf("parse schema.json: %v", err)
	}

	cases := []struct {
		def string
		typ reflect.Type
	}{
		{"settings", reflect.TypeOf(Settings{})},
		{"podGC", reflect.TypeOf(PodGC{})},
		{"artifactRepositoryRef", reflect.TypeOf(ArtifactRepositoryRef{})},
		{"hook", reflect.TypeOf(Hook{})},
		{"dnsConfig", reflect.TypeOf(DNSConfig{})},
		{"podDisruptionBudget", reflect.TypeOf(PodDisruptionBudget{})},
		{"podMeta", reflect.TypeOf(PodMeta{})},
		{"workflowMeta", reflect.TypeOf(WorkflowMeta{})},
		{"volume", reflect.TypeOf(Volume{})},
		{"volumeClaimTemplate", reflect.TypeOf(VolumeClaimTemplate{})},
		{"volumeMount", reflect.TypeOf(VolumeMount{})},
		{"nodeAdvanced", reflect.TypeOf(NodeAdvanced{})},
		{"resources", reflect.TypeOf(Resources{})},
		{"podResources", reflect.TypeOf(Resources{})},
		{"resourceClaim", reflect.TypeOf(ResourceClaim{})},
		{"envVar", reflect.TypeOf(EnvVar{})},
		{"envFrom", reflect.TypeOf(EnvFromRef{})},
		{"semaphore", reflect.TypeOf(Semaphore{})},
		{"mutex", reflect.TypeOf(Mutex{})},
		{"synchronization", reflect.TypeOf(Synchronization{})},
		{"workflowTemplateRef", reflect.TypeOf(WorkflowTemplateRef{})},
		{"cron", reflect.TypeOf(CronConfig{})},
	}

	for _, c := range cases {
		def, ok := doc.Defs[c.def]
		if !ok {
			t.Errorf("schema.json missing $defs/%s", c.def)
			continue
		}
		goFields := jsonFieldNames(c.typ)
		for name := range goFields {
			if _, ok := def.Properties[name]; !ok {
				t.Errorf("%s.%s exists in Go but not in schema.json $defs/%s", c.typ.Name(), name, c.def)
			}
		}
		for name := range def.Properties {
			if _, ok := goFields[name]; !ok {
				t.Errorf("schema.json $defs/%s.%s has no field on Go %s", c.def, name, c.typ.Name())
			}
		}
	}
}

// jsonFieldNames returns the set of json field names for a struct, honouring the
// json tag and skipping "-" and embedded/unexported fields.
func jsonFieldNames(t reflect.Type) map[string]struct{} {
	out := map[string]struct{}{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" { // unexported
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name := strings.SplitN(tag, ",", 2)[0]
		if name == "" {
			name = f.Name
		}
		out[name] = struct{}{}
	}
	return out
}
