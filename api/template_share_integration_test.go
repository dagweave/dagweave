//go:build pg_integration && fga_integration

package api

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/dagweave/dagweave/store"
)

func TestTemplateSharePostgres(t *testing.T) {
	ctx := context.Background()
	url := pgtest.Fresh(t)
	ws, err := store.NewPostgres(ctx, url)
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(ws.Close)
	as, err := auth.NewPostgresStore(ctx, url)
	if err != nil {
		t.Fatalf("auth store: %v", err)
	}
	t.Cleanup(as.Close)
	teams, groups, alice, bob := seedScenario(t, as)
	s := &Server{Templates: ws, Auth: &Auth{Store: as}, TeamsEnabled: true, Authz: BuildEmbeddedChecker(as, true, nil)}
	shareScenario(t, s, teams, groups, alice, bob)

	// A template read from another team carries the id of that team's row.
	name := mintShared(t, ws, teams[0], teams[1])
	if err := ws.SetVisibility(teams[1], name, store.VisibilityTeam); err != nil {
		t.Fatalf("SetVisibility: %v", err)
	}
	_, shared, err := store.OwnedTeamTemplate(ws, name, teams[:])
	if err != nil {
		t.Fatalf("OwnedTeamTemplate: %v", err)
	}
	_, theirs, err := store.OwnedTemplate(ws, name, teams[1])
	if err != nil {
		t.Fatalf("OwnedTemplate: %v", err)
	}
	if shared != theirs || shared.ID == name {
		t.Fatalf("shared = %+v, theirs = %+v", shared, theirs)
	}
}

func TestTemplateShareOpenFGA(t *testing.T) {
	apiURL := startOpenFGA(t)
	fga := bootstrapFGA(t, apiURL)
	storeID, err := fga.GetStoreId()
	if err != nil {
		t.Fatalf("store id: %v", err)
	}
	modelID, err := fga.GetAuthorizationModelId()
	if err != nil {
		t.Fatalf("model id: %v", err)
	}
	as := auth.NewMemoryStore()
	teams, groups, alice, bob := seedScenario(t, as)
	checker, err := BuildFGAChecker(as, true, nil, apiURL, storeID, modelID, "")
	if err != nil {
		t.Fatalf("checker: %v", err)
	}
	s := &Server{Templates: store.NewMemory(), Auth: &Auth{Store: as}, TeamsEnabled: true, Authz: checker}
	shareScenario(t, s, teams, groups, alice, bob)
}
