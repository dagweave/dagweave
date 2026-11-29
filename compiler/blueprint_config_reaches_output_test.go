package compiler

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every shipped blueprint compiled, asserting each typed node's config reaches the
// manifest. The upstream corpus cannot test this: most of it decompiles to
// raw-template nodes, which pass their YAML through verbatim, so the images survive
// whatever the compiler does with a typed container. Blueprints are built from
// run-container and friends, so a dropped image shows up here.
func TestBlueprintConfigReachesTheManifest(t *testing.T) {
	dir := "../marketplace/catalog"
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	checked, missing := 0, 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var bp struct {
			Nodes []struct {
				TypeID string         `json:"typeId"`
				Config map[string]any `json:"config"`
			} `json:"nodes"`
		}
		if json.Unmarshal(raw, &bp) != nil {
			continue
		}
		out, err := Compile(raw)
		if err != nil {
			continue // a blueprint the compiler refuses is a different question
		}
		checked++
		got := string(out)
		for _, n := range bp.Nodes {
			// image and command ride out as arguments; args and env are baked into the
			// template body and read back off it. Both land in the manifest, so looking for
			// the literal covers either route.
			// Which config keys a node type puts on the wire. All of these ride out as
			// arguments, so the literal has to appear somewhere in the manifest.
			keys := []string{"image", "command"}
			switch n.TypeID {
			case "git-checkout":
				keys = []string{"repoUrl", "revision"}
			case "git-commit-push":
				// A commit that lands with an empty message or somebody else's name is
				// wrong in a way nothing reports. gitSecret is left out: it names a secret,
				// and a failure here prints whatever it is given.
				keys = []string{"commitMessage", "authorName", "authorEmail", "branch"}
			}
			for _, key := range keys {
				v, ok := n.Config[key].(string)
				if !ok || v == "" || strings.Contains(v, "{{") {
					continue
				}
				if !strings.Contains(got, v) {
					t.Errorf("%s: node %s declares %s %q, absent from the manifest", e.Name(), n.TypeID, key, v)
					missing++
				}
			}
		}
	}
	t.Logf("compiled %d blueprints, %d declared images missing", checked, missing)
	if checked < 30 {
		t.Fatalf("only %d blueprints compiled; proves nothing", checked)
	}
}
