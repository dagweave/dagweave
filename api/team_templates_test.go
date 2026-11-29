package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/store"
)

// reqAsTeam builds a request carrying user uid with a pinned active team, so
// ownerID resolves to teamID when TEAMS_ENABLED is on (mirrors requireAuth).
func reqAsTeam(method, body, uid, teamID string) *http.Request {
	r := reqAs(method, body, uid)
	return r.WithContext(contextWithActiveTeam(r.Context(), teamID))
}

// teamTemplatesServer wires an authed, teams-on server whose auth store has an
// "acme" team with alice+bob as members and a separate "other" team with carol.
// Everyone also has a personal team (id = user id) so ListTeamsForUser resolves.
func teamTemplatesServer(t *testing.T, teamsEnabled bool) (*Server, *store.Memory) {
	t.Helper()
	as := auth.NewMemoryStore()
	ctx := context.Background()
	mkTeam := func(id string) {
		if err := as.CreateTeam(ctx, auth.Team{ID: id}); err != nil {
			t.Fatalf("CreateTeam %s: %v", id, err)
		}
	}
	mkMember := func(team, user string) {
		if err := as.AddMember(ctx, auth.TeamMember{TeamID: team, UserID: user, Role: auth.RoleEditor}); err != nil {
			t.Fatalf("AddMember %s/%s: %v", team, user, err)
		}
	}
	for _, id := range []string{"acme", "other", "alice", "bob", "carol"} {
		mkTeam(id)
	}
	// Personal-team memberships (id == user id) + shared-team memberships.
	mkMember("alice", "alice")
	mkMember("bob", "bob")
	mkMember("carol", "carol")
	mkMember("acme", "alice")
	mkMember("acme", "bob")
	mkMember("other", "carol")

	mem := store.NewMemory()
	s := &Server{Store: mem, Templates: mem, Auth: &Auth{Store: as}, TeamsEnabled: teamsEnabled}
	return s, mem
}

// publishAs publishes publishCanvasIR under name+visibility as uid with the given
// active team, returning the minted WFT name.
func publishAs(t *testing.T, s *Server, uid, team, name, visibility string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"name": name, "ir": json.RawMessage(publishCanvasIR), "visibility": visibility})
	w := httptest.NewRecorder()
	r := reqAsTeam(http.MethodPost, string(body), uid, team)
	s.publishTemplate(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("publish %s (%s): status %d: %s", name, visibility, w.Code, w.Body.String())
	}
	var out struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode publish: %v", err)
	}
	return out.Name
}

func listAs(t *testing.T, s *Server, uid, team string) []templateEntry {
	t.Helper()
	w := httptest.NewRecorder()
	s.listTemplates(w, reqAsTeam(http.MethodGet, "", uid, team))
	if w.Code != http.StatusOK {
		t.Fatalf("list as %s: status %d: %s", uid, w.Code, w.Body.String())
	}
	var out []templateEntry
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	return out
}

func getAs(t *testing.T, s *Server, uid, team, name string) int {
	t.Helper()
	w := httptest.NewRecorder()
	r := reqAsTeam(http.MethodGet, "", uid, team)
	r.SetPathValue("name", name)
	s.getTemplate(w, r)
	return w.Code
}

// sharedEntry returns the shared (team-visible) entry for base, or nil.
func sharedEntry(entries []templateEntry, base string) *templateEntry {
	for i := range entries {
		if entries[i].Base == base && entries[i].Shared {
			return &entries[i]
		}
	}
	return nil
}

// TestTeamVisibleTemplateSharedWithTeammate is the headline slice proof:
// alice publishes a WFT team-visible under team "acme";
// bob (an acme member whose active team is his personal team) sees it in the
// "Team Templates" shared group and can fetch its body, while a private WFT and a
// non-member (carol) and the teams-off case never expose it.
func TestTeamVisibleTemplateSharedWithTeammate(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)

	// alice, active on acme, publishes one team-visible and one private WFT.
	shared := publishAs(t, s, "alice", "acme", "greeter", store.VisibilityTeam)
	priv := publishAs(t, s, "alice", "acme", "secret", store.VisibilityPrivate)

	// bob (active on his personal team) sees greeter as shared, not secret.
	bobList := listAs(t, s, "bob", "bob")
	if e := sharedEntry(bobList, "greeter"); e == nil {
		t.Fatalf("bob's list missing shared greeter: %+v", bobList)
	} else if e.Owner != "acme" {
		t.Fatalf("shared greeter owner = %q, want acme", e.Owner)
	}
	if sharedEntry(bobList, "secret") != nil {
		t.Fatalf("bob must NOT see private secret as shared: %+v", bobList)
	}
	if code := getAs(t, s, "bob", "bob", shared); code != http.StatusOK {
		t.Fatalf("bob GET shared %s: status %d, want 200", shared, code)
	}
	if code := getAs(t, s, "bob", "bob", priv); code != http.StatusNotFound {
		t.Fatalf("bob GET private %s: status %d, want 404", priv, code)
	}

	// carol (team "other", not an acme member) sees nothing shared and 404s the get.
	carolList := listAs(t, s, "carol", "carol")
	if sharedEntry(carolList, "greeter") != nil {
		t.Fatalf("carol must NOT see acme's team template: %+v", carolList)
	}
	if code := getAs(t, s, "carol", "carol", shared); code != http.StatusNotFound {
		t.Fatalf("carol GET shared %s: status %d, want 404", shared, code)
	}

	// alice, active on acme, sees greeter under her own (not shared) group, owner-exact.
	aliceList := listAs(t, s, "alice", "acme")
	if sharedEntry(aliceList, "greeter") != nil {
		t.Fatalf("acme's own template must not be double-listed as shared: %+v", aliceList)
	}
	var ownGreeter bool
	for _, e := range aliceList {
		if e.Base == "greeter" && !e.Shared {
			ownGreeter = true
		}
	}
	if !ownGreeter {
		t.Fatalf("alice's own list missing owner greeter: %+v", aliceList)
	}
}

// TestTeamVisibilityGatedOnTeamsEnabled proves the widening is gated: with
// TEAMS_ENABLED off, bob (still an acme member) never sees or fetches the
// team-visible template, so reads stay owner-exact.
//
// The fixture is a deployment that ran teams on and then turned them off, which is
// the only way a teams-off instance can hold a team-owned WFT: with the flag off
// ownerID ignores the active team, so its own publish path cannot mint one. If
// alice owned the template instead of acme, both refusals below would hold
// whatever callerTeamIDs did, so the test asserts its premise first.
func TestTeamVisibilityGatedOnTeamsEnabled(t *testing.T) {
	s, _ := teamTemplatesServer(t, true)
	shared := publishAs(t, s, "alice", "acme", "greeter", store.VisibilityTeam)

	// Teams on, bob reaches it; the refusals below are otherwise unattributable.
	if sharedEntry(listAs(t, s, "bob", "bob"), "greeter") == nil {
		t.Fatal("premise: teams on, bob must see acme's shared greeter, or the refusals below prove nothing")
	}
	if code := getAs(t, s, "bob", "bob", shared); code != http.StatusOK {
		t.Fatalf("premise: teams on, bob GET %s: status %d, want 200", shared, code)
	}

	// The operator turns teams off. The team rows and the acme-owned WFT stay.
	s.TeamsEnabled = false

	bobList := listAs(t, s, "bob", "")
	if sharedEntry(bobList, "greeter") != nil {
		t.Errorf("teams off: bob still lists acme's team template: %+v; the TEAMS_ENABLED gate in "+
			"callerTeamIDs is all that keeps a deployment carrying team rows with the feature off "+
			"from widening reads onto another owner's WFTs", bobList)
	}
	if code := getAs(t, s, "bob", "", shared); code != http.StatusNotFound {
		t.Errorf("teams off: bob GET %s: status %d, want 404; the TEAMS_ENABLED gate in callerTeamIDs "+
			"is all that keeps this read owner-exact, and this template is owned by acme", shared, code)
	}
}

// errTeamLookupDown is the error Postgres ListTeamsForUser returns when its
// JOIN column list is out of step with scanTeam.
var errTeamLookupDown = errors.New("number of field descriptions must equal number of destinations, got 11 and 12")

// failingTeamStore is an auth store where ListTeamsForUser is the one call that
// fails while every other team query works.
type failingTeamStore struct{ *auth.MemoryStore }

func (failingTeamStore) ListTeamsForUser(context.Context, string) ([]auth.Team, error) {
	return nil, errTeamLookupDown
}

// TestTeamLookupFailureIsNotAnEmptyTeamList : callerTeamIDs
// must not return nil on a store error, since nil is also what it returns for
// somebody genuinely in no teams, and the three paths that widen on team
// membership would carry on with a narrowed view as if it were the true one.
//
// An empty team list only narrows what the store returns, so this is not an
// escalation. The failure shows up as a 404 bob cannot tell from the 404 for a
// template he may not see, a listing with the Team Templates group absent, or a
// run dispatched against WFTs it could not resolve. Each must be a 500.
func TestTeamLookupFailureIsNotAnEmptyTeamList(t *testing.T) {
	s, mem := teamTemplatesServer(t, true)
	s.Connectors = mem
	shared := publishAs(t, s, "alice", "acme", "greeter", store.VisibilityTeam)

	// While the lookup works bob can see the row, so the statuses below are about the
	// lookup and not about whether the template is shared with him.
	if code := getAs(t, s, "bob", "bob", shared); code != http.StatusOK {
		t.Fatalf("precondition: bob GET %s: status %d, want 200", shared, code)
	}
	if sharedEntry(listAs(t, s, "bob", "bob"), "greeter") == nil {
		t.Fatal("precondition: bob's list is missing the shared greeter")
	}

	healthy, ok := s.Auth.Store.(*auth.MemoryStore)
	if !ok {
		t.Fatalf("teamTemplatesServer auth store is %T, want *auth.MemoryStore", s.Auth.Store)
	}
	s.Auth.Store = failingTeamStore{healthy}

	// The listing: without the fix this is a 200 whose Team Templates group is gone.
	w := httptest.NewRecorder()
	s.listTemplates(w, reqAsTeam(http.MethodGet, "", "bob", "bob"))
	if w.Code != http.StatusInternalServerError {
		t.Errorf("listTemplates with the team lookup down: status %d, want 500: %s", w.Code, w.Body)
	}

	// The read: without the fix this is the same 404 a non-member gets.
	if code := getAs(t, s, "bob", "bob", shared); code != http.StatusInternalServerError {
		t.Errorf("getTemplate with the team lookup down: status %d, want 500", code)
	}

	// The dispatch: without the fix the run reaches dispatchRun on an unreadable team
	// list and 404s on the unknown connector instead.
	rw := httptest.NewRecorder()
	rr := reqAsTeam(http.MethodPost, `{"connectorId":"conn-1","namespace":"prod"}`, "bob", "bob")
	// A real workflow, or the run stops at the id and never reaches the team lookup.
	wfID, _ := mem.Create([]byte(`{"name":"w"}`), "w", "", "bob")
	rr.SetPathValue("id", wfID)
	s.runWorkflow(rw, rr)
	if rw.Code != http.StatusInternalServerError {
		t.Errorf("runWorkflow with the team lookup down: status %d, want 500: %s", rw.Code, rw.Body)
	}
}
