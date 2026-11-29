package registry

import "testing"

// TestTrustMetadataPopulated is a CI gate: every registered node type must ship
// non-empty trust metadata (Version, Description, Changelog). A new blueprint
// that forgets any of them fails the build here.
func TestTrustMetadataPopulated(t *testing.T) {
	for _, info := range NodeTypes() {
		if info.Version == "" {
			t.Errorf("node type %q has empty Version", info.TypeID)
		}
		if info.Description == "" {
			t.Errorf("node type %q has empty Description", info.TypeID)
		}
		if info.Changelog == "" {
			t.Errorf("node type %q has empty Changelog", info.TypeID)
		}
		if !info.Verified {
			t.Errorf("node type %q is not marked Verified", info.TypeID)
		}
	}
}

// TestPodBasedClassification pins which node types the Inspector may offer the
// pod-level Advanced form for. The import-only types a decompile lands on
// (container, script, resource, data, container-set-plain) have to classify like
// the palette types they mirror, or an imported workflow loses Advanced outright.
func TestPodBasedClassification(t *testing.T) {
	want := map[string]bool{
		"approval":            false, // suspend: nothing runs
		"container":           true,
		"container-set":       true,
		"container-set-plain": true,
		"data":                true,
		"git-checkout":        true,
		"git-commit-push":     true,
		"http":                false, // the executor makes the call
		"http-request":        false, // ditto
		"k8s-resource":        true,
		"plugin":              false, // the executor hosts the plugin
		"resource":            true,
		"run-container":       true,
		"run-script":          true,
		"script":              true,
	}
	for _, info := range NodeTypes() {
		w, ok := want[info.TypeID]
		if !ok {
			t.Errorf("node type %q is unclassified: add it to want", info.TypeID)
			continue
		}
		if info.PodBased != w {
			t.Errorf("node type %q PodBased = %v, want %v", info.TypeID, info.PodBased, w)
		}
	}
}

// TestResolve covers the pinning seam: empty version resolves latest, a matching
// version resolves, a mismatched version errors naming the unavailable version.
func TestResolve(t *testing.T) {
	b, err := Resolve("git-checkout", "")
	if err != nil {
		t.Fatalf("resolve latest: %v", err)
	}
	if b.TypeID() != "git-checkout" {
		t.Fatalf("resolved %q, want git-checkout", b.TypeID())
	}

	if _, err := Resolve("git-checkout", b.Version()); err != nil {
		t.Fatalf("resolve matching version: %v", err)
	}

	if _, err := Resolve("git-checkout", "9.9.9"); err == nil {
		t.Fatal("expected error resolving unavailable version, got nil")
	}

	if _, err := Resolve("no-such-type", ""); err == nil {
		t.Fatal("expected error resolving unknown type, got nil")
	}
}
