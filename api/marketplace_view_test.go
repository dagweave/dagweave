package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/store"
)

// A team member can look inside a listing before installing it; someone outside
// the team gets the 404 install would give. The publishing team sees the listing
// marked as its own.
func TestMarketplaceListingCanBeViewed(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)
	name := publishAs(t, s, "alice", "acme", "packer", store.VisibilityMarketplace)

	view := func(uid, team string) (int, listingBody) {
		w := httptest.NewRecorder()
		r := reqAsTeam(http.MethodGet, "", uid, team)
		r.SetPathValue("name", name)
		s.marketplaceListing(w, r)
		var out listingBody
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	code, got := view("bob", "bob")
	if code != http.StatusOK || !strings.Contains(got.Body, "kind: WorkflowTemplate") || got.Entrypoint == "" || got.Owner != "acme" || got.Own {
		t.Fatalf("bob's view = %d %+v, want the body, published by acme, not his own", code, got)
	}
	if code, _ := view("carol", "other"); code != http.StatusNotFound {
		t.Fatalf("carol's view = %d, want 404", code)
	}
	if _, own := view("alice", "acme"); !own.Own {
		t.Fatalf("acme's view of its own listing = %+v, want own", own)
	}

	w := httptest.NewRecorder()
	s.marketplaceListings(w, reqAsTeam(http.MethodGet, "", "alice", "acme"))
	var listings []listingView
	_ = json.Unmarshal(w.Body.Bytes(), &listings)
	if len(listings) != 1 || !listings[0].Own {
		t.Fatalf("acme's gallery = %+v, want its listing marked own", listings)
	}
}
