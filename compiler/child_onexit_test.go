package compiler

import (
	"strings"
	"testing"
)

// A decomposed child inherits the root spec, which is right: the leaf may need the
// root's volumes, service account or pull secrets. Two fields do not belong to it.
// Arguments are excluded because they live on the referencing task. onExit is the
// same shape: every published child named the root's handler, which no child
// defines, so each one shipped a reference to a template that does not exist.
func TestDecomposedChildDropsTheRootExitHandler(t *testing.T) {
	ir := []byte(`{"name":"exits","nodes":[
	  {"id":"a","typeId":"run-container","config":{"image":"alpine:3.20","command":"echo hi"}}],
	  "edges":[],"settings":{"onExit":"cleanup"}}`)
	b, err := CompileBundle(ir, Options{Decompose: true})
	if err != nil {
		t.Fatalf("CompileBundle: %v", err)
	}
	if len(b.Children) == 0 {
		t.Fatal("no children emitted; the case proves nothing")
	}
	for _, ch := range b.Children {
		if strings.Contains(string(ch.YAML), "onExit:") {
			t.Errorf("child %s carries an onExit it cannot resolve:\n%s", ch.Name, ch.YAML)
		}
	}
}
