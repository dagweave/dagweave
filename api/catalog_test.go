package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/catalog"
	"github.com/dagweave/dagweave/registry"
	"github.com/dagweave/dagweave/store"
)

// catalogVersionT is the version the embedded bundle currently carries for an item.
// Tests read it instead of pinning a literal, because bumping catalog/PINNED_SHA
// moves these.
func catalogVersionT(t *testing.T, itemID string) string {
	t.Helper()
	for _, item := range catalog.List() {
		if item.ID == itemID {
			return item.Version
		}
	}
	t.Fatalf("%s not in the embedded catalog", itemID)
	return ""
}

// TestListCatalog covers GET /api/catalog: the read-only endpoint returns the
// vendored catalog items shaped as NodeTypeInfo, each marked catalog:true with the
// item id as its typeId and its config schema attached.
func TestListCatalog(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/catalog")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: got %d, want 200", resp.StatusCode)
	}

	var items []registry.NodeTypeInfo
	if err := json.NewDecoder(resp.Body).Decode(&items); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("no catalog items returned")
	}

	var slack *registry.NodeTypeInfo
	for i := range items {
		if items[i].TypeID == "slack-post-message" {
			slack = &items[i]
			break
		}
	}
	if slack == nil {
		t.Fatalf("slack-post-message not returned; got %d items", len(items))
	}
	if !slack.Catalog {
		t.Error("slack item not marked catalog:true")
	}
	if slack.Core {
		t.Error("catalog item must not be core")
	}
	if slack.Label == "" {
		t.Error("empty label")
	}
	if want := catalogVersionT(t, "slack-post-message"); slack.Version != want {
		t.Errorf("version: got %q, want %q", slack.Version, want)
	}
	if len(slack.ConfigSchema) == 0 {
		t.Error("empty configSchema")
	}
	// Ports must be arrays, never null, matching /api/node-types.
	if slack.Ports.Inputs == nil || slack.Ports.Outputs == nil {
		t.Error("ports must be non-nil arrays")
	}
	// Every item has release notes, and listCatalog must return them.
	for _, it := range items {
		if !strings.HasPrefix(it.Changelog, "## "+it.Version) {
			t.Errorf("%s changelog = %q, want it to open on its own version %s", it.TypeID, it.Changelog, it.Version)
		}
	}
}

// The picker's rows are /api/node-types plus /api/catalog, minus the palette-hidden ones the
// builder drops. No label may name two of them: a blueprint and a catalog item can share both
// id and title (Git checkout, Git Commit & Push), and nothing on either row says which one can
// be wired to the next step. Only the blueprint has ports.
func TestPickerSetHasNoDuplicateLabels(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	get := func(path string) []registry.NodeTypeInfo {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d, want 200", path, resp.StatusCode)
		}
		var out []registry.NodeTypeInfo
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if len(out) == 0 {
			t.Fatalf("GET %s returned nothing", path)
		}
		return out
	}

	// Where each pickable label came from, so a failure names both rows.
	from := map[string][]string{}
	for _, path := range []string{"/api/node-types", "/api/catalog"} {
		for _, row := range get(path) {
			if row.PaletteHidden {
				continue
			}
			from[row.Label] = append(from[row.Label], path+" "+row.TypeID)
		}
	}
	for label, origins := range from {
		if len(origins) > 1 {
			t.Errorf("the picker offers %d rows labelled %q (%v); an author cannot tell them apart", len(origins), label, origins)
		}
	}
	for _, label := range []string{"Git checkout", "Git commit & push"} {
		if len(from[label]) != 1 {
			t.Errorf("pickable rows labelled %q: %d, want exactly 1", label, len(from[label]))
		}
	}
}
