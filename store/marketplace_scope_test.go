// One table for the marketplace visibility clause, driven over both implementations. A listing
// goes back only to the team that published it, so the fixture publishes from two teams and leaves
// a private and a team-visible row behind to prove neither is a listing. A gallery can only answer
// shorter or longer, so the viewer that must not see a row is the case that matters. Memory walks
// a map and Postgres spells it as a DISTINCT ON over a WHERE.
package store

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// marketplaceStore is the visibility clause's two readers plus what publishes a row.
type marketplaceStore interface {
	ResolveOrMint(ownerID, base, contentHash string, body, inputSchema json.RawMessage) (string, int, error)
	SetVisibility(ownerID, name, visibility string) error
	SetPublished(ownerID, name string, published bool) error
	ListMarketplaceListings(viewerIDs, orgTeamIDs []string, limit, offset int) ([]MarketplaceListing, error)
	GetMarketplaceTemplate(name string, viewerIDs, orgTeamIDs []string) (string, string, json.RawMessage, error)
}

func runMarketplaceScope(t *testing.T, s marketplaceStore) {
	t.Helper()
	mint := func(owner, base, hash, body string) string {
		t.Helper()
		name, _, err := s.ResolveOrMint(owner, base, hash, json.RawMessage(body), nil)
		if err != nil {
			t.Fatalf("ResolveOrMint(%s, %s): %v", owner, base, err)
		}
		return name
	}
	publish := func(owner, name, visibility string) {
		t.Helper()
		if err := s.SetVisibility(owner, name, visibility); err != nil {
			t.Fatalf("SetVisibility(%s, %s, %s): %v", owner, name, visibility, err)
		}
		// Both halves, in the order publishTemplate writes them: a listing is published.
		if err := s.SetPublished(owner, name, true); err != nil {
			t.Fatalf("SetPublished(%s, %s): %v", owner, name, err)
		}
	}

	// acme lists greeter at both versions, so the gallery has a collapse to get wrong.
	greeter1 := mint("acme", "greeter", "h-g1", `{"g":1}`)
	greeter2 := mint("acme", "greeter", "h-g2", `{"g":2}`)
	publish("acme", greeter1, VisibilityMarketplace)
	publish("acme", greeter2, VisibilityMarketplace)
	// Neither of these is a listing: one was never shared, the other was shared down the team path.
	secret := mint("acme", "secret", "h-s1", `{"s":1}`)
	shared := mint("acme", "shared", "h-sh1", `{"sh":1}`)
	publish("acme", shared, VisibilityTeam)
	// globex lists two of its own.
	packer := mint("globex", "packer", "h-p1", `{"p":1}`)
	hidden := mint("globex", "hidden", "h-h1", `{"h":1}`)
	publish("globex", packer, VisibilityMarketplace)
	publish("globex", hidden, VisibilityMarketplace)
	// One base published by both teams, so a name collision has a winner to pick.
	acmeCollide := mint("acme", "collide", "h-c1", `{"c":"acme"}`)
	globexCollide := mint("globex", "collide", "h-c2", `{"c":"globex"}`)
	publish("acme", acmeCollide, VisibilityMarketplace)
	publish("globex", globexCollide, VisibilityMarketplace)
	// Still carrying the scope that listed to every team, as a row migration 0095 missed would.
	stale := mint("globex", "stale", "h-st1", `{"st":1}`)
	publish("globex", stale, "marketplace-deployment")
	// Withdrawn: published, then unpublished. Its scope is still set.
	withdrawn := mint("globex", "withdrawn", "h-w1", `{"w":1}`)
	publish("globex", withdrawn, VisibilityMarketplace)
	if err := s.SetPublished("globex", withdrawn, false); err != nil {
		t.Fatalf("SetPublished(globex, %s, false): %v", withdrawn, err)
	}

	listings := func(viewers []string, limit, offset int) []string {
		t.Helper()
		got, err := s.ListMarketplaceListings(viewers, nil, limit, offset)
		if err != nil {
			t.Fatalf("ListMarketplaceListings(%v): %v", viewers, err)
		}
		out := make([]string, len(got))
		for i, l := range got {
			out[i] = l.Owner + "/" + l.Name
		}
		return out
	}

	// Fatal and ahead of the subtests: subtests are independent, so a premise written as a case leaves the rest green in the run where it goes red.
	acmeSees := []string{"acme/" + acmeCollide, "acme/" + greeter2}
	if got := listings([]string{"acme"}, 0, 0); !slices.Equal(got, acmeSees) {
		t.Fatalf("acme's own gallery reads back as %v, want %v; nothing below proves anything until it does", got, acmeSees)
	}
	globexSees := []string{"globex/" + globexCollide, "globex/" + hidden, "globex/" + packer}
	if got := listings([]string{"globex"}, 0, 0); !slices.Equal(got, globexSees) {
		t.Fatalf("globex's gallery reads back as %v, want %v; without a listing of theirs to leak, every scoping case below passes on an empty gallery", got, globexSees)
	}

	t.Run("ListMarketplaceListings", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			viewers       []string
			limit, offset int
			want          []string
			why           string
		}{
			{"a team sees its own listings and no other team's", []string{"acme"}, 0, 0, acmeSees,
				"globex's hidden is published at the same visibility as acme's greeter and differs only by owner, so this list is the team half of the clause and nothing else"},
			{"the other team sees the mirror of that", []string{"globex"}, 0, 0, globexSees,
				"acme's greeter is the row that must not be here, and a viewer set that widened would show one team the templates another chose to keep in-house"},
			{"a viewer in both teams sees both", []string{"acme", "globex"}, 0, 0,
				[]string{"acme/" + acmeCollide, "acme/" + greeter2, "globex/" + globexCollide, "globex/" + hidden, "globex/" + packer},
				"the viewer set is a list because a user is in more than one team, so a clause that read only its first entry would drop the second team's listings"},
			{"a viewer in no team sees nothing", nil, 0, 0, nil,
				"an empty viewer set is the signed-out gallery, and an ANY over an empty array has to match no owner rather than every owner"},
			{"an unknown viewer sees nothing", []string{"nobody"}, 0, 0, nil,
				"a viewer id is the whole input, so an id that belongs to no team must not be a way to read either team's shelf"},
			{"the window is a page of the same ordered set", []string{"acme", "globex"}, 2, 1,
				[]string{"acme/" + greeter2, "globex/" + globexCollide},
				"a limit taken before the ordering pages a different set each time, and the gallery is the one list a signed-out visitor can ask for unbounded"},
			{"an offset past the end is empty rather than a wrap", []string{"acme"}, 2, 99, nil,
				"an offset the store subtracts rather than clamps reads backwards from the end and shows the first page again"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				if got := listings(tc.viewers, tc.limit, tc.offset); !slices.Equal(got, tc.want) {
					t.Fatalf("ListMarketplaceListings(%v, %d, %d) = %v, want %v; %s", tc.viewers, tc.limit, tc.offset, got, tc.want, tc.why)
				}
			})
		}

		// Only the latest version of a base is a listing, and greeter has two.
		for _, l := range listings([]string{"acme"}, 0, 0) {
			if l == "acme/"+greeter1 {
				t.Fatalf("the gallery carries %s as well as %s; a collapse that keeps every version turns one template into a page of near-identical cards", greeter1, greeter2)
			}
		}
	})

	t.Run("GetMarketplaceTemplate", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			wftName   string
			viewers   []string
			wantOwner string
			wantBase  string
			wantBody  string
			wantErr   error
			why       string
		}{
			{"the publishing team fetches its own listing", greeter2, []string{"acme"}, "acme", "greeter", `{"g":2}`, nil,
				"this is the install path behind the gallery card, so a listing that lists and will not fetch is a button that always fails"},
			{"an older version fetches by its own name", greeter1, []string{"acme"}, "acme", "greeter", `{"g":1}`, nil,
				"the gallery collapses to the newest but an install already pinned to v1 asks for v1 by name, and that read is not the gallery's"},
			{"another team's listing does not fetch by name", packer, []string{"acme"}, "", "", "", ErrNotFound,
				"no listing reaches every team any more, so a name read off another team's card must not install"},
			{"a row left at the removed scope fetches for nobody, its own team included", stale, []string{"globex", "nobody"}, "", "", "", ErrNotFound,
				"a reader that still knew marketplace-deployment would hand every tenant a row the migration missed"},
			{"a collision goes to the lowest owner id", acmeCollide, []string{"acme", "globex"}, "acme", "collide", `{"c":"acme"}`, nil,
				"both teams minted the same name at the same visibility, and a fetch with no tie-break returns whichever row the plan happened to reach first"},
			{"another team's team-scoped listing does not fetch", greeter2, []string{"globex"}, "", "", "", ErrNotFound,
				"the name is guessable from the base, so this clause is the only thing between a held name and another team's body"},
			{"a signed-out viewer does not get a team-scoped listing", greeter2, nil, "", "", "", ErrNotFound,
				"an empty viewer set must match no owner rather than every owner, which is what an ANY over an empty array has to mean"},
			{"a private template is not a listing to its own team", secret, []string{"acme"}, "", "", "", ErrNotFound,
				"the marketplace path answers on visibility alone, so a private row reachable through it publishes everything the owner never published"},
			{"a team-visible template is not a listing either", shared, []string{"acme"}, "", "", "", ErrNotFound,
				"team visibility is the other sharing path with its own reader, and folding the two together puts every shared template in the public gallery"},
			{"an unknown name does not fetch", "no-such-v1", []string{"acme"}, "", "", "", ErrNotFound,
				"a miss must read the same as a refusal, or the gallery becomes a way to ask which templates exist"},
			{"an unpublished listing does not fetch, for its owner or anybody", withdrawn, []string{"globex"}, "", "", "", ErrNotFound,
				"unpublish clears the flag and deliberately leaves the scope behind for a re-publish, so a reader answering on visibility alone keeps installing a template its owner withdrew"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				owner, base, body, err := s.GetMarketplaceTemplate(tc.wftName, tc.viewers, nil)
				if tc.wantErr != nil {
					if !errors.Is(err, tc.wantErr) {
						t.Fatalf("GetMarketplaceTemplate(%s, %v) = %s/%s, %v, want %v; %s", tc.wftName, tc.viewers, owner, base, err, tc.wantErr, tc.why)
					}
					return
				}
				if err != nil {
					t.Fatalf("GetMarketplaceTemplate(%s, %v): %v; %s", tc.wftName, tc.viewers, err, tc.why)
				}
				if owner != tc.wantOwner || base != tc.wantBase || compactJSON(t, body) != tc.wantBody {
					t.Fatalf("GetMarketplaceTemplate(%s, %v) = %s/%s %s, want %s/%s %s; %s",
						tc.wftName, tc.viewers, owner, base, body, tc.wantOwner, tc.wantBase, tc.wantBody, tc.why)
				}
			})
		}
	})
}

// The memory half of the table, in `go test ./store/...` with no tag.
func TestMemoryMarketplaceScope(t *testing.T) {
	runMarketplaceScope(t, NewMemory())
}

// runOrganisationScope is the organisation half of the clause. acme and globex are
// in one organisation and initech is in none. An organisation listing reaches the
// teams in the publisher's organisation and its own members, and a plain
// marketplace listing still reaches only its own members whatever organisation
// its team is in.
func runOrganisationScope(t *testing.T, s marketplaceStore) {
	t.Helper()
	publish := func(owner, base, visibility string, published bool) string {
		t.Helper()
		name, _, err := s.ResolveOrMint(owner, base, "h-"+owner+"-"+base, json.RawMessage(`{"b":"`+owner+base+`"}`), nil)
		if err != nil {
			t.Fatalf("ResolveOrMint(%s, %s): %v", owner, base, err)
		}
		if err := s.SetVisibility(owner, name, visibility); err != nil {
			t.Fatalf("SetVisibility: %v", err)
		}
		if err := s.SetPublished(owner, name, published); err != nil {
			t.Fatalf("SetPublished: %v", err)
		}
		return name
	}
	shared := publish("acme", "shared", VisibilityOrganisation, true)
	inHouse := publish("acme", "inhouse", VisibilityMarketplace, true)
	withdrawn := publish("acme", "withdrawn", VisibilityOrganisation, false)
	theirs := publish("globex", "theirs", VisibilityOrganisation, true)
	outsider := publish("initech", "outsider", VisibilityOrganisation, true)
	org := []string{"acme", "globex"}

	listings := func(viewers, orgTeams []string) []string {
		t.Helper()
		got, err := s.ListMarketplaceListings(viewers, orgTeams, 0, 0)
		if err != nil {
			t.Fatalf("ListMarketplaceListings(%v, %v): %v", viewers, orgTeams, err)
		}
		out := make([]string, len(got))
		for i, l := range got {
			out[i] = l.Owner + "/" + l.Name
		}
		return out
	}
	for _, tc := range []struct {
		name              string
		viewers, orgTeams []string
		want              []string
		why               string
	}{
		{"a team in the organisation sees its own and the other team's organisation listings", []string{"globex"}, org,
			[]string{"acme/" + shared, "globex/" + theirs},
			"acme's in-house listing is the row that must not be here: joining an organisation widens nothing its publisher did not choose"},
		{"the publisher sees both its scopes", []string{"acme"}, org,
			[]string{"acme/" + inHouse, "acme/" + shared, "globex/" + theirs},
			"an organisation listing is a listing to its own team too"},
		{"a team outside sees only its own", []string{"initech"}, nil,
			[]string{"initech/" + outsider},
			"initech is in no organisation, so its organisation listing reaches its own members and nobody else's reaches it"},
		{"a team that left keeps its own listing and loses the rest", []string{"globex"}, nil,
			[]string{"globex/" + theirs},
			"the organisation set is read at request time, so leaving is the moment the other teams' listings go"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := listings(tc.viewers, tc.orgTeams); !slices.Equal(got, tc.want) {
				t.Fatalf("listings = %v, want %v; %s", got, tc.want, tc.why)
			}
		})
	}

	for _, tc := range []struct {
		name              string
		wftName           string
		viewers, orgTeams []string
		wantErr           error
	}{
		{"an organisation listing installs inside the organisation", shared, []string{"globex"}, org, nil},
		{"and not from outside it, even by name", shared, []string{"initech"}, nil, ErrNotFound},
		{"an in-house listing does not install from another team in the organisation", inHouse, []string{"globex"}, org, ErrNotFound},
		{"an unpublished organisation listing installs for nobody", withdrawn, []string{"acme"}, org, ErrNotFound},
		{"an outsider's organisation listing does not reach in", outsider, []string{"acme"}, org, ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := s.GetMarketplaceTemplate(tc.wftName, tc.viewers, tc.orgTeams)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("GetMarketplaceTemplate(%s, %v, %v) = %v, want %v", tc.wftName, tc.viewers, tc.orgTeams, err, tc.wantErr)
			}
		})
	}
}

func TestMemoryOrganisationScope(t *testing.T) {
	runOrganisationScope(t, NewMemory())
}
