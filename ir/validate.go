package ir

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed schema.json
var schemaJSON []byte

// SchemaJSON returns the embedded IR JSON Schema. The API serves this to the web
// so the Inspector forms are driven by the same schema that validates the IR,
// one source of truth for field shape, titles and enums.
func SchemaJSON() []byte { return schemaJSON }

const schemaURL = "https://dagweave.dev/schemas/ir/workflow.json"

var (
	compiledSchema *jsonschema.Schema
	compileOnce    sync.Once
	compileErr     error
)

func schema() (*jsonschema.Schema, error) {
	compileOnce.Do(func() {
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(schemaJSON))
		if err != nil {
			compileErr = fmt.Errorf("parse embedded IR schema: %w", err)
			return
		}
		c := jsonschema.NewCompiler()
		if err := c.AddResource(schemaURL, doc); err != nil {
			compileErr = fmt.Errorf("add IR schema resource: %w", err)
			return
		}
		compiledSchema, compileErr = c.Compile(schemaURL)
	})
	return compiledSchema, compileErr
}

// Validate checks raw IR JSON against the envelope schema. It validates the
// graph shape only; per-node-type config is validated by each node's blueprint.
func Validate(raw []byte) error {
	sch, err := schema()
	if err != nil {
		return err
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("parse IR JSON: %w", err)
	}
	return sch.Validate(inst)
}

// Parse validates raw IR JSON, then decodes it into a Workflow.
func Parse(raw []byte) (*Workflow, error) {
	if err := Validate(raw); err != nil {
		return nil, err
	}
	var wf Workflow
	if err := json.Unmarshal(raw, &wf); err != nil {
		return nil, fmt.Errorf("decode IR: %w", err)
	}
	return &wf, nil
}
