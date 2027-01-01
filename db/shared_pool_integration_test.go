//go:build pg_integration

package db_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/dagweave/dagweave/auth"
	"github.com/dagweave/dagweave/internal/pgtest"
	"github.com/dagweave/dagweave/store"
)

// The api serves the workflow tables and the auth tables from one process, and
// a deployment's max_connections is small enough that two pools each honouring
// pool_max_conns could overrun it. The cap has to hold across both stores together.
func TestWorkflowAndAuthStoresShareOnePoolsConnections(t *testing.T) {
	ctx := context.Background()
	url := pgtest.Fresh(t)
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	const cap = 3
	url += sep + "application_name=sharedpool&pool_max_conns=3"

	st, err := store.NewPostgres(ctx, url)
	if err != nil {
		t.Fatalf("open the store: %v", err)
	}
	defer st.Close()
	as := auth.NewPostgresStoreOnPool(st.Pool())
	defer as.Close()

	var wg sync.WaitGroup
	for range 20 {
		wg.Add(2)
		go func() { defer wg.Done(); _, _ = st.List("team") }()
		go func() { defer wg.Done(); _, _ = as.UserByEmail(ctx, "nobody@example.com") }()
	}
	wg.Wait()

	var held int
	if err := st.Pool().QueryRow(ctx,
		`SELECT count(*) FROM pg_stat_activity WHERE application_name = 'sharedpool'`).Scan(&held); err != nil {
		t.Fatalf("count connections: %v", err)
	}
	if held > cap {
		t.Fatalf("the two stores hold %d connections, want at most pool_max_conns=%d between them", held, cap)
	}

	// Closing the lent pool's user must not take the owner's pool with it.
	as.Close()
	if _, err := st.Get("nothing", "team"); err == nil || strings.Contains(err.Error(), "closed pool") {
		t.Fatalf("the store lost its pool when the auth store closed: %v", err)
	}
}
