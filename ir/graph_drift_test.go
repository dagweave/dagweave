// The other copy of this shape. schema_drift_test.go holds schema.json against the
// Go structs; web/src/graph.ts holds a third description, hand-written because
// fetching the schema at runtime puts a network call in front of the draft restore.
// This test compares the two, so a field added to the schema cannot go uncoerced and
// a renamed one cannot be dropped on the way in.
package ir

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

const graphTS = "../web/src/graph.ts"

func TestSchemaMatchesDrawableTable(t *testing.T) {
	// A missing file fails instead of skipping, so a green run always means the two were compared.
	src, err := os.ReadFile(graphTS)
	if err != nil {
		t.Fatalf("read %s: %v", graphTS, err)
	}

	var doc struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(schemaJSON, &doc); err != nil {
		t.Fatalf("parse schema.json: %v", err)
	}

	for _, c := range []struct {
		konst string
		def   string
	}{
		{"IR_SHAPE", ""},
		{"SETTINGS_SHAPE", "settings"},
		{"NODE_SHAPE", "node"},
		{"ADVANCED_SHAPE", "nodeAdvanced"},
		{"EDGE_SHAPE", "edge"},
		{"ENDPOINT", "endpoint"},
		{"POSITION", "position"},
		{"RESOURCES", "resources"},
		{"RESOURCES", "podResources"},
		{"RESOURCE_CLAIMS", "resourceClaim"},
		{"POD_META", "podMeta"},
	} {
		name := c.def
		if name == "" {
			name = "(top level)"
		}
		t.Run(name, func(t *testing.T) {
			want := doc.Properties
			if c.def != "" {
				def, ok := doc.Defs[c.def]
				if !ok {
					t.Fatalf("schema.json has no $defs/%s", c.def)
				}
				want = def.Properties
			}
			got, err := tsShapeFields(string(src), c.konst)
			if err != nil {
				t.Fatalf("%v", err)
			}
			// A scanner that read nothing agrees with everything, which is the way this passes for the wrong reason.
			if len(got) == 0 || len(want) == 0 {
				t.Fatalf("read %d keys from %s and %d from schema %s; neither side may be empty",
					len(got), c.konst, len(want), name)
			}
			for k := range want {
				if _, ok := got[k]; !ok {
					t.Errorf("schema %s has %q and %s in %s does not, so a document carrying it reaches the canvas unchecked",
						name, k, c.konst, graphTS)
				}
			}
			for k := range got {
				if _, ok := want[k]; !ok {
					t.Errorf("%s in %s has %q and schema %s does not, so the coercion keeps a field the write path refuses",
						c.konst, graphTS, k, name)
				}
			}
		})
	}
}

// tsShapeFields returns the keys of the first `fields:` object inside `const NAME: Shape = ...`.
func tsShapeFields(src, konst string) (map[string]struct{}, error) {
	marker := "const " + konst + ": Shape = "
	i := strings.Index(src, marker)
	if i < 0 {
		return nil, fmt.Errorf("%s declares no %s, so this pairing is stale", graphTS, konst)
	}
	block, err := braceBlock(src[i+len(marker):])
	if err != nil {
		return nil, fmt.Errorf("%s: %w", konst, err)
	}
	f := strings.Index(block, "fields:")
	if f < 0 {
		return nil, fmt.Errorf("%s has no fields: object", konst)
	}
	obj, err := braceBlock(block[f+len("fields:"):])
	if err != nil {
		return nil, fmt.Errorf("%s fields: %w", konst, err)
	}
	return topLevelKeys(obj), nil
}

// braceBlock returns the first {...} in s, braces included, matched by depth.
func braceBlock(s string) (string, error) {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return "", fmt.Errorf("no object literal")
	}
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], nil
			}
		}
	}
	return "", fmt.Errorf("object literal is never closed")
}

// topLevelKeys reads the `key:` names sitting directly inside obj, skipping nested
// objects, arrays, quoted spans and line comments so only the depth-1 keys count.
func topLevelKeys(obj string) map[string]struct{} {
	out := map[string]struct{}{}
	body := obj[1 : len(obj)-1]
	depth := 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '{' || c == '[' || c == '(':
			depth++
		case c == '}' || c == ']' || c == ')':
			depth--
		case c == '"' || c == '\'' || c == '`':
			for i++; i < len(body) && body[i] != c; i++ {
				if body[i] == '\\' {
					i++
				}
			}
		case c == '/' && i+1 < len(body) && body[i+1] == '/':
			for ; i < len(body) && body[i] != '\n'; i++ {
			}
		case depth == 0 && (isIdentByte(c) && (i == 0 || !isIdentByte(body[i-1]))):
			j := i
			for j < len(body) && isIdentByte(body[j]) {
				j++
			}
			k := j
			for k < len(body) && (body[k] == ' ' || body[k] == '\n' || body[k] == '\t') {
				k++
			}
			if k < len(body) && body[k] == ':' {
				out[body[i:j]] = struct{}{}
			}
			i = j - 1
		}
	}
	return out
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
