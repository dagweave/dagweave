package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

// TestMemoryMarketplaceListings covers the marketplace store methods: a WFT
// published with VisibilityMarketplace is a listing for its own team and nobody
// else's, listings collapse to the latest version per base, and a private WFT never
// surfaces.
func TestMemoryMarketplaceListings(t *testing.T) {
	m := NewMemory()

	// acme publishes greeter as two marketplace versions (v1 then v2) plus a private one.
	g1, _, err := m.ResolveOrMint("acme", "greeter", "h1", json.RawMessage(`{"g":1}`), nil)
	if err != nil {
		t.Fatalf("mint g1: %v", err)
	}
	g2, _, err := m.ResolveOrMint("acme", "greeter", "h2", json.RawMessage(`{"g":2}`), nil)
	if err != nil {
		t.Fatalf("mint g2: %v", err)
	}
	priv, _, err := m.ResolveOrMint("acme", "secret", "hp", json.RawMessage(`{"p":1}`), nil)
	if err != nil {
		t.Fatalf("mint priv: %v", err)
	}
	// other team publishes a listing too.
	o1, _, err := m.ResolveOrMint("other", "packer", "ho", json.RawMessage(`{"o":1}`), nil)
	if err != nil {
		t.Fatalf("mint o1: %v", err)
	}
	for _, n := range []struct{ owner, name, visibility string }{
		{"acme", g1, VisibilityMarketplace},
		{"acme", g2, VisibilityMarketplace},
		{"other", o1, VisibilityMarketplace},
	} {
		if err := m.SetVisibility(n.owner, n.name, n.visibility); err != nil {
			t.Fatalf("SetVisibility %s: %v", n.name, err)
		}
		// Both halves, in the order publishTemplate writes them: a listing is published.
		if err := m.SetPublished(n.owner, n.name, true); err != nil {
			t.Fatalf("SetPublished %s: %v", n.name, err)
		}
	}
	_ = priv // left private

	// acme sees its own latest greeter (v2), not its private one and not other's packer.
	listings, err := m.ListMarketplaceListings([]string{"acme"}, nil, 0, 0)
	if err != nil {
		t.Fatalf("ListMarketplaceListings: %v", err)
	}
	if len(listings) != 1 {
		t.Fatalf("acme listings = %+v, want 1 (latest per base, no private, no other team's)", listings)
	}
	if listings[0].Owner != "acme" || listings[0].Base != "greeter" || listings[0].Version != 2 || listings[0].Name != g2 {
		t.Fatalf("listing[0] = %+v, want acme greeter v2 (%s)", listings[0], g2)
	}

	// The other team sees only its own: acme's greeter is a listing inside acme.
	otherView, err := m.ListMarketplaceListings([]string{"other"}, nil, 0, 0)
	if err != nil {
		t.Fatalf("ListMarketplaceListings(other): %v", err)
	}
	if len(otherView) != 1 || otherView[0].Owner != "other" {
		t.Fatalf("other's listings = %+v, want only its own packer", otherView)
	}

	// GetMarketplaceTemplate resolves a name the viewer may see, for the install copy.
	owner, base, body, err := m.GetMarketplaceTemplate(g2, []string{"acme"}, nil)
	if err != nil {
		t.Fatalf("GetMarketplaceTemplate(%s): %v", g2, err)
	}
	if owner != "acme" || base != "greeter" || string(body) != `{"g":2}` {
		t.Fatalf("GetMarketplaceTemplate = (%q,%q,%s), want acme/greeter/{\"g\":2}", owner, base, body)
	}

	// The same name is not resolvable for another team, so install cannot reach past the scope.
	if _, _, _, err := m.GetMarketplaceTemplate(g2, []string{"other"}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMarketplaceTemplate(acme's listing, as other): want ErrNotFound, got %v", err)
	}
	// Nor is other's listing for acme.
	if _, _, _, err := m.GetMarketplaceTemplate(o1, []string{"acme"}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMarketplaceTemplate(other's listing, as acme): want ErrNotFound, got %v", err)
	}

	// A private WFT is never reachable as a listing.
	if _, _, _, err := m.GetMarketplaceTemplate(priv, []string{"acme"}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMarketplaceTemplate(private): want ErrNotFound, got %v", err)
	}
	if _, _, _, err := m.GetMarketplaceTemplate("nope-v1", []string{"acme"}, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMarketplaceTemplate(missing): want ErrNotFound, got %v", err)
	}
}

// TestMemoryListMarketplaceListingsPaged mirrors TestListRunsPaged for the gallery:
// an (owner, base)-ordered window, non-overlapping offset pages, an empty (non-nil)
// page past the end, the default page size when no limit is given, and the hard cap, so the
// listing is always bounded.
func TestMemoryListMarketplaceListingsPaged(t *testing.T) {
	publish := func(m *Memory, owner, base string) {
		name, _, err := m.ResolveOrMint(owner, base, base+"-h", json.RawMessage(`{"b":1}`), nil)
		if err != nil {
			t.Fatalf("mint %s/%s: %v", owner, base, err)
		}
		if err := m.SetVisibility(owner, name, VisibilityMarketplace); err != nil {
			t.Fatalf("SetVisibility %s: %v", name, err)
		}
		// Both halves, in the order publishTemplate writes them: a listing is published.
		if err := m.SetPublished(owner, name, true); err != nil {
			t.Fatalf("SetPublished %s: %v", name, err)
		}
	}

	m := NewMemory()
	// Six listings under one owner, sortable by base: b0..b5.
	for i := 0; i < 6; i++ {
		publish(m, "acme", fmt.Sprintf("b%d", i))
	}

	page1, err := m.ListMarketplaceListings([]string{"acme"}, nil, 2, 0)
	if err != nil {
		t.Fatalf("ListMarketplaceListings: %v", err)
	}
	if len(page1) != 2 || page1[0].Base != "b0" || page1[1].Base != "b1" {
		t.Fatalf("page1 = %+v, want b0,b1", page1)
	}
	page2, _ := m.ListMarketplaceListings([]string{"acme"}, nil, 2, 2)
	page3, _ := m.ListMarketplaceListings([]string{"acme"}, nil, 2, 4)
	if len(page2) != 2 || len(page3) != 2 {
		t.Fatalf("window sizes: page2=%d page3=%d, want 2 and 2", len(page2), len(page3))
	}
	seen := map[string]bool{}
	for _, l := range append(append(append([]MarketplaceListing{}, page1...), page2...), page3...) {
		seen[l.Base] = true
	}
	if len(seen) != 6 {
		t.Fatalf("pages overlap or miss rows: %d unique of 6", len(seen))
	}

	// Offset past the end is an empty, non-nil page.
	past, _ := m.ListMarketplaceListings([]string{"acme"}, nil, 2, 99)
	if past == nil || len(past) != 0 {
		t.Fatalf("offset past end: want empty non-nil, got %v", past)
	}

	// Default page size and cap: 600 listings, no limit -> default, a huge limit -> cap.
	big := NewMemory()
	for i := 0; i < 600; i++ {
		publish(big, "carol", fmt.Sprintf("base-%03d", i))
	}
	// Literals, because a want that reads the constant moves with a change to it.
	if def, _ := big.ListMarketplaceListings([]string{"carol"}, nil, 0, 0); len(def) != 100 {
		t.Fatalf("default page: want 100, got %d", len(def))
	}
	if capped, _ := big.ListMarketplaceListings([]string{"carol"}, nil, 1000, 0); len(capped) != 500 {
		t.Fatalf("capped page: want 500, got %d", len(capped))
	}
}
