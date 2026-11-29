package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/store"
)

// marketplaceServer wires a teams-on server over a Memory store.
func marketplaceServer() (*Server, *store.Memory) {
	mem := store.NewMemory()
	s := &Server{
		Store:        mem,
		Templates:    mem,
		TeamsEnabled: true,
	}
	return s, mem
}

// joinTeams puts uid in each team as role, which is how a listing reaches past the
// team that published it.
func joinTeams(t *testing.T, s *Server, uid string, role authz.Role, teams ...string) *auth.MemoryStore {
	t.Helper()
	if s.Auth == nil {
		s.Auth = &Auth{Store: auth.NewMemoryStore()}
	}
	as := s.Auth.Store.(*auth.MemoryStore)
	ctx := context.Background()
	for _, id := range teams {
		if err := as.CreateTeam(ctx, auth.Team{ID: id}); err != nil && !errors.Is(err, auth.ErrTeamExists) {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: id, UserID: uid, Role: role}); err != nil {
			t.Fatalf("AddMember %s/%s: %v", id, uid, err)
		}
	}
	return as
}

// publishMkt posts a publish request with the given visibility as uid active on team,
// returning the recorder.
func publishMkt(s *Server, uid, team, name, visibility string) *httptest.ResponseRecorder {
	return publishMktIR(s, uid, team, name, visibility, publishCanvasIR)
}

// publishMktIR is publishMkt over a chosen canvas, for when a second version of the
// same base needs different content to mint at all.
func publishMktIR(s *Server, uid, team, name, visibility, ir string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]any{"name": name, "ir": json.RawMessage(ir), "visibility": visibility})
	w := httptest.NewRecorder()
	s.publishTemplate(w, reqAsTeam(http.MethodPost, string(body), uid, team))
	return w
}

// browseMkt fetches the gallery as uid active on team, failing the test on a non-200.
func browseMkt(t *testing.T, s *Server, uid, team string) []listingView {
	t.Helper()
	w := httptest.NewRecorder()
	s.marketplaceListings(w, reqAsTeam(http.MethodGet, "", uid, team))
	if w.Code != http.StatusOK {
		t.Fatalf("browse as %s/%s: status %d: %s", uid, team, w.Code, w.Body.String())
	}
	var out []listingView
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode listings: %v", err)
	}
	return out
}

// TestMarketplaceListingIsTenantPrivate: a listing published at the plain
// marketplace scope goes to the publishing team only. Another team does not see it
// in the gallery and cannot resolve its name to install it.
func TestMarketplaceListingIsTenantPrivate(t *testing.T) {
	s, _ := marketplaceServer()

	if w := publishMkt(s, "u1", "tbiz", "greeter", store.VisibilityMarketplace); w.Code != http.StatusOK {
		t.Fatalf("publish: status %d: %s", w.Code, w.Body.String())
	}

	// The other tenant's gallery is empty.
	if got := browseMkt(t, s, "u2", "tother"); len(got) != 0 {
		t.Fatalf("tother sees %+v, want no listings from another tenant", got)
	}

	// The publisher still sees its own listing, so this has not just broken publishing.
	mine := browseMkt(t, s, "u1", "tbiz")
	if len(mine) != 1 || mine[0].Owner != "tbiz" || mine[0].Base != "greeter" {
		t.Fatalf("tbiz sees %+v, want its own greeter listing", mine)
	}

	// Install cannot reach it either: the name does not resolve for the other tenant.
	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"name": mine[0].Name})
	s.marketplaceInstall(w, reqAsTeam(http.MethodPost, string(body), "u2", "tother"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant install: status %d, want 404: %s", w.Code, w.Body.String())
	}
}

// Listing to every team on the deployment is not supported: asking for it by name
// is a 400, not a silent private publish.
func TestMarketplacePublishRefusesDeploymentWide(t *testing.T) {
	s, mem := marketplaceServer()

	for _, team := range []string{"tbiz", "tpro"} {
		w := publishMkt(s, "u1", team, "packer", "marketplace-deployment")
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s publish at marketplace-deployment: status %d, want 400: %s", team, w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `\"marketplace\" instead`) {
			t.Errorf("refusal %s does not say what to send instead", w.Body.String())
		}
		if bases, _ := mem.ListBasesPaged(team, 0, 0); len(bases) != 0 {
			t.Errorf("bases under %s = %v, want none; a refused publish must not mint", team, bases)
		}
	}
	if got := browseMkt(t, s, "u2", "tbiz"); len(got) != 0 {
		t.Fatalf("tbiz sees %+v after a refused publish, want nothing", got)
	}
}

// TestMarketplaceListingVisibleToPublishingTeamMembers: with a real team store, a
// member browsing under their personal team still sees their team's listing; someone
// in another team does not.
func TestMarketplaceListingVisibleToPublishingTeamMembers(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)

	publishAs(t, s, "alice", "acme", "greeter", store.VisibilityMarketplace)

	// bob is in acme, so acme's listing is his even while he works in his personal team.
	if got := browseMkt(t, s, "bob", "bob"); len(got) != 1 || got[0].Owner != "acme" {
		t.Fatalf("bob sees %+v, want acme's greeter listing", got)
	}
	if got := browseMkt(t, s, "carol", "other"); len(got) != 0 {
		t.Fatalf("carol sees %+v, want nothing from acme", got)
	}
}

// TestMarketplaceInstallCopiesIntoCaller: a team publishes a listing; a member of
// it working in a different team installs it, getting an editable, vetted,
// referenceable copy in its own registry; re-install dedups; and a team cannot
// install its own listing back into itself.
func TestMarketplaceInstallCopiesIntoCaller(t *testing.T) {
	s, mem := marketplaceServer()

	// tbiz publishes greeter -> greeter-v1, and u2 is in both teams.
	if w := publishMkt(s, "u1", "tbiz", "greeter", store.VisibilityMarketplace); w.Code != http.StatusOK {
		t.Fatalf("publish: status %d: %s", w.Code, w.Body.String())
	}
	joinTeams(t, s, "u2", authz.RoleEditor, "tbiz", "tpro")
	listings, _ := mem.ListMarketplaceListings([]string{"tpro", "tbiz"}, nil, 0, 0)
	if len(listings) != 1 {
		t.Fatalf("listings = %+v, want 1", listings)
	}
	listingName := listings[0].Name

	// A different team, tpro, installs it into its own registry.
	install := func(uid, team string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		body, _ := json.Marshal(map[string]string{"name": listingName})
		s.marketplaceInstall(w, reqAsTeam(http.MethodPost, string(body), uid, team))
		return w
	}
	w := install("u2", "tpro")
	if w.Code != http.StatusOK {
		t.Fatalf("install into tpro: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var out struct {
		Name    string `json:"name"`
		Base    string `json:"base"`
		Version int    `json:"version"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode install: %v", err)
	}
	if out.Base != "greeter" || out.Version != 1 {
		t.Fatalf("install result = %+v, want base greeter v1", out)
	}

	// The copy lives under the caller (tpro), is vetted (referenceable), and has a body.
	if vetted, _ := mem.TemplateVetted("tpro", out.Name); !vetted {
		t.Fatalf("installed WFT %q not vetted/referenceable under tpro", out.Name)
	}
	if body, err := mem.GetTemplate("tpro", out.Name); err != nil || len(body) == 0 {
		t.Fatalf("installed WFT %q not readable under tpro: body=%s err=%v", out.Name, body, err)
	}

	// Re-install dedups on content hash: same version, no v2.
	w = install("u2", "tpro")
	if w.Code != http.StatusOK {
		t.Fatalf("re-install: status %d, want 200", w.Code)
	}
	var out2 struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out2)
	if out2.Version != 1 {
		t.Fatalf("re-install version = %d, want 1 (dedup)", out2.Version)
	}

	// The publishing team cannot install its own listing back into itself.
	w = install("u1", "tbiz")
	if w.Code != http.StatusBadRequest {
		t.Fatalf("self-install: status %d, want 400: %s", w.Code, w.Body.String())
	}
}

// The gallery's whole argument is that another team published this and you can
// trust it, so it has to name that team, not print the owner id (32 hex
// characters, which says nothing).
func TestMarketplaceListingNamesThePublishingTeam(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)
	ts, ok := s.Auth.Store.(auth.TeamStore)
	if !ok {
		t.Fatal("test server has no team store")
	}
	if err := ts.CreateTeam(context.Background(), auth.Team{ID: "platform", Name: "Platform Engineering"}); err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	if err := s.Auth.Store.(*auth.MemoryStore).AddMember(context.Background(), auth.TeamMember{TeamID: "platform", UserID: "dana", Role: auth.RoleEditor}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}

	publishAs(t, s, "dana", "platform", "greeter", store.VisibilityMarketplace)

	got := browseMkt(t, s, "dana", "platform")
	if len(got) != 1 {
		t.Fatalf("listings = %+v, want one", got)
	}
	if got[0].OwnerName != "Platform Engineering" {
		t.Errorf("ownerName = %q, want the team's name; the id alone tells a reader nothing", got[0].OwnerName)
	}
	if got[0].Owner != "platform" {
		t.Errorf("owner = %q, want the id kept alongside the name; installs key on it", got[0].Owner)
	}
}

// greeterV2IR is publishCanvasIR with different content, so publishing it over the
// same base mints a second version rather than deduping onto the first.
const greeterV2IR = `{
  "name": "my-reusable",
  "nodes": [
    {"id": "s1", "typeId": "run-script", "config": {"language": "bash", "source": "echo hello"}}
  ],
  "edges": []
}`

// installServer wires the install path end to end: team tpub has published
// greeter, and uid holds role in tinst and is a viewer in tpub, which is what lets
// it see tpub's listing. Returns the server and the listing's minted name. The
// publish runs before Authz and Audit are attached, so it neither needs a role nor
// leaves an event for the install assertions to trip over.
//
// tpub publishes twice so its listing sits at v2 while the copy tinst mints is its
// own v1. Same name on both sides would let an audit event naming the wrong one
// still pass.
func installServer(t *testing.T, uid string, role authz.Role) (*Server, string) {
	t.Helper()
	s, mem := marketplaceServer()
	for _, ir := range []string{publishCanvasIR, greeterV2IR} {
		if w := publishMktIR(s, "pub", "tpub", "greeter", store.VisibilityMarketplace, ir); w.Code != http.StatusOK {
			t.Fatalf("publish: status %d: %s", w.Code, w.Body.String())
		}
	}
	as := joinTeams(t, s, uid, role, "tinst")
	joinTeams(t, s, uid, authz.RoleViewer, "tpub")
	s.Authz = BuildEmbeddedChecker(as, true, nil)
	s.Audit = mem

	listings, err := mem.ListMarketplaceListings([]string{"tinst", "tpub"}, nil, 0, 0)
	if err != nil || len(listings) != 1 {
		t.Fatalf("listings = %+v (err %v), want the one greeter listing", listings, err)
	}
	return s, listings[0].Name
}

// installAs posts the install of listing as uid active on team.
func installAs(s *Server, listing, uid, team string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"name": listing})
	s.marketplaceInstall(w, reqAsTeam(http.MethodPost, string(body), uid, team))
	return w
}

// Install mints into the caller's registry, so it is a write on the team's
// templates and a viewer must not reach it.
func TestMarketplaceInstallRefusesViewer(t *testing.T) {
	s, listing := installServer(t, "u1", authz.RoleViewer)

	if w := installAs(s, listing, "u1", "tinst"); w.Code != http.StatusForbidden {
		t.Fatalf("viewer install: status %d, want 403: %s", w.Code, w.Body.String())
	}
	// The refusal held: nothing was minted under the caller.
	if bases, _ := s.Templates.ListBasesPaged("tinst", 0, 0); len(bases) != 0 {
		t.Fatalf("bases under tinst = %v, want none; the install must not have landed", bases)
	}

	// One refusal, recorded at the central choke point, under the capability it wanted.
	e := onlyEvent(t, s.Audit, "tinst")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != "template.write" {
		t.Fatalf("event = %q/%q, want template.write denied", e.Action, e.Outcome)
	}
	// Collection-scoped: the gate runs before the body, so there is no name yet to ask about.
	if e.ObjectType != "template" || e.ObjectID != "" {
		t.Errorf("event on %s/%q, want the template collection", e.ObjectType, e.ObjectID)
	}
	d := detailsOf(t, e)
	if d["authzAction"] != string(authz.ActionTemplateWrite) || d["reason"] != "rbac_denied" {
		t.Errorf("details = %v, want the raw authz action and a denial reason", d)
	}
}

// An install that lands is another team's work entering your registry, so the
// trail names where it came from.
func TestMarketplaceInstallAuditsSuccess(t *testing.T) {
	s, listing := installServer(t, "u1", authz.RoleEditor)

	w := installAs(s, listing, "u1", "tinst")
	if w.Code != http.StatusOK {
		t.Fatalf("editor install: status %d, want 200: %s", w.Code, w.Body.String())
	}
	var out struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode install: %v", err)
	}

	e := onlyEvent(t, s.Audit, "tinst")
	if e.Action != auditActionMarketplaceInstall || e.Outcome != store.AuditOutcomeSuccess {
		t.Fatalf("event = %q/%q, want marketplace.install success", e.Action, e.Outcome)
	}
	if out.Name == listing {
		t.Fatalf("copy and listing are both %q; the rest of this test cannot tell them apart", listing)
	}
	if e.ObjectType != "template" || e.ObjectID != out.Name {
		t.Errorf("event on %s/%s, want the INSTALLED copy %s", e.ObjectType, e.ObjectID, out.Name)
	}
	d := detailsOf(t, e)
	if d["from"] != "tpub" || d["listing"] != listing {
		t.Errorf("details = %v, want the publishing team and the listing %q it copied", d, listing)
	}
}

// The route carries no requireNotImpersonating wrapper: authorize refuses every
// non-read action an impersonator takes and records the refusal against the real
// admin.
func TestMarketplaceInstallRefusesAnImpersonator(t *testing.T) {
	s, listing := installServer(t, "u1", authz.RoleEditor)

	w := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"name": listing})
	r := reqAsTeam(http.MethodPost, string(body), "u1", "tinst")
	r = r.WithContext(contextWithImpersonation(r.Context(),
		impersonation{realAdminID: "admin", realAdminEmail: "admin@test"}))
	s.marketplaceInstall(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("impersonated install: status %d, want 403: %s", w.Code, w.Body.String())
	}
	if bases, _ := s.Templates.ListBasesPaged("tinst", 0, 0); len(bases) != 0 {
		t.Fatalf("bases under tinst = %v, want none", bases)
	}

	e := onlyEvent(t, s.Audit, "tinst")
	if e.Outcome != store.AuditOutcomeDenied || e.Action != "template.write" {
		t.Fatalf("event = %q/%q, want template.write denied", e.Action, e.Outcome)
	}
	// The trail names the admin who did it, not the user they were acting as.
	if e.ActorUserID != "admin" {
		t.Errorf("actor = %q, want the real admin", e.ActorUserID)
	}
	inner, _ := detailsOf(t, e)["details"].(map[string]any)
	if inner["reason"] != "impersonation_read_only" {
		t.Errorf("details = %s, want the impersonation refusal reason", e.Details)
	}
}

// A team with no name resolves to no byline rather than falling back to the id,
// because a meaningless hex string is worse than no attribution at all.
func TestMarketplaceListingWithoutATeamNameCarriesNoByline(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)
	// teamTemplatesServer creates its teams with an id and no name.
	publishAs(t, s, "alice", "acme", "greeter", store.VisibilityMarketplace)

	got := browseMkt(t, s, "alice", "acme")
	if len(got) != 1 {
		t.Fatalf("listings = %+v, want one", got)
	}
	if got[0].OwnerName != "" {
		t.Errorf("ownerName = %q, want empty so the gallery drops the byline", got[0].OwnerName)
	}
}
