package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/marketplace"
	"github.com/dagweave/dagweave/store"
)

// TestListBlueprints covers GET /api/blueprints: the public endpoint returns
// the curated blueprints, each with a category, featured ones first.
func TestListBlueprints(t *testing.T) {
	srv := httptest.NewServer((&Server{Store: store.NewMemory()}).Handler())
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/api/blueprints")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status: got %d, want 200", resp.StatusCode)
	}
	var entries []blueprintEntry
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		t.Fatalf("decode: %v", err)
	}
	// Every embedded blueprint, counted from the catalog itself so adding one needs no edit here.
	want, err := marketplace.List()
	if err != nil {
		t.Fatalf("marketplace.List: %v", err)
	}
	if len(entries) != len(want) {
		t.Fatalf("entries: got %d, want %d", len(entries), len(want))
	}
	sawFeatured := false
	for _, e := range entries {
		if e.Title == "" {
			t.Errorf("%s: empty title", e.ID)
		}
		if e.Category == "" {
			t.Errorf("%s: empty category", e.ID)
		}
		if len(e.IR) == 0 {
			t.Errorf("%s: empty IR", e.ID)
		}
		if e.Featured {
			sawFeatured = true
		}
	}
	if !sawFeatured {
		t.Error("no featured templates")
	}
	// Featured sort first.
	if !entries[0].Featured {
		t.Errorf("first entry not featured: %s", entries[0].ID)
	}
}
