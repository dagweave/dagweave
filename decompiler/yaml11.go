// Rescue for scalars YAML 1.1 reads as something other than the text written.
//
// Import decodes through sigs.k8s.io/yaml, which parses with its goyaml.v2 fork.
// v2 follows YAML 1.1, so a bare `n` resolves to false and sigs coerces that into a
// string field as the text "false"; a step named n fails the decode outright. The
// same coercion respells numbers: 0x10 arrives as 16, 0755 as 493, 1.10 as 1.1. Both
// go through goyaml.v3 first and come back quoted, except under a key Argo can hold a
// real boolean or a real number in, where quoting would break a working manifest.

package decompiler

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"

	wfv1 "github.com/argoproj/argo-workflows/v4/pkg/apis/workflow/v1alpha1"
	goyaml "sigs.k8s.io/yaml/goyaml.v3"
)

// yaml11Bools are the plain scalars YAML 1.1 resolves as booleans and YAML 1.2 does not.
var yaml11Bools = map[string]bool{
	"y": true, "Y": true, "yes": true, "Yes": true, "YES": true,
	"n": true, "N": true, "no": true, "No": true, "NO": true,
	"on": true, "On": true, "ON": true, "off": true, "Off": true, "OFF": true,
}

// quoteYAML11Scalars quotes those scalars in data, or hands data back if v3 cannot read it.
func quoteYAML11Scalars(data []byte) []byte {
	var doc goyaml.Node
	if err := goyaml.Unmarshal(data, &doc); err != nil || doc.Kind == 0 {
		return data
	}
	if !quoteScalars(&doc, "") {
		return data
	}
	out, err := goyaml.Marshal(&doc)
	if err != nil {
		return data
	}
	return out
}

// quoteScalars quotes the scalars found under key; reports whether it changed anything.
func quoteScalars(n *goyaml.Node, key string) bool {
	if n.Kind == goyaml.ScalarNode {
		if n.Style != 0 || !needsQuoting(n, key) {
			return false
		}
		n.Tag = "!!str"
		n.Style = goyaml.SingleQuotedStyle
		return true
	}
	changed := false
	if n.Kind == goyaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			// A mapping key is a string in JSON whatever it looks like in YAML.
			if quoteScalars(n.Content[i], "") {
				changed = true
			}
			if quoteScalars(n.Content[i+1], n.Content[i].Value) {
				changed = true
			}
		}
		return changed
	}
	// A sequence carries its parent's key so withItems: [n, y] is still covered.
	for _, c := range n.Content {
		if quoteScalars(c, key) {
			changed = true
		}
	}
	return changed
}

// needsQuoting reports whether a plain scalar reaches a string field as different text.
func needsQuoting(n *goyaml.Node, key string) bool {
	switch n.Tag {
	case "!!str":
		return yaml11Bools[n.Value] && !boolFields()[key]
	case "!!int", "!!float":
		return respelled(n) && !numberFields()[key]
	case "!!bool":
		return n.Value != strings.ToLower(n.Value) && !boolFields()[key]
	}
	return false
}

// respelled reports whether writing the number back gives text other than what was written.
func respelled(n *goyaml.Node) bool {
	var v any
	if err := n.Decode(&v); err != nil {
		return false
	}
	switch t := v.(type) {
	case int:
		return strconv.Itoa(t) != n.Value
	case int64:
		return strconv.FormatInt(t, 10) != n.Value
	case uint64:
		return strconv.FormatUint(t, 10) != n.Value
	case float64:
		return strconv.FormatFloat(t, 'g', -1, 64) != n.Value
	}
	return false
}

var (
	scalarFieldsOnce  sync.Once
	boolFieldsCache   map[string]bool
	numberFieldsCache map[string]bool
)

// boolFields reads the boolean-holding keys off the vendored types, so no list goes stale.
func boolFields() map[string]bool {
	scalarFields()
	return boolFieldsCache
}

// numberFields does the same for the keys holding a number, which Argo has far more of.
func numberFields() map[string]bool {
	scalarFields()
	return numberFieldsCache
}

func scalarFields() {
	scalarFieldsOnce.Do(func() {
		boolFieldsCache = map[string]bool{}
		numberFieldsCache = map[string]bool{}
		seen := map[reflect.Type]bool{}
		collectScalarFields(reflect.TypeOf(wfv1.Workflow{}), seen)
		collectScalarFields(reflect.TypeOf(wfv1.CronWorkflow{}), seen)
	})
}

func collectScalarFields(t reflect.Type, seen map[reflect.Type]bool) {
	t = elemType(t)
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name := strings.Split(f.Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			switch et := elemType(f.Type); {
			case et.Kind() == reflect.Bool:
				boolFieldsCache[name] = true
			case isNumberKind(et.Kind()), decodesItself(et):
				numberFieldsCache[name] = true
			}
		}
		collectScalarFields(f.Type, seen)
	}
}

func isNumberKind(k reflect.Kind) bool {
	switch k {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

var jsonUnmarshaler = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

// decodesItself covers IntOrString and Quantity: what they take is opaque, so leave them.
func decodesItself(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && reflect.PointerTo(t).Implements(jsonUnmarshaler)
}

// elemType unwraps pointers, slices, arrays and map values down to the type held.
func elemType(t reflect.Type) reflect.Type {
	for {
		switch t.Kind() {
		case reflect.Ptr, reflect.Slice, reflect.Array, reflect.Map:
			t = t.Elem()
		default:
			return t
		}
	}
}
