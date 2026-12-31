//go:build pg_integration && fga_integration

package api

import (
	"context"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/authz"
	"github.com/dagweave/dagweave/internal/pgtest"
)

// removalScenarios runs the whole removal against real stores, a fresh database each time.
func removalScenarios(t *testing.T, checker func(t *testing.T, as *auth.PostgresStore) authz.Checker) {
	t.Helper()
	fixture := func(t *testing.T) *removalFixture {
		t.Helper()
		url := pgtest.Fresh(t)
		as, err := auth.NewPostgresStore(context.Background(), url)
		if err != nil {
			t.Fatalf("auth store: %v", err)
		}
		t.Cleanup(as.Close)
		return newRemovalFixture(t, moveStore(t, url), as, checker(t, as))
	}
	t.Run("delete and rejoin", func(t *testing.T) { fixture(t).testDelete(t) })
	t.Run("refuse", func(t *testing.T) { fixture(t).testRefuse(t) })
	t.Run("hand over to a member", func(t *testing.T) { fixture(t).testHandOver(t, `"userId":"carol"`, "carol") })
	t.Run("hand over to a group", func(t *testing.T) { fixture(t).testHandOver(t, `"groupId":"g-acme"`, "g-acme") })
}

func TestMemberRemovalPostgres(t *testing.T) {
	removalScenarios(t, func(_ *testing.T, as *auth.PostgresStore) authz.Checker {
		return BuildEmbeddedChecker(as, true, nil)
	})
}

func TestMemberRemovalOpenFGA(t *testing.T) {
	apiURL := startOpenFGA(t)
	removalScenarios(t, func(t *testing.T, as *auth.PostgresStore) authz.Checker {
		t.Helper()
		// Its own store, since the group and user ids are the same every time.
		fga := bootstrapFGA(t, apiURL)
		storeID, err := fga.GetStoreId()
		if err != nil {
			t.Fatalf("store id: %v", err)
		}
		modelID, err := fga.GetAuthorizationModelId()
		if err != nil {
			t.Fatalf("model id: %v", err)
		}
		c, err := BuildFGAChecker(as, true, nil, apiURL, storeID, modelID, "")
		if err != nil {
			t.Fatalf("checker: %v", err)
		}
		return c
	})
}
