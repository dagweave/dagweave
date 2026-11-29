package compiler

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/ir"
)

// A single-choice param keeps its enum for Argo to check. A multi-choice one has a
// JSON array default, which Argo would refuse as not one of the values, so it goes
// without.
func TestMultiChoiceParamSendsNoEnum(t *testing.T) {
	env, regions := "dev", `["eu"]`
	src := ir.Workflow{
		Name:  "regional-export",
		Nodes: []ir.Node{{ID: "show", TypeID: "container", Config: json.RawMessage(`{"image":"alpine","command":["true"]}`)}},
		Edges: []ir.Edge{},
		Params: []ir.Param{
			{Name: "env", Value: &env, Enum: []string{"dev", "staging", "prod"}},
			{Name: "regions", Value: &regions, Enum: []string{"eu", "us", "apac"}},
		},
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatal(err)
	}
	out, err := Compile(raw)
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	s := string(out)
	if !strings.Contains(s, "staging") {
		t.Fatalf("the single-choice enum went missing:\n%s", s)
	}
	if strings.Contains(s, "apac") {
		t.Fatalf("the multi-choice param kept its enum:\n%s", s)
	}
}
