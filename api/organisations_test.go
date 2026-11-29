package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// orgServer has three teams, each owned by one person: plat, data and web. dave
// edits in plat and owns nothing.
func orgServer(t *testing.T) (*Server, *store.Memory, *auth.MemoryStore) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	for _, tm := range []struct{ id, owner string }{
		{"plat", "alice"}, {"data", "bob"}, {"web", "carol"},
	} {
		if err := as.CreateTeam(ctx, auth.Team{ID: tm.id, Name: tm.id}); err != nil {
			t.Fatalf("CreateTeam: %v", err)
		}
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: tm.id, UserID: tm.owner, Role: auth.RoleOwner}); err != nil {
			t.Fatalf("AddMember: %v", err)
		}
	}
	if err := as.AddMember(ctx, auth.TeamMember{TeamID: "plat", UserID: "dave", Role: auth.RoleEditor}); err != nil {
		t.Fatalf("AddMember: %v", err)
	}
	mem := store.NewMemory()
	s := &Server{
		Store: mem, Templates: mem, TeamsEnabled: true,
		Auth: &Auth{Store: as},
	}
	return s, mem, as
}

func orgCall(s *Server, h http.HandlerFunc, method, body, uid, team string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h(w, reqAsTeam(method, body, uid, team))
	return w
}

func wantCode(t *testing.T, w *httptest.ResponseRecorder, code int, what string) {
	t.Helper()
	if w.Code != code {
		t.Fatalf("%s: status %d, want %d: %s", what, w.Code, code, w.Body.String())
	}
}

// acmeWithPlatAndData is plat's owner making the Acme organisation and data's
// owner accepting the invitation, all through the API. Returns its id.
func acmeWithPlatAndData(t *testing.T, s *Server) string {
	t.Helper()
	w := orgCall(s, s.createOrganisation, http.MethodPost, `{"name":"Acme"}`, "alice", "plat")
	wantCode(t, w, http.StatusOK, "create")
	var made struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &made)
	wantCode(t, orgCall(s, s.inviteTeam, http.MethodPost, `{"teamId":"data"}`, "alice", "plat"), http.StatusNoContent, "invite data")
	wantCode(t, orgCall(s, s.acceptOrganisation, http.MethodPost, `{"organisationId":"`+made.ID+`"}`, "bob", "data"),
		http.StatusNoContent, "data accepts")
	return made.ID
}

func listingBases(t *testing.T, s *Server, uid, team string) map[string]listingView {
	t.Helper()
	out := map[string]listingView{}
	for _, l := range browseMkt(t, s, uid, team) {
		out[l.Base] = l
	}
	return out
}

func installCode(s *Server, name, uid, team string) int {
	return installAs(s, name, uid, team).Code
}

func listingDetailCode(s *Server, name, uid, team string) int {
	w := httptest.NewRecorder()
	r := reqAsTeam(http.MethodGet, "", uid, team)
	r.SetPathValue("name", name)
	s.marketplaceListing(w, r)
	return w.Code
}

// A team outside the organisation cannot see an organisation listing, cannot read
// it and cannot install it, even with its name in hand. A team inside can do all three.
func TestAnOrganisationListingStaysInsideTheOrganisation(t *testing.T) {
	s, _, _ := orgServer(t)
	acmeWithPlatAndData(t, s)
	name := publishAs(t, s, "alice", "plat", "greeter", store.VisibilityOrganisation)

	got := listingBases(t, s, "bob", "data")
	if l, ok := got["greeter"]; !ok || !l.Organisation || l.Owner != "plat" || l.OwnerName != "plat" {
		t.Fatalf("data sees %+v, want plat's greeter marked as an organisation listing and named for plat", got)
	}
	if code := listingDetailCode(s, name, "bob", "data"); code != http.StatusOK {
		t.Fatalf("data reading the listing: %d, want 200", code)
	}
	if code := installCode(s, name, "bob", "data"); code != http.StatusOK {
		t.Fatalf("data installing the listing: %d, want 200", code)
	}

	if got := browseMkt(t, s, "carol", "web"); len(got) != 0 {
		t.Fatalf("web, outside the organisation, sees %+v", got)
	}
	if code := listingDetailCode(s, name, "carol", "web"); code != http.StatusNotFound {
		t.Errorf("web reading the listing by name: %d, want 404", code)
	}
	if code := installCode(s, name, "carol", "web"); code != http.StatusNotFound {
		t.Errorf("web installing the listing by name: %d, want 404", code)
	}
	if bases, _ := s.Templates.ListBasesPaged("web", 0, 0); len(bases) != 0 {
		t.Errorf("web's registry holds %v after a refused install", bases)
	}
}

// Taking a team out hides its organisation listings from the teams left behind,
// and theirs from it. What was already installed is a copy and stays.
func TestLeavingTheOrganisationHidesTheTeamsListings(t *testing.T) {
	s, mem, _ := orgServer(t)
	acmeWithPlatAndData(t, s)
	greeter := publishAs(t, s, "alice", "plat", "greeter", store.VisibilityOrganisation)
	w := installAs(s, greeter, "bob", "data")
	wantCode(t, w, http.StatusOK, "data installs greeter")
	var copied struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &copied)

	loader := publishAs(t, s, "bob", "data", "loader", store.VisibilityOrganisation)
	if _, ok := listingBases(t, s, "alice", "plat")["loader"]; !ok {
		t.Fatal("plat cannot see data's loader while both are in the organisation; the premise is wrong")
	}

	wantCode(t, orgCall(s, s.leaveOrganisation, http.MethodDelete, "", "bob", "data"), http.StatusNoContent, "data leaves")

	if _, ok := listingBases(t, s, "alice", "plat")["loader"]; ok {
		t.Error("plat still sees data's loader after data left")
	}
	if code := installCode(s, loader, "alice", "plat"); code != http.StatusNotFound {
		t.Errorf("plat installing data's loader by name after it left: %d, want 404", code)
	}
	mine := listingBases(t, s, "bob", "data")
	if _, ok := mine["loader"]; !ok {
		t.Error("data lost sight of its own loader by leaving")
	}
	if _, ok := mine["greeter"]; ok {
		t.Error("data still sees plat's greeter after leaving")
	}
	if body, err := mem.GetTemplate("data", copied.Name); err != nil || len(body) == 0 {
		t.Errorf("data's installed copy %q went with the organisation: %v", copied.Name, err)
	}
}

// Joining an organisation shows other teams nothing new. A listing reaches the
// organisation when its publisher publishes it there.
func TestAListingOnlyWidensWhenItsPublisherRepublishes(t *testing.T) {
	s, _, _ := orgServer(t)
	packer := publishAs(t, s, "alice", "plat", "packer", store.VisibilityMarketplace)
	acmeWithPlatAndData(t, s)

	if _, ok := listingBases(t, s, "bob", "data")["packer"]; ok {
		t.Fatal("plat joining an organisation widened its in-house packer listing to data")
	}
	if code := installCode(s, packer, "bob", "data"); code != http.StatusNotFound {
		t.Fatalf("data installing plat's in-house listing by name: %d, want 404", code)
	}

	if again := publishAs(t, s, "alice", "plat", "packer", store.VisibilityOrganisation); again != packer {
		t.Fatalf("republishing minted %s, want the same %s", again, packer)
	}
	if l, ok := listingBases(t, s, "bob", "data")["packer"]; !ok || !l.Organisation {
		t.Fatal("republishing at organisation did not reach data")
	}
}

// Who may do what: owners decide their own team's membership, admins invite,
// and only a team in an organisation can publish to one.
func TestOrganisationRoutesCheckWhoIsAsking(t *testing.T) {
	s, _, _ := orgServer(t)

	wantCode(t, orgCall(s, s.createOrganisation, http.MethodPost, `{"name":"Acme"}`, "dave", "plat"),
		http.StatusForbidden, "an editor creates an organisation")
	wantCode(t, orgCall(s, s.createOrganisation, http.MethodPost, `{"name":"  "}`, "alice", "plat"),
		http.StatusBadRequest, "a blank organisation name")
	org := acmeWithPlatAndData(t, s)
	wantCode(t, orgCall(s, s.createOrganisation, http.MethodPost, `{"name":"Again"}`, "alice", "plat"),
		http.StatusConflict, "a second organisation for plat")

	wantCode(t, orgCall(s, s.inviteTeam, http.MethodPost, `{"teamId":"web"}`, "bob", "data"),
		http.StatusForbidden, "a team owner who is not an admin invites")
	wantCode(t, orgCall(s, s.inviteTeam, http.MethodPost, `{"teamId":"nope"}`, "alice", "plat"),
		http.StatusNotFound, "inviting a team that does not exist")
	wantCode(t, orgCall(s, s.inviteTeam, http.MethodPost, `{"teamId":"data"}`, "alice", "plat"),
		http.StatusConflict, "inviting a team already in")
	wantCode(t, orgCall(s, s.acceptOrganisation, http.MethodPost, `{"organisationId":"`+org+`"}`, "carol", "web"),
		http.StatusNotFound, "accepting with no invitation")

	wantCode(t, orgCall(s, s.inviteTeam, http.MethodPost, `{"teamId":"web"}`, "alice", "plat"), http.StatusNoContent, "invite web")
	w := orgCall(s, s.getOrganisation, http.MethodGet, "", "carol", "web")
	wantCode(t, w, http.StatusOK, "web reads its organisation")
	var view struct {
		Organisation *organisationView `json:"organisation"`
		Invitations  []orgTeamView     `json:"invitations"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	if view.Organisation != nil || len(view.Invitations) != 1 || view.Invitations[0].Name != "Acme" {
		t.Fatalf("web's view = %+v, want no organisation and Acme's invitation", view)
	}

	w = orgCall(s, s.getOrganisation, http.MethodGet, "", "alice", "plat")
	view.Organisation = nil
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	if view.Organisation == nil || !view.Organisation.Admin || len(view.Organisation.Teams) != 2 || len(view.Organisation.Invited) != 1 {
		t.Fatalf("plat's admin view = %+v, want admin, two teams and web invited", view.Organisation)
	}
	w = orgCall(s, s.getOrganisation, http.MethodGet, "", "bob", "data")
	view.Organisation = nil
	_ = json.Unmarshal(w.Body.Bytes(), &view)
	if view.Organisation == nil || view.Organisation.Admin || view.Organisation.Invited != nil {
		t.Fatalf("data's view = %+v, want the organisation without the admin's invite list", view.Organisation)
	}

	if w := publishMkt(s, "carol", "web", "greeter", store.VisibilityOrganisation); w.Code != http.StatusBadRequest {
		t.Errorf("a team in no organisation publishing to one: %d, want 400", w.Code)
	}

	wantCode(t, orgCall(s, s.leaveOrganisation, http.MethodDelete, "", "dave", "plat"),
		http.StatusForbidden, "an editor takes the team out")
	wantCode(t, orgCall(s, s.leaveOrganisation, http.MethodDelete, "", "carol", "web"),
		http.StatusBadRequest, "leaving with no organisation")

	w = orgCall(s, s.listTeams, http.MethodGet, "", "bob", "data")
	var teams struct {
		Teams []teamView `json:"teams"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &teams)
	if len(teams.Teams) != 1 || teams.Teams[0].Organisation == nil || teams.Teams[0].Organisation.Name != "Acme" {
		t.Fatalf("bob's teams = %+v, want data in Acme", teams.Teams)
	}
}
