package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// setPublishedT drives PUT /api/templates/{name}/published as uid active on team.
func setPublishedT(s *Server, uid, team, name string, published bool) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]bool{"published": published})
	r := reqAsTeam(http.MethodPut, string(body), uid, team)
	r.SetPathValue("name", name)
	w := httptest.NewRecorder()
	s.setPublished(w, r)
	return w
}

// Withdrawing a template has to withdraw it from the marketplace: it leaves every
// other team's gallery and can no longer be installed by name. The assertions are
// on the install, because a template missing from the gallery and still
// installable by id is the same bug.
func TestUnpublishRemovesMarketplaceListing(t *testing.T) {
	s, mem := marketplaceServer()

	if w := publishMkt(s, "pub", "tpub", "greeter", store.VisibilityMarketplace); w.Code != http.StatusOK {
		t.Fatalf("publish: status %d: %s", w.Code, w.Body.String())
	}
	// Both installers are in the publishing team, so its listing is in their gallery.
	joinTeams(t, s, "u2", authz.RoleEditor, "tinst", "tpub")
	joinTeams(t, s, "u3", authz.RoleEditor, "tlate", "tpub")
	listed := browseMkt(t, s, "u2", "tinst")
	if len(listed) != 1 {
		t.Fatalf("listings = %+v, want the one greeter listing", listed)
	}
	name := listed[0].Name

	// An install that happened while the listing was up, before anything is withdrawn.
	w := installAs(s, name, "u2", "tinst")
	if w.Code != http.StatusOK {
		t.Fatalf("install before unpublish: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var installed struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &installed); err != nil {
		t.Fatalf("decode install: %v", err)
	}

	// The publishing team withdraws it.
	if w := setPublishedT(s, "pub", "tpub", name, false); w.Code != http.StatusOK {
		t.Fatalf("unpublish: status %d, want 200: %s", w.Code, w.Body.String())
	}

	// (a) It is gone from the gallery of a team that never installed it.
	if got := browseMkt(t, s, "u3", "tlate"); len(got) != 0 {
		t.Errorf("after unpublish the gallery still offers %+v: unpublish sets published=false and ListMarketplaceListings filters on visibility alone", got)
	}

	// (b) The install path is the one that matters: the name must stop resolving.
	if w := installAs(s, name, "u3", "tlate"); w.Code != http.StatusNotFound {
		t.Errorf("install of unpublished %q: status %d, want 404: an unpublished template is still installable by name because GetMarketplaceTemplate filters on visibility alone", name, w.Code)
	}
	if bases, _ := s.Templates.ListBasesPaged("tlate", 0, 0); len(bases) != 0 {
		t.Errorf("bases under tlate = %v, want none: the withdrawn template must not have landed in a new registry", bases)
	}

	// (c) The install that already happened is a copy, and withdrawal must not reach it.
	if body, err := mem.GetTemplate("tinst", installed.Name); err != nil || len(body) == 0 {
		t.Errorf("installed copy %q unreadable under tinst after the publisher withdrew: body=%s err=%v", installed.Name, body, err)
	}
	vs, err := mem.ListVersions("tinst", "greeter")
	if err != nil {
		t.Fatalf("ListVersions(tinst, greeter): %v", err)
	}
	stillPublished := false
	for _, v := range vs {
		if v.Name == installed.Name && v.Published {
			stillPublished = true
		}
	}
	if !stillPublished {
		t.Errorf("installed copy %q is no longer published under tinst (%+v): withdrawing a listing must not withdraw someone else's install", installed.Name, vs)
	}

	// (d) Withdrawal is reversible, so the fix has to be a filter rather than a delete.
	if w := setPublishedT(s, "pub", "tpub", name, true); w.Code != http.StatusOK {
		t.Fatalf("re-publish: status %d, want 200: %s", w.Code, w.Body.String())
	}
	got := browseMkt(t, s, "u3", "tlate")
	if len(got) != 1 || got[0].Name != name {
		t.Errorf("after re-publish the gallery shows %+v, want %q back: unpublish must not discard the chosen visibility", got, name)
	}
	if w := installAs(s, name, "u3", "tlate"); w.Code != http.StatusOK {
		t.Errorf("install after re-publish: status %d, want 200: %s", w.Code, w.Body.String())
	}
}

// The empty owner is not nobody: with auth off it is the one tenant, and it also
// owns the bundled catalog rows. Those rows are vetted and never published, so a
// marketplace read that starts requiring published must not sweep them up. They
// are private, and were never listings in the first place.
func TestUnpublishUnlistsForTheGlobalOwner(t *testing.T) {
	mem := store.NewMemory()
	s := &Server{Store: mem, Templates: mem}

	// The seed's catalog shape: global owner, vetted, private, published=false.
	catalog, _, err := mem.ResolveOrMint(store.GlobalOwner, "catalog-echo", "hash-catalog-echo-1",
		json.RawMessage(`{"kind":"WorkflowTemplate"}`), nil)
	if err != nil {
		t.Fatalf("mint the catalog row: %v", err)
	}
	if err := mem.SetVetted(store.GlobalOwner, catalog, true); err != nil {
		t.Fatalf("SetVetted: %v", err)
	}

	// With auth off ownerID is GlobalOwner, so this publishes under the empty owner.
	body, _ := json.Marshal(map[string]any{
		"name": "greeter", "ir": json.RawMessage(publishCanvasIR),
		"visibility": store.VisibilityMarketplace,
	})
	w := httptest.NewRecorder()
	s.publishTemplate(w, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("global publish: status %d: %s", w.Code, w.Body.String())
	}
	var pub struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pub); err != nil {
		t.Fatalf("decode publish: %v", err)
	}

	browse := func() []listingView {
		t.Helper()
		w := httptest.NewRecorder()
		s.marketplaceListings(w, httptest.NewRequest(http.MethodGet, "/", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("global browse: status %d: %s", w.Code, w.Body.String())
		}
		var out []listingView
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode listings: %v", err)
		}
		return out
	}

	// The empty owner sees its own listing, and the private catalog row is not in it.
	got := browse()
	if len(got) != 1 || got[0].Name != pub.Name || got[0].Owner != store.GlobalOwner {
		t.Fatalf("global gallery = %+v, want only the empty owner's %q", got, pub.Name)
	}

	// A global template can also be unpublished, by the only caller that owns it.
	r := httptest.NewRequest(http.MethodPut, "/", bytes.NewReader([]byte(`{"published":false}`)))
	r.SetPathValue("name", pub.Name)
	w = httptest.NewRecorder()
	s.setPublished(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("global unpublish: status %d, want 200: %s", w.Code, w.Body.String())
	}
	if got := browse(); len(got) != 0 {
		t.Errorf("after unpublish the global gallery still offers %+v", got)
	}

	// Requiring published costs the catalog rows nothing: they are reached through vetted.
	if vetted, err := mem.TemplateVetted(store.GlobalOwner, catalog); err != nil || !vetted {
		t.Errorf("catalog row %q lost its vetted flag (err %v)", catalog, err)
	}
}
