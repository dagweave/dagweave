//go:build pg_integration

// Real-Postgres integration test for adopted runs.
//
// The Memory store round-trips a Go struct, so it cannot catch a missing adopted
// column, a wrong scan order, or the ON CONFLICT that stops two concurrent reports
// about one cluster Workflow minting two rows. Only a real Postgres with the
// embedded migrations applied as in production can. The predicates are not here:
// `AND NOT adopted`, the ListAdoptedRuns scoping and the dispatch reclaim's DELETE
// are three cross-store tables in run_adopt_test.go, driven from the callers below.
// Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresAdoptedRun -v
package store

import (
	"sync"
	"testing"
)

// The Postgres half of the table in run_adopt_test.go, which is where the
// `AND NOT adopted` predicates in run_postgres.go are actually held to anything.
func TestPostgresAdoptedRunMovesNoExistingNumber(t *testing.T) {
	runAdoptedRunMovesNoNumber(t, startPostgres(t))
}

// The Postgres half of the other table in run_adopt_test.go: the owner, adopted
// and connector conjuncts of the ListAdoptedRuns query.
func TestPostgresAdoptedRunListScope(t *testing.T) {
	runAdoptedListScope(t, startPostgres(t))
}

// The Postgres half of the third table: the four conjuncts of the reclaim's DELETE.
func TestPostgresDispatchReclaimScope(t *testing.T) {
	runDispatchReclaimScope(t, startPostgres(t))
}

func TestPostgresAdoptedRunIntegration(t *testing.T) {
	p := startPostgres(t)
	owner, _ := newID()
	conn, _ := newID()

	adopted, err := p.UpdateRunStatus(RunStatusUpdate{
		OwnerID: owner, ConnectorID: conn,
		ArgoUID: "uid-1", SetArgoUID: "uid-1",
		SetArgoName: "nightly-etl-abc12", SetArgoNamespace: "data",
		Phase: "FAILED", Adopt: true,
		Nodes: []byte(`[{"id":"n1","name":"load","phase":"FAILED","message":"exit 1"}]`),
	})
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}

	// (a) The column and the identity round-trip through the real schema.
	got, err := p.GetRun(adopted.ID, owner)
	if err != nil || !got.Adopted {
		t.Fatalf("GetRun adopted: Adopted=%v err=%v", got.Adopted, err)
	}
	if got.ArgoName != "nightly-etl-abc12" || got.ArgoNamespace != "data" || got.Source != "" {
		t.Fatalf("adopted row = %+v", got)
	}
	if !adopted.JustFailed || adopted.RootCauseNode != "load" {
		t.Fatalf("first sight of a failed foreign run: JustFailed=%v rootCause=%q", adopted.JustFailed, adopted.RootCauseNode)
	}

	// (b) Concurrent reports about one cluster Workflow settle on one row. The
	// watcher re-reports on every change, so this race is the normal case.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = p.UpdateRunStatus(RunStatusUpdate{
				OwnerID: owner, ConnectorID: conn,
				ArgoUID: "uid-race", SetArgoUID: "uid-race",
				Phase: "RUNNING", Adopt: true,
			})
		}()
	}
	wg.Wait()
	rows, err := p.ListAdoptedRuns(owner, "", []string{conn}, 0, 0, RunFilter{})
	if err != nil {
		t.Fatalf("ListAdoptedRuns after race: %v", err)
	}
	raced := 0
	for _, r := range rows {
		if r.ArgoUID == "uid-race" {
			raced++
		}
	}
	if raced != 1 {
		t.Fatalf("eight concurrent reports produced %d rows, want 1", raced)
	}
}
