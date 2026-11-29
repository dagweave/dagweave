//go:build pg_integration

// Real-Postgres integration test for the run-status broadcast (LISTEN/NOTIFY).
// The memory bus is a channel fan-out in one process, so it cannot catch a wrong
// channel name, a payload that will not round-trip, or a LISTEN registration lost
// because the connection went back to the pool; only a real database can. Two
// stores over one database stand in for two replicas. Gated behind pg_integration
// (needs docker), so excluded from `make check`. Run it with:
//
//	go test -tags pg_integration ./store/ -run TestPostgresRunEventBusIntegration -v
package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestPostgresRunEventBusIntegration(t *testing.T) {
	a := startPostgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// A second store over the same database, which is what a second replica is.
	b, err := NewPostgres(ctx, a.databaseURL)
	if err != nil {
		t.Fatalf("open second store: %v", err)
	}
	defer b.Close()

	listenA, err := a.ListenRunEvents(ctx)
	if err != nil {
		t.Fatalf("ListenRunEvents a: %v", err)
	}
	listenB, err := b.ListenRunEvents(ctx)
	if err != nil {
		t.Fatalf("ListenRunEvents b: %v", err)
	}

	want := RunEventNotice{RunID: "run-1", WorkflowID: "wf-1", OwnerID: "alice", Origin: "replica-b"}
	if err := b.NotifyRunEvent(want); err != nil {
		t.Fatalf("NotifyRunEvent: %v", err)
	}

	// Both listeners see it: a broadcast, not a queue one of them drains.
	for name, ch := range map[string]<-chan RunEventNotice{"a": listenA, "b": listenB} {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("listener %s got %+v, want %+v", name, got, want)
			}
		case <-time.After(30 * time.Second):
			t.Fatalf("listener %s received no notice over LISTEN/NOTIFY", name)
		}
	}
}

// A managed-database URL carries pool_max_conns, which only the pool parser
// understands. pgx.Connect hands it to the server, which answers FATAL:
// unrecognized configuration parameter, and cross-replica fan-out would stop.
func TestListenSurvivesThePoolParameterInTheURL(t *testing.T) {
	a := startPostgres(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sep := "?"
	if strings.Contains(a.databaseURL, "?") {
		sep = "&"
	}
	withPool, err := NewPostgres(ctx, a.databaseURL+sep+"pool_max_conns=4")
	if err != nil {
		t.Fatalf("open a store with pool_max_conns in its URL: %v", err)
	}
	defer withPool.Close()

	if _, err := withPool.ListenRunEvents(ctx); err != nil {
		t.Fatalf("a pool parameter in the URL killed the listener, so two replicas would "+
			"each show only the runs they dispatched: %v", err)
	}
}
